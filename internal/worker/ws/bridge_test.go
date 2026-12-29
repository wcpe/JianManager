package ws

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSecret = "test-bridge-secret"

// signToken 用给定 secret 签发一个 HS256 token，便于各用例构造合法/非法 token。
func signToken(t *testing.T, secret string, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	s, err := tok.SignedString([]byte(secret))
	require.NoError(t, err)
	return s
}

func TestValidateBridgeToken(t *testing.T) {
	now := time.Now()
	validClaims := jwt.MapClaims{
		"instanceId": "inst-uuid-1",
		"scope":      PluginBridgeScope,
		"exp":        now.Add(5 * time.Minute).Unix(),
		"iat":        now.Unix(),
	}

	tests := []struct {
		name          string
		token         string
		queryInstance string
		wantInstance  string
		wantErr       error
	}{
		{
			name:          "合法 token + instance 一致",
			token:         signToken(t, testSecret, validClaims),
			queryInstance: "inst-uuid-1",
			wantInstance:  "inst-uuid-1",
		},
		{
			name:          "合法 token + query 省略 instance（仅校验签名与 scope）",
			token:         signToken(t, testSecret, validClaims),
			queryInstance: "",
			wantInstance:  "inst-uuid-1",
		},
		{
			name:    "空 token 被拒",
			token:   "",
			wantErr: errBridgeNoToken,
		},
		{
			name:    "错误签名密钥被拒",
			token:   signToken(t, "wrong-secret", validClaims),
			wantErr: errBridgeBadToken,
		},
		{
			name: "scope 非 plugin-bridge 被拒（终端 token 不得冒连）",
			token: signToken(t, testSecret, jwt.MapClaims{
				"instanceId": "inst-uuid-1",
				"permission": "write", // 终端 token 形态，无 plugin-bridge scope
				"exp":        now.Add(5 * time.Minute).Unix(),
			}),
			wantErr: errBridgeBadScope,
		},
		{
			name: "缺 instanceId 被拒",
			token: signToken(t, testSecret, jwt.MapClaims{
				"scope": PluginBridgeScope,
				"exp":   now.Add(5 * time.Minute).Unix(),
			}),
			wantErr: errBridgeNoInstance,
		},
		{
			name:          "instanceId 与 query instance 不一致被拒",
			token:         signToken(t, testSecret, validClaims),
			queryInstance: "other-uuid",
			wantErr:       errBridgeInstMismatch,
		},
		{
			name: "过期 token 被拒",
			token: signToken(t, testSecret, jwt.MapClaims{
				"instanceId": "inst-uuid-1",
				"scope":      PluginBridgeScope,
				"exp":        now.Add(-1 * time.Minute).Unix(),
			}),
			wantErr: errBridgeBadToken,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := validateBridgeToken(testSecret, tt.token, tt.queryInstance)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantInstance, got)
		})
	}
}

// dialBridge 用合法 token 连一个 httptest 起的插件桥服务端，返回客户端连接。
func dialBridge(t *testing.T, srvURL, instance string) *websocket.Conn {
	t.Helper()
	token := signToken(t, testSecret, jwt.MapClaims{
		"instanceId": instance,
		"scope":      PluginBridgeScope,
		"exp":        time.Now().Add(5 * time.Minute).Unix(),
	})
	wsURL := "ws" + strings.TrimPrefix(srvURL, "http") + "/ws/plugin-bridge?token=" + token + "&instance=" + instance
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	return conn
}

func readyProbe(t *testing.T, url, instance string) *websocket.Conn {
	t.Helper()
	conn := dialBridge(t, url, instance)
	t.Cleanup(func() { _ = conn.Close() })
	readWelcome(t, conn)
	return conn
}

func readWelcome(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	var msg bridgeMessage
	require.NoError(t, conn.ReadJSON(&msg))
	require.Equal(t, "welcome", msg.Type)
}

func requireReplaced(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, err := conn.ReadMessage()
	require.Error(t, err)
	var netErr net.Error
	if errors.As(err, &netErr) {
		require.False(t, netErr.Timeout(), "旧连接必须由服务端主动关闭")
	}
}

// TestSessionTable_SingleActiveReplace 验证「实例 UUID→会话」表的单活动会话顶替语义：
// 同实例第二次连入顶替第一次（旧连被关闭），表内同实例始终仅 1 个会话；不同实例各占一格。
// 经真实 WS 服务端建会话（避免不可构造的裸 *websocket.Conn）。
func TestSessionTable_SingleActiveReplace(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	first := readyProbe(t, srv.URL, "inst-1")
	old, ok := s.CommandSession("inst-1")
	require.True(t, ok)
	require.Equal(t, 1, s.SessionCount())

	readyProbe(t, srv.URL, "inst-1")
	next, ok := s.CommandSession("inst-1")
	require.True(t, ok)
	require.False(t, old == next, "重连必须更换会话")
	require.Equal(t, 1, s.SessionCount())
	requireReplaced(t, first)

	readyProbe(t, srv.URL, "inst-2")
	require.True(t, s.IsConnected("inst-2"))
	require.Equal(t, 2, s.SessionCount())
}

// TestBridge_HandshakeHeartbeatLifecycle 端到端走一遍握手→connected→hello→ping/pong→断开→disconnected。
// 用 httptest 起真实 WS 服务端，gorilla 客户端连入，校验事件冒泡顺序与心跳回应。
func TestBridge_HandshakeHeartbeatLifecycle(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)

	var mu sync.Mutex
	var events []PluginEvent
	s.SetEventHandler(func(e PluginEvent) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	})

	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	token := signToken(t, testSecret, jwt.MapClaims{
		"instanceId": "inst-1",
		"scope":      PluginBridgeScope,
		"exp":        time.Now().Add(5 * time.Minute).Unix(),
	})
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/plugin-bridge?token=" + token + "&instance=inst-1"

	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	defer conn.Close()

	// 服务端应回 welcome。
	var welcome bridgeMessage
	require.NoError(t, conn.ReadJSON(&welcome))
	assert.Equal(t, "welcome", welcome.Type)
	assert.Equal(t, "inst-1", welcome.Instance)

	// 客户端发 hello + ping。
	require.NoError(t, conn.WriteJSON(bridgeMessage{Type: "hello", Platform: "bukkit", Version: "1.2.3"}))
	require.NoError(t, conn.WriteJSON(bridgeMessage{Type: "ping"}))

	// 服务端应回 pong。
	var pong bridgeMessage
	require.NoError(t, conn.ReadJSON(&pong))
	assert.Equal(t, "pong", pong.Type)

	// 主动关闭，触发 disconnected。
	conn.Close()

	// 轮询等待 disconnected 冒泡（异步 handleSession）。
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			if e.Type == PluginEventDisconnected {
				return true
			}
		}
		return false
	}, 2*time.Second, 20*time.Millisecond, "应冒泡 disconnected 事件")

	mu.Lock()
	defer mu.Unlock()
	// 首个事件必为 connected。
	require.NotEmpty(t, events)
	assert.Equal(t, PluginEventConnected, events[0].Type)
	assert.Equal(t, "inst-1", events[0].InstanceUUID)
	// 应包含一次 heartbeat（来自 ping）。
	var sawHeartbeat bool
	for _, e := range events {
		if e.Type == PluginEventHeartbeat {
			sawHeartbeat = true
		}
	}
	assert.True(t, sawHeartbeat, "ping 应冒泡 heartbeat 事件")
}

// TestBridge_RejectsBadScopeOverWS 验证非法 token（scope 错）在 WS 握手层被拒（HTTP 401，不升级）。
func TestBridge_RejectsBadScopeOverWS(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	badToken := signToken(t, testSecret, jwt.MapClaims{
		"instanceId": "inst-1",
		"permission": "write", // 无 plugin-bridge scope
		"exp":        time.Now().Add(5 * time.Minute).Unix(),
	})
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/plugin-bridge?token=" + badToken + "&instance=inst-1"

	_, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.Error(t, err) // 握手失败
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

// 顶替时旧会话清理缓存期间不应暴露新会话，其他实例仍能独立上线。
func TestBridgeSessionHandoff(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	cleaning := make(chan bool, 1)
	release := make(chan struct{})
	finishCleanup := sync.OnceFunc(func() { close(release) })
	defer finishCleanup()
	var first sync.Once
	s.SetMetricSnapshotDropHandler(func(id string) {
		if id == "handoff" {
			first.Do(func() {
				_, active := s.CommandSession(id)
				cleaning <- active
				<-release
			})
		}
	})
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	readyProbe(t, srv.URL, "handoff")
	replacement := dialBridge(t, srv.URL, "handoff")
	defer replacement.Close()
	select {
	case active := <-cleaning:
		require.False(t, active, "正在清理快照，不能把命令发给尚未就绪的新连接")
	case <-time.After(5 * time.Second):
		t.Fatal("旧会话没有开始清理")
	}
	readyProbe(t, srv.URL, "independent")
	require.True(t, s.IsConnected("independent"))
	require.Equal(t, 1, s.SessionCount())
	// 中间连接在等待时又被顶替，不能收到 welcome，更不能放行最后一条连接。
	last := dialBridge(t, srv.URL, "handoff")
	defer last.Close()
	requireReplaced(t, replacement)
	require.False(t, s.IsConnected("handoff"))
	finishCleanup()
	readWelcome(t, last)
	require.True(t, s.IsConnected("handoff"))
	require.Equal(t, 2, s.SessionCount())
}

// ServerProbe 发的是 WebSocket 控制帧。空闲会话即使一直没有 JSON ping 或玩家事件，
// 面板重新订阅也需要靠心跳恢复连接状态。连续 ping 都要回 pong，但只需上报一次。
func TestBridge_ControlPingRestoresHeartbeat(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	events := make(chan PluginEvent, 16)
	s.SetEventHandler(func(e PluginEvent) { events <- e })
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	nextEvent := func(kind string) {
		t.Helper()
		select {
		case evt := <-events:
			require.Equal(t, "inst-1", evt.InstanceUUID)
			require.Equal(t, kind, evt.Type)
			require.Positive(t, evt.Timestamp)
		case <-time.After(5 * time.Second):
			t.Fatalf("等待 %s 超时", kind)
		}
	}

	// 顶替连接不继承旧连接的心跳节流时间。
	for range 2 {
		conn := readyProbe(t, srv.URL, "inst-1")
		nextEvent(PluginEventConnected)
		var pongs []string
		conn.SetPongHandler(func(payload string) error {
			pongs = append(pongs, payload)
			return nil
		})
		for _, payload := range []string{"", "ping2"} {
			require.NoError(t, conn.WriteControl(websocket.PingMessage, []byte(payload), time.Now().Add(5*time.Second)))
		}
		// 用后续事件作为读循环的同步点，不用 sleep 猜测前面的控制帧是否已处理。
		require.NoError(t, conn.WriteJSON(bridgeMessage{Type: "event", Event: "player_join"}))
		nextEvent(PluginEventHeartbeat)
		nextEvent("player_join")
		ok, err := s.SendCommand("inst-1", bridgeMessage{Type: "command"})
		require.NoError(t, err)
		require.True(t, ok)
		var command bridgeMessage
		require.NoError(t, conn.ReadJSON(&command))
		require.Equal(t, "command", command.Type)
		require.Equal(t, []string{"", "ping2"}, pongs)
	}
}

func TestBridge_HeartbeatRateAndSessionIdentity(t *testing.T) {
	s := NewPluginBridgeServer(testSecret)
	old := &PluginSession{InstanceID: "inst-1"}
	current := &PluginSession{InstanceID: "inst-1"}
	s.sessions["inst-1"] = current
	var timestamps []int64
	s.SetEventHandler(func(e PluginEvent) { timestamps = append(timestamps, e.Timestamp) })

	start := time.Now()
	next := start.Add(bridgeHeartbeatMinInterval)
	s.emitHeartbeat(old, start)
	s.emitHeartbeat(current, start)
	s.emitHeartbeat(current, next.Add(-time.Millisecond))
	s.emitHeartbeat(current, next)
	require.Equal(t, []int64{start.UnixMilli(), next.UnixMilli()}, timestamps)
}
