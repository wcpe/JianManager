package router

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/wcpe/JianManager/internal/controlplane/mcp"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/privateaccess"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
)

func privateAgentHTTPAllowed(m *privateaccess.Manager, r *http.Request, user, token uint) bool {
	if m == nil {
		return true
	}
	policy := m.Policy()
	mode := m.MCPMode()
	return !m.Paused(user, token) && !m.BlockEgress() && !policy.DenySensitive && len(policy.BlockedTools) == 0 && len(policy.Frozen) == 0 && (mode == "" || mode == privateaccess.Controlled && m.TrustedAgentRequest(r))
}

// Business endpoints accept both humans and agents. Recheck only the
// agent branch after authentication, and cancel streams on policy change.
func privateBusinessGate(m *privateaccess.Manager) gin.HandlerFunc {
	return func(c *gin.Context) {
		p := middleware.GetAgentPrincipal(c)
		if p == nil || m == nil {
			c.Next()
			return
		}
		changed, ok := m.ObserveTransport(c.Request)
		if !ok || !privateAgentHTTPAllowed(m, c.Request, p.ActAsUserID, p.TokenID) {
			c.AbortWithStatus(403)
			return
		}
		ctx, cancel := context.WithCancel(c.Request.Context())
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		go func() {
			select {
			case <-changed:
				cancel()
			case <-ctx.Done():
			}
		}()
		c.Next()
	}
}

func privateAgentGate(m *privateaccess.Manager, transport bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if m != nil {
			if !transport && (m.BlockEgress() || len(m.Policy().Frozen) > 0 || m.Policy().DenySensitive || len(m.Policy().BlockedTools) > 0) {
				c.AbortWithStatusJSON(403, gin.H{"error": "PRIVATE_POLICY_DENIED"})
				return
			}
			mode := m.MCPMode()
			if mode != "" && (!m.TrustedAgentRequest(c.Request) || mode == privateaccess.Off || !transport && mode != privateaccess.Controlled) {
				c.AbortWithStatusJSON(403, gin.H{"error": "PRIVATE_POLICY_DENIED"})
				return
			}
		}
		c.Next()
	}
}

func registerPrivateAccess(g *gin.RouterGroup, s *Services) {
	m := s.PrivateAccess
	group := g.Group("/private-access")
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if !jarHumanSession(c) || !middleware.IsPlatformAdmin(c) || currentUserID(c) == 0 {
			c.AbortWithStatusJSON(403, gin.H{"error": "FORBIDDEN"})
			return
		}
		c.Next()
	})
	group.GET("", func(c *gin.Context) { c.JSON(200, m.Status(c.Request.Context(), currentUserID(c))) })
	group.GET("/destinations", func(c *gin.Context) {
		type view struct {
			Kind    string `json:"kind"`
			ID      uint   `json:"id"`
			Enabled bool   `json:"enabled"`
			Local   bool   `json:"local"`
			Blocked bool   `json:"blocked"`
		}
		rows := []view{}
		add := func(kind string, id uint, enabled bool, raw string) {
			local := false
			if u, e := url.Parse(raw); e == nil {
				ip, e := netip.ParseAddr(u.Hostname())
				local = e == nil && ip.Unmap().IsLoopback()
			}
			rows = append(rows, view{kind, id, enabled, local, !enabled || m.BlockEgress() || m.LocalOnly() && !local})
		}
		if s.Assistant != nil {
			items, e := s.Assistant.ListProviders()
			if e != nil {
				c.AbortWithStatus(503)
				return
			}
			for _, p := range items {
				add("model", p.ID, p.Enabled, p.BaseURL)
			}
		}
		if s.AssistantMCP != nil {
			items, e := s.AssistantMCP.ListConnections()
			if e != nil {
				c.AbortWithStatus(503)
				return
			}
			for _, p := range items {
				add("mcp", p.ID, p.Enabled, p.Endpoint)
			}
		}
		c.JSON(200, rows)
	})
	group.GET("/tools", func(c *gin.Context) { c.JSON(200, mcp.PolicyCatalog(m, s.DevMode)) })
	group.GET("/tools/:token/:id", func(c *gin.Context) {
		token, a := strconv.ParseUint(c.Param("token"), 10, 32)
		id, b := strconv.ParseUint(c.Param("id"), 10, 32)
		if a != nil || b != nil || token == 0 || id == 0 || s.AgentToken == nil {
			c.AbortWithStatus(400)
			return
		}
		p, e := s.AgentToken.PrincipalByID(uint(token))
		if e != nil {
			c.AbortWithStatus(404)
			return
		}
		rows := mcp.InstanceCatalog(mcp.ToolDeps{PrivateAccess: m, Agent: s.AgentToken}, p, uint(id), s.DevMode)
		c.JSON(200, rows)
	})
	group.GET("/root", func(c *gin.Context) {
		body, e := m.Root()
		if e != nil {
			c.AbortWithStatus(404)
			return
		}
		c.Header("Content-Disposition", `attachment; filename="jm-root.crt"`)
		c.Data(http.StatusOK, "application/x-pem-file", body)
	})
	group.POST("/:action", func(c *gin.Context) {
		var in struct {
			Revision *uint64                   `json:"revision"`
			Profile  privateaccess.Profile     `json:"profile"`
			Policy   *privateaccess.DataPolicy `json:"policy"`
			Mode     string                    `json:"mode"`
		}
		if !decodeWorkspaceJSON(c, &in) || in.Revision == nil {
			c.AbortWithStatusJSON(400, gin.H{"error": "INVALID_REQUEST"})
			return
		}
		actor, action := currentUserID(c), c.Param("action")
		ctx := c.Request.Context()
		var e error
		switch action {
		case "access", "disable-https":
			e = m.SetAccess(c.Request, actor, *in.Revision, action, in.Profile)
		case "policy":
			if in.Policy == nil {
				e = privateaccess.ErrInvalid
			} else {
				allowed := map[string]bool{}
				for _, d := range mcp.PolicyCatalog(nil, true) {
					allowed[d.Name] = true
				}
				for _, name := range in.Policy.BlockedTools {
					if !allowed[name] {
						e = privateaccess.ErrInvalid
						break
					}
				}
				if e == nil {
					e = m.UpdatePolicy(c.Request, actor, *in.Revision, in.Profile.Domain, *in.Policy)
				}
			}
		case "sources":
			e = m.UpdateSources(c.Request, actor, *in.Revision, in.Profile)
		case "stage":
			e = m.Stage(actor, *in.Revision, in.Profile)
		case "confirm", "cancel", "mode", "renew":
			e = m.Change(ctx, actor, *in.Revision, action, in.Mode)
		default:
			c.AbortWithStatus(404)
			return
		}
		if s.Audit != nil {
			s.Audit.RecordResultSafe(actor, "access."+action, "private_access", strconv.FormatUint(*in.Revision, 10), "{}", c.ClientIP(), e == nil, "")
		}
		if e != nil {
			status := 409
			if errors.Is(e, privateaccess.ErrInvalid) {
				status = 400
			}
			c.AbortWithStatusJSON(status, gin.H{"error": e.Error()})
			return
		}
		c.JSON(200, m.Status(ctx, actor))
	})
}
