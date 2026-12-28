package ws

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSendCommandAndWait_RoundTrip 验证治理同步往返：Worker 下发 command 帧、
// 探针执行后回 command_result（携带相同 requestId），Worker 把结果同步返回给调用方。
func TestSendCommandAndWait_RoundTrip(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	conn := readyProbe(t, srv.URL, "inst-1")
	type reply struct {
		res CommandResult
		err error
	}
	done := make(chan reply, 1)
	go func() {
		frame := map[string]any{"type": "command", "action": "kick", "target": "alice", "requestId": "req-1"}
		res, err := s.SendCommandAndWait("inst-1", "req-1", frame, 5*time.Second)
		done <- reply{res, err}
	}()
	var cmd struct{ RequestID, Action, Target string }
	require.NoError(t, conn.ReadJSON(&cmd))
	require.Equal(t, "req-1", cmd.RequestID)
	require.Equal(t, "kick", cmd.Action)
	require.Equal(t, "alice", cmd.Target)
	data, err := json.Marshal(map[string]any{
		"requestId": cmd.RequestID, "success": true, "output": "已踢出 alice",
	})
	require.NoError(t, err)
	require.NoError(t, conn.WriteJSON(bridgeMessage{Type: "event", Event: "command_result", Data: data}))
	// 结果是断开前最后一帧，不能因会话同时结束而被当成未连接。
	require.NoError(t, conn.Close())
	got := <-done
	require.NoError(t, got.err)
	require.True(t, got.res.Success)
	require.Equal(t, "已踢出 alice", got.res.Output)
}

// TestSendCommandAndWait_NotConnected 实例无活动会话时立即返回错误（不阻塞到超时）。
func TestSendCommandAndWait_NotConnected(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	_, err := s.SendCommandAndWait("nope", "req-1", map[string]interface{}{"type": "command"}, time.Second)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrBridgeNotConnected)
}

// TestSendCommandAndWait_Timeout 探针不回 command_result 时按超时返回（不永久阻塞）。
func TestSendCommandAndWait_Timeout(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	conn := readyProbe(t, srv.URL, "inst-1")
	// 没有回执时令等待窗口立即到期，再从另一端核对确实已写出。
	_, err := s.SendCommandAndWait("inst-1", "req-1", map[string]any{"type": "command", "requestId": "req-1"}, 0)
	require.ErrorIs(t, err, ErrBridgeCommandTimeout)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	var sent struct{ RequestID string }
	require.NoError(t, conn.ReadJSON(&sent))
	require.Equal(t, "req-1", sent.RequestID)
}

func TestProbeReadReceiptIsPrivate(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	var events []PluginEvent
	s.SetEventHandler(func(e PluginEvent) { events = append(events, e) })
	sess := &PluginSession{InstanceID: "sample", pending: make(map[string]chan CommandResult)}
	const id = "probe-read:sample"
	pending := sess.registerPending(id)
	frame := bridgeMessage{Type: "event", Event: "command_result", Data: json.RawMessage(`{"requestId":"probe-read:sample","success":true,"output":"sample"}`)}
	wire, err := json.Marshal(frame)
	require.NoError(t, err)
	s.dispatchFrame(sess, frame, wire, true)
	require.Len(t, pending, 1)
	require.Equal(t, "sample", (<-pending).Output)
	sess.unregisterPending(id)
	// 超时或重发到达时已无等待者，仍不允许把回执扇出到普通事件通道。
	s.dispatchFrame(sess, frame, wire, false)
	require.Empty(t, events)
}

// 确保 command_result 也作为 PluginEvent 冒泡（观测用），不被 pending 路由吞掉。
func TestCommandResult_AlsoBubbles(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	got := make(chan PluginEvent, 8)
	s.SetEventHandler(func(e PluginEvent) { got <- e })
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	conn := readyProbe(t, srv.URL, "inst-1")

	// 没有等待者的事件仍应按序到达订阅方。
	data, err := json.Marshal(map[string]any{"requestId": "orphan", "success": true})
	require.NoError(t, err)
	require.NoError(t, conn.WriteJSON(bridgeMessage{Type: "event", Event: "command_result", Data: data}))
	for _, want := range []string{PluginEventConnected, "command_result"} {
		select {
		case event := <-got:
			require.Equal(t, want, event.Type)
			require.Equal(t, "inst-1", event.InstanceUUID)
		case <-time.After(5 * time.Second):
			t.Fatalf("未收到事件 %s", want)
		}
	}
}
