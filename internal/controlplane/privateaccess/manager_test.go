package privateaccess

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func sample(t *testing.T) Profile {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, e)
	defer l.Close()
	return Profile{Domain: "panel.example.test", Address: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Sources: []string{"127.0.0.1/32"}, MCP: ReadOnly}
}
func TestValidateProfile(t *testing.T) {
	p := sample(t)
	_, e := validate(p, true)
	require.NoError(t, e)
	for _, mutate := range []func(*Profile){
		func(p *Profile) { p.Port = 0 }, func(p *Profile) { p.Address = "0.0.0.0" }, func(p *Profile) { p.Address = "::" },
		func(p *Profile) { p.Domain = "*.example.test" }, func(p *Profile) { p.Domain = "invalid." }, func(p *Profile) { p.Domain = "localhost" },
		func(p *Profile) { p.Domain = "127.0.0.1" }, func(p *Profile) { p.Domain = "x.test:8080" }, func(p *Profile) { p.MCP = Controlled },
		func(p *Profile) { p.Sources = []string{"0.0.0.0/0"} }, func(p *Profile) { p.Sources = nil },
	} {
		q := p
		mutate(&q)
		_, e := validate(q, true)
		require.ErrorIs(t, e, ErrInvalid)
	}
}
func TestTrialRequiresNewAuthenticatedOrigin(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	m := New(dir, false, true)
	defer m.Close()
	web := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/private-access/confirm" {
			if m.Change(r.Context(), 7, 1, "confirm", "") != nil {
				w.WriteHeader(409)
				return
			}
		}
		if r.Header.Get("X-Forwarded-For") != "" {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(200)
	})
	require.NoError(t, m.Start(ctx, web))
	p := sample(t)
	require.NoError(t, m.Stage(7, 0, p))
	require.ErrorIs(t, m.Change(ctx, 7, 1, "confirm", ""), ErrConfirmation)
	require.ErrorIs(t, m.Change(context.WithValue(ctx, sessionKey{}, m.live.Load().trial), 8, 1, "confirm", ""), ErrConfirmation)
	require.Empty(t, m.Origin())
	root, e := m.Root()
	require.NoError(t, e)
	require.NotContains(t, string(root), "PRIVATE KEY")
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(root))
	tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: p.Domain, MinVersion: tls.VersionTLS12}}
	client := &http.Client{Transport: tr, Timeout: 4 * time.Second}
	call := func(path, host, origin string, code int) {
		t.Helper()
		r, e := http.NewRequest("POST", "https://"+p.addr()+path, nil)
		require.NoError(t, e)
		r.Host = host
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		res, e := client.Do(r)
		require.NoError(t, e)
		res.Body.Close()
		require.Equal(t, code, res.StatusCode)
	}
	call("/api/v1/mcp", p.host(), p.origin(), 403)
	call("/api/v1/private-access/confirm", "untrusted.example.test", p.origin(), 403)
	call("/api/v1/private-access/confirm", p.host(), "null", 403)
	call("/api/v1/private-access/confirm", p.host(), p.origin(), 200)
	require.Equal(t, p.origin(), m.Origin())
	require.Equal(t, ReadOnly, m.MCPMode())
	v := m.Status(ctx, 7)
	require.NotNil(t, v.Active)
	require.Nil(t, v.Pending)
	require.NoError(t, m.Change(ctx, 7, v.Revision, "renew", ""))
	require.NotEqual(t, v.Active.Leaf, m.Status(ctx, 7).Active.Leaf)
	require.NoError(t, m.Change(ctx, 7, v.Revision, "mode", Controlled))
	require.ErrorIs(t, m.Change(ctx, 7, v.Revision, "mode", Off), ErrConflict)
	q := sample(t)
	require.NoError(t, m.Stage(7, 3, q))
	m.expire(m.live.Load().trial)
	require.Equal(t, p.origin(), m.Origin())
	require.Nil(t, m.Status(ctx, 7).Pending)
	require.NoError(t, m.Change(ctx, 7, 5, "mode", Off))
	m.Close()
	other := New(dir, false, true)
	defer other.Close()
	require.Eventually(t, func() bool {
		next := New(dir, false, true)
		if next.Start(ctx, web) != nil {
			next.Close()
			return false
		}
		other = next
		return true
	}, 3*time.Second, 25*time.Millisecond)
	defer other.Close()
	restored, e := other.Root()
	require.NoError(t, e)
	require.Equal(t, root, restored)
	require.Equal(t, Off, other.MCPMode())
}
func TestCannotReplaceLostRoot(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, false, true)
	require.NoError(t, m.Start(t.Context(), http.NotFoundHandler()))
	p := sample(t)
	require.NoError(t, m.Stage(1, 0, p))
	require.NoError(t, m.Change(context.WithValue(t.Context(), sessionKey{}, m.live.Load().trial), 1, 1, "confirm", ""))
	m.Close()
	require.NoError(t, os.Rename(filepath.Join(dir, "private-authority.pem"), filepath.Join(dir, "saved.pem")))
	require.ErrorIs(t, New(dir, false, true).Start(t.Context(), http.NotFoundHandler()), ErrIdentity)
}
func TestBootstrapIsLoopbackOnly(t *testing.T) {
	m := New(t.TempDir(), true, true)
	r := httptest.NewRequest("GET", "http://localhost/", nil)
	r.RemoteAddr = "127.0.0.1:1"
	local := m.Bootstrap(http.NotFoundHandler())
	for _, tc := range []struct {
		host   string
		status int
	}{{"localhost", 404}, {"external.example.test", 403}} {
		r.Host = tc.host
		w := httptest.NewRecorder()
		local.ServeHTTP(w, r)
		require.Equal(t, tc.status, w.Code)
	}
}

func TestSeparateAgentsAndEmergencyDisconnect(t *testing.T) {
	m := New(t.TempDir(), false, true)
	defer m.Close()
	p := sample(t)
	p.AgentSources = []string{"127.0.0.2/32"}
	require.NoError(t, m.Start(t.Context(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/mcp" && !m.TrustedAgentRequest(r) {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(200)
	})))
	p.MCP = Controlled
	require.ErrorIs(t, m.Stage(1, 0, p), ErrInvalid)
	p.MCP = ReadOnly
	require.NoError(t, m.Stage(1, 0, p))
	r := m.live.Load().trial
	ctx := context.WithValue(t.Context(), sessionKey{}, r)
	call := func(peer, path string, status int) {
		req := httptest.NewRequest("GET", p.origin()+path, nil)
		req.RemoteAddr = peer
		req.TLS.ServerName = p.Domain
		w := httptest.NewRecorder()
		m.serve(p.addr(), w, req)
		require.Equal(t, status, w.Code)
	}
	call("127.0.0.2:4000", "/api/v1/mcp", 403)
	require.NoError(t, m.Change(ctx, 1, 1, "confirm", ""))
	call("127.0.0.1:4000", "/", 200)
	call("127.0.0.1:4000", "/api/v1/mcp", 403)
	call("127.0.0.2:4000", "/", 403)
	call("127.0.0.2:4000", "/api/v1/mcp", 200)
	req := httptest.NewRequestWithContext(ctx, "GET", p.origin()+"/api/v1/mcp/sse", nil)
	req.RemoteAddr = "127.0.0.2:4000"
	changed, ok := m.ObserveTransport(req)
	require.True(t, ok)
	require.NoError(t, m.Change(ctx, 1, 2, "mode", Off))
	select {
	case <-changed:
	default:
		t.Fatal("previous connection retained")
	}
	_, ok = m.ObserveTransport(req)
	require.False(t, ok)
}

func TestChangeSourcesPreservesCurrentBrowser(t *testing.T) {
	m := New(t.TempDir(), false, true)
	defer m.Close()
	require.NoError(t, m.Start(t.Context(), http.NotFoundHandler()))
	p := sample(t)
	require.NoError(t, m.Stage(1, 0, p))
	ctx := context.WithValue(t.Context(), sessionKey{}, m.live.Load().trial)
	require.NoError(t, m.Change(ctx, 1, 1, "confirm", ""))
	r := httptest.NewRequestWithContext(ctx, "POST", p.origin()+"/api/v1/private-access/sources", nil)
	r.RemoteAddr = "127.0.0.1:3000"
	update := Profile{Domain: p.Domain, Sources: []string{"127.0.0.3/32"}}
	require.ErrorIs(t, m.UpdateSources(r, 1, 2, update), ErrUnsafe)
	require.True(t, m.TrustedAgentRequest(r))
	update.Sources = p.Sources
	update.AgentSources = []string{"127.0.0.3/32"}
	require.NoError(t, m.UpdateSources(r, 1, 2, update))
	v := m.live.Load().active
	require.Equal(t, p.origin(), v.profile.origin())
	require.False(t, m.TrustedAgentRequest(r.WithContext(context.WithValue(ctx, sessionKey{}, v))))
	require.ErrorIs(t, m.UpdateSources(r, 1, 2, update), ErrConfirmation)
}

func TestPolicyRevocationSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, false, true)
	defer m.Close()
	require.NoError(t, m.Start(t.Context(), http.NotFoundHandler()))
	p := sample(t)
	p.MCP = ReadOnly
	require.NoError(t, m.Stage(1, 0, p))
	ctx := context.WithValue(t.Context(), sessionKey{}, m.live.Load().trial)
	require.NoError(t, m.Change(ctx, 1, 1, "confirm", ""))
	require.NoError(t, m.Change(ctx, 1, 2, "mode", Controlled))
	ctx = context.WithValue(t.Context(), sessionKey{}, m.live.Load().active)
	r := httptest.NewRequestWithContext(ctx, "POST", p.origin()+"/api/v1/private-access/policy", nil)
	rule := DataPolicy{Frozen: []string{"test"}, PausedUsers: []uint{2}, PausedTokenIDs: []uint{8}}
	require.Error(t, m.UpdatePolicy(r, 1, 3, "other.example.test", rule))
	require.Error(t, m.UpdatePolicy(r, 1, 3, p.Domain, DataPolicy{PausedUsers: []uint{0}}))
	require.NoError(t, m.UpdatePolicy(r, 1, 3, p.Domain, rule))
	require.True(t, m.Paused(3, 8))
	require.True(t, m.Paused(2, 3))
	require.False(t, m.AllowsWrite(3, 4, "test"))
	require.True(t, m.AllowsWrite(3, 4, "dev"))
	require.Error(t, m.UpdatePolicy(r, 1, 4, p.Domain, DataPolicy{}))
	r = r.WithContext(context.WithValue(ctx, sessionKey{}, m.live.Load().active))
	require.NoError(t, m.UpdatePolicy(r, 1, 4, p.Domain, DataPolicy{NoEgress: true}))
	require.True(t, m.BlockEgress())
	m.Close()
	require.True(t, m.BlockEgress())
	other := New(dir, false, true)
	defer other.Close()
	require.NoError(t, other.Start(t.Context(), http.NotFoundHandler()))
	require.True(t, other.BlockEgress())
}

func TestAddressReleasedBeforeImmediateRestart(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, false, true)
	defer m.Close()
	require.NoError(t, m.Start(t.Context(), http.NotFoundHandler()))
	p := sample(t)
	require.NoError(t, m.Stage(4, 0, p))
	require.NoError(t, m.Change(context.WithValue(t.Context(), sessionKey{}, m.live.Load().trial), 4, 1, "confirm", ""))
	m.Close()
	// A failed bind must allow retry on the same manager, without changing
	// the saved identity or bypassing transport policy.
	occupied, e := net.Listen("tcp", p.addr())
	require.NoError(t, e)
	defer occupied.Close()
	next := New(dir, false, true)
	defer next.Close()
	require.ErrorIs(t, next.Start(t.Context(), http.NotFoundHandler()), ErrUnavailable)
	require.NoError(t, occupied.Close())
	require.NoError(t, next.Start(t.Context(), http.NotFoundHandler()))
	require.Equal(t, ReadOnly, next.MCPMode())
}
