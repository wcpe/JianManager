package router

import (
	"bytes"
	"context"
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
	write.GET("/manifests/:id/jar-options", func(c *gin.Context) {
		id, ok := manifestID(c)
		if !ok {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		ctx := gitops.WithManifestTargetAccess(c.Request.Context(), func(id uint) bool { return canManageInstance(c, authz, id) })
		rows, err := svc.JarOptions(ctx, currentUserID(c), id)
		if err != nil {
			manifestError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": rows})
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
	write.POST("/artifact-locks", func(c *gin.Context) {
		if !canCreateArtifactLock(getAccess(c)) {
			manifestError(c, gitops.ErrForbidden)
			return
		}
		in, ok := decodeArtifactLock(c)
		if !ok {
			manifestError(c, gitops.ErrInvalidRequest)
			return
		}
		ctx := manifestValidationContext(c, authz, true)
		out, reused, err := svc.CreateArtifactLock(ctx, currentUserID(c), in)
		if err != nil {
			manifestError(c, err)
			return
		}
		c.Set(manifestAuditTarget, out.ID)
		status := http.StatusCreated
		if reused {
			status = http.StatusOK
		}
		c.JSON(status, out)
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
		result, err := svc.Create(manifestValidationContext(c, authz, true), currentUserID(c), in)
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
		out, err := svc.Verify(manifestValidationContext(c, authz, false), currentUserID(c), id)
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
		case "/api/v1/gitops/artifact-locks":
			action, targetType = "gitops.artifact_lock.create", "release_artifact_lock"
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

// 通用权限中间件对平台管理员直接放行，建锁还要求明确授予三个节点。
func canCreateArtifactLock(access *service.UserAccess) bool {
	if access == nil || !access.IsPlatformAdmin {
		return false
	}
	for _, node := range []string{"release.read", "release.write", "instance.read"} {
		if _, ok := access.Nodes[node]; !ok {
			return false
		}
	}
	return true
}

func decodeArtifactLock(c *gin.Context) (gitops.ArtifactLockRequest, bool) {
	var in gitops.ArtifactLockRequest
	if c.ContentType() != "application/json" || c.Request.Body == nil || c.Request.URL.RawQuery != "" {
		return in, false
	}
	var items []json.RawMessage
	body := http.MaxBytesReader(c.Writer, c.Request.Body, 60<<10)
	if !decodeImportObject(body, map[string]any{"entries": &items}) || len(items) == 0 || len(items) > 256 {
		return in, false
	}
	in.Entries = make([]gitops.ArtifactLockInput, len(items))
	for i, item := range items {
		entry := &in.Entries[i]
		fields := map[string]any{"targetId": &entry.TargetID, "versionId": &entry.VersionID}
		if !decodeImportObject(bytes.NewReader(item), fields) || len(fields) != 0 {
			return in, false
		}
	}
	return in, true
}

// 制品校验可能跨越角色调整或会话失效。入事务前只重载一次身份，随后各目标共享新组关系，
// 但仍受原请求的令牌能力和资源范围约束，不把更新后的身份写回请求上下文。
func manifestValidationContext(c *gin.Context, authz *service.AuthzService, write bool) context.Context {
	access := getAccess(c)
	actor := currentUserID(c)
	principal := middleware.GetUserTokenPrincipal(c)
	ctx := gitops.WithManifestTargetAccess(c.Request.Context(), func(target uint) bool {
		if authz == nil || !access.Can("instance.read") {
			return false
		}
		allowed, err := authz.CanAccessInstance(access, target)
		return err == nil && allowed
	})
	return gitops.WithArtifactLockRecheck(ctx, func() bool {
		if authz == nil || access == nil || actor == 0 || actor != access.UserID {
			return false
		}
		fresh, err := authz.LoadUserAccess(actor)
		if err != nil || fresh.AuthVersion != access.AuthVersion || fresh.Role != access.Role ||
			fresh.RoleKey != access.RoleKey || fresh.IsPlatformAdmin != access.IsPlatformAdmin {
			return false
		}
		middleware.NarrowAccessForUserToken(fresh, principal)
		fresh.TokenScopedNodeIDs = access.TokenScopedNodeIDs
		fresh.TokenScopedInstanceIDs = access.TokenScopedInstanceIDs
		if !fresh.Can("release.read") || !fresh.Can("instance.read") || (write && !fresh.Can("release.write")) {
			return false
		}
		access = fresh
		return true
	})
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
	case gitops.ErrSignature:
		status = http.StatusUnauthorized
	case gitops.ErrForbidden:
		status = http.StatusForbidden
	case gitops.ErrInternal:
		status = http.StatusInternalServerError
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
