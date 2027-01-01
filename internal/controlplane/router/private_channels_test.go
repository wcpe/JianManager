package router

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/mcp"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/privateaccess"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestPrivatePolicyCancelsExistingAgentStreamAndRechecksTicket(t *testing.T) {
	m := privateaccess.New(t.TempDir(), false, true)
	defer m.Close()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, e)
	addr := l.Addr().String()
	profile := privateaccess.Profile{Domain: "panel.example.test", Address: "127.0.0.1", Sources: []string{"127.0.0.1/32"}, Port: l.Addr().(*net.TCPAddr).Port, MCP: privateaccess.ReadOnly}
	require.NoError(t, l.Close())
	ready := make(chan struct{}, 1)
	r := gin.New()
	r.POST("/api/v1/private-access/confirm", func(c *gin.Context) {
		if m.Change(c.Request.Context(), 1, 1, "confirm", "") != nil || m.Change(c.Request.Context(), 1, 2, "mode", privateaccess.Controlled) != nil {
			c.AbortWithStatus(409)
			return
		}
		c.Status(200)
	})
	r.POST("/apply", func(c *gin.Context) {
		p := privateaccess.DataPolicy{PausedTokenIDs: []uint{12}, BlockedTools: []string{"instance_restart"}}
		if m.UpdatePolicy(c.Request, 1, 3, profile.Domain, p) != nil {
			c.AbortWithStatus(409)
			return
		}
		c.Status(200)
	})
	r.GET("/observe", func(c *gin.Context) {
		if c.Query("human") == "" {
			c.Set(middleware.CtxAgentPrincipal, &service.AgentPrincipal{ActAsUserID: 8, TokenID: 12})
		}
		c.Next()
	}, privateBusinessGate(m), func(c *gin.Context) {
		if c.Query("wait") != "" {
			ready <- struct{}{}
			<-c.Request.Context().Done()
		}
		c.Status(204)
	})
	require.NoError(t, m.Start(t.Context(), r))
	require.NoError(t, m.Stage(1, 0, profile))
	pem, e := m.Root()
	require.NoError(t, e)
	ca := x509.NewCertPool()
	require.True(t, ca.AppendCertsFromPEM(pem))
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: ca, ServerName: profile.Domain}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Timeout: 10 * time.Second, Transport: tr}
	call := func(method, path string) int {
		req, e := http.NewRequestWithContext(t.Context(), method, "https://"+addr+path, nil)
		if e != nil {
			return -1
		}
		req.Host = fmt.Sprintf("%s:%d", profile.Domain, profile.Port)
		resp, e := client.Do(req)
		if e != nil {
			return -1
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	require.Equal(t, 200, call("POST", "/api/v1/private-access/confirm"))
	require.True(t, mcp.DeferredAllowed(m, 9, 14, "test", "instance_restart"))
	done := make(chan int, 1)
	go func() { done <- call("GET", "/observe?wait=yes") }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("stream unavailable")
	}
	require.Equal(t, 200, call("POST", "/apply"))
	require.Equal(t, 204, <-done)
	require.Equal(t, 403, call("GET", "/observe"))
	require.Equal(t, 204, call("GET", "/observe?human=yes"))
	require.False(t, mcp.DeferredAllowed(m, 9, 14, "test", "instance_restart"))
	require.False(t, mcp.DeferredAllowed(m, 8, 12, "test", "instance_stop"))
	require.True(t, mcp.DeferredAllowed(m, 9, 14, "test", "instance_stop"))
}
