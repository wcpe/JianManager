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

func registerGitOpsManifest(protected *gin.RouterGroup, svc *gitops.ManifestService, authz *service.AuthzService, audit *service.AuditService) {
	read := protected.Group("/gitops", manifestAudit(audit), middleware.RequirePerm("release.read"))
	write := read.Group("", middleware.RequirePerm("release.write"))
	read.GET("/manifests", func(c *gin.Context) {
		if !manifestQueryClean(c, "environment", "state", "page", "pageSize") {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		page := workspaceQueryInt(c, "page", 1)
		pageSize := workspaceQueryInt(c, "pageSize", 50)
		check := manifestTargetCheck(c, authz)
		items, total, err := svc.List(gitops.WithManifestTargetAccess(c.Request.Context(), check), currentUserID(c), c.Query("environment"), c.Query("state"), page, pageSize)
		if err != nil {
			manifestError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
	})
	read.GET("/manifests/:id", func(c *gin.Context) {
		id, ok := manifestID(c)
		if !ok {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		out, err := svc.GetVisible(gitops.WithManifestTargetAccess(c.Request.Context(), manifestTargetCheck(c, authz)), currentUserID(c), id)
		if err != nil {
			manifestError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	read.GET("/manifests/:id/items", func(c *gin.Context) {
		if !manifestQueryClean(c, "kind", "path") {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		id, ok := manifestID(c)
		if !ok {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		ctx := gitops.WithManifestTargetAccess(c.Request.Context(), manifestTargetCheck(c, authz))
		if _, err := svc.GetVisible(ctx, currentUserID(c), id); err != nil {
			manifestError(c, err)
			return
		}
		items, total, err := svc.ItemsVisible(ctx, currentUserID(c), id, c.Query("kind"), c.Query("path"))
		if err != nil {
			manifestError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
	})
	write.POST("/manifests", func(c *gin.Context) {
		var in gitops.ManifestCreateRequest
		if !decodeManifestJSON(c, &in) {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		if authz == nil || getAccess(c) == nil || !getAccess(c).Can("instance.read") {
			manifestError(c, gitops.ErrTargetUnsupported)
			return
		}
		check := func(id uint) bool { return canAccessInstance(c, authz, id) }
		for _, id := range in.TargetIDs {
			if !check(id) {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
				return
			}
		}
		result, err := svc.Create(gitops.WithManifestTargetAccess(c.Request.Context(), check), currentUserID(c), in)
		if err != nil {
			manifestError(c, err)
			return
		}
		c.Set(manifestAuditTarget, strconv.FormatUint(uint64(result.Manifest.ID), 10))
		status := http.StatusCreated
		if result.Reused {
			status = http.StatusOK
		}
		c.JSON(status, result.Manifest)
	})
	read.POST("/manifests/:id/verify", func(c *gin.Context) {
		id, ok := manifestID(c)
		if !ok {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		check := func(target uint) bool {
			return authz != nil && getAccess(c) != nil && getAccess(c).Can("instance.read") && canAccessInstance(c, authz, target)
		}
		out, err := svc.Verify(gitops.WithManifestTargetAccess(c.Request.Context(), check), currentUserID(c), id)
		if err != nil {
			manifestError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	write.POST("/manifests/:id/supersede", func(c *gin.Context) {
		id, ok := manifestID(c)
		if !ok {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if !decodeManifestJSON(c, &in) {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		out, err := svc.Supersede(gitops.WithManifestTargetAccess(c.Request.Context(), manifestTargetCheck(c, authz)), currentUserID(c), id, in.Reason)
		if err != nil {
			manifestError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
}

const (
	manifestAuditTarget = "gitopsManifestTarget"
	manifestAuditError  = "gitopsManifestError"
)

func manifestAudit(audit *service.AuditService) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
		if audit == nil || c.Request.Method != http.MethodPost {
			return
		}
		action, targetType := "", "release_manifest"
		switch c.FullPath() {
		case "/api/v1/gitops/topology/locks":
			action, targetType = "gitops.topology.lock", "release_artifact_lock"
		case "/api/v1/gitops/manifests/:id/topology/preview":
			action = "gitops.topology.preview"
		case "/api/v1/gitops/manifests/:id/topology/apply":
			action = "gitops.topology.apply.request"
		case "/api/v1/gitops/manifests/:id/topology/rollback":
			action = "gitops.topology.rollback.request"
		case "/api/v1/gitops/manifests":
			action = "gitops.manifest.create"
		case "/api/v1/gitops/manifests/:id/verify":
			action = "gitops.manifest.verify"
		case "/api/v1/gitops/manifests/:id/supersede":
			action = "gitops.manifest.supersede"
		default:
			return
		}
		target := c.GetString(manifestAuditTarget)
		if target == "" {
			target = c.Param("id")
		}
		status := c.Writer.Status()
		code := c.GetString(manifestAuditError)
		if status == http.StatusForbidden {
			code = "FORBIDDEN"
		}
		audit.RecordResultSafe(currentUserID(c), action, targetType, target, marshalAuditDetail(gin.H{"status": status}), c.ClientIP(), status < 400, code)
	}
}

func manifestTargetCheck(c *gin.Context, authz *service.AuthzService) func(uint) bool {
	return func(target uint) bool {
		return authz != nil && getAccess(c) != nil && getAccess(c).Can("instance.read") && canAccessInstance(c, authz, target)
	}
}

func manifestID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	return uint(id), err == nil && id > 0 && strconv.FormatUint(id, 10) == c.Param("id")
}

func decodeManifestJSON(c *gin.Context, dst any) bool {
	if c.ContentType() != "application/json" || c.Request.Body == nil || c.Request.URL.RawQuery != "" {
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil {
		return false
	}
	return dec.Decode(new(any)) == io.EOF
}

func manifestQueryClean(c *gin.Context, allowed ...string) bool {
	for key, vals := range c.Request.URL.Query() {
		ok := false
		for _, item := range allowed {
			if key == item {
				ok = true
				break
			}
		}
		if !ok || len(vals) != 1 {
			return false
		}
	}
	return true
}

func manifestError(c *gin.Context, err error) {
	code := gitops.ErrorCode(err)
	c.Set(manifestAuditError, string(code))
	status := http.StatusBadGateway
	switch code {
	case gitops.ErrInvalidRequest:
		status = http.StatusBadRequest
	case gitops.ErrNotFound:
		status = http.StatusNotFound
	case gitops.ErrInputChanged, gitops.ErrManifestImmutable:
		status = http.StatusConflict
	case gitops.ErrMissingArtifactDigest, gitops.ErrSecretUnavailable, gitops.ErrTargetUnsupported, gitops.ErrTopologyInvalid, gitops.ErrTopologyMissing:
		status = http.StatusUnprocessableEntity
	case gitops.ErrSourceUnavailable:
		status = http.StatusBadGateway
	}
	c.JSON(status, gin.H{"error": code})
}
