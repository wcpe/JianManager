package privateaccess

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ConfigureLAN is only called before Start for a dedicated, source-filtered
// listener. The operator's network list is the outer boundary on both ports.
func (m *Manager) ConfigureLAN(addr netip.AddrPort, allowed []netip.Prefix) error {
	if m.web != nil || m.dev || !(addr.Addr().IsPrivate() || addr.Addr().String() == "127.0.0.1" && len(allowed) == 1 && allowed[0].String() == "127.0.0.1/32") || !addr.Addr().Is4() || addr.Port() == 0 || len(allowed) == 0 {
		return ErrUnsafe
	}
	m.lanAddr = addr
	m.ceiling = slices.Clone(allowed)
	p := Profile{Address: addr.Addr().String(), Domain: addr.Addr().String(), Port: int(addr.Port()), MCP: Off}
	for _, a := range allowed {
		if !allowedNet(a) {
			return ErrInvalid
		}
		p.Sources = append(p.Sources, a.String())
	}
	raw, e := readPrivate(m.lanPath())
	if e == nil {
		var saved struct {
			Profile  Profile
			Revision uint64
		}
		if json.Unmarshal(raw, &saved) != nil || saved.Revision == 0 || saved.Profile.Address != p.Address || saved.Profile.Domain != p.Domain || saved.Profile.Port != p.Port {
			return ErrUnsafe
		}
		p = saved.Profile
		m.rev = saved.Revision
	} else if !errors.Is(e, os.ErrNotExist) {
		return ErrIdentity
	}
	r, e := m.lanRoute(p)
	if e != nil {
		return e
	}
	m.lan.Store(r)
	m.ready = true
	return nil
}
func (m *Manager) lanPath() string { return filepath.Join(m.dir, "private-lan.json") }
func (m *Manager) inside(p Profile) bool {
	if !m.lanAddr.IsValid() {
		return true
	}
	if p.Address != m.lanAddr.Addr().String() && !m.isAlias(p.Address) {
		return false
	}
	for _, network := range [][]string{p.Sources, p.AgentSources} {
		for _, v := range network {
			n, err := netip.ParsePrefix(v)
			if err != nil || !slices.ContainsFunc(m.ceiling, func(c netip.Prefix) bool { return c.Contains(n.Addr()) && c.Bits() <= n.Bits() }) {
				return false
			}
		}
	}
	return true
}
func (m *Manager) lanRoute(p Profile) (*route, error) {
	if !m.inside(p) {
		return nil, ErrUnsafe
	}
	if _, err := validateListener(p, false, m.lanAddr.Addr().IsLoopback()); err != nil {
		return nil, err
	}
	web, _ := networks(p.Sources)
	agents, _ := networks(p.AgentSources)
	return &route{profile: p, network: web, agents: agents}, nil
}
func (m *Manager) activeRoute() *route {
	if active := m.live.Load().active; active != nil {
		return active
	}
	return m.lan.Load()
}
func (m *Manager) saveLAN(r *route) error {
	b, e := json.Marshal(struct {
		Profile  Profile
		Revision uint64
	}{r.profile, m.rev + 1})
	if e != nil {
		return ErrInvalid
	}
	return writePrivate(m.lanPath(), b)
}
func (m *Manager) LANStatus() *Profile {
	if r := m.lan.Load(); r != nil {
		p := r.profile
		p.Sources = slices.Clone(p.Sources)
		p.AgentSources = slices.Clone(p.AgentSources)
		p.Policy = p.Policy.clone()
		return &p
	}
	return nil
}

// SetAccess pins changes to the active transport and rejects stale previews.
func (m *Manager) SetAccess(req *http.Request, actor uint, rev uint64, action string, p Profile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.live.Load()
	r := m.activeRoute()
	if m.lan.Load() == nil || r == nil || m.closed || actor == 0 || m.rev != rev || v.trial != nil || req.Context().Value(sessionKey{}) != r {
		return ErrConflict
	}
	// An HTTP alias shares the primary policy. Match the actual request authority,
	// never treat it as a new domain for the stored route.
	alias := m.AliasHost()
	viaAlias := action == "access" && v.active == nil && req.TLS == nil && alias != "" && m.isAlias(p.Domain) && (req.Host == alias || strings.HasSuffix(alias, ":80") && req.Host == p.Domain)
	if r.profile.Domain != p.Domain && !viaAlias {
		return ErrConflict
	}
	ip := remoteIP(req.RemoteAddr)
	if action == "disable-https" {
		if v.active == nil || req.TLS == nil {
			return ErrUnsafe
		}
		next := *m.lan.Load()
		next.profile.MCP = Off
		next.profile.Policy = r.profile.Policy.clone()
		next.profile.Sources = slices.Clone(r.profile.Sources)
		next.profile.AgentSources = nil
		back, err := m.lanRoute(next.profile)
		if err != nil || !back.permits(ip) {
			return ErrUnsafe
		}
		if e := m.saveLAN(back); e != nil {
			return e
		}
		if e := os.Remove(m.file()); e != nil {
			return ErrIdentity
		}
		m.lan.Store(back)
		m.live.Store(&routes{})
		m.rev++
		m.notifyLocked()
		m.retire(v.active, nil)
		return nil
	}
	if action != "access" {
		return ErrInvalid
	}
	next := *r
	next.profile.Sources = slices.Clone(p.Sources)
	next.profile.AgentSources = slices.Clone(p.AgentSources)
	next.profile.MCP = p.MCP
	if _, e := validateListener(next.profile, m.dev, m.pinnedAddress(next.profile.Address)); e != nil || !m.inside(next.profile) {
		return ErrInvalid
	}
	next.network, _ = networks(p.Sources)
	next.agents, _ = networks(p.AgentSources)
	if !next.permits(ip) {
		return ErrUnsafe
	}
	if v.active != nil {
		if err := m.save(&next); err != nil {
			return err
		}
		m.live.Store(&routes{active: &next})
	} else {
		if err := m.saveLAN(&next); err != nil {
			return err
		}
		m.lan.Store(&next)
	}
	m.rev++
	m.notifyLocked()
	return nil
}

func (m *Manager) lanHTTP(next http.Handler, w http.ResponseWriter, r *http.Request) {
	lan := m.lan.Load()
	if lan == nil || m.shutdown.Load() {
		w.WriteHeader(403)
		return
	}
	// The launcher only needs these two non-secret local liveness probes.
	if r.Method == "GET" && (r.URL.Path == "/api/v1/system/info" || r.URL.Path == "/api/v1/setup/status") && remoteIP(r.RemoteAddr) == m.lanAddr.Addr() {
		next.ServeHTTP(w, r)
		return
	}
	if current := m.live.Load().active; current != nil {
		if r.Method == "GET" && (r.URL.Path == "/" || r.URL.Path == "/login" || r.URL.Path == "/setup") {
			http.Redirect(w, r, current.profile.origin()+"/setup", http.StatusFound)
			return
		}
		w.WriteHeader(403)
		return
	}
	ip := remoteIP(r.RemoteAddr)
	if !lan.permits(ip) && !(lan.permitsAgent(ip) && isMCP(r.URL.Path)) {
		w.WriteHeader(403)
		return
	}
	ctx := context.WithValue(r.Context(), sessionKey{}, lan)
	next.ServeHTTP(w, r.WithContext(ctx))
}
func isMCP(p string) bool {
	return p == "/api/v1/mcp" || p == "/api/v1/mcp/sse" || p == "/api/v1/mcp/message"
}
