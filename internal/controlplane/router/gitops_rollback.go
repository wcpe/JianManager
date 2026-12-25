package router

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func registerGitOpsRollback(protected *gin.RouterGroup, svc *gitops.RollbackService, authz *service.AuthzService, audit *service.AuditService) {
	read := protected.Group("/gitops", middleware.RequirePerm("release.rollback"))
	read.GET("/rollback-candidates", func(c *gin.Context) {
		if !rollbackQueryClean(c, "environment", "instanceId", "page", "pageSize") {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		page, pageSize, ok := rollbackPage(c)
		if !ok {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		var instanceID uint
		if raw := c.Query("instanceId"); raw != "" {
			n, err := strconv.ParseUint(raw, 10, 32)
			if err != nil || n == 0 {
				rollbackError(c, gitops.ErrInvalidRequest)
				return
			}
			instanceID = uint(n)
			if !canAccessInstance(c, authz, instanceID) {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
				return
			}
		}
		items, total, err := svc.Candidates(c.Request.Context(), currentUserID(c), c.Query("environment"), instanceID, page, pageSize)
		if err != nil {
			rollbackError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
	})
	read.POST("/rollbacks", func(c *gin.Context) {
		if getAccess(c) == nil || !getAccess(c).Can("workspace.write") {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
			return
		}
		var in gitops.RollbackCreateRequest
		if !decodeRollbackJSON(c, &in) {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		allowed := func(id uint) bool { return canAccessInstance(c, authz, id) }
		out, reused, err := svc.Create(c.Request.Context(), currentUserID(c), in, allowed)
		if err != nil {
			rollbackError(c, err)
			return
		}
		if audit != nil {
			audit.RecordResultSafe(currentUserID(c), "gitops.rollback.create", "rollback_order", strconv.FormatUint(uint64(out.ID), 10), "{}", c.ClientIP(), true, "")
		}
		status := http.StatusAccepted
		if reused {
			status = http.StatusOK
		}
		c.JSON(status, out)
	})
	read.GET("/rollbacks", func(c *gin.Context) {
		if !rollbackQueryClean(c, "state", "environment", "page", "pageSize") {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		page, pageSize, ok := rollbackPage(c)
		if !ok {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		items, total, err := svc.List(c.Request.Context(), currentUserID(c), c.Query("state"), c.Query("environment"), page, pageSize)
		if err != nil {
			rollbackError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
	})
	read.GET("/rollbacks/:id", func(c *gin.Context) {
		id, ok := rollbackID(c)
		if !ok {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		out, err := svc.Get(c.Request.Context(), currentUserID(c), id)
		if err != nil {
			rollbackError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	read.POST("/rollbacks/:id/approve", func(c *gin.Context) {
		id, ok := rollbackID(c)
		if !ok {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		var in struct {
			Revision uint64 `json:"revision"`
			Comment  string `json:"comment"`
		}
		if !decodeRollbackJSON(c, &in) {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		out, err := svc.Approve(c.Request.Context(), currentUserID(c), id, in.Revision, in.Comment)
		if err != nil {
			rollbackError(c, err)
			return
		}
		if audit != nil {
			audit.RecordResultSafe(currentUserID(c), "gitops.rollback.approve", "rollback_order", strconv.FormatUint(uint64(id), 10), "{}", c.ClientIP(), true, "")
		}
		c.JSON(http.StatusOK, out)
	})
	read.POST("/rollbacks/:id/cancel", func(c *gin.Context) {
		id, ok := rollbackID(c)
		if !ok {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if !decodeRollbackJSON(c, &in) {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		out, err := svc.Cancel(c.Request.Context(), currentUserID(c), id, in.Reason)
		if err != nil {
			rollbackError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	read.GET("/rollbacks/:id/targets", func(c *gin.Context) {
		if !rollbackQueryClean(c, "page", "pageSize", "state") {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		page, pageSize, ok := rollbackPage(c)
		if !ok {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		id, ok := rollbackID(c)
		if !ok {
			rollbackError(c, gitops.ErrInvalidRequest)
			return
		}
		rows, total, err := svc.Targets(c.Request.Context(), currentUserID(c), id, c.Query("state"), page, pageSize)
		if err != nil {
			rollbackError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
	})
}

func rollbackID(c *gin.Context) (uint, bool) {
	n, err := strconv.ParseUint(c.Param("id"), 10, 32)
	return uint(n), err == nil && n > 0 && strconv.FormatUint(n, 10) == c.Param("id")
}
func rollbackPage(c *gin.Context) (int, int, bool) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 {
		return 0, 0, false
	}
	size, err := strconv.Atoi(c.DefaultQuery("pageSize", "50"))
	return page, size, err == nil && size > 0 && size <= 100
}
func rollbackQueryClean(c *gin.Context, allowed ...string) bool {
	for key, vals := range c.Request.URL.Query() {
		found := false
		for _, a := range allowed {
			if key == a {
				found = true
				break
			}
		}
		if !found || len(vals) != 1 {
			return false
		}
	}
	return true
}
func decodeRollbackJSON(c *gin.Context, dst any) bool {
	if c.ContentType() != "application/json" || c.Request.URL.RawQuery != "" || c.Request.Body == nil {
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil {
		return false
	}
	return dec.Decode(new(any)) == io.EOF
}
func rollbackError(c *gin.Context, err error) {
	code := gitops.ErrorCode(err)
	status := http.StatusBadGateway
	switch code {
	case gitops.ErrInvalidRequest:
		status = http.StatusBadRequest
	case gitops.ErrNotFound:
		status = http.StatusNotFound
	case gitops.ErrRollbackConflict, gitops.ErrApprovalStale, gitops.ErrTargetDrifted, gitops.ErrIdempotencyConflict:
		status = http.StatusConflict
	case gitops.ErrTargetVersionUnavailable, gitops.ErrArtifactUnavailable, gitops.ErrRollbackPathForbidden:
		status = http.StatusUnprocessableEntity
	}
	c.JSON(status, gin.H{"error": code})
}
