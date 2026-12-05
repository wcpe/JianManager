package ws

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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
