package privateaccess

import (
	"crypto/x509"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestLANOptionalAccess(t *testing.T) {
	dir := t.TempDir()
	newManager := func() *Manager {
		m := New(dir, false, false)
		require.NoError(t, m.ConfigureLAN(netip.MustParseAddrPort("192.168.1.1:8080"), []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}))
		t.Cleanup(m.Close)
		return m
	}
	m := newManager()
	require.Equal(t, Off, m.MCPMode())
	invoke := func(m *Manager, addr string, fn func(*http.Request)) int {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "http://192.168.1.1:8080/api/v1/mcp", nil)
		req.RemoteAddr = addr + ":5517"
		m.Bootstrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fn(r); w.WriteHeader(200) })).ServeHTTP(rr, req)
		return rr.Code
	}
	require.Equal(t, 200, invoke(m, "192.168.1.3", func(r *http.Request) {
		profile := Profile{Domain: "192.168.1.1", Sources: []string{"192.168.1.3/32"}, AgentSources: []string{"192.168.1.4/32"}, MCP: ReadOnly}
		require.ErrorIs(t, m.SetAccess(r, 1, 5, "access", profile), ErrConflict)
		broad := profile
		broad.Sources = []string{"192.168.0.0/16"}
		require.ErrorIs(t, m.SetAccess(r, 1, 0, "access", broad), ErrInvalid)
		require.NoError(t, m.SetAccess(r, 1, 0, "access", profile))
		require.False(t, m.TrustedAgentRequest(r))
	}))
	require.Equal(t, ReadOnly, m.MCPMode())
	m.Close()
	m = newManager()
	require.Equal(t, ReadOnly, m.MCPMode())
	require.Equal(t, 200, invoke(m, "192.168.1.4", func(r *http.Request) { require.True(t, m.TrustedAgentRequest(r)) }))
	require.Equal(t, 403, invoke(m, "192.168.1.5", func(*http.Request) { t.Fatal("unexpected access") }))
}
func TestLANIPCertificate(t *testing.T) {
	a, e := loadAuthority(t.TempDir()+"/local.pem", true)
	require.NoError(t, e)
	cert, e := a.issue("192.168.1.1")
	require.NoError(t, e)
	leaf, e := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, e)
	require.NoError(t, leaf.VerifyHostname("192.168.1.1"))
	require.Error(t, leaf.VerifyHostname("192.168.1.2"))
}

func TestLANAliasUsesSameAccessPolicy(t *testing.T) {
	m := New(t.TempDir(), false, false)
	t.Cleanup(m.Close)
	const primary = "192.168.5.1"
	const alias = "192.0.2.18"
	require.NoError(t, m.ConfigureLAN(netip.MustParseAddrPort(primary+":8080"), []netip.Prefix{netip.MustParsePrefix("192.168.5.0/24")}))
	m.alias = netip.MustParseAddr(alias)
	req := httptest.NewRequest("POST", "http://"+alias+":8080/api/v1/private-access/access", nil)
	req.RemoteAddr = "192.168.5.4:8001"
	called := false
	m.Bootstrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		p := Profile{Domain: alias, Sources: []string{"192.168.5.4/32"}, AgentSources: []string{"192.168.5.4/32"}, MCP: ReadOnly}
		require.ErrorIs(t, m.SetAccess(r, 1, 1, "access", p), ErrConflict)
		wrong := r.Clone(r.Context())
		wrong.Host = primary + ":8080"
		require.ErrorIs(t, m.SetAccess(wrong, 1, 0, "access", p), ErrConflict)
		require.NoError(t, m.SetAccess(r, 1, 0, "access", p))
	})).ServeHTTP(httptest.NewRecorder(), req)
	require.True(t, called)
	require.Equal(t, primary, m.LANStatus().Domain)
	require.Equal(t, ReadOnly, m.MCPMode())
}
