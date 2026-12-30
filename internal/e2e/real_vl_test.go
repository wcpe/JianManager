//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/logcoord"
	"github.com/wcpe/JianManager/internal/platform/logasset"
	"github.com/wcpe/JianManager/internal/worker/logs/logtail"
)

// 只运行已批准平台的本地可执行文件。普通测试不下载资产，也不接入已有日志库。
func startTestVL(t *testing.T, binary string) (*e2eClient, <-chan error) {
	t.Helper()
	pkg, ok := logasset.Approved(runtime.GOOS, runtime.GOARCH)
	require.True(t, ok, "当前平台没有批准的 VictoriaLogs 二进制")
	absolute, err := filepath.Abs(binary)
	require.NoError(t, err)
	file, err := os.Open(absolute)
	require.NoError(t, err)
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	closeErr := file.Close()
	require.NoError(t, err)
	require.NoError(t, closeErr)
	require.Equal(t, pkg.ExecutableSHA256, hex.EncodeToString(hash.Sum(nil)), "VictoriaLogs 校验未通过")
	dir := t.TempDir()
	port, free := servicePort(t)
	addr := "127.0.0.1:" + port
	cmd := exec.Command(absolute, "-httpListenAddr="+addr, "-storageDataPath="+filepath.Join(dir, "storage"), "-memory.allowedBytes=128MiB")
	cmd.Dir = dir
	free()
	exit := startTestProcess(t, cmd, "VictoriaLogs")
	vl := &e2eClient{baseURL: "http://" + addr, client: &http.Client{Timeout: 5 * time.Second}}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	require.NoError(t, waitForService(ctx, exit, func(ctx context.Context) error {
		resp, _, err := vl.requestContext(ctx, http.MethodGet, "/health", nil)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return errors.New(resp.Status)
		}
		return nil
	}))
	return vl, exit
}

func TestE2E_RealVictoriaLogs(t *testing.T) {
	binary := os.Getenv("JM_E2E_VL_BINARY")
	if binary == "" {
		if os.Getenv("JM_E2E_REQUIRE_VL") == "1" {
			t.Fatal("请提供 JM_E2E_VL_BINARY")
		}
		t.Skip("未指定本地 VictoriaLogs，运行 make e2e-real-vl 可单独验收")
	}
	prepareServices(t)
	vl, exit := startTestVL(t, binary)
	dir := t.TempDir()
	cp, nodeID, _ := setupClusterWithWorker(t, dir,
		"JIANMANAGER_LOG_QUERY_VL_URL="+vl.baseURL,
		"JIANMANAGER_LOG_INGEST_TIME_ZONE=UTC",
		"JIANMANAGER_LOG_TAILER_ENABLED=true",
		"JIANMANAGER_LOG_TAILER_SCAN_INTERVAL=200ms",
		"JIANMANAGER_LOG_TAILER_PROGRESS_INTERVAL=100ms",
		"JIANMANAGER_LOG_TAILER_READ_FROM_HEAD=true",
	)
	res, data, err := cp.request(http.MethodPost, "/api/v1/instances", map[string]any{
		"name": "log-test", "nodeId": nodeID, "type": "minecraft_java", "processType": "direct", "startCommand": "java -version",
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, res.StatusCode)
	var inst struct {
		ID   uint
		UUID string
	}
	require.NoError(t, json.Unmarshal(data, &inst))
	require.NotZero(t, inst.ID)
	require.NotEmpty(t, inst.UUID)
	target := "inst:" + strconv.FormatUint(uint64(inst.ID), 10)
	bindings, err := logtail.OpenBindings(filepath.Join(dir, "worker", "var", "log", "tailer.registry.jsonl.bindings.json"), "")
	require.NoError(t, err)
	entries := bindings.Entries()
	require.Len(t, entries, 1)
	require.Equal(t, inst.UUID, entries[0].UUID)
	require.Equal(t, target, entries[0].TargetID)
	wd := entries[0].WorkDir
	if !filepath.IsAbs(wd) {
		wd = filepath.Join(dir, wd)
	}
	rel, err := filepath.Rel(dir, wd)
	require.NoError(t, err)
	require.True(t, filepath.IsLocal(rel))
	require.NoError(t, os.MkdirAll(filepath.Join(wd, "logs"), 0700))
	logPath := filepath.Join(wd, "logs", "latest.log")
	const n = 9
	appendBatch := func(start, count int) []string {
		t.Helper()
		lines := make([]string, count)
		stamp := time.Now().UTC().Format("15:04:05")
		for i := range lines {
			lines[i] = fmt.Sprintf("[%s] [Server thread/INFO]: item-%d", stamp, start+i)
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		require.NoError(t, err)
		_, err = io.WriteString(f, strings.Join(lines, "\n")+"\n")
		closed := f.Close()
		require.NoError(t, err)
		require.NoError(t, closed)
		return lines
	}
	expected := appendBatch(0, n)
	// 等真实写入完成后再固定首个查询视图，避免把采集过程中的临时前缀当成最终快照。
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	committed := map[string]string{}
	require.NoError(t, waitForService(ctx, exit, func(ctx context.Context) error {
		res, body, err := vl.requestContext(ctx, http.MethodGet, "/select/logsql/query?query=*&limit=20", nil)
		if err != nil {
			return err
		}
		if res.StatusCode != http.StatusOK {
			return errors.New(res.Status)
		}
		rows := map[string]string{}
		decoder := json.NewDecoder(bytes.NewReader(body))
		for decoder.More() {
			var row struct {
				ID     string `json:"event_id"`
				Source string `json:"log_source_id"`
				Msg    string `json:"_msg"`
			}
			if err := decoder.Decode(&row); err != nil {
				return err
			}
			if row.Source == target+"/file" && row.ID != "" {
				rows[row.ID] = row.Msg
			}
		}
		if len(rows) != n {
			return fmt.Errorf("已入库 %d 条，期望 %d 条", len(rows), n)
		}
		committed = rows
		return nil
	}))
	const endpoint = "/api/v1/logs/federation"
	params := url.Values{"instanceId": {fmt.Sprint(inst.ID)}, "source": {"instance"}, "limit": {"3"}}
	got := map[string]string{}
	var messages []string
	for idx := 0; idx < 3; idx++ {
		res, data, err := cp.request(http.MethodGet, endpoint+"?"+params.Encode(), nil)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, res.StatusCode)
		var page logcoord.SearchResponse
		require.NoError(t, json.Unmarshal(data, &page))
		require.True(t, page.Coverage.Complete)
		require.Len(t, page.Items, 3)
		if idx == 0 {
			require.NotEmpty(t, page.View.ViewID)
			params.Set("viewId", page.View.ViewID)
		}
		require.Equal(t, params.Get("viewId"), page.View.ViewID)
		for _, item := range page.Items {
			require.Equal(t, target+"/file", item.LogSourceID)
			require.Equal(t, "INFO", item.Level)
			require.NotEmpty(t, item.EventID)
			require.Greater(t, item.RecordEnd, item.RecordStart)
			_, duplicate := got[item.EventID]
			require.False(t, duplicate)
			got[item.EventID] = item.Message
			messages = append(messages, item.Message)
		}
		require.Equal(t, idx == 2, page.Exhausted)
		require.Equal(t, idx == 2, page.NextCursor == "")
		params.Set("cursor", page.NextCursor)
	}
	require.Equal(t, committed, got)
	require.ElementsMatch(t, expected, messages)
	// 同一个文件的 9 行共享时间戳。三页拼接后的降序结果须与文件逐行反向对应，
	// 仅比较集合无法发现同秒事件被内容标识打乱。
	for i, message := range messages {
		require.Equal(t, expected[len(expected)-1-i], message)
	}
	params.Del("limit")
	params.Del("cursor")
	params.Del("viewId")
	// HTTP 响应头就绪后才写入新事件，不能靠重放历史记录通过。
	liveCtx, stop := context.WithTimeout(t.Context(), 40*time.Second)
	defer stop()
	req, err := http.NewRequestWithContext(liveCtx, http.MethodGet, cp.baseURL+endpoint+"/live?"+params.Encode(), nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+cp.token)
	response, err := (&http.Client{Timeout: 40 * time.Second}).Do(req)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, "text/event-stream", strings.SplitN(response.Header.Get("Content-Type"), ";", 2)[0])
	marker := appendBatch(n, 1)[0]
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		value, ok := strings.CutPrefix(scanner.Text(), "data: ")
		if !ok {
			continue
		}
		var frame logcoord.LiveFrame
		require.NoError(t, json.Unmarshal([]byte(value), &frame))
		require.NotEqual(t, "error", frame.Type, frame.Code)
		if frame.Type != "event" {
			continue
		}
		require.NotNil(t, frame.Event)
		row := frame.Event
		if _, replay := committed[row.EventID]; replay {
			continue
		}
		require.NotEmpty(t, row.EventID)
		require.Equal(t, target+"/file", row.LogSourceID)
		require.Equal(t, "INFO", row.Level)
		require.Equal(t, marker, row.Message)
		return
	}
	require.NoError(t, scanner.Err())
	t.Fatal("实时跟随提前结束，未收到新增事件")
}
