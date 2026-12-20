package grpc

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/ws"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 插件桥全状态查询的 Worker gRPC 侧测试。
// 复刻 ws 包的桥连入测试形态：起一个真实 /ws/plugin-bridge 服务端 + 模拟探针 WS 连接，
// 验证 QueryServerState 的下发-回执往返与各降级分支。

const bridgeTestSecret = "test-state-secret"

// dialStateBridge 以合法实例级 token 反向连入插件桥服务端（模拟探针侧连接）。
func dialStateBridge(t *testing.T, srvURL, instance string) *websocket.Conn {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"instanceId": instance,
		"scope":      ws.PluginBridgeScope,
		"exp":        time.Now().Add(5 * time.Minute).Unix(),
	})
	signed, err := tok.SignedString([]byte(bridgeTestSecret))
	require.NoError(t, err)
	wsURL := "ws" + strings.TrimPrefix(srvURL, "http") + "/ws/plugin-bridge?token=" + signed + "&instance=" + instance
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	return conn
}

// newStateBridgeServer 起一个插件桥服务端 + httptest WS 服务，返回二者与一个连入的探针连接（已消化 welcome）。
func newStateBridgeServer(t *testing.T, instance string) (*ws.PluginBridgeServer, *httptest.Server, *websocket.Conn) {
	t.Helper()
	bridge := ws.NewPluginBridgeServer(bridgeTestSecret)
	srv, conn := connectStateBridge(t, bridge, instance)
	return bridge, srv, conn
}

func connectStateBridge(t *testing.T, bridge *ws.PluginBridgeServer, instance string) (*httptest.Server, *websocket.Conn) {
	t.Helper()
	srv := httptest.NewServer(bridge.Handler())
	t.Cleanup(srv.Close)

	conn := dialStateBridge(t, srv.URL, instance)
	t.Cleanup(func() { _ = conn.Close() })
	// 消化握手 welcome。
	var welcome map[string]any
	require.NoError(t, conn.ReadJSON(&welcome))
	require.Eventually(t, func() bool { return bridge.IsConnected(instance) }, time.Second, 10*time.Millisecond)
	return srv, conn
}

// 在连入前挂好真实事件回调，订阅与控制面相同的扇出通道。
func newReceiptBridge(t *testing.T, instance string) (*Server, *websocket.Conn, func(string)) {
	t.Helper()
	events := make(chan *workerpb.PluginEvent, 8)
	s := &Server{pluginEventSubs: []chan *workerpb.PluginEvent{events}}
	s.SetPluginBridge(ws.NewPluginBridgeServer(bridgeTestSecret))
	_, conn := connectStateBridge(t, s.bridge, instance)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	nextEvent := func(want string) {
		t.Helper()
		select {
		case event := <-events:
			require.Equal(t, want, event.Type)
		case <-time.After(2 * time.Second):
			t.Fatalf("未收到预期事件 %s", want)
		}
	}
	nextEvent(ws.PluginEventConnected)
	return s, conn, nextEvent
}

// TestSendPluginCommand_ReceiptScope 只有同步核心诊断回执不进入事件流。
func TestSendPluginCommand_ReceiptScope(t *testing.T) {
	const payload = `{"jsonrpc":"2.0", "id":1, "method":"tools/list"}`
	for _, tt := range []struct {
		name, domain, action string
		wait, private        bool
	}{
		{"同步诊断", "core", "mcp", true, true},
		{"异步诊断", "core", "mcp", false, false},
		{"其他核心命令", "core", "bridge_status", true, false},
		{"业务同名动作", "economy", "mcp", true, false},
		{"普通业务", "economy", "balance", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, conn, nextEvent := newReceiptBridge(t, "inst-command")
			cmd := &workerpb.PluginCommand{Domain: tt.domain, Action: tt.action, RequestId: "caller-id", PayloadJson: payload}
			var frame map[string]any
			done := replyProbe(t, conn, func(_ string, command map[string]any) (string, bool) {
				frame = command
				return "ok", true
			})
			resp, err := s.SendPluginCommand(t.Context(), &workerpb.SendPluginCommandRequest{
				InstanceUuid: "inst-command", Command: cmd, Wait: tt.wait,
			})
			require.NoError(t, err)
			require.Equal(t, tt.action, <-done)
			require.Equal(t, tt.domain, frame["domain"])
			require.True(t, frame["payloadJson"] == payload && cmd.PayloadJson == payload)
			require.Equal(t, "caller-id", cmd.RequestId)
			require.Equal(t, cmd.RequestId, resp.RequestId)
			require.True(t, resp.Success)
			if tt.wait {
				require.Equal(t, "receipt", resp.Outcome)
				require.True(t, resp.Output == "ok")
			}
			// 同一连接按序处理：断开事件到达时，此前的回执必已完成分发。
			require.NoError(t, conn.Close())
			wireID, _ := frame["requestId"].(string)
			if tt.private {
				assert.True(t, strings.HasPrefix(wireID, ws.ProbeReadRequestPrefix))
				assert.NotContains(t, wireID, cmd.RequestId)
			} else {
				require.Equal(t, cmd.RequestId, wireID)
				nextEvent("command_result")
			}
			nextEvent(ws.PluginEventDisconnected)
		})
	}
}

// TestSendPluginCommand_MCPLateReceipt 复用外部编号重试时，迟到的失败回执不能串给新等待者或订阅者。
func TestSendPluginCommand_MCPLateReceipt(t *testing.T) {
	s, conn, nextEvent := newReceiptBridge(t, "inst-retry")
	req := &workerpb.SendPluginCommandRequest{
		InstanceUuid: "inst-retry", Wait: true,
		Command: &workerpb.PluginCommand{Domain: "core", Action: "mcp", RequestId: "retry"},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	resp, err := s.SendPluginCommand(ctx, req)
	require.NoError(t, err)
	require.Less(t, time.Since(start), 2*time.Second)
	require.False(t, resp.Success)
	require.Equal(t, "transport", resp.Outcome)
	require.Equal(t, "retry", resp.RequestId)
	require.True(t, resp.Error == ws.ErrBridgeCommandTimeout.Error())
	var first map[string]any
	require.NoError(t, conn.ReadJSON(&first))
	oldID, _ := first["requestId"].(string)
	require.True(t, strings.HasPrefix(oldID, ws.ProbeReadRequestPrefix))

	var newID string
	var lateErr error
	done := replyProbe(t, conn, func(_ string, frame map[string]any) (string, bool) {
		newID, _ = frame["requestId"].(string)
		lateErr = conn.WriteJSON(map[string]any{"type": "event", "event": "command_result", "data": map[string]any{
			"requestId": oldID, "success": false, "error": "late",
		}})
		return "ok", true
	})
	resp, err = s.SendPluginCommand(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, "mcp", <-done)
	require.NoError(t, lateErr)
	require.NotEqual(t, oldID, newID)
	require.True(t, resp.Success && resp.Output == "ok")
	require.Equal(t, "retry", resp.RequestId)
	require.NoError(t, conn.Close())
	nextEvent(ws.PluginEventDisconnected)
}

// TestSendPluginCommand_MCPDisconnect 已取消的读取不写入桥，探针中途断开或已离线都保留调用方编号。
func TestSendPluginCommand_MCPDisconnect(t *testing.T) {
	s, conn, nextEvent := newReceiptBridge(t, "inst-disconnect")
	req := &workerpb.SendPluginCommandRequest{
		InstanceUuid: "inst-disconnect", Wait: true,
		Command: &workerpb.PluginCommand{Domain: "core", Action: "mcp", RequestId: "caller"},
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	resp, err := s.SendPluginCommand(ctx, req)
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.Equal(t, "transport", resp.Outcome)
	require.Equal(t, "caller", resp.RequestId)
	require.True(t, resp.Error == context.Canceled.Error())

	// 心跳应是取消后第一帧，不能在它之前收到已取消的命令。
	require.NoError(t, conn.WriteJSON(map[string]string{"type": "ping"}))
	var pong map[string]any
	require.NoError(t, conn.ReadJSON(&pong))
	require.Equal(t, "pong", pong["type"])
	nextEvent(ws.PluginEventHeartbeat)

	closed := make(chan error, 1)
	go func() {
		var frame map[string]any
		if err := conn.ReadJSON(&frame); err != nil {
			closed <- err
			return
		}
		closed <- conn.Close()
	}()
	ctx, cancel = context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	resp, err = s.SendPluginCommand(ctx, req)
	require.NoError(t, err)
	require.NoError(t, <-closed)
	require.Less(t, time.Since(start), 2*time.Second)
	require.False(t, resp.Success)
	require.Equal(t, "transport", resp.Outcome)
	require.Equal(t, "caller", resp.RequestId)
	nextEvent(ws.PluginEventDisconnected)

	resp, err = s.SendPluginCommand(t.Context(), req)
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.Equal(t, "transport", resp.Outcome)
	require.Equal(t, "caller", resp.RequestId)
	require.True(t, resp.Error == ws.ErrBridgeNotConnected.Error())
}

// TestQueryServerState_NoBridge 本节点未启用插件桥时返回 success=false + error（不 panic）。
func TestQueryServerState_NoBridge(t *testing.T) {
	s := &Server{} // bridge 为 nil
	resp, err := s.QueryServerState(context.Background(), &workerpb.QueryServerStateRequest{InstanceUuid: "inst-1"})
	require.NoError(t, err)
	assert.False(t, resp.Success)
	assert.False(t, resp.Connected)
	assert.NotEmpty(t, resp.Error)
}

// TestQueryServerState_NotConnected 探针未连入时连接状态降级（不下发指令、不阻塞到超时）。
func TestQueryServerState_NotConnected(t *testing.T) {
	bridge := ws.NewPluginBridgeServer(bridgeTestSecret)
	s := &Server{bridge: bridge}
	start := time.Now()
	resp, err := s.QueryServerState(context.Background(), &workerpb.QueryServerStateRequest{InstanceUuid: "nope"})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.False(t, resp.Connected)
	assert.Empty(t, resp.StateJson)
	assert.Less(t, time.Since(start), time.Second) // 未连入即返回，未走 5s 等待
}

// TestQueryServerState_RoundTrip 探针连入时下发 query_state、探针回带 state_json 的 command_result，
// Worker 把 output 透传到 state_json（不解析）。
func TestQueryServerState_RoundTrip(t *testing.T) {
	const instance = "inst-state-1"
	bridge, _, conn := newStateBridgeServer(t, instance)
	s := &Server{bridge: bridge}

	const stateJSON = `{"server":{"version":"git-Paper-123"},"jvm":{"threads":42},"classloader":{"loadedClasses":12345}}`

	// 模拟探针：读到 query_state 指令后回一个带相同 requestId、output=stateJSON 的 command_result。
	go func() {
		var cmd map[string]any
		if err := conn.ReadJSON(&cmd); err != nil {
			return
		}
		if cmd["action"] != "query_state" {
			return
		}
		reqID, _ := cmd["requestId"].(string)
		data, _ := json.Marshal(map[string]any{"requestId": reqID, "success": true, "output": stateJSON})
		_ = conn.WriteJSON(map[string]any{"type": "event", "event": "command_result", "data": json.RawMessage(data)})
	}()

	resp, err := s.QueryServerState(context.Background(), &workerpb.QueryServerStateRequest{InstanceUuid: instance})
	require.NoError(t, err)
	assert.True(t, resp.Success)
	assert.True(t, resp.Connected)
	assert.Equal(t, stateJSON, resp.StateJson)
	// state_json 必须是 Worker 原样透传（合法 JSON，未被改写）。
	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(resp.StateJson), &parsed))
	assert.Contains(t, parsed, "classloader")
}

// TestQueryServerState_Timeout 探针在线但不回 command_result 时降级为 N/A（connected=true、state_json 空 + error）。
func TestQueryServerState_Timeout(t *testing.T) {
	const instance = "inst-state-timeout"
	bridge, _, conn := newStateBridgeServer(t, instance)
	s := &Server{bridge: bridge}

	// 探针读掉指令但不回执（模拟采集卡住）。
	go func() { var m map[string]any; _ = conn.ReadJSON(&m) }()

	// 用一个短超时上下文的等价物：直接复用生产 5s 超时，但探针不回 → 走 Worker 侧超时分支。
	// 为不让单测真等 5s，这里只断言降级语义（connected=true + state 空），并允许至多 ~6s。
	done := make(chan *workerpb.QueryServerStateResponse, 1)
	go func() {
		resp, _ := s.QueryServerState(context.Background(), &workerpb.QueryServerStateRequest{InstanceUuid: instance})
		done <- resp
	}()
	select {
	case resp := <-done:
		assert.True(t, resp.Success)
		assert.True(t, resp.Connected) // 探针在线，仅本次采集超时
		assert.Empty(t, resp.StateJson)
		assert.NotEmpty(t, resp.Error)
	case <-time.After(7 * time.Second):
		t.Fatal("QueryServerState 未在超时窗口内返回（应由 Worker 侧 5s 兜底降级）")
	}
}

// TestPluginCommandFrame_BusinessDomainPayload 验证 JBIS 业务命令帧：
// domain/payloadJson 仅在非空时进帧（业务/监控分流）；治理命令帧保持原样不含这两字段。
func TestPluginCommandFrame_BusinessDomainPayload(t *testing.T) {
	// 业务命令：domain + payloadJson 进帧，供探针 BusinessHost 按 domain 路由。
	biz := pluginCommandFrame(&workerpb.PluginCommand{
		Action:      "balance",
		RequestId:   "req-1",
		Domain:      "economy",
		PayloadJson: `{"player":"alice","currency":"coin"}`,
	})
	assert.Equal(t, "economy", biz["domain"])
	assert.Equal(t, `{"player":"alice","currency":"coin"}`, biz["payloadJson"])
	assert.Equal(t, "balance", biz["action"])
	assert.Equal(t, "req-1", biz["requestId"])

	// 治理命令：无 domain/payloadJson 字段（帧与既有完全一致，业务/监控分流）。
	gov := pluginCommandFrame(&workerpb.PluginCommand{Action: "kick", Target: "bob", RequestId: "req-2"})
	_, hasDomain := gov["domain"]
	_, hasPayload := gov["payloadJson"]
	assert.False(t, hasDomain, "治理命令帧不应含 domain")
	assert.False(t, hasPayload, "治理命令帧不应含 payloadJson")
	assert.Equal(t, "kick", gov["action"])
	assert.Equal(t, "bob", gov["target"])
}

func TestPluginCommandFrame_BusinessPrincipal(t *testing.T) {
	principal := &workerpb.PluginCommandPrincipal{
		Operator: "fixture-user", OperatorId: 8, NodeId: "fixture-node", Reason: "fixture-context",
	}
	const payload = `{"operator":"payload-value","operatorId":17,"nodeId":"payload-node","reason":"payload-context"}`
	t.Run("独立来源且用户 ID 为数字", func(t *testing.T) {
		frame := pluginCommandFrame(&workerpb.PluginCommand{
			Domain: "cardpack", Action: "list", PayloadJson: payload, Principal: principal,
		})
		assert.Equal(t, map[string]interface{}{
			"operator": "fixture-user", "operatorId": uint64(8), "nodeId": "fixture-node", "reason": "fixture-context",
		}, frame["principal"])
		assert.Equal(t, payload, frame["payloadJson"])
		assert.Empty(t, frame["reason"], "业务来源原因不得进入治理原因字段")
	})
	t.Run("旧业务帧不从 payload 推断来源", func(t *testing.T) {
		frame := pluginCommandFrame(&workerpb.PluginCommand{Domain: "cardpack", Action: "list", PayloadJson: payload})
		assert.NotContains(t, frame, "principal")
	})
	for _, domain := range []string{"", "core", "jbis"} {
		t.Run("治理或元查询帧忽略业务来源/"+domain, func(t *testing.T) {
			frame := pluginCommandFrame(&workerpb.PluginCommand{Domain: domain, Action: "kick", Reason: "fixture-governance", Principal: principal})
			assert.NotContains(t, frame, "principal")
			assert.Equal(t, "fixture-governance", frame["reason"])
		})
	}
}
