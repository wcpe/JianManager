package router

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func registerGitOpsWorkspace(protected *gin.RouterGroup, svc *gitops.WorkspaceService, audit *service.AuditService, authz *service.AuthzService) {
	group := protected.Group("/gitops", workspaceAudit(audit), middleware.RequirePerm("workspace.read"))
	write := middleware.RequirePerm("workspace.write")
	push := middleware.RequirePerm("workspace.push")
	for _, action := range []string{"read", "create", "approve", "request-changes", "merge"} {
		group.POST("/workspaces/:id/review/"+action, write, push, func(c *gin.Context) {
			access := getAccess(c)
			if !jarHumanSession(c) || access == nil || (action == "approve" || action == "request-changes") && !access.Can("approval.decide") || action == "merge" && !middleware.IsPlatformAdmin(c) {
				workspaceError(c, gitops.ErrForbidden)
				return
			}
			var input gitops.ReviewInput
			if !decodeWorkspaceJSON(c, &input) {
				workspaceError(c, gitops.ErrInvalidRequest)
				return
			}
			out, err := svc.Review(c.Request.Context(), currentUserID(c), workspaceID(c), action, input)
			workspaceReply(c, http.StatusOK, out, err)
		})
	}
	group.POST("/workspaces", write, func(c *gin.Context) {
		var in struct {
			SourceID uint   `json:"sourceId"`
			Branch   string `json:"branch"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.CreateWorkspace(c.Request.Context(), currentUserID(c), in.SourceID, in.Branch)
		if err == nil {
			c.Set("workspaceCreatedID", ws.ID)
		}
		workspaceReply(c, http.StatusCreated, ws, err)
	})
	group.GET("/workspaces", func(c *gin.Context) {
		items, total, err := svc.ListWorkspaces(c.Request.Context(), currentUserID(c), workspaceQueryInt(c, "page", 1), workspaceQueryInt(c, "pageSize", 50), c.Query("state"))
		workspaceReply(c, http.StatusOK, gin.H{"items": items, "total": total}, err)
	})
	group.GET("/workspaces/:id", func(c *gin.Context) {
		ws, err := svc.GetWorkspace(c.Request.Context(), workspaceID(c), currentUserID(c))
		workspaceReply(c, http.StatusOK, ws, err)
	})
	group.GET("/workspaces/:id/branches", func(c *gin.Context) {
		page, err := svc.Branches(c.Request.Context(), workspaceID(c), currentUserID(c), workspaceQueryInt(c, "page", 1))
		workspaceReply(c, http.StatusOK, page, err)
	})
	group.POST("/workspaces/:id/branches", write, push, func(c *gin.Context) {
		var in struct {
			Branch string `json:"branch"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.CreateBranch(c.Request.Context(), workspaceID(c), currentUserID(c), in.Branch)
		workspaceReply(c, http.StatusCreated, ws, err)
	})
	group.POST("/workspaces/:id/checkout", write, func(c *gin.Context) {
		var in struct {
			Commit string `json:"commit"`
			Branch string `json:"branch"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.Checkout(c.Request.Context(), workspaceID(c), currentUserID(c), in.Branch, in.Commit)
		workspaceReply(c, http.StatusOK, ws, err)
	})
	group.GET("/workspaces/:id/history", func(c *gin.Context) {
		items, err := svc.History(c.Request.Context(), workspaceID(c), currentUserID(c), c.Query("commit"), workspaceQueryInt(c, "limit", 30))
		workspaceReply(c, http.StatusOK, gin.H{"items": items}, err)
	})
	group.GET("/workspaces/:id/diff", func(c *gin.Context) {
		summary, err := svc.Diff(c.Request.Context(), workspaceID(c), currentUserID(c), c.Query("base"), c.Query("target"), c.Query("path"))
		workspaceReply(c, http.StatusOK, summary, err)
	})
	group.GET("/workspaces/:id/files", func(c *gin.Context) {
		items, err := svc.Files(c.Request.Context(), workspaceID(c), currentUserID(c), c.Query("path"))
		workspaceReply(c, http.StatusOK, gin.H{"items": items, "nextCursor": nil}, err)
	})
	group.PUT("/workspaces/:id/files/*path", write, func(c *gin.Context) {
		var in struct {
			Path     string  `json:"path"`
			Content  *string `json:"content"`
			Revision *uint64 `json:"revision"`
		}
		name := strings.TrimPrefix(c.Param("path"), "/")
		if !decodeWorkspaceJSON(c, &in) || in.Content == nil || in.Revision == nil || (in.Path != "" && in.Path != name) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		file, err := svc.WriteFile(c.Request.Context(), workspaceID(c), currentUserID(c), name, *in.Content, *in.Revision)
		workspaceReply(c, http.StatusOK, file, err)
	})
	group.POST("/workspaces/:id/stage", write, workspaceStageHandler(svc, true))
	group.POST("/workspaces/:id/unstage", write, workspaceStageHandler(svc, false))
	group.POST("/workspaces/:id/discard", write, func(c *gin.Context) {
		var in struct {
			Paths   []string `json:"paths"`
			Confirm bool     `json:"confirm"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		if err := svc.Discard(c.Request.Context(), workspaceID(c), currentUserID(c), in.Paths, in.Confirm); err != nil {
			workspaceError(c, err)
			return
		}
		summary, err := svc.DiffSummary(c.Request.Context(), workspaceID(c), currentUserID(c))
		workspaceReply(c, http.StatusOK, summary, err)
	})
	group.POST("/workspaces/:id/commits", write, func(c *gin.Context) {
		var in struct {
			Message      string `json:"message"`
			ExpectedHead string `json:"expectedHead"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		commit, err := svc.Commit(c.Request.Context(), workspaceID(c), currentUserID(c), in.Message, in.ExpectedHead)
		workspaceReply(c, http.StatusCreated, commit, err)
	})
	group.POST("/workspaces/:id/rebase", write, func(c *gin.Context) {
		var in struct {
			Onto string `json:"onto"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.Rebase(c.Request.Context(), workspaceID(c), currentUserID(c), in.Onto)
		workspaceReply(c, http.StatusOK, ws, err)
	})
	group.POST("/workspaces/:id/rebase/cancel", write, func(c *gin.Context) {
		if !decodeWorkspaceJSON(c, &struct{}{}) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.CancelRebase(c.Request.Context(), workspaceID(c), currentUserID(c))
		workspaceReply(c, http.StatusOK, ws, err)
	})
	group.POST("/workspaces/:id/push", write, push, func(c *gin.Context) {
		var in struct {
			ExpectedHead string `json:"expectedHead"`
		}
		if !decodeWorkspaceJSON(c, &in) || in.ExpectedHead == "" {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.Push(c.Request.Context(), workspaceID(c), currentUserID(c), in.ExpectedHead)
		workspaceReply(c, http.StatusOK, ws, err)
	})
	group.GET("/workspaces/:id/conflicts", func(c *gin.Context) {
		items, err := svc.Conflicts(c.Request.Context(), workspaceID(c), currentUserID(c))
		workspaceReply(c, http.StatusOK, gin.H{"items": items}, err)
	})
	group.POST("/workspaces/:id/conflicts/resolve", write, func(c *gin.Context) {
		var in struct {
			Path     string  `json:"path"`
			Content  *string `json:"content"`
			Revision uint64  `json:"revision"`
		}
		if !decodeWorkspaceJSON(c, &in) || in.Content == nil || in.Revision == 0 {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		item, err := svc.ResolveConflict(c.Request.Context(), workspaceID(c), currentUserID(c), in.Path, *in.Content, in.Revision)
		workspaceReply(c, http.StatusOK, item, err)
	})
	registerWorkspaceBaselines(group, svc, authz)
}

func registerWorkspaceBaselines(group *gin.RouterGroup, svc *gitops.WorkspaceService, authz *service.AuthzService) {
	group.GET("/baselines", func(c *gin.Context) {
		items, err := svc.BaselinesByType(c.Request.Context(), currentUserID(c), c.Query("environment"), c.Query("type"))
		workspaceReply(c, http.StatusOK, gin.H{"items": items}, err)
	})
	group.PUT("/baselines/:id", middleware.RequirePerm("workspace.write"), func(c *gin.Context) { saveBaseline(c, svc) })
	overrides := group.Group("/baselines/:id/overrides", middleware.RequirePerm("workspace.write"), middleware.RequirePerm("instance.write"))
	overrides.PUT("/:instanceId", workspaceOverrideHandler(svc, authz, false))
	overrides.DELETE("/:instanceId", workspaceOverrideHandler(svc, authz, true))
	group.GET("/effective-config", func(c *gin.Context) {
		var instance uint64
		if raw, exists := c.GetQuery("instanceId"); exists {
			var err error
			instance, err = strconv.ParseUint(raw, 10, 32)
			if err != nil || instance == 0 {
				workspaceError(c, gitops.ErrInvalidRequest)
				return
			}
			if !workspaceTargetAllowed(c, authz, uint(instance)) {
				return
			}
		}
		out, err := svc.EffectiveConfigByType(c.Request.Context(), currentUserID(c), c.Query("environment"), c.Query("type"), uint(instance), c.Query("path"))
		workspaceReply(c, http.StatusOK, out, err)
	})
	group.POST("/secrets/preflight", func(c *gin.Context) {
		var in struct {
			References []string `json:"references"`
			TargetIDs  []uint   `json:"targetIds"`
		}
		if !decodeWorkspaceJSON(c, &in) || len(in.TargetIDs) == 0 || len(in.TargetIDs) > 256 {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		for _, id := range in.TargetIDs {
			if !workspaceTargetAllowed(c, authz, id) {
				return
			}
		}
		out, err := svc.SecretPreflight(c.Request.Context(), in.References, in.TargetIDs)
		workspaceReply(c, http.StatusOK, out, err)
	})
}

func workspaceOverrideHandler(svc *gitops.WorkspaceService, authz *service.AuthzService, remove bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseUint(c.Param("instanceId"), 10, 32)
		if err != nil || id == 0 || workspaceID(c) == 0 {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		if authz == nil || !canManageInstance(c, authz, uint(id)) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
			return
		}
		var in struct {
			Path     string  `json:"path"`
			Content  *string `json:"content"`
			Revision *uint64 `json:"revision"`
		}
		if !decodeWorkspaceJSON(c, &in) || in.Revision == nil || (in.Content == nil) != remove {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		if remove {
			if err := svc.DeleteOverride(c.Request.Context(), currentUserID(c), workspaceID(c), uint(id), in.Path, *in.Revision); err != nil {
				workspaceError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
			return
		}
		out, err := svc.SaveOverride(c.Request.Context(), currentUserID(c), workspaceID(c), uint(id), in.Path, *in.Content, *in.Revision)
		workspaceReply(c, http.StatusOK, out, err)
	}
}

func workspaceTargetAllowed(c *gin.Context, authz *service.AuthzService, instanceID uint) bool {
	if instanceID == 0 || authz == nil || !getAccess(c).Can("instance.read") || !canAccessInstance(c, authz, instanceID) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		return false
	}
	return true
}

func workspaceStageHandler(svc *gitops.WorkspaceService, staged bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in struct {
			Paths []string `json:"paths"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		action := svc.Stage
		if !staged {
			action = svc.Unstage
		}
		if err := action(c.Request.Context(), workspaceID(c), currentUserID(c), in.Paths); err != nil {
			workspaceError(c, err)
			return
		}
		summary, err := svc.DiffSummary(c.Request.Context(), workspaceID(c), currentUserID(c))
		workspaceReply(c, http.StatusOK, summary, err)
	}
}

func saveBaseline(c *gin.Context, svc *gitops.WorkspaceService) {
	var in model.GitOpsBaseline
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if !decodeWorkspaceJSON(c, &in) || err != nil {
		workspaceError(c, gitops.ErrInvalidRequest)
		return
	}
	if err := gitops.ValidateRemoteText(in.Content); err != nil {
		workspaceError(c, err)
		return
	}
	in.ID = uint(id)
	out, err := svc.SaveBaseline(c.Request.Context(), &in, currentUserID(c))
	workspaceReply(c, http.StatusOK, out, err)
}

// 通用审计跳过整个配置域；仅从静态路由模板生成动作名，拒绝将路径参数、分支或请求正文写入审计。
func workspaceAudit(audit *service.AuditService) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
		if audit == nil || c.Request.Method == http.MethodGet {
			return
		}
		id := workspaceID(c)
		if created := c.GetUint("workspaceCreatedID"); created != 0 {
			id = created
		}
		name := strings.TrimPrefix(c.FullPath(), "/api/v1/gitops/")
		name = strings.NewReplacer("/:id", "", "/:instanceId", "", "/*path", "", "/", ".").Replace(name)
		if c.Request.Method == http.MethodDelete {
			name += ".delete"
		}
		code := c.GetString("workspaceErrorCode")
		if c.Writer.Status() == http.StatusForbidden {
			code = "FORBIDDEN"
		}
		audit.RecordResultSafe(currentUserID(c), "gitops."+name, "gitops_workspace", strconv.FormatUint(uint64(id), 10), "{}", c.ClientIP(), c.Writer.Status() < 400, code)
	}
}

func decodeWorkspaceJSON(c *gin.Context, dst any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<20))
	body = bytes.TrimSpace(body)
	if err != nil || len(body) == 0 || body[0] != '{' || !utf8.Valid(body) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
}

func workspaceID(c *gin.Context) uint {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		return 0
	}
	return uint(id)
}

func workspaceQueryInt(c *gin.Context, key string, fallback int) int {
	n, err := strconv.Atoi(c.Query(key))
	if err != nil || n < 1 {
		return fallback
	}
	return n
}

func workspaceReply(c *gin.Context, status int, data any, err error) {
	if err != nil {
		workspaceError(c, err)
		return
	}
	c.JSON(status, data)
}

func workspaceError(c *gin.Context, err error) {
	code := gitops.ErrorCode(err)
	status := http.StatusBadGateway
	switch code {
	case gitops.ErrInvalidRequest, gitops.ErrInvalidPath:
		status = http.StatusBadRequest
	case gitops.ErrInvalidReference, gitops.ErrReferenceUnavailable:
		status = http.StatusUnprocessableEntity
	case gitops.ErrNotFound, "BRANCH_NOT_FOUND":
		status = http.StatusNotFound
	case gitops.ErrRevisionConflict, gitops.ErrBranchProtected, gitops.ErrMergeConflict, gitops.ErrWorkspaceBusy, gitops.ErrSourceDisabled, gitops.ErrSourceChanged:
		status = http.StatusConflict
	case gitops.ErrPayloadTooLarge:
		status = http.StatusRequestEntityTooLarge
	case gitops.ErrInternal:
		status = http.StatusInternalServerError
	}
	c.Set("workspaceErrorCode", string(code))
	c.JSON(status, gin.H{"error": code})
}
