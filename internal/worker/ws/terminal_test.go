package ws

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTerminalServerAcceptsControlPlaneToken(t *testing.T) {
	server := NewTerminalServer(testSecret)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/terminal", server.Handler())
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()

	now := time.Now()
	token := signToken(t, testSecret, jwt.MapClaims{
		"instanceId": "terminal-survival-uuid",
		"permission": "write",
		"exp":        now.Add(30 * time.Second).Unix(),
		"iat":        now.Unix(),
	})
	wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws/terminal"

	conn, resp, err := websocket.DefaultDialer.Dial(wsURL+"?token="+url.QueryEscape(token), nil)
	if resp != nil {
		defer resp.Body.Close()
	}
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))

	var welcome TerminalMessage
	require.NoError(t, conn.ReadJSON(&welcome))
	assert.Equal(t, "stdout", welcome.Type)
	assert.Equal(t, "terminal-survival-uuid", welcome.InstanceID)
	assert.Contains(t, welcome.Data, "已连接到实例 terminal-survival-uuid")
}

// TestRedecodeBroadcastsStreamChunks 回归（review）：重绘协议必须保留 stdout/stderr
// 分块身份，前端才能按普通行缓冲路径处理跨流半行与 stderr 级别。
func TestRedecodeBroadcastsStreamChunks(t *testing.T) {
	server := NewTerminalServer(testSecret)
	server.SetRedecodeHandler(func(instanceID, charset string, publish func([]RedrawChunk)) bool {
		publish([]RedrawChunk{
			{Stream: "stdout", Data: "Loading "},
			{Stream: "stderr", Data: "Permission denied\n"},
		})
		return true
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/terminal", server.Handler())
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()

	now := time.Now()
	token := signToken(t, testSecret, jwt.MapClaims{
		"instanceId": "inst-redecode",
		"permission": "write",
		"exp":        now.Add(30 * time.Second).Unix(),
		"iat":        now.Unix(),
	})
	wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws/terminal"
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL+"?token="+url.QueryEscape(token), nil)
	if resp != nil {
		defer resp.Body.Close()
	}
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))

	var welcome TerminalMessage
	require.NoError(t, conn.ReadJSON(&welcome))
	require.NoError(t, conn.WriteJSON(TerminalMessage{Type: "redecode", Charset: "utf8"}))

	var redraw TerminalMessage
	require.NoError(t, conn.ReadJSON(&redraw))
	assert.Equal(t, "redraw", redraw.Type)
	require.Len(t, redraw.Chunks, 2)
	assert.Equal(t, "stdout", redraw.Chunks[0].Stream)
	assert.Equal(t, "stderr", redraw.Chunks[1].Stream)
	assert.Equal(t, "Loading Permission denied\n", string(server.BufferedOutput("inst-redecode")))
}

// TestTerminalReplayPreservesStreamIdentity 回归（review）：重连回放也必须保留
// stdout/stderr 身份；字节级拼接会把跨流半行并成一行并丢掉 stderr 的 ERROR 分类。
func TestTerminalReplayPreservesStreamIdentity(t *testing.T) {
	server := NewTerminalServer(testSecret)
	server.Broadcast("inst-replay", "stdout", "Loading ")
	server.Broadcast("inst-replay", "stderr", "Permission denied\n")

	mux := http.NewServeMux()
	mux.HandleFunc("/ws/terminal", server.Handler())
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()

	now := time.Now()
	token := signToken(t, testSecret, jwt.MapClaims{
		"instanceId": "inst-replay",
		"permission": "write",
		"exp":        now.Add(30 * time.Second).Unix(),
		"iat":        now.Unix(),
	})
	wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws/terminal"
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL+"?token="+url.QueryEscape(token), nil)
	if resp != nil {
		defer resp.Body.Close()
	}
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))

	var welcome, stdoutMsg, stderrMsg TerminalMessage
	require.NoError(t, conn.ReadJSON(&welcome))
	require.NoError(t, conn.ReadJSON(&stdoutMsg))
	require.NoError(t, conn.ReadJSON(&stderrMsg))
	assert.Equal(t, "stdout", stdoutMsg.Type)
	assert.Equal(t, "Loading ", stdoutMsg.Data)
	assert.Equal(t, "stderr", stderrMsg.Type)
	assert.Equal(t, "Permission denied\n", stderrMsg.Data)
}

// TestBroadcastWritesBufferBeforeSending 锁住「先写共享环形缓冲区、再给观察者发消息」这个顺序。
//
// 为什么必须定序：客户端收到广播后可以立刻读缓冲区（重连回放与崩溃快照读的都是它），
// 若实现反过来（先发消息后写缓冲），那条读路径就会看到旧内容。这个竞态在 Windows 上偶发
// 失败过（重绘用例读到空缓冲）。
//
// 为什么不靠真实连接碰运气：这里先占住服务端会话的写锁，让广播必然阻塞在 writeJSON 上——
// 那时缓冲必须已经写入（定序正确），否则本用例直接失败。
func TestBroadcastWritesBufferBeforeSending(t *testing.T) {
	server := NewTerminalServer(testSecret)
	srv, conn := dialTerminalConn(t, server, "inst-order")
	defer srv.Close()
	defer conn.Close()

	session := requireSession(t, server, "inst-order")
	session.writeMu.Lock() // 占住写锁：广播会阻塞在 writeJSON 上
	var unlockOnce sync.Once
	release := func() { unlockOnce.Do(session.writeMu.Unlock) }
	t.Cleanup(release)

	done := make(chan struct{})
	go func() {
		server.Broadcast("inst-order", "stdout", "hello")
		close(done)
	}()

	waitBufferedOutput(t, server, "inst-order", "hello",
		"广播阻塞在发消息期间，共享缓冲区应已写入 hello")

	release()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("释放写锁后广播应完成")
	}
}

// TestBroadcastRedrawWritesBufferBeforeSending 与上一条同理，覆盖重绘分块路径。
func TestBroadcastRedrawWritesBufferBeforeSending(t *testing.T) {
	server := NewTerminalServer(testSecret)
	srv, conn := dialTerminalConn(t, server, "inst-redraw-order")
	defer srv.Close()
	defer conn.Close()

	session := requireSession(t, server, "inst-redraw-order")
	session.writeMu.Lock()
	var unlockOnce sync.Once
	release := func() { unlockOnce.Do(session.writeMu.Unlock) }
	t.Cleanup(release)

	done := make(chan struct{})
	go func() {
		server.BroadcastRedraw("inst-redraw-order", []RedrawChunk{
			{Stream: "stdout", Data: "Loading "},
			{Stream: "stderr", Data: "Permission denied\n"},
		})
		close(done)
	}()

	waitBufferedOutput(t, server, "inst-redraw-order", "Loading Permission denied\n",
		"重绘阻塞在发消息期间，共享缓冲区应已写入重绘文本")

	release()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("释放写锁后重绘广播应完成")
	}
}

// dialTerminalConn 建一条已通过握手的终端连接（并读完欢迎消息，避免干扰后续断言）。
func dialTerminalConn(t *testing.T, server *TerminalServer, instanceID string) (*httptest.Server, *websocket.Conn) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/terminal", server.Handler())
	httpServer := httptest.NewServer(mux)

	token := signToken(t, testSecret, jwt.MapClaims{
		"instanceId": instanceID,
		"permission": "write",
		"exp":        time.Now().Add(30 * time.Second).Unix(),
		"iat":        time.Now().Unix(),
	})
	wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws/terminal"
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL+"?token="+url.QueryEscape(token), nil)
	if resp != nil {
		defer resp.Body.Close()
	}
	require.NoError(t, err)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	var welcome TerminalMessage
	require.NoError(t, conn.ReadJSON(&welcome))
	return httpServer, conn
}

// requireSession 取该实例当前唯一的服务端会话。
func requireSession(t *testing.T, server *TerminalServer, instanceID string) *TerminalSession {
	t.Helper()
	server.mu.RLock()
	sessions := server.sessions[instanceID]
	server.mu.RUnlock()
	require.Len(t, sessions, 1, "该实例应恰有一条终端会话")
	return sessions[0]
}

// waitBufferedOutput 轮询等待共享环形缓冲区读出期望文本；超时即失败并给出来由。
func waitBufferedOutput(t *testing.T, server *TerminalServer, instanceID, want, why string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got := string(server.BufferedOutput(instanceID)); got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s（实得 %q）", why, string(server.BufferedOutput(instanceID)))
		}
		time.Sleep(5 * time.Millisecond)
	}
}
