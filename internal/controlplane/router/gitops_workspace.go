package router

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func registerGitOpsWorkspace(protected *gin.RouterGroup, svc *gitops.WorkspaceService) {
	group := protected.Group("/gitops")
	group.POST("/workspaces", func(c *gin.Context) {
		var in struct {
			SourceID uint   `json:"sourceId"`
			Branch   string `json:"branch"`
		}
		if !decodeWorkspaceJSON(c, &in) || in.SourceID == 0 {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.CreateWorkspace(c.Request.Context(), currentUserID(c), in.SourceID, in.Branch)
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, ws)
	})
	group.GET("/workspaces", func(c *gin.Context) {
		page, pageSize := workspaceQueryInt(c, "page", 1), workspaceQueryInt(c, "pageSize", 50)
		items, total, err := svc.ListWorkspaces(c.Request.Context(), currentUserID(c), page, pageSize, c.Query("state"))
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items, "total": total})
	})
	group.GET("/workspaces/:id", func(c *gin.Context) {
		ws, err := svc.GetWorkspace(c.Request.Context(), workspaceID(c), currentUserID(c))
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, ws)
	})
	group.POST("/workspaces/:id/checkout", func(c *gin.Context) {
		var in struct {
			Commit string `json:"commit"`
			Branch string `json:"branch"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.Checkout(c.Request.Context(), workspaceID(c), currentUserID(c), in.Branch, in.Commit)
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"taskId": "workspace-checkout-" + strconv.FormatUint(uint64(ws.ID), 10), "revision": ws.Revision})
	})
	group.GET("/workspaces/:id/files", func(c *gin.Context) {
		files, err := svc.Files(c.Request.Context(), workspaceID(c), currentUserID(c), c.Query("path"))
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": files, "nextCursor": nil})
	})
	group.PUT("/workspaces/:id/files/*path", func(c *gin.Context) {
		var in struct {
			Content  string `json:"content"`
			Revision uint64 `json:"revision"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		path := strings.TrimPrefix(c.Param("path"), "/")
		file, err := svc.WriteFile(c.Request.Context(), workspaceID(c), currentUserID(c), path, in.Content, in.Revision)
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, file)
	})
	group.POST("/workspaces/:id/stage", workspaceStageHandler(svc, true))
	group.POST("/workspaces/:id/unstage", workspaceStageHandler(svc, false))
	group.POST("/workspaces/:id/discard", func(c *gin.Context) {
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
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, summary)
	})
	group.POST("/workspaces/:id/commits", func(c *gin.Context) {
		var in struct {
			Message      string `json:"message"`
			ExpectedHead string `json:"expectedHead"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		commit, err := svc.Commit(c.Request.Context(), workspaceID(c), currentUserID(c), in.Message, in.ExpectedHead)
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, commit)
	})
	group.POST("/workspaces/:id/rebase", func(c *gin.Context) {
		var in struct {
			Onto string `json:"onto"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.Rebase(c.Request.Context(), workspaceID(c), currentUserID(c), in.Onto)
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"state": ws.State, "revision": ws.Revision, "headCommit": ws.HeadCommit})
	})
	group.POST("/workspaces/:id/push", func(c *gin.Context) {
		var in struct {
			ExpectedHead string `json:"expectedHead"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		ws, err := svc.Push(c.Request.Context(), workspaceID(c), currentUserID(c), in.ExpectedHead)
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"taskId": "workspace-push-" + strconv.FormatUint(uint64(ws.ID), 10), "commit": ws.HeadCommit})
	})
	group.GET("/workspaces/:id/conflicts", func(c *gin.Context) {
		items, err := svc.Conflicts(c.Request.Context(), workspaceID(c), currentUserID(c))
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	group.POST("/workspaces/:id/conflicts/resolve", func(c *gin.Context) {
		var in struct {
			Path, Content string
			Revision      uint64
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		item, err := svc.ResolveConflict(c.Request.Context(), workspaceID(c), currentUserID(c), in.Path, in.Content, in.Revision)
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	})
	group.GET("/baselines", func(c *gin.Context) {
		items, err := svc.Baselines(c.Request.Context(), currentUserID(c), c.Query("environment"))
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})
	group.PUT("/baselines/:id", func(c *gin.Context) { saveBaseline(c, svc) })
	group.GET("/effective-config", func(c *gin.Context) {
		instance, _ := strconv.ParseUint(c.Query("instanceId"), 10, 32)
		out, err := svc.EffectiveConfig(c.Request.Context(), currentUserID(c), c.Query("environment"), uint(instance), c.Query("path"))
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
	group.POST("/secrets/preflight", func(c *gin.Context) {
		var in struct {
			References []string `json:"references"`
			TargetIDs  []uint   `json:"targetIds"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			workspaceError(c, gitops.ErrInvalidRequest)
			return
		}
		out, err := svc.SecretPreflight(c.Request.Context(), in.References, in.TargetIDs)
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
	})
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
		var err error
		if staged {
			err = svc.Stage(c.Request.Context(), workspaceID(c), currentUserID(c), in.Paths)
		} else {
			err = svc.Unstage(c.Request.Context(), workspaceID(c), currentUserID(c), in.Paths)
		}
		if err != nil {
			workspaceError(c, err)
			return
		}
		summary, err := svc.DiffSummary(c.Request.Context(), workspaceID(c), currentUserID(c))
		if err != nil {
			workspaceError(c, err)
			return
		}
		c.JSON(http.StatusOK, summary)
	}
}
func saveBaseline(c *gin.Context, svc *gitops.WorkspaceService) {
	var in model.GitOpsBaseline
	if !decodeWorkspaceJSON(c, &in) {
		workspaceError(c, gitops.ErrInvalidRequest)
		return
	}
	if id, err := strconv.ParseUint(c.Param("id"), 10, 32); err == nil {
		in.ID = uint(id)
	}
	out, err := svc.SaveBaseline(c.Request.Context(), &in, currentUserID(c))
	if err != nil {
		workspaceError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
func decodeWorkspaceJSON(c *gin.Context, dst any) bool {
	d := json.NewDecoder(c.Request.Body)
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil
}
func workspaceID(c *gin.Context) uint {
	id, _ := strconv.ParseUint(c.Param("id"), 10, 32)
	return uint(id)
}
func workspaceQueryInt(c *gin.Context, key string, fallback int) int {
	n, err := strconv.Atoi(c.Query(key))
	if err != nil || n < 1 {
		return fallback
	}
	return n
}
func workspaceError(c *gin.Context, err error) {
	code := gitops.ErrorCode(err)
	status := http.StatusInternalServerError
	switch code {
	case gitops.ErrInvalidRequest, gitops.ErrInvalidPath:
		status = http.StatusBadRequest
	case gitops.ErrInvalidReference:
		status = http.StatusUnprocessableEntity
	case gitops.ErrNotFound:
		status = http.StatusNotFound
	case gitops.ErrRevisionConflict, gitops.ErrBranchProtected, gitops.ErrMergeConflict, gitops.ErrWorkspaceBusy, gitops.ErrSourceDisabled:
		status = http.StatusConflict
	}
	c.JSON(status, gin.H{"error": code})
}
