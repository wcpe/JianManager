package grpc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/metrics"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/internal/worker/ws"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 这里只验证推送、直接抓取和桥回执，不需要派生进程。启动桥协程前设置实例状态，
// 避免进程采样或退出时异步落盘干扰有界等待的断言。
func newObservedRegionServer(t *testing.T) (*Server, string) {
	t.Helper()
	manager := process.NewManager(t.TempDir())
	id := t.Name()
	require.NoError(t, manager.Create(id, "区域服", "unused", "", t.TempDir(), nil, false, process.ProcessTypeDirect, "", "", 0, 0))
	instance, exists := manager.GetInstance(id)
	require.True(t, exists)
	instance.State = process.StateRunning
	return NewServer(manager, "test-node", nil, nil, nil), id
}

func observedStatusText(now int64) string {
	return fmt.Sprintf(`{"latestMetricSnapshot":{"timestampMs":%d,"platform":"BUKKIT","server":{"tick":{"source":"FOLIA_GLOBAL_REGION"},"observedRegions":[{"worldName":"world","foliaRegionId":9007199254740993,"regionSequence":4,"observed":true,"sampleCount":42,"lastSeenMs":%d,"centerChunkX":111,"playerNames":["private-player"]}],"observedRegionWorlds":[]}}}`, now, now)
}

func TestGetInstanceMetrics_ObservedRegionsManaged(t *testing.T) {
	srv, instance := newObservedRegionServer(t)
	bridge, _, conn := newStateBridgeServer(t, instance)
	srv.bridge = bridge
	store := metrics.NewPushedSnapshotStore()
	srv.SetProbeSnapshotReader(store)
	store.Store(instance, metrics.ProbeSnapshot{TPS: 18.5, PlayersOnline: 3})

	now := time.Now().UnixMilli()
	output := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":{"isError":false,"content":[{"type":"text","text":%q}]}}`, observedStatusText(now))
	commands := make(chan map[string]any, 3)
	go func() {
		for {
			var command map[string]any
			if conn.ReadJSON(&command) != nil {
				return
			}
			commands <- command
			if conn.WriteJSON(map[string]any{"type": "event", "event": "command_result", "data": map[string]any{
				"requestId": command["requestId"], "success": true, "output": output,
			}}) != nil {
				return
			}
		}
	}()

	// 普通指标请求即使命中托管旧推送，也不应产生额外的桥流量。
	req := &workerpb.GetInstanceMetricsRequest{InstanceUuid: instance}
	resp, err := srv.GetInstanceMetrics(context.Background(), req)
	require.NoError(t, err)
	require.Empty(t, commands)
	require.Equal(t, float32(18.5), resp.Tps)

	req.IncludeObservedRegions = true
	resp, err = srv.GetInstanceMetrics(context.Background(), req)
	require.NoError(t, err)
	require.Len(t, commands, 1)
	command := <-commands
	require.Equal(t, "core", command["domain"])
	require.Equal(t, "mcp", command["action"])
	require.True(t, strings.HasPrefix(command["requestId"].(string), ws.ProbeReadRequestPrefix))
	require.JSONEq(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"server_status","arguments":{}}}`, command["payloadJson"].(string))
	require.Equal(t, float32(18.5), resp.Tps)
	require.Equal(t, int32(3), resp.OnlinePlayers)
	require.True(t, resp.ProbeAvailable)
	snapshot := resp.GetObservedRegionSnapshot()
	require.Equal(t, "fresh", snapshot.GetFreshness())
	require.Equal(t, now, snapshot.GetCollectedAtMs())
	require.Len(t, snapshot.GetRegions(), 1)
	require.Equal(t, int64(9007199254740993), snapshot.Regions[0].FoliaRegionId)
	require.Equal(t, int64(42), snapshot.Regions[0].GetSampleCount())
	require.Nil(t, snapshot.Regions[0].PlayerCount)
	require.NotContains(t, resp.String(), "private-player")
	require.NotContains(t, resp.String(), "centerChunkX")

	// 新推送的空数组也有明确含义，不能被额外回退覆盖。
	pushed, ok := metrics.ProbeSnapshotFromPushed(json.RawMessage(fmt.Sprintf(`{"tps":20,"timestampMs":%d,"tick":{"source":"FOLIA_GLOBAL_REGION"},"observedRegions":[],"observedRegionWorlds":[]}`, now)))
	require.True(t, ok)
	store.Store(instance, pushed)
	resp, err = srv.GetInstanceMetrics(context.Background(), req)
	require.NoError(t, err)
	require.Empty(t, commands)
	require.Equal(t, "fresh", resp.GetObservedRegionSnapshot().GetFreshness())
	require.Empty(t, resp.ObservedRegionSnapshot.Regions)
	req.IncludeObservedRegions = false
	resp, err = srv.GetInstanceMetrics(context.Background(), req)
	require.NoError(t, err)
	require.Nil(t, resp.ObservedRegionSnapshot, "普通实时请求不增加区域载荷")
	req.IncludeObservedRegions = true

	// 直接抓取已有区域快照时不得另发命令，避免把两份不同时间的样本混在一起。
	store.Forget(instance)
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `serverprobe_tps{window="1m"} 19.5
serverprobe_folia_observed_region_players{world="direct",folia_region_id="3",region="2",observed="true"} 1
`)
	}))
	t.Cleanup(probe.Close)
	req.ProbePort = int32(probe.Listener.Addr().(*net.TCPAddr).Port)
	resp, err = srv.GetInstanceMetrics(context.Background(), req)
	require.NoError(t, err)
	require.Empty(t, commands)
	require.Equal(t, float32(19.5), resp.Tps)
	require.Len(t, resp.GetObservedRegionSnapshot().GetRegions(), 1)
	require.Equal(t, "direct", resp.ObservedRegionSnapshot.Regions[0].WorldName)
}

func TestGetInstanceMetrics_ObservedRegionsUnavailableIsLocal(t *testing.T) {
	srv, instance := newObservedRegionServer(t)
	store := metrics.NewPushedSnapshotStore()
	store.Store(instance, metrics.ProbeSnapshot{TPS: 17.5, PlayersOnline: 4})
	srv.SetProbeSnapshotReader(store)
	req := &workerpb.GetInstanceMetricsRequest{InstanceUuid: instance, IncludeObservedRegions: true}
	check := func(ctx context.Context) {
		t.Helper()
		resp, err := srv.GetInstanceMetrics(ctx, req)
		require.NoError(t, err)
		require.True(t, resp.ProbeAvailable)
		require.Equal(t, float32(17.5), resp.Tps)
		require.Equal(t, int32(4), resp.OnlinePlayers)
		require.Empty(t, resp.GetObservedRegionSnapshot().GetRegions())
		require.NotEqual(t, "fresh", resp.GetObservedRegionSnapshot().GetFreshness())
	}
	check(context.Background())
	bridge, _, conn := newStateBridgeServer(t, instance)
	srv.bridge = bridge
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	start := time.Now()
	check(ctx)
	require.Less(t, time.Since(start), time.Second)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	var cmd map[string]any
	require.NoError(t, conn.ReadJSON(&cmd), "旧推送应尝试一次只读回退")
	require.NoError(t, conn.Close())
	require.Eventually(t, func() bool { return !bridge.IsConnected(instance) }, time.Second, 10*time.Millisecond)
	check(context.Background())
}

func TestObservedRegionsRead_ConcurrentWaitersShareOnlyOneCommand(t *testing.T) {
	const instance = "shared-read"
	bridge, _, conn := newStateBridgeServer(t, instance)
	srv := &Server{bridge: bridge}
	first := make(chan *workerpb.ObservedRegionSnapshot, 1)
	go func() { first <- srv.readObservedRegions(context.Background(), instance) }()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	var command map[string]any
	require.NoError(t, conn.ReadJSON(&command))

	// 第一笔仍在等回执；短截止的调用只结束自己的等待，不能清掉首笔或另发命令。
	ctx, cancel := context.WithTimeout(context.Background(), 220*time.Millisecond)
	defer cancel()
	require.Nil(t, srv.readObservedRegions(ctx, instance))
	output := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":%q}]}}`, observedStatusText(time.Now().UnixMilli()))
	require.NoError(t, conn.WriteJSON(map[string]any{"type": "event", "event": "command_result", "data": map[string]any{
		"requestId": command["requestId"], "success": true, "output": output,
	}}))
	require.Equal(t, "fresh", (<-first).GetFreshness())
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
	var timeout net.Error
	require.ErrorAs(t, conn.ReadJSON(&command), &timeout)
	require.True(t, timeout.Timeout())
}

func replyToObservedReads(conn *websocket.Conn, status string, failFirst bool) *atomic.Int32 {
	calls := &atomic.Int32{}
	go func() {
		for {
			var command map[string]any
			if conn.ReadJSON(&command) != nil {
				return
			}
			failed := calls.Add(1) == 1 && failFirst
			output := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":{"isError":%t,"content":[{"type":"text","text":%q}]}}`, failed, status)
			if conn.WriteJSON(map[string]any{"type": "event", "event": "command_result", "data": map[string]any{
				"requestId": command["requestId"], "success": true, "output": output,
			}}) != nil {
				return
			}
		}
	}()
	return calls
}

func reconnectObservedBridge(t *testing.T, url, instance string) *websocket.Conn {
	t.Helper()
	conn := dialStateBridge(t, url, instance)
	t.Cleanup(func() { _ = conn.Close() })
	var welcome map[string]any
	require.NoError(t, conn.ReadJSON(&welcome))
	return conn
}

func TestGetInstanceMetrics_ObservedRegionsNotFoliaIsSessionLocal(t *testing.T) {
	srv, instance := newObservedRegionServer(t)
	bridge, host, conn := newStateBridgeServer(t, instance)
	srv.bridge = bridge
	store := metrics.NewPushedSnapshotStore()
	store.Store(instance, metrics.ProbeSnapshot{TPS: 19})
	srv.SetProbeSnapshotReader(store)
	poll := func() *workerpb.ObservedRegionSnapshot {
		t.Helper()
		resp, err := srv.GetInstanceMetrics(context.Background(), &workerpb.GetInstanceMetricsRequest{InstanceUuid: instance, IncludeObservedRegions: true})
		require.NoError(t, err)
		require.Equal(t, float32(19), resp.Tps)
		return resp.ObservedRegionSnapshot
	}

	// 错误回执不应留下负判定；明确非 Folia 后，同一会话不再反复请求诊断快照。
	paper := fmt.Sprintf(`{"latestMetricSnapshot":{"timestampMs":%d,"platform":"BUKKIT","server":{"tick":{"source":"PAPER_API"},"observedRegions":null}}}`, time.Now().UnixMilli())
	calls := replyToObservedReads(conn, paper, true)
	require.NotEqual(t, "not_folia", poll().GetFreshness())
	require.Equal(t, "not_folia", poll().GetFreshness())
	for range 3 {
		snapshot := poll()
		require.Equal(t, "not_folia", snapshot.GetFreshness())
		require.Zero(t, snapshot.CollectedAtMs, "缓存只保留明确判定，不保留上次回执内容")
	}
	require.Equal(t, int32(2), calls.Load())

	// 相同实例更换内核并重连时必须重新辨认，并且不能缓存正向区域数据。
	next := reconnectObservedBridge(t, host.URL, instance)
	freshCalls := replyToObservedReads(next, observedStatusText(time.Now().UnixMilli()), false)
	for range 2 {
		snapshot := poll()
		require.Equal(t, "fresh", snapshot.GetFreshness())
		require.Len(t, snapshot.Regions, 1)
	}
	require.Equal(t, int32(2), freshCalls.Load())
}

func TestObservedRegionsRead_ReconnectWhileInFlight(t *testing.T) {
	const instance = "reconnect-read"
	bridge, host, conn := newStateBridgeServer(t, instance)
	srv := &Server{bridge: bridge}
	first := make(chan *workerpb.ObservedRegionSnapshot, 1)
	go func() { first <- srv.readObservedRegions(context.Background(), instance) }()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	var command map[string]any
	require.NoError(t, conn.ReadJSON(&command))

	// 旧连接尚未回执，同一实例的新连接也不能加入上一代的在途请求。
	next := reconnectObservedBridge(t, host.URL, instance)
	calls := replyToObservedReads(next, observedStatusText(time.Now().UnixMilli()), false)
	snapshot := srv.readObservedRegions(context.Background(), instance)
	require.Equal(t, "fresh", snapshot.GetFreshness())
	require.Equal(t, int32(1), calls.Load())
	require.Nil(t, <-first)
}

func TestObservedRegionsFromMCP_RejectsErrorAndMalformedContent(t *testing.T) {
	text, err := json.Marshal(observedStatusText(time.Now().UnixMilli()))
	require.NoError(t, err)
	for name, output := range map[string]string{
		"非 JSON":   "bad",
		"错误回执":     fmt.Sprintf(`{"jsonrpc":"2.0","error":{"code":-1},"result":{"content":[{"type":"text","text":%s}]}}`, text),
		"工具错误":     fmt.Sprintf(`{"result":{"isError":true,"content":[{"type":"text","text":%s}]}}`, text),
		"空内容":      `{"result":{"content":[]}}`,
		"首块非状态":    fmt.Sprintf(`{"result":{"content":[{"type":"text","text":"bad"},{"type":"text","text":%s}]}}`, text),
		"超长诊断回执":   fmt.Sprintf(`{"result":{"content":[{"type":"text","text":%s}]},"extra":"%s"}`, text, strings.Repeat("x", observedStatusMaxBytes)),
		"类型不符":     fmt.Sprintf(`{"result":{"content":[{"type":"image","text":%s}]}}`, text),
		"内层非 JSON": `{"result":{"content":[{"type":"text","text":"bad"}]}}`,
		"未封装":      observedStatusText(time.Now().UnixMilli()),
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := observedRegionsFromMCP(output)
			require.Empty(t, snapshot.GetRegions())
			require.NotEqual(t, "fresh", snapshot.GetFreshness())
		})
	}
}
