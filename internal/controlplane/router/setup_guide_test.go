package router

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestSetupLANFilter(t *testing.T) {
	const host = "192.168.5.1:8080"
	cfg, e := NewLANSetup("worker-a", host, "192.168.5.0/24,10.2.1.6/32")
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []string{"0.0.0.0/0", "192.168.0.0/13", "192.168.5.0/25,203.0.113.5/32", "10.1.1.0/24", ""} {
		if _, e := NewLANSetup("worker-a", host, v); e == nil {
			t.Fatalf("accepted %s", v)
		}
	}
	h := cfg.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Forwarded-For") != "" {
			t.Error("forwarded address trusted")
		}
		w.WriteHeader(204)
	}))
	for _, tc := range []struct {
		peer, uri, origin string
		code              int
	}{
		{"192.168.5.90", "/setup", "", 204}, {"10.2.1.6", "/api/v1/setup", "http://" + host, 204},
		{"10.2.1.7", "/api/v1/setup", "", 403}, {"192.168.5.90", "/api/v1/setup", "http://wrong.example", 403},
		{"192.168.5.90", "/api/v1/mcp", "", 403}, {"192.168.5.90", "/api/v1/agent/instances", "", 403}, {"192.168.5.90", "/api/v1/mcp/sse", "", 403},
	} {
		r := httptest.NewRequest("GET", "http://"+host+tc.uri, nil)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		r.RemoteAddr = tc.peer + ":4001"
		r.Header.Set("X-Forwarded-For", "192.168.5.10")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Errorf("%s got %d want %d", tc.uri, w.Code, tc.code)
		}
	}
}
func TestSetupGuideNeedsLiveProof(t *testing.T) {
	now := time.Now()
	n := model.Node{ID: 1, Name: "worker-a", TunnelConnected: true, Status: model.NodeStatusOnline, LogIngestHealthy: true, LastHeartbeat: &now}
	v := setupGuideView{Worker: n.Name, Role: service.ProductionPlane, Trusted: true, Secure: true, Bound: true, Ready: true, Revision: 1, Head: "a", Commit: "a"}
	v.observe(n, now)
	if !v.eligible() {
		t.Fatal("valid node rejected")
	}
	v.observe(n, now.Add(91*time.Second))
	if v.eligible() {
		t.Fatal("stale heartbeat")
	}
	v.observe(n, now)
	v.Commit = "b"
	if v.eligible() {
		t.Fatal("changed source")
	}
	v.Commit = "a"
	n.Maintenance = true
	v.observe(n, now)
	if v.eligible() {
		t.Fatal("maintenance")
	}
}

func TestLocalFirstRunOnlyAllowsOwnLoopback(t *testing.T) {
	const addr = "127.0.0.1:8080"
	v, e := NewLANSetup("default", addr, "127.0.0.1/32")
	if e != nil || !v.allows(netip.MustParseAddr("127.0.0.1")) {
		t.Fatal("local install blocked")
	}
	for _, n := range []string{"0.0.0.0/0", "10.23.1.0/24", "127.0.0.0/8", "127.0.0.1/32,192.168.1.0/24"} {
		if _, err := NewLANSetup("default", addr, n); err == nil {
			t.Fatal("broadened a loopback-only install")
		}
	}
	s := setupGuideView{WorkerID: 1, Online: true, Fresh: true, Logging: true, Secure: true, Role: service.ProductionPlane}
	if s.eligible() {
		t.Fatal("existing trust requirement was lost")
	}
	s.Managed = true
	if !s.eligible() || s.Trusted {
		t.Fatal("base confirmation must not grant promotion")
	}
	s.Revision = 1
	s.Bound = true
	s.Ready = true
	s.Commit = "abc"
	if s.eligible() {
		t.Fatal("unverified mirror accepted")
	}
	s.DirectSource = true
	if !s.eligible() {
		t.Fatal("direct source requires no local mirror")
	}
}

func TestGuideRequiresEnabledPullToMatchMirror(t *testing.T) {
	now := time.Now()
	v := setupGuideView{WorkerID: 1, Online: true, Fresh: true, Logging: true, Secure: true, Managed: true, Role: service.ProductionPlane, Head: "head"}
	if !v.eligible() {
		t.Fatal("disabled pull rejected")
	}
	v.Pull.Enabled = true
	v.Pull.Commit = v.Head
	if v.eligible() {
		t.Fatal("no successful pull")
	}
	v.Pull.LastOK = &now
	if !v.eligible() {
		t.Fatal("valid pull rejected")
	}
	v.Pull.Error = "FETCH_FAILED"
	if v.eligible() {
		t.Fatal("pull failed")
	}
	v.Pull.Error = ""
	v.Pull.Commit = "different"
	if v.eligible() {
		t.Fatal("mismatched pull")
	}
}
