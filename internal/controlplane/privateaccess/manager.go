package privateaccess

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	Off        = "off"
	Summary    = "summary"
	ReadOnly   = "read"
	Controlled = "controlled"
)

var (
	ErrInvalid      = errors.New("INVALID_PRIVATE_PROFILE")
	ErrConflict     = errors.New("PRIVATE_PROFILE_CHANGED")
	ErrUnavailable  = errors.New("PRIVATE_LISTENER_UNAVAILABLE")
	ErrConfirmation = errors.New("CONFIRM_FROM_NEW_HTTPS")
	ErrUnsafe       = errors.New("LOOPBACK_BOOTSTRAP_REQUIRED")
)

type Profile struct {
	Policy       DataPolicy `json:"policy"`
	Domain       string     `json:"domain"`
	Address      string     `json:"address"`
	Port         int        `json:"port"`
	Sources      []string   `json:"sources"`
	AgentSources []string   `json:"agentSources,omitempty"`
	MCP          string     `json:"mcp"`
}
type ProfileView struct {
	Profile
	URL     string    `json:"url"`
	Leaf    string    `json:"leaf"`
	Expires time.Time `json:"expires"`
}
type snapshot struct {
	Profile
	Revision uint64 `json:"revision"`
	Root     string `json:"root"`
}
type Status struct {
	LAN           *Profile     `json:"lan,omitempty"`
	Ready         bool         `json:"ready"`
	Development   bool         `json:"development"`
	Revision      uint64       `json:"revision"`
	Fingerprint   string       `json:"fingerprint,omitempty"`
	RootExpiry    *time.Time   `json:"rootExpiry,omitempty"`
	Active        *ProfileView `json:"active,omitempty"`
	Pending       *ProfileView `json:"pending,omitempty"`
	Deadline      *time.Time   `json:"deadline,omitempty"`
	CanConfirm    bool         `json:"canConfirm"`
	RenewalFailed bool         `json:"renewalFailed"`
}
type sessionKey struct{}
type route struct {
	profile Profile
	network []netip.Prefix
	agents  []netip.Prefix
	cert    *tls.Certificate
}

func (p Profile) addr() string { return net.JoinHostPort(p.Address, strconv.Itoa(p.Port)) }
func (p Profile) host() string {
	if p.Port == 443 {
		return p.Domain
	}
	return net.JoinHostPort(p.Domain, strconv.Itoa(p.Port))
}
func (p Profile) origin() string { return "https://" + p.host() }
func (r *route) view() *ProfileView {
	if r == nil {
		return nil
	}
	return &ProfileView{r.profile, r.profile.origin(), fingerprint(r.cert.Certificate[0]), r.cert.Leaf.NotAfter}
}
func (r *route) permits(ip netip.Addr) bool {
	return slices.ContainsFunc(r.network, func(p netip.Prefix) bool { return p.Contains(ip.Unmap()) })
}
func (r *route) permitsAgent(ip netip.Addr) bool {
	if len(r.agents) == 0 {
		return r.permits(ip)
	}
	return slices.ContainsFunc(r.agents, func(p netip.Prefix) bool { return p.Contains(ip.Unmap()) })
}
func allowedNet(p netip.Prefix) bool {
	if !p.IsValid() || p.Masked() != p || p.Addr().Is4In6() {
		return false
	}
	addr := p.Addr()
	if addr.IsLoopback() {
		return addr.Is4() && p.Bits() >= 8 || addr.Is6() && p.Bits() == 128
	}
	if !addr.IsPrivate() {
		return false
	}
	if addr.Is6() {
		return p.Bits() >= 7
	}
	// IsPrivate matches the start. The mask must also fit inside its RFC 1918 range.
	switch addr.As4()[0] {
	case 10:
		return p.Bits() >= 8
	case 172:
		return p.Bits() >= 12
	case 192:
		return p.Bits() >= 16
	}
	return false
}
func validate(p Profile, dev bool) ([]netip.Prefix, error) {
	return validateListener(p, dev, false)
}
func validateListener(p Profile, dev, pinned bool) ([]netip.Prefix, error) {
	if !p.Policy.valid() {
		return nil, ErrInvalid
	}
	a, e := netip.ParseAddr(p.Address)
	if e != nil || a.Zone() != "" || a.Is4In6() || (!a.IsPrivate() && !a.IsLoopback() && !pinned) || a.String() != p.Address || p.Port < 1 || p.Port > 65535 || len(p.Sources) == 0 || len(p.Sources) > 32 {
		return nil, ErrInvalid
	}
	if p.MCP != Off && p.MCP != Summary && p.MCP != ReadOnly && (p.MCP != Controlled || dev) {
		return nil, ErrInvalid
	}
	if p.Domain == p.Address && (a.IsPrivate() || pinned) && a.Is4() {
		if _, err := networks(p.AgentSources); err != nil {
			return nil, err
		}
		return networks(p.Sources)
	}
	labels := strings.Split(p.Domain, ".")
	if len(labels) < 2 || len(p.Domain) > 253 || len(labels[len(labels)-1]) < 2 || net.ParseIP(p.Domain) != nil {
		return nil, ErrInvalid
	}
	for j, v := range labels {
		if len(v) == 0 || len(v) > 63 || v[0] == '-' || v[len(v)-1] == '-' {
			return nil, ErrInvalid
		}
		for _, c := range v {
			if c >= 'a' && c <= 'z' || j < len(labels)-1 && (c == '-' || c >= '0' && c <= '9') {
				continue
			}
			return nil, ErrInvalid
		}
	}
	if _, err := networks(p.AgentSources); err != nil {
		return nil, err
	}
	return networks(p.Sources)
}
func networks(values []string) ([]netip.Prefix, error) {
	if len(values) > 32 {
		return nil, ErrInvalid
	}
	var nets []netip.Prefix
	for _, s := range values {
		prefix, e := netip.ParsePrefix(s)
		if e != nil || !allowedNet(prefix) || slices.Contains(nets, prefix) {
			return nil, ErrInvalid
		}
		nets = append(nets, prefix)
	}
	return nets, nil
}

type routes struct{ active, trial *route }

// Keep the socket as well as the server. Serve may not yet have registered
// its listener when a staged address is cancelled or the manager closes.
type privateListener struct {
	socket net.Listener
	server *http.Server
}

func (l *privateListener) release() {
	_ = l.socket.Close()
	// Draining established connections must never hold the manager lock.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := l.server.Shutdown(ctx); err != nil {
			_ = l.server.Close()
		}
	}()
}

type Manager struct {
	alias   netip.Addr
	lanAddr netip.AddrPort
	ceiling []netip.Prefix
	lan     atomic.Pointer[route]
	// Changes to listeners and durable profiles are serialized. No lock is held
	// while serving requests. Closing old listeners happens after publishing.
	mu                 sync.Mutex
	dir                string
	dev, ready, closed bool
	shutdown           atomic.Bool
	rev                uint64
	owner              uint
	expiry             time.Time
	timer              *time.Timer
	ca                 *authority
	web                http.Handler
	listeners          map[string]*privateListener
	live               atomic.Pointer[routes]
	failed             bool
	policyChanged      chan struct{}
}

func New(dir string, dev, ready bool) *Manager {
	m := &Manager{dir: dir, dev: dev, ready: ready, listeners: map[string]*privateListener{}}
	m.policyChanged = make(chan struct{})
	m.live.Store(&routes{})
	return m
}
func (m *Manager) MCPMode() string {
	r := m.activeRoute()
	if r == nil {
		return ""
	}
	return r.profile.MCP
}
func (m *Manager) Origin() string {
	r := m.live.Load().active
	if r == nil {
		return ""
	}
	return r.profile.origin()
}
func (m *Manager) file() string { return filepath.Join(m.dir, "private-listener.json") }
func (m *Manager) authority(create bool) error {
	if m.ca != nil {
		return nil
	}
	a, e := loadAuthority(filepath.Join(m.dir, "private-authority.pem"), create)
	if e != nil {
		return e
	}
	m.ca = a
	return nil
}

func (m *Manager) Start(ctx context.Context, web http.Handler) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.web != nil || web == nil || m.closed {
		return ErrConflict
	}
	m.web = web
	started := false
	defer func() {
		if !started {
			m.web = nil
		}
	}()
	raw, e := readPrivate(m.file())
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return ErrIdentity
	}
	if e == nil {
		if !m.ready {
			return ErrUnsafe
		}
		var saved snapshot
		if json.Unmarshal(raw, &saved) != nil || saved.Revision == 0 || m.authority(false) != nil || saved.Root != fingerprint(m.ca.cert.Raw) {
			return ErrIdentity
		}
		r, e := m.prepare(saved.Profile)
		if e != nil {
			return e
		}
		m.live.Store(&routes{active: r})
		m.rev = saved.Revision
	}
	started = true
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				m.Close()
				return
			case <-t.C:
				m.renewDue()
			}
		}
	}()
	return nil
}

func (m *Manager) prepare(p Profile) (*route, error) {
	if !m.inside(p) || m.lanAddr.IsValid() && int(m.lanAddr.Port()) == p.Port {
		return nil, ErrUnsafe
	}
	if p.Domain == p.Address && !m.lanAddr.IsValid() {
		return nil, ErrInvalid
	}
	nets, e := validateListener(p, m.dev, m.pinnedAddress(p.Address))
	if e != nil {
		return nil, e
	}
	if e = m.authority(true); e != nil {
		return nil, e
	}
	cert, e := m.ca.issue(p.Domain)
	if e != nil {
		return nil, e
	}
	agents, err := networks(p.AgentSources)
	if err != nil {
		return nil, err
	}
	r := &route{profile: p, network: nets, agents: agents, cert: cert}
	addr := p.addr()
	if m.listeners[addr] != nil {
		return r, nil
	}
	ln, e := net.Listen("tcp", addr)
	if e != nil {
		return nil, ErrUnavailable
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		m.serve(addr, w, req)
	}), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 1 << 16}
	conf := &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		r := m.live.Load().find(addr, hello.ServerName)
		ip := remoteIP(hello.Conn.RemoteAddr().String())
		if r == nil || (!r.permits(ip) && !r.permitsAgent(ip)) || !time.Now().Before(r.cert.Leaf.NotAfter) {
			return nil, ErrInvalid
		}
		return r.cert, nil
	}}
	socket := tls.NewListener(ln, conf)
	m.listeners[addr] = &privateListener{socket: socket, server: srv}
	go func() { _ = srv.Serve(socket) }()
	return r, nil
}

func remoteIP(peer string) netip.Addr { a, _ := netip.ParseAddrPort(peer); return a.Addr().Unmap() }
func (v *routes) find(addr, domain string) *route {
	for _, r := range []*route{v.trial, v.active} {
		if r != nil && r.profile.addr() == addr && (r.profile.Domain == domain || domain == "" && r.profile.Address == r.profile.Domain) {
			return r
		}
	}
	return nil
}

func (m *Manager) serve(addr string, w http.ResponseWriter, req *http.Request) {
	if req.TLS == nil {
		w.WriteHeader(403)
		return
	}
	view := m.live.Load()
	r := view.find(addr, req.TLS.ServerName)
	ip := remoteIP(req.RemoteAddr)
	if r == nil || !strings.EqualFold(req.Host, r.profile.host()) || !time.Now().Before(r.cert.Leaf.NotAfter) {
		w.WriteHeader(403)
		return
	}
	origins := req.Header.Values("Origin")
	if len(origins) > 1 || len(origins) == 1 && origins[0] != r.profile.origin() {
		w.WriteHeader(403)
		return
	}
	// This listener terminates TLS locally. Proxy headers have no authority.
	for _, k := range []string{"Forwarded", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Forwarded-For", "X-Real-IP"} {
		req.Header.Del(k)
	}
	trial := view.trial == r
	if !r.permits(ip) {
		// A dedicated agent host may use the transport and discover the
		// authorization server. It never gains browser access through this rule.
		p := req.URL.Path
		agentPath := p == "/api/v1/mcp" || p == "/api/v1/mcp/sse" || p == "/api/v1/mcp/message" || strings.HasPrefix(p, "/.well-known/") || p == "/oauth/token" || p == "/oauth/register" || p == "/oauth/revoke"
		if trial || !agentPath || !r.permitsAgent(ip) {
			w.WriteHeader(403)
			return
		}
	}
	if trial {
		// Only login and confirmation are available before explicit acceptance.
		p := req.URL.Path
		shell := req.Method == http.MethodGet && (p == "/" || strings.HasPrefix(p, "/assets/") || p == "/favicon.ico" || p == "/setup" || p == "/login" || p == "/mcp-activity" || p == "/mcp")
		if !shell && !trialAllowed(req.Method, p) {
			w.WriteHeader(403)
			return
		}
	}
	ctx := context.WithValue(req.Context(), sessionKey{}, r)
	m.web.ServeHTTP(w, req.WithContext(ctx))
}
func trialAllowed(method, path string) bool {
	if method == "POST" {
		return slices.Contains([]string{"/api/v1/auth/login", "/api/v1/auth/refresh", "/api/v1/auth/logout", "/api/v1/private-access/confirm"}, path)
	}
	return method == "GET" && slices.Contains([]string{"/api/v1/system/info", "/api/v1/auth/me", "/api/v1/auth/permissions", "/api/v1/setup/status", "/api/v1/private-access"}, path)
}
func (m *Manager) TrustedAgentRequest(req *http.Request) bool {
	r, _ := req.Context().Value(sessionKey{}).(*route)
	return r != nil && m.activeRoute() == r && r.permitsAgent(remoteIP(req.RemoteAddr))
}

// ObserveTransport closes the previous SSE streams when a policy is replaced.
// A renewed leaf certificate alone does not invalidate those sessions.
func (m *Manager) ObserveTransport(req *http.Request) (<-chan struct{}, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.MCPMode() == Off || (m.MCPMode() != "" && !m.TrustedAgentRequest(req)) {
		return nil, false
	}
	return m.policyChanged, true
}
func (m *Manager) notifyLocked() {
	close(m.policyChanged)
	m.policyChanged = make(chan struct{})
}

func (m *Manager) Status(ctx context.Context, actor uint) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.live.Load()
	s := Status{LAN: m.LANStatus(), Ready: m.ready && !m.closed, Development: m.dev, Revision: m.rev, Active: v.active.view(), Pending: v.trial.view(), RenewalFailed: m.failed}
	if m.ca != nil {
		exp := m.ca.cert.NotAfter
		s.Fingerprint = fingerprint(m.ca.cert.Raw)
		s.RootExpiry = &exp
	}
	if v.trial != nil {
		deadline := m.expiry
		s.Deadline = &deadline
		s.CanConfirm = actor == m.owner && ctx.Value(sessionKey{}) == v.trial && time.Now().Before(deadline)
	}
	return s
}
func (m *Manager) Root() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ca == nil {
		return nil, ErrIdentity
	}
	return m.ca.public(), nil
}

func (m *Manager) Stage(actor uint, revision uint64, p Profile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.ready || m.web == nil || m.closed || actor == 0 {
		return ErrUnsafe
	}
	old := m.live.Load()
	if m.rev != revision || old.trial != nil {
		return ErrConflict
	}
	p.Policy = DataPolicy{}
	if current := m.activeRoute(); current != nil {
		p.Policy = current.profile.Policy.clone()
	}
	if p.MCP == Controlled || m.lan.Load() != nil && p.MCP != Off && p.MCP != m.MCPMode() {
		return ErrInvalid
	}
	if old.active != nil && old.active.profile.addr() == p.addr() && old.active.profile.Domain == p.Domain {
		return ErrConflict
	}
	r, e := m.prepare(p)
	if e != nil {
		return e
	}
	m.owner = actor
	m.expiry = time.Now().Add(10 * time.Minute)
	m.rev++
	m.live.Store(&routes{active: old.active, trial: r})
	m.timer = time.AfterFunc(time.Until(m.expiry), func() { m.expire(r) })
	return nil
}

func (m *Manager) save(r *route) error {
	b, e := json.Marshal(snapshot{r.profile, m.rev + 1, fingerprint(m.ca.cert.Raw)})
	if e != nil {
		return ErrInvalid
	}
	return writePrivate(m.file(), b)
}
func (m *Manager) cancelLocked(v *routes) {
	m.timer.Stop()
	m.rev++
	m.live.Store(&routes{active: v.active})
	m.retire(v.trial, v.active)
}
func (m *Manager) expire(r *route) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v := m.live.Load(); v.trial == r {
		m.cancelLocked(v)
	}
}
func (m *Manager) retire(old, next *route) {
	if old == nil || next != nil && old.profile.addr() == next.profile.addr() {
		return
	}
	addr := old.profile.addr()
	if s := m.listeners[addr]; s != nil {
		delete(m.listeners, addr)
		s.release()
	}
}

func (m *Manager) Change(ctx context.Context, actor uint, revision uint64, action, mode string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.rev != revision || actor == 0 {
		return ErrConflict
	}
	v := m.live.Load()
	switch action {
	case "confirm":
		if v.trial == nil || ctx.Value(sessionKey{}) != v.trial || actor != m.owner || !time.Now().Before(m.expiry) {
			return ErrConfirmation
		}
		if e := m.save(v.trial); e != nil {
			return e
		}
		m.timer.Stop()
		m.rev++
		m.live.Store(&routes{active: v.trial})
		m.notifyLocked()
		m.retire(v.active, v.trial)
	case "cancel":
		if v.trial == nil {
			return ErrConflict
		}
		m.cancelLocked(v)
	case "mode":
		if m.lan.Load() != nil && ctx.Value(sessionKey{}) != v.active {
			return ErrUnsafe
		}
		if v.active == nil || v.trial != nil && mode != Off {
			return ErrConflict
		}
		next := *v.active
		next.profile.MCP = mode
		if _, e := validateListener(next.profile, m.dev, m.pinnedAddress(next.profile.Address)); e != nil {
			return e
		}
		if e := m.save(&next); e != nil {
			return e
		}
		if v.trial != nil {
			m.cancelLocked(v)
		} else {
			m.rev++
		}
		m.live.Store(&routes{active: &next})
		m.notifyLocked()
	case "renew":
		if v.trial != nil || v.active == nil {
			return ErrConflict
		}
		return m.renewLocked(v.active)
	default:
		return ErrInvalid
	}
	return nil
}
func (m *Manager) renewLocked(r *route) error {
	c, e := m.ca.issue(r.profile.Domain)
	m.failed = e != nil
	if e != nil {
		return e
	}
	next := *r
	next.cert = c
	m.live.Store(&routes{active: &next})
	return nil
}
func (m *Manager) renewDue() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v := m.live.Load(); !m.closed && v.active != nil && v.trial == nil && time.Until(v.active.cert.Leaf.NotAfter) < 30*24*time.Hour {
		_ = m.renewLocked(v.active)
	}
}
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	m.shutdown.Store(true)
	m.notifyLocked()
	if m.timer != nil {
		m.timer.Stop()
	}
	m.live.Store(&routes{})
	for _, s := range m.listeners {
		s.release()
	}
}

// Bootstrap keeps the original loopback listener for local administration.
// When private management is active it must not function as a proxy backend.
func (m *Manager) Bootstrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.lan.Load() != nil {
			m.lanHTTP(next, w, r)
			return
		}
		if m.ready {
			host := r.Host
			if h, _, e := net.SplitHostPort(host); e == nil {
				host = h
			}
			if !remoteIP(r.RemoteAddr).IsLoopback() || host != "localhost" && !net.ParseIP(host).IsLoopback() {
				w.WriteHeader(403)
				return
			}
			if v := r.Header.Get("Origin"); v != "" && v != "http://"+r.Host {
				w.WriteHeader(403)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// UpdateSources changes only the two allowlists. The request must arrive over
// the active HTTPS endpoint and its browser must remain in the new list.
func (m *Manager) UpdateSources(req *http.Request, actor uint, rev uint64, p Profile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.live.Load()
	if actor == 0 || m.closed || m.rev != rev || v.active == nil || v.trial != nil || req.Context().Value(sessionKey{}) != v.active || p.Domain != v.active.profile.Domain || p.Address != "" || p.MCP != "" || p.Port != 0 {
		return ErrConfirmation
	}
	next := *v.active
	next.profile.Sources = slices.Clone(p.Sources)
	next.profile.AgentSources = slices.Clone(p.AgentSources)
	var err error
	if !m.inside(next.profile) {
		return ErrUnsafe
	}
	next.network, err = validateListener(next.profile, m.dev, m.pinnedAddress(next.profile.Address))
	if err != nil {
		return err
	}
	if !next.permits(remoteIP(req.RemoteAddr)) {
		return ErrUnsafe
	}
	next.agents, err = networks(next.profile.AgentSources)
	if err != nil {
		return err
	}
	if err = m.save(&next); err != nil {
		return err
	}
	m.rev++
	m.live.Store(&routes{active: &next})
	m.notifyLocked()
	return nil
}
