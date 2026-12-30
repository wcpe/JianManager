package router

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func safeReleaseError(c *gin.Context, err error) {
	if errors.Is(err, service.ErrSafeReleaseBlocked) || errors.Is(err, service.ErrDeliveryManifestChanged) {
		c.JSON(http.StatusConflict, gin.H{"error": "SAFE_RELEASE_BLOCKED"})
		return
	}
	topologyError(c, err)
}

func safeReleaseTicket(c *gin.Context, t *model.ApprovalTicket, created bool, err error) {
	if err != nil {
		safeReleaseError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"approvalId": t.ID, "status": t.Status, "created": created})
}

// 只供人类管理员发起，复核及执行使用原审批中心。没有机器直执旁路。
func registerSafeRelease(protected *gin.RouterGroup, svc *service.SafeReleaseService, audit *service.AuditService) {
	g := protected.Group("/gitops/safe-releases", middleware.RequirePerm("release.read"), middleware.RequirePerm("release.write"),
		middleware.RequirePerm("instance.read"), middleware.RequirePerm("instance.operate"))
	g.Use(func(c *gin.Context) {
		if middleware.GetAgentPrincipal(c) != nil || middleware.GetUserTokenPrincipal(c) != nil || !middleware.IsPlatformAdmin(c) || currentUserID(c) == 0 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "TOPOLOGY_FORBIDDEN"})
			return
		}
		c.Next()
		if audit != nil && c.Request.Method == http.MethodPost {
			audit.RecordResultSafe(currentUserID(c), "gitops.safe_release", "safe_release", c.Param("id"), marshalAuditDetail(gin.H{"action": c.FullPath(), "status": c.Writer.Status()}), c.ClientIP(), c.Writer.Status() < 400, "")
		}
	})
	g.POST("/preview", func(c *gin.Context) {
		var req service.SafeReleaseInput
		if !decodeManifestJSON(c, &req) {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		out, err := svc.Preview(c.Request.Context(), currentUserID(c), req)
		if err != nil {
			safeReleaseError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	g.POST("", func(c *gin.Context) {
		var req struct {
			service.SafeReleaseInput
			PlanDigest string `json:"planDigest"`
			Reason     string `json:"reason"`
		}
		if !decodeManifestJSON(c, &req) {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		t, created, err := svc.Submit(c.Request.Context(), currentUserID(c), req.SafeReleaseInput, req.PlanDigest, req.Reason)
		safeReleaseTicket(c, t, created, err)
	})
	g.GET("/:id", func(c *gin.Context) {
		id, ok := manifestID(c)
		if !ok || c.Request.URL.RawQuery != "" {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		op, err := svc.Get(c.Request.Context(), currentUserID(c), id)
		if err != nil {
			safeReleaseError(c, err)
			return
		}
		c.JSON(http.StatusOK, op)
	})
	for _, cmd := range []string{"pause", "retry", "restore", "cancel"} {
		g.POST("/:id/"+cmd, func(c *gin.Context) {
			id, ok := manifestID(c)
			var req struct {
				Version uint64 `json:"version"`
				Reason  string `json:"reason"`
			}
			if !ok || !decodeManifestJSON(c, &req) || req.Version == 0 {
				manifestError(c, gitops.ErrInvalidRequest)
				return
			}
			if cmd == "pause" {
				if err := svc.Pause(c.Request.Context(), currentUserID(c), id, req.Version); err != nil {
					safeReleaseError(c, err)
					return
				}
				c.JSON(http.StatusAccepted, gin.H{"pauseRequested": true})
				return
			}
			t, created, err := svc.Continue(c.Request.Context(), currentUserID(c), id, req.Version, cmd, req.Reason)
			safeReleaseTicket(c, t, created, err)
		})
	}
}
