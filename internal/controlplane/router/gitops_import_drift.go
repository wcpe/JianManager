package router

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

type importHandler struct {
	svc    *gitops.ImportDriftService
	authz  *service.AuthzService
	groups *service.InstanceGroupService
}

func registerGitOpsImportDrift(protected *gin.RouterGroup, svc *gitops.ImportDriftService, authz *service.AuthzService, groups *service.InstanceGroupService, audit *service.AuditService) {
	h := importHandler{svc: svc, authz: authz, groups: groups}
	// 读权限是共同前提；子组只叠加权限，不能改成任一节点满足即可。
	read := protected.Group("/gitops", importAudit(audit), middleware.RequirePerm("workspace.read"))
	write := read.Group("", middleware.RequirePerm("workspace.write"))
	collect := read.Group("", middleware.RequirePerm("instance.read"))
	read.POST("/imports/preview", h.preview)
	read.GET("/imports/:id", h.getPreview)
	write.POST("/imports/:id/confirm", h.confirm)
	read.GET("/conflicts", h.conflicts)
	write.POST("/conflicts/:id/resolve", h.resolve)
	collect.GET("/collection-allowlists/:instanceId", h.allowlist)
	collect.POST("/collections", h.collect)
	collect.POST("/plugins/impact", h.pluginImpact)
	collect.GET("/collections/:id", h.history)
	collect.GET("/drift", h.drift)
	collect.POST("/drift/:instanceId/sample", h.sample)
	managed := read.Group("", middleware.RequirePerm("instance.read"))
	managed.POST("/managed-files/:instanceId/adopt-plugins", middleware.RequirePerm("workspace.write"), middleware.RequirePerm("instance.write"), h.adoptPlugins)
	managed.POST("/managed-files/:instanceId/adopt", middleware.RequirePerm("workspace.write"), middleware.RequirePerm("instance.write"), h.adoptManagedFile)
	managed.POST("/managed-files/:instanceId/release", middleware.RequirePerm("workspace.write"), middleware.RequirePerm("instance.write"), h.releaseManagedFile)
	managed.GET("/managed-files/:instanceId", h.listManagedFiles)
}

func (h importHandler) instanceAccess(c *gin.Context) func(uint) bool {
	return func(id uint) bool {
		return id != 0 && h.authz != nil && getAccess(c).Can("instance.read") && canAccessInstance(c, h.authz, id)
	}
}

// 实例或组织分组可能由旧层和历史批次间接引用，必须由服务在解析每个来源时复核。
func (h importHandler) importContext(c *gin.Context) context.Context {
	ctx := gitops.WithImportInstanceAccess(c.Request.Context(), h.instanceAccess(c))
	guard := newConfigScopeGuard(c, h.authz).withGroups(h.groups)
	return gitops.WithImportGroupAccess(ctx, func(groupID uint) bool {
		access := getAccess(c)
		if groupID == 0 || !access.Can("instance.read") {
			return false
		}
		// 带资源范围的管理员令牌也必须与组织分组成员求交集。
		if access.IsPlatformAdmin && access.TokenScopedInstanceIDs == nil && access.TokenScopedNodeIDs == nil {
			return true
		}
		return guard.groupHasVisibleMember(groupID)
	})
}

func (h importHandler) preview(c *gin.Context) {
	var in gitops.ImportPreviewRequest
	fields := map[string]any{
		"sourceType": &in.SourceType, "sourceId": &in.SourceID, "revision": &in.Revision,
		"environment": &in.Environment, "type": &in.Type,
		"legacyVersionIds": &in.LegacyVersionIDs, "collectionId": &in.CollectionID, "instanceId": &in.InstanceID,
	}
	if !decodeImportJSON(c, fields) || in.SourceID == 0 || in.SourceID > math.MaxUint32 || strings.TrimSpace(in.Revision) == "" ||
		!validImportEnvironment(in.Environment) || !validImportIDs(in.LegacyVersionIDs) ||
		(fields["instanceId"] == nil && (in.InstanceID == 0 || in.InstanceID > math.MaxUint32)) ||
		(fields["collectionId"] == nil && !validCollectionID(in.CollectionID)) {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	usesInstances := in.InstanceID != 0 || in.CollectionID != "" || in.SourceType == gitops.ImportSourceLegacy || len(in.LegacyVersionIDs) > 0
	if usesInstances && !getAccess(c).Can("instance.read") {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		return
	}
	if in.InstanceID != 0 && !h.checkTargets(c, []uint{in.InstanceID}) {
		return
	}
	out, err := h.svc.PreviewImport(h.importContext(c), currentUserID(c), in)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.Set(importAuditTarget, strconv.FormatUint(uint64(out.ID), 10))
	c.JSON(http.StatusOK, out)
}

func (h importHandler) getPreview(c *gin.Context) {
	id, ok := importUint(c.Param("id"))
	if _, clean := importQuery(c); !ok || !clean {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	out, err := h.svc.GetPreview(h.importContext(c), currentUserID(c), id)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h importHandler) confirm(c *gin.Context) {
	id, ok := importUint(c.Param("id"))
	var revision uint64
	var raw []json.RawMessage
	if !ok || !decodeImportJSON(c, map[string]any{"revision": &revision, "entries": &raw}) || revision == 0 {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	entries, ok := importSelections(raw)
	if !ok {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	c.Set(importAuditTarget, c.Param("id"))
	out, err := h.svc.Confirm(h.importContext(c), currentUserID(c), id, revision, entries)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h importHandler) conflicts(c *gin.Context) {
	q, clean := importQuery(c, "batchId", "state")
	batchID, ok := importUint(q.Get("batchId"))
	state := q.Get("state")
	if !clean || !ok || (state != "" && state != gitops.ConflictStateOpen && state != gitops.ConflictStateResolved) {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	items, total, err := h.svc.ListConflicts(h.importContext(c), currentUserID(c), batchID, state)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
}

func (h importHandler) resolve(c *gin.Context) {
	id, ok := importUint(c.Param("id"))
	var revision uint64
	var decision, content string
	fields := map[string]any{"revision": &revision, "decision": &decision, "content": &content}
	if !ok || !decodeImportJSON(c, fields) || revision == 0 || (fields["content"] == nil) != (decision == "manual") {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	switch decision {
	case "git", "legacy", "instance", "target", "manual":
	default:
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	c.Set(importAuditTarget, c.Param("id"))
	out, err := h.svc.ResolveConflict(h.importContext(c), currentUserID(c), id, revision, decision, content)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h importHandler) checkTargets(c *gin.Context, ids []uint) bool {
	if err := h.svc.CheckImportTargets(c.Request.Context(), ids, h.instanceAccess(c)); err != nil {
		gitopsImportError(c, err)
		return false
	}
	return true
}

func (h importHandler) instanceParam(c *gin.Context) (uint, bool) {
	id, ok := importUint(c.Param("instanceId"))
	if _, clean := importQuery(c); !ok || !clean {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return 0, false
	}
	return id, h.checkTargets(c, []uint{id})
}

func (h importHandler) managedBodyInstanceParam(c *gin.Context) (uint, bool) {
	id, ok := importUint(c.Param("instanceId"))
	if !ok || c.Request.URL.RawQuery != "" {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return 0, false
	}
	return id, h.checkTargets(c, []uint{id})
}

func (h importHandler) allowlist(c *gin.Context) {
	if id, ok := h.instanceParam(c); ok {
		c.JSON(http.StatusOK, h.svc.Allowlist(c.Request.Context(), id))
	}
}

func (h importHandler) collect(c *gin.Context) {
	var ids []uint
	var revision uint64
	if !decodeImportJSON(c, map[string]any{"instanceIds": &ids, "allowlistRevision": &revision}) || revision == 0 || len(ids) == 0 || !validImportIDs(ids) {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	if !h.checkTargets(c, ids) {
		return
	}
	out, err := h.svc.Collection(c.Request.Context(), currentUserID(c), ids, revision)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.Set(importAuditTarget, out.ID)
	c.JSON(http.StatusCreated, gin.H{"collectionId": out.ID, "state": out.State})
}

func (h importHandler) history(c *gin.Context) {
	id := c.Param("id")
	if _, clean := importQuery(c); !clean || !validCollectionID(id) {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	out, err := h.svc.GetCollectionScoped(c.Request.Context(), currentUserID(c), id, h.instanceAccess(c))
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	out.TaskID = ""
	c.JSON(http.StatusOK, out)
}

func (h importHandler) drift(c *gin.Context) {
	q, ok := importQuery(c, "instanceId", "state", "environment", "cursor")
	state := q.Get("state")
	if !ok || !validImportEnvironment(q.Get("environment")) || (state != "" && state != gitops.DriftStateChecked && state != gitops.DriftStateEquivalent && state != gitops.DriftStateUnknown && state != gitops.DriftStateMismatch) {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	var instanceID uint
	var scope []uint
	if q.Has("instanceId") {
		instanceID, ok = importUint(q.Get("instanceId"))
		if !ok {
			gitopsImportError(c, gitops.ErrInvalidRequest)
			return
		}
		if !h.checkTargets(c, []uint{instanceID}) {
			return
		}
		scope = []uint{instanceID}
	} else {
		ids, scoped, err := newConfigScopeGuard(c, h.authz).accessible()
		if err != nil {
			gitopsImportError(c, err)
			return
		}
		if scoped {
			// 只有明确的不限范围才传 nil，权限收窄到空集时返回空页。
			scope = ids
			if scope == nil {
				scope = []uint{}
			}
		}
	}
	items, next, err := h.svc.ListDriftScoped(c.Request.Context(), currentUserID(c), instanceID, state, q.Get("environment"), q.Get("cursor"), scope)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	var cursor *string
	if next != "" {
		cursor = &next
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "nextCursor": cursor})
}

func (h importHandler) sample(c *gin.Context) {
	id, ok := h.instanceParam(c)
	if !ok {
		return
	}
	c.Set(importAuditTarget, c.Param("instanceId"))
	if _, err := h.svc.SampleDrift(c.Request.Context(), currentUserID(c), id); err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"instanceId": id})
}

func (h importHandler) listManagedFiles(c *gin.Context) {
	id, ok := h.instanceParam(c)
	if !ok {
		return
	}
	items, err := h.svc.ListManagedFiles(h.importContext(c), id)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (h importHandler) adoptManagedFile(c *gin.Context) {
	id, ok := h.managedBodyInstanceParam(c)
	if !ok {
		return
	}
	var in struct {
		BatchID      uint   `json:"batchId"`
		EntryID      uint   `json:"entryId"`
		SourceCommit string `json:"sourceCommit"`
	}
	var old gitops.ManagedFileBaseline
	fields := map[string]any{"batchId": &in.BatchID, "entryId": &in.EntryID, "sourceCommit": &in.SourceCommit,
		"previousId": &old.ID, "previousEntryId": &old.EntryID, "previousCommit": &old.Commit, "previousHash": &old.Hash}
	if !decodeImportJSON(c, fields) || in.BatchID == 0 || in.EntryID == 0 || in.SourceCommit == "" || len(fields) != 0 && len(fields) != 4 {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	c.Set(importAuditTarget, c.Param("instanceId"))
	var out gitops.ManagedFileResponse
	var err error
	if len(fields) == 0 {
		c.Set("managedRefresh", true)
		out, err = h.svc.RefreshManagedFile(h.importContext(c), currentUserID(c), id, in.BatchID, in.EntryID, in.SourceCommit, old)
	} else {
		out, err = h.svc.AdoptManagedFile(h.importContext(c), currentUserID(c), id, in.BatchID, in.EntryID, in.SourceCommit)
	}
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h importHandler) releaseManagedFile(c *gin.Context) {
	id, ok := h.managedBodyInstanceParam(c)
	if !ok {
		return
	}
	var in struct {
		ID uint `json:"id"`
	}
	if !decodeImportJSON(c, map[string]any{"id": &in.ID}) || in.ID == 0 {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	c.Set(importAuditTarget, c.Param("instanceId"))
	out, err := h.svc.ReleaseManagedFile(h.importContext(c), id, in.ID)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

const (
	importAuditTarget = "gitopsImportTarget"
	importAuditError  = "gitopsImportError"
)

// GitOps 路由不经过通用正文审计。这里只记固定动作、校验过的目标标识和结果。
func importAudit(audit *service.AuditService) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
		if audit == nil || c.Request.Method != http.MethodPost {
			return
		}
		var action, target string
		switch c.FullPath() {
		case "/api/v1/gitops/imports/preview":
			action, target = "gitops.import.preview", "gitops_import"
		case "/api/v1/gitops/imports/:id/confirm":
			action, target = "gitops.import.confirm", "gitops_import"
		case "/api/v1/gitops/conflicts/:id/resolve":
			action, target = "gitops.conflict.resolve", "gitops_conflict"
		case "/api/v1/gitops/collections":
			action, target = "gitops.collection.create", "gitops_collection"
		case "/api/v1/gitops/drift/:instanceId/sample":
			action, target = "gitops.drift.sample", "instance"
		case "/api/v1/gitops/plugins/impact":
			action, target = "gitops.plugins.impact", "gitops_import"
		case "/api/v1/gitops/managed-files/:instanceId/adopt-plugins":
			action, target = "gitops.plugins.adopt", "instance"
		case "/api/v1/gitops/managed-files/:instanceId/adopt":
			action, target = "gitops.managed_file.adopt", "instance"
			if c.GetBool("managedRefresh") {
				action = "gitops.managed_file.refresh"
			}
		case "/api/v1/gitops/managed-files/:instanceId/release":
			action, target = "gitops.managed_file.release", "instance"
		default:
			return
		}
		status := c.Writer.Status()
		code := c.GetString(importAuditError)
		if status == http.StatusForbidden {
			code = "FORBIDDEN"
		}
		audit.RecordResultSafe(currentUserID(c), action, target, c.GetString(importAuditTarget), marshalAuditDetail(gin.H{"status": status}), c.ClientIP(), status < 400, code)
	}
}

func gitopsImportError(c *gin.Context, err error) {
	code := gitops.ErrorCode(err)
	c.Set(importAuditError, string(code))
	var status int
	switch code {
	case gitops.ErrInvalidPath:
		status = http.StatusBadRequest
	case gitops.ErrConflictUnresolved, gitops.ErrCollectionInProgress, gitops.ErrRevisionConflict, gitops.ErrWorkspaceBusy:
		status = http.StatusConflict
	case gitops.ErrPluginConflict, gitops.ErrPluginMissing, gitops.ErrTargetUnsupported, gitops.ErrAllowlistViolation, gitops.ErrSensitivePath, gitops.ErrInvalidReference, gitops.ErrTopologyInvalid:
		status = http.StatusUnprocessableEntity
	case gitops.ErrWorkerUnavailable:
		status = http.StatusBadGateway
	default:
		// 复用配置源的上游错误、请求、修订与大小限制映射。
		sourceError(c, err)
		return
	}
	c.JSON(status, gin.H{"error": code})
}

func (h importHandler) pluginImpact(c *gin.Context) {
	var env, revision string
	var ids []uint
	if !decodeImportJSON(c, map[string]any{"environment": &env, "revision": &revision, "instanceIds": &ids}) || env == "" || !validImportEnvironment(env) || len(ids) == 0 || len(ids) > 64 || !validImportIDs(ids) {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	if !h.checkTargets(c, ids) {
		return
	}
	items, err := h.svc.PluginImpact(h.importContext(c), currentUserID(c), env, revision, ids)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "revision": revision, "environment": env})
}
func (h importHandler) adoptPlugins(c *gin.Context) {
	id, ok := h.managedBodyInstanceParam(c)
	if !ok {
		return
	}
	var batchID uint
	var entryIDs []uint
	var sourceCommit string
	if !decodeImportJSON(c, map[string]any{"batchId": &batchID, "entryIds": &entryIDs, "sourceCommit": &sourceCommit}) || batchID == 0 || batchID > math.MaxUint32 || len(entryIDs) == 0 || !validImportIDs(entryIDs) {
		gitopsImportError(c, gitops.ErrInvalidRequest)
		return
	}
	c.Set(importAuditTarget, c.Param("instanceId"))
	out, err := h.svc.AdoptPluginFiles(h.importContext(c), currentUserID(c), id, batchID, entryIDs, sourceCommit)
	if err != nil {
		gitopsImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": out})
}
