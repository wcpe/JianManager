package router

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/version"
	"net/http"
	"net/netip"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/privateaccess"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// LANSetup is opt-in. Ordinary installations keep their existing bootstrap and private access.
type LANSetup struct {
	Managed  bool
	EtcDir   string
	slot     enrollmentSlot
	Pull     *gitops.MirrorPull
	Access   *privateaccess.Manager
	Worker   string
	Host     string
	Networks []netip.Prefix
}

func NewLANSetup(worker, host, cidrs string) (*LANSetup, error) {
	if worker == "" && cidrs == "" {
		return nil, nil
	}
	bad := errors.New("invalid private bootstrap listener")
	addr, err := netip.ParseAddrPort(host)
	if err == nil && addr.Addr().String() == "127.0.0.1" && addr.Port() > 0 && cidrs == "127.0.0.1/32" && worker != "" && len(worker) <= 100 {
		return &LANSetup{Worker: worker, Host: host, Networks: []netip.Prefix{netip.PrefixFrom(addr.Addr(), 32)}}, nil
	}
	if err != nil || !addr.Addr().IsPrivate() || !addr.Addr().Is4() || addr.Port() == 0 || worker == "" || len(worker) > 100 {
		return nil, bad
	}
	m := &LANSetup{Worker: worker, Host: host}
	for _, v := range strings.Split(cidrs, ",") {
		n, e := netip.ParsePrefix(v)
		if e != nil || !n.Addr().Is4() || !n.Addr().IsPrivate() || n != n.Masked() || len(m.Networks) >= 32 {
			return nil, bad
		}
		minBits := map[byte]int{10: 8, 172: 12, 192: 16}[n.Addr().As4()[0]]
		if minBits == 0 || n.Bits() < minBits {
			return nil, bad
		}
		m.Networks = append(m.Networks, n)
	}
	if !m.allows(addr.Addr()) {
		return nil, bad
	}
	return m, nil
}
func (m *LANSetup) allows(a netip.Addr) bool {
	for _, n := range m.Networks {
		if n.Contains(a.Unmap()) {
			return true
		}
	}
	return false
}

// A private interface rejects forwarded addresses, cross-origin forms and
// unapproved transports. MCP remains independently opt-in.
func (m *LANSetup) Wrap(next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return m.WrapHost(m.Host, next)
}
func matchesHTTPHost(actual, expected string) bool {
	return actual == expected || strings.HasSuffix(expected, ":80") && strings.TrimSuffix(expected, ":80") == actual
}
func (m *LANSetup) WrapHost(host string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		origins := r.Header.Values("Origin")
		deny := err != nil || !m.allows(peer.Addr()) || !matchesHTTPHost(r.Host, host) || len(origins) > 1 || len(origins) == 1 && !matchesHTTPHost(origins[0], "http://"+host) || r.Header.Get("Sec-Fetch-Site") == "cross-site"
		for _, k := range []string{"X-Forwarded-For", "X-Real-IP", "Forwarded", "X-Forwarded-Proto", "X-Forwarded-Host"} {
			r.Header.Del(k)
		}
		p := strings.ToLower(path.Clean(r.URL.Path))
		for _, prefix := range []string{"/api/v1/oauth", "/.well-known"} {
			if p == prefix || strings.HasPrefix(p, prefix+"/") {
				deny = true
			}
		}
		agent := strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")), "jmat_")
		mcp := p == "/api/v1/mcp" || p == "/api/v1/mcp/sse" || p == "/api/v1/mcp/message"
		tokens := p == "/api/v1/agent/tokens" || strings.HasPrefix(p, "/api/v1/agent/tokens/")
		if mcp && (m.Access == nil || m.Access.MCPMode() == privateaccess.Off) || (agent && !mcp) || (strings.HasPrefix(p, "/api/v1/agent/") && !tokens) {
			deny = true
		}
		if deny {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(p, "/api/v1/setup") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

type setupGuideView struct {
	Platform        string            `json:"platform,omitempty"`
	DirectSource    bool              `json:"directSource,omitempty"`
	Managed         bool              `json:"managed,omitempty"`
	CheckedAt       int64             `json:"checkedAt,omitempty"`
	LastBeat        int64             `json:"lastBeat,omitempty"`
	RegisteredAt    int64             `json:"registeredAt,omitempty"`
	LastAttempt     int64             `json:"lastAttempt,omitempty"`
	LastSuccess     int64             `json:"lastSuccess,omitempty"`
	NodeIssue       string            `json:"nodeIssue,omitempty"`
	SourceIssue     string            `json:"sourceIssue,omitempty"`
	Enrollment      uint              `json:"enrollment"`
	Expiry          int64             `json:"expiry"`
	Pull            gitops.PullStatus `json:"pull"`
	RemoteAvailable bool              `json:"remoteAvailable"`
	LAN             string            `json:"lan"`
	HTTPS           string            `json:"https"`
	Pending         string            `json:"pending"`
	MCP             string            `json:"mcp"`
	Agents          []string          `json:"agents"`
	AccessRevision  uint64            `json:"accessRevision"`

	Worker      string   `json:"worker"`
	WorkerID    uint     `json:"workerId"`
	Online      bool     `json:"online"`
	Fresh       bool     `json:"fresh"`
	Logging     bool     `json:"logging"`
	Secure      bool     `json:"secure"`
	Trusted     bool     `json:"trusted"`
	Role        string   `json:"role"`
	Networks    []string `json:"networks"`
	Repository  string   `json:"repository"`
	Head        string   `json:"head"`
	Bound       bool     `json:"bound"`
	Ready       bool     `json:"ready"`
	SourceState string   `json:"sourceState"`
	Revision    uint64   `json:"revision"`
	Commit      string   `json:"commit"`
	Digest      string   `json:"digest"`
	Accepted    bool     `json:"accepted"`
}

func (v *setupGuideView) eligible() bool {
	if v.WorkerID == 0 || !v.Online || !v.Fresh || !v.Logging || !v.Secure || v.Role != service.ProductionPlane || (!v.Trusted && !v.Managed) || v.Pending != "" || v.Pull.Busy {
		return false
	}
	if v.Pull.Enabled && (v.Pull.LastOK == nil || v.Pull.Error != "" || v.Head == "" || v.Pull.Commit != v.Head) {
		return false
	}
	if v.Revision == 0 {
		return !v.Bound && v.Commit == ""
	}
	return v.Bound && v.Ready && v.Commit != "" && (v.DirectSource || v.Commit == v.Head)
}
func (v *setupGuideView) observe(n model.Node, now time.Time) {
	if !n.CreatedAt.IsZero() {
		v.RegisteredAt = n.CreatedAt.Unix()
	}
	if n.LastHeartbeat != nil {
		v.LastBeat = n.LastHeartbeat.Unix()
	}
	v.WorkerID = n.ID
	v.Online = n.Status == model.NodeStatusOnline && n.TunnelConnected && !n.Maintenance
	v.Logging = n.LogIngestHealthy
	v.Fresh = n.LastHeartbeat != nil && now.Sub(*n.LastHeartbeat) <= 90*time.Second && now.Sub(*n.LastHeartbeat) >= -10*time.Second
	v.NodeIssue = ""
	switch {
	case n.Maintenance:
		v.NodeIssue = "maintenance"
	case !v.Online:
		v.NodeIssue = "offline"
	case !v.Fresh:
		v.NodeIssue = "stale"
	case !v.Logging && now.Sub(n.CreatedAt) < 45*time.Second:
		v.NodeIssue = "starting"
	case !v.Logging:
		v.NodeIssue = "ingest"
	}
}
func setupGuide(c *gin.Context, s *Services) (setupGuideView, error) {
	v := setupGuideView{Platform: runtime.GOOS, Managed: s.SetupLAN.Managed, Worker: s.SetupLAN.Worker, Role: s.Deployment.Role, Secure: s.Deployment.SecureWorker, Trusted: s.Deployment.Trusted}
	for _, n := range s.SetupLAN.Networks {
		v.Networks = append(v.Networks, n.String())
	}
	v.CheckedAt = time.Now().Unix()
	v.LAN = s.SetupLAN.Host
	if m := s.PrivateAccess; m != nil && m.AliasHost() != "" {
		if matchesHTTPHost(c.Request.Host, m.AliasHost()) || c.Request.TLS != nil && m.Status(c.Request.Context(), currentUserID(c)).Active != nil {
			v.LAN = m.AliasHost()
		}
	}
	if s.SetupLAN.EtcDir != "" && s.EnrollToken != nil {
		s.SetupLAN.slot.mu.Lock()
		pending, e := s.SetupLAN.outstanding(s)
		s.SetupLAN.slot.mu.Unlock()
		if e != nil {
			return v, e
		}
		v.Enrollment, v.Expiry = pending.ID, pending.Deadline
	}
	if s.SetupLAN.Pull != nil {
		v.RemoteAvailable = true
		v.Pull = s.SetupLAN.Pull.Status()
	}
	if m := s.PrivateAccess; m != nil {
		status := m.Status(c.Request.Context(), currentUserID(c))
		v.AccessRevision = status.Revision
		v.MCP = m.MCPMode()
		profile := m.LANStatus()
		if status.Active != nil {
			v.HTTPS = status.Active.URL
			profile = &status.Active.Profile
		}
		if status.Pending != nil {
			v.Pending = status.Pending.URL
		}
		if profile != nil {
			v.Networks = profile.Sources
			v.Agents = profile.AgentSources
		}
	}
	nodes, err := s.Node.List()
	if err != nil {
		return v, err
	}
	for _, n := range nodes {
		if n.Name == v.Worker {
			v.observe(n, time.Now())
			break
		}
	}
	if s.GitOps.Mirror() {
		v.Repository, v.Head, err = s.GitOps.SetupMirror(c.Request.Context())
	}
	if err != nil {
		v.Head = ""
	}
	src, err := s.GitOps.Source(c.Request.Context())
	if err != nil {
		return v, err
	}
	if src != nil {
		if src.LastAttemptAt != nil {
			v.LastAttempt = src.LastAttemptAt.Unix()
		}
		if src.LastSuccessAt != nil {
			v.LastSuccess = src.LastSuccessAt.Unix()
		}
		if src.State == "error" {
			v.SourceIssue = "unavailable"
		}
		v.SourceState = src.State
		if v.Managed && !s.GitOps.Mirror() {
			v.Repository = src.Owner + "/" + src.Repo
			v.DirectSource = true
		}
		v.Bound = src.Owner+"/"+src.Repo == v.Repository && src.Branch == "main" && src.Enabled
		v.Commit, v.Revision = src.Commit, src.Revision
		v.Ready = v.Bound && src.State == "ready" && src.LastSuccessAt != nil && (v.DirectSource && src.Commit != "" || v.Head != "" && src.Commit == v.Head)
	}
	if v.eligible() {
		stable := v
		stable.LAN = s.SetupLAN.Host
		if s.PrivateAccess != nil {
			if alias := s.PrivateAccess.AliasHost(); alias != "" {
				stable.LAN += "," + alias
			}
		}
		// Sampling times are observations, not changes to approved settings.
		stable.CheckedAt, stable.LastBeat, stable.RegisteredAt, stable.LastAttempt, stable.LastSuccess = 0, 0, 0, 0, 0
		stable.NodeIssue, stable.SourceIssue, stable.Platform = "", "", ""
		stable.Pull = gitops.PullStatus{Enabled: v.Pull.Enabled, Revision: v.Pull.Revision}
		if !v.Bound && !v.Pull.Enabled {
			stable.Head = ""
		}
		raw, _ := json.Marshal(stable)
		hash := sha256.Sum256(raw)
		v.Digest = hex.EncodeToString(hash[:])
		action := "setup.confirm"
		rows, e := s.Audit.List(service.AuditFilter{Action: &action, TargetID: &v.Digest, Limit: 1})
		if e != nil {
			return v, e
		}
		v.Accepted = len(rows) > 0 && !rows[0].Failed
	}
	return v, nil
}
func registerSetupGuide(g *gin.RouterGroup, s *Services) {
	if s.SetupLAN == nil {
		return
	}
	h := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		uid := currentUserID(c)
		if uid == 0 || !jarHumanSession(c) || !middleware.IsPlatformAdmin(c) {
			c.AbortWithStatus(403)
			return
		}
		if s.Node == nil || s.Deployment == nil || s.GitOps == nil || s.Audit == nil || s.DevMode {
			c.AbortWithStatus(503)
			return
		}
		v, err := setupGuide(c, s)
		if err != nil {
			c.AbortWithStatus(503)
			return
		}
		if c.Request.Method == http.MethodPost {
			var in struct {
				Digest  string `json:"digest"`
				Confirm bool   `json:"confirm"`
			}
			if !decodeWorkspaceJSON(c, &in) || !in.Confirm || !v.eligible() || in.Digest != v.Digest {
				c.AbortWithStatusJSON(409, gin.H{"error": "CHECK_AGAIN"})
				return
			}
			if !v.Accepted {
				if err = s.Audit.Record(uid, "setup.confirm", "setup", v.Digest, "{}", c.ClientIP()); err != nil {
					c.AbortWithStatus(503)
					return
				}
				v.Accepted = true
			}
		}
		c.JSON(200, v)
	}
	registerSetupOptions(g, s)
	g.GET("/setup/guide", h)
	g.POST("/setup/confirm", h)
}

// The only stored credential is a sealed per-installation value. In particular,
// neither the generic audit body recorder nor a handler error includes a token.
func registerSetupOptions(g *gin.RouterGroup, s *Services) {
	group := g.Group("/setup")
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if currentUserID(c) == 0 || !jarHumanSession(c) || !middleware.IsPlatformAdmin(c) || s.Audit == nil {
			c.AbortWithStatus(403)
			return
		}
		c.Next()
	})
	registerLocalEnrollment(group, s)
	group.POST("/pull", func(c *gin.Context) {
		p := s.SetupLAN.Pull
		if p == nil {
			c.AbortWithStatus(503)
			return
		}
		var in struct {
			Revision *uint64 `json:"revision"`
			Action   string  `json:"action"`
			Token    string  `json:"token"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
		if !decodeWorkspaceJSON(c, &in) || in.Revision == nil || in.Action != "connect" && in.Action != "remove" && in.Action != "refresh" {
			c.AbortWithStatus(400)
			return
		}
		err := p.Apply(c.Request.Context(), *in.Revision, in.Action, in.Token)
		s.Audit.RecordResultSafe(currentUserID(c), "setup.pull."+in.Action, "mirror", strconv.FormatUint(*in.Revision, 10), "{}", c.ClientIP(), err == nil, "")
		if err != nil {
			code := 502
			switch err {
			case gitops.ErrForbidden:
				code = 403
			case gitops.ErrRevisionConflict:
				code = 409
			case gitops.ErrInvalidRequest:
				code = 400
			}
			c.AbortWithStatusJSON(code, gin.H{"error": "PULL_REJECTED"})
			return
		}
		c.JSON(200, p.Status())
	})
	releases := func(c *gin.Context) {
		uid := currentUserID(c)
		action := "setup.release.read"
		current := version.Version
		if c.Request.Method == "POST" {
			var in struct {
				Version string `json:"version"`
			}
			if !decodeWorkspaceJSON(c, &in) || in.Version != current {
				c.AbortWithStatus(409)
				return
			}
			if e := s.Audit.Record(uid, action, "guide", current, "{}", c.ClientIP()); e != nil {
				c.AbortWithStatus(503)
				return
			}
		}
		records, e := s.Audit.List(service.AuditFilter{UserID: &uid, Action: &action, Limit: 100})
		if e != nil {
			c.AbortWithStatus(503)
			return
		}
		seen := false
		last := ""
		for _, r := range records {
			if r.Failed {
				continue
			}
			if r.TargetID == current {
				seen = true
			} else if last == "" {
				last = r.TargetID
			}
		}
		c.JSON(200, gin.H{"version": current, "previous": last, "seen": seen})
	}
	group.GET("/releases", releases)
	group.POST("/releases", releases)
}
