package router

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/logcoord"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type nativeHTTPWorker struct {
	*fedWorker
	subscribe func(context.Context, logcoord.LiveWorkerRequest, func(logcoord.Event) error) error
}

func (w *nativeHTTPWorker) LiveTail(ctx context.Context, q logcoord.LiveWorkerRequest, send func(logcoord.Event) error) error {
	return w.subscribe(ctx, q, send)
}

// 按 SSE 边界解析结构化帧，心跳注释和其他事件的正文不能满足断言。
func readNativeFrame(t *testing.T, body io.Reader, want string) logcoord.LiveFrame {
	t.Helper()
	scanner := bufio.NewScanner(body)
	var event, data string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if event == want {
				var frame logcoord.LiveFrame
				require.NoError(t, json.Unmarshal([]byte(data), &frame))
				require.Equal(t, want, frame.Type)
				return frame
			}
			event, data = "", ""
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "event":
			event = strings.TrimSpace(value)
		case "data":
			data += strings.TrimPrefix(value, " ") + "\n"
		}
	}
	require.NoError(t, scanner.Err())
	t.Fatalf("连接关闭前没有收到 %s 帧", want)
	return logcoord.LiveFrame{}
}

func TestNativeLogHTTPStreamsImmediatelyAndCancelsWorker(t *testing.T) {
	stopped := make(chan struct{})
	worker := &nativeHTTPWorker{fedWorker: &fedWorker{targets: []logcoord.WorkerTargetResult{{TargetID: "inst:1", State: logcoord.CoverageSuccess}}}}
	worker.subscribe = func(ctx context.Context, q logcoord.LiveWorkerRequest, send func(logcoord.Event) error) error {
		defer close(stopped)
		if len(q.TargetIDs) != 1 || q.TargetIDs[0] != "inst:1" {
			t.Errorf("查询目标不符 %v", q.TargetIDs)
		}
		if err := send(logcoord.Event{EventID: "real-time", LogSourceID: "inst:1/file", Message: "hello"}); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
	coord := logcoord.New(&fedResolver{targets: []logcoord.TargetInfo{{ID: "inst:1", WorkerID: "w1", Readiness: logcoord.ReadyOnline}}}, &fedDialer{clients: map[string]logcoord.WorkerClient{"w1": worker}})
	r, _ := setupFederationRouter(t, coord)
	token := getAdminToken(t, r)
	server := httptest.NewServer(r)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/v1/logs/federation/live?source=instance&instanceId=1", nil)
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "text/event-stream", media)
	frame := readNativeFrame(t, response.Body, "event")
	require.NotNil(t, frame.Event)
	require.Equal(t, "real-time", frame.Event.EventID)
	require.Equal(t, "inst:1/file", frame.Event.LogSourceID)
	require.Equal(t, "hello", frame.Event.Message)
	cancel()
	response.Body.Close()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("worker subscription survived browser cancel")
	}
}

func TestNativeLogHTTPRejectsTextSourcesAndUnauthenticatedClient(t *testing.T) {
	coord := logcoord.New(&fedResolver{}, &fedDialer{})
	r, _ := setupFederationRouter(t, coord)
	token := getAdminToken(t, r)
	for _, query := range []string{"source=worker", "source=control_plane", "view=platform", "to=2026-11-11T00:00:00Z", "cursor=historical"} {
		resp := makeRequest(r, "GET", "/api/v1/logs/federation/live?"+query, nil, token)
		require.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())
	}
	resp := makeRequest(r, "GET", "/api/v1/logs/federation/live?token="+token, nil, "")
	require.Equal(t, http.StatusUnauthorized, resp.Code)
}

func TestNativeLogHTTPRevocationStopsExistingConnection(t *testing.T) {
	stopped := make(chan struct{})
	worker := &nativeHTTPWorker{fedWorker: &fedWorker{targets: []logcoord.WorkerTargetResult{{TargetID: "inst:1", State: logcoord.CoverageSuccess}}}, subscribe: func(ctx context.Context, q logcoord.LiveWorkerRequest, send func(logcoord.Event) error) error {
		defer close(stopped)
		<-ctx.Done()
		return ctx.Err()
	}}
	coord := logcoord.New(&fedResolver{targets: []logcoord.TargetInfo{{ID: "inst:1", WorkerID: "w1", Readiness: logcoord.ReadyOnline}}}, &fedDialer{clients: map[string]logcoord.WorkerClient{"w1": worker}})
	r, db := setupFederationRouter(t, coord)
	token := getAdminToken(t, r)
	server := httptest.NewServer(r)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/v1/logs/federation/live?instanceId=1&source=instance", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer response.Body.Close()
	require.NoError(t, db.Model(&model.User{}).Where("username = ?", "admin").Update("status", model.UserStatusDisabled).Error)
	frame := readNativeFrame(t, response.Body, "error")
	require.Equal(t, "FORBIDDEN", frame.Code)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("worker survived permission revocation")
	}
}

func TestLiveConnectionLimitIsReleased(t *testing.T) {
	a, ok := acquireLiveSlot(900001)
	require.True(t, ok)
	defer a()
	b, ok := acquireLiveSlot(900001)
	require.True(t, ok)
	_, ok = acquireLiveSlot(900001)
	require.False(t, ok)
	b()
	c, ok := acquireLiveSlot(900001)
	require.True(t, ok)
	c()
}
