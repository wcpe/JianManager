package router

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

func registerTopologyRelease(protected *gin.RouterGroup, svc *service.TopologyReleaseService, audit *service.AuditService) {
	human := func(c *gin.Context) {
		if middleware.GetAgentPrincipal(c) != nil || middleware.GetUserTokenPrincipal(c) != nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "TOPOLOGY_FORBIDDEN"})
			return
		}
		c.Next()
	}
	protected.GET("/gitops/topology/approvals/:id/preview", manifestAudit(audit), human, middleware.RequirePerm("approval.decide"), func(c *gin.Context) {
		id, ok := manifestID(c)
		if !ok || c.Request.URL.RawQuery != "" {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		out, err := svc.Review(c.Request.Context(), currentUserID(c), id)
		if err != nil {
			topologyError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	g := protected.Group("/gitops/manifests/:id/topology", manifestAudit(audit), human, middleware.RequirePerm("release.read"), middleware.RequirePerm("release.write"))
	g.Use(func(c *gin.Context) {
		if !middleware.IsPlatformAdmin(c) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "TOPOLOGY_FORBIDDEN"})
			return
		}
		c.Next()
	})
	g.POST("/preview", func(c *gin.Context) {
		id, ok := manifestID(c)
		var req struct {
			Operation string `json:"operation"`
		}
		if !ok || !decodeManifestJSON(c, &req) {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		out, err := svc.Preview(c.Request.Context(), currentUserID(c), id, req.Operation)
		if err != nil {
			topologyError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	for _, operation := range []string{"apply", "rollback"} {
		g.POST("/"+operation, func(c *gin.Context) {
			id, ok := manifestID(c)
			var req struct {
				PlanDigest string `json:"planDigest"`
				Reason     string `json:"reason"`
			}
			if !ok || !decodeManifestJSON(c, &req) {
				manifestError(c, gitops.ErrInvalidRequest)
				return
			}
			ticket, created, err := svc.Submit(c.Request.Context(), currentUserID(c), id, operation, req.PlanDigest, req.Reason)
			if err != nil {
				topologyError(c, err)
				return
			}
			c.JSON(http.StatusAccepted, gin.H{"approvalId": ticket.ID, "status": ticket.Status, "created": created})
		})
	}
}

func registerTopologyLock(protected *gin.RouterGroup, svc *service.TopologyReleaseService, manifests *gitops.ManifestService, authz *service.AuthzService, audit *service.AuditService) {
	protected.POST("/gitops/topology/locks", manifestAudit(audit), middleware.RequirePerm("release.read"), middleware.RequirePerm("release.write"), func(c *gin.Context) {
		if middleware.GetAgentPrincipal(c) != nil || middleware.GetUserTokenPrincipal(c) != nil || !middleware.IsPlatformAdmin(c) || currentUserID(c) == 0 {
			topologyError(c, service.ErrTopologyForbidden)
			return
		}
		var in gitops.TopologyLockRequest
		if !decodeManifestJSON(c, &in) {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		if !svc.AllowsNamespace(in.Environment) {
			topologyError(c, service.ErrTopologyForbidden)
			return
		}
		ctx := gitops.WithManifestTargetAccess(c.Request.Context(), manifestTargetCheck(c, authz))
		id, err := manifests.CreateTopologyLock(ctx, in)
		if err != nil {
			topologyError(c, err)
			return
		}
		c.Set(manifestAuditTarget, id)
		c.JSON(http.StatusOK, gin.H{"artifactLockId": id})
	})
}

func topologyError(c *gin.Context, err error) {
	status, code := http.StatusConflict, "TOPOLOGY_DRIFT"
	switch {
	case errors.Is(err, service.ErrTestLeaseBusy), errors.Is(err, service.ErrTestLeaseRequired), errors.Is(err, service.ErrTestLeaseReconcile):
		code = service.TestLeaseMessage(err)
	case errors.Is(err, service.ErrTopologyForbidden):
		status, code = http.StatusForbidden, "TOPOLOGY_FORBIDDEN"
	case errors.Is(err, service.ErrTopologyHistory):
		code = "TOPOLOGY_HISTORY_MISSING"
	case errors.Is(err, topology.ErrUnavailable):
		status, code = http.StatusServiceUnavailable, "BEACON_UNAVAILABLE"
	case errors.Is(err, topology.ErrRejected):
		status, code = http.StatusBadGateway, "BEACON_REJECTED"
	case errors.Is(err, topology.ErrDrift):
	default:
		manifestError(c, err)
		return
	}
	c.Set(manifestAuditError, code)
	c.JSON(status, gin.H{"error": code})
}
