package router

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func DeskAuthorized(authz *service.AuthzService, actor, target uint, review bool) bool {
	if authz == nil || actor == 0 || target == 0 {
		return false
	}
	a, err := authz.LoadUserAccess(actor)
	if err != nil || a == nil || !a.Can("instance.read") || !a.Can("release.read") || !a.Can("file.read") || !rollbackTarget(authz, a, target) {
		return false
	}
	if review {
		return a.Can("approval.decide") && a.Can("release.write")
	}
	return canCreateArtifactLock(a) && a.Can("instance.operate") && a.Can("file.write") && a.Can("workspace.write")
}

type deskUploadRequest struct {
	WorkspaceID uint     `json:"workspaceId"`
	Target      uint     `json:"target"`
	Revision    uint64   `json:"revision"`
	Paths       []string `json:"paths"`
	Digest      string   `json:"digest"`
	Selected    []string `json:"selected"`
}

func readDeskUpload(c *gin.Context, local ...bool) (deskUploadRequest, []service.DeskUpload, error) {
	var in deskUploadRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.DeskMaxUpload+(1<<20))
	reader, err := c.Request.MultipartReader()
	if err != nil {
		return in, nil, gitops.ErrInvalidRequest
	}
	meta, err := reader.NextPart()
	if err != nil || meta.FormName() != "meta" {
		return in, nil, gitops.ErrInvalidRequest
	}
	raw, err := io.ReadAll(io.LimitReader(meta, (768<<10)+1))
	if err != nil || len(raw) > 768<<10 {
		return in, nil, gitops.ErrPayloadTooLarge
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || len(in.Paths) == 0 || len(in.Paths) > 256 || in.Target == 0 || in.Revision == 0 || (len(local) == 0 && (in.WorkspaceID == 0 || (in.Digest == "") != (len(in.Selected) == 0))) || (len(local) > 0 && (in.WorkspaceID != 0 || len(in.Selected) != 0)) {
		return in, nil, gitops.ErrInvalidRequest
	}
	var files []service.DeskUpload
	left := int64(service.DeskMaxUpload)
	for _, name := range in.Paths {
		part, err := reader.NextPart()
		if err != nil || part.FormName() != "file" {
			return in, nil, gitops.ErrInvalidRequest
		}
		data, err := io.ReadAll(io.LimitReader(part, left+1))
		if err != nil || int64(len(data)) > left {
			return in, nil, gitops.ErrPayloadTooLarge
		}
		left -= int64(len(data))
		files = append(files, service.DeskUpload{Path: name, Data: data})
	}
	if _, err = reader.NextPart(); err != io.EOF {
		return in, nil, gitops.ErrInvalidRequest
	}
	return in, files, nil
}

func deskReply(c *gin.Context, out any, err error) {
	if err == nil {
		c.JSON(200, out)
		return
	}
	status := http.StatusConflict
	code := string(gitops.ErrorCode(err))
	switch {
	case errors.Is(err, service.ErrPlaneMismatch):
		code = "PLANE_MISMATCH"
	case errors.Is(err, service.ErrTestProof):
		code = "TEST_PROOF"
	case errors.Is(err, gitops.ErrForbidden):
		status = 403
	case errors.Is(err, gitops.ErrInvalidRequest), errors.Is(err, gitops.ErrInvalidPath):
		status = 400
	case errors.Is(err, gitops.ErrPayloadTooLarge):
		status = 413
	case errors.Is(err, service.ErrInvalidPluginAsset):
		code = "INVALID_PLUGIN"
	case errors.Is(err, service.ErrGitOpsManagedFile):
		code = "FIELD_MANAGED"
	case errors.Is(err, service.ErrProductionConfirmation):
		code = "PROD_CONFIRMATION"
	case code == string(gitops.ErrInternal):
		code = "RELEASE_BLOCKED"
	}
	c.Set("deskCode", code)
	c.JSON(status, gin.H{"error": code})
}
func registerReleaseDesk(group *gin.RouterGroup, s *service.ReleaseDesk, audit *service.AuditService) {
	g := group.Group("/gitops/desk", middleware.RequirePerm("release.read"), middleware.RequirePerm("instance.read"))
	g.Use(func(c *gin.Context) {
		if !jarHumanSession(c) || currentUserID(c) == 0 {
			c.AbortWithStatusJSON(403, gin.H{"error": "FORBIDDEN"})
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Next()
		if audit != nil && c.Request.Method == "POST" {
			name := c.Param("action")
			if !isDeskAction(name) {
				name = c.FullPath()
			}
			id := c.GetString("deskID")
			if id == "" {
				id = c.Param("id")
			}
			audit.RecordResultSafe(currentUserID(c), "gitops.desk."+name, "release_operation", id, "{}", c.ClientIP(), c.Writer.Status() < 400 && c.GetString("deskCode") == "", c.GetString("deskCode"))
		}
	})
	registerWindows(g, s)
	registerOperations(g, s)
	g.GET("/revision", middleware.RequirePerm("workspace.read"), func(c *gin.Context) { v, e := s.SourceView(c.Request.Context()); deskReply(c, v, e) })
	g.GET("/maintenance/:id", func(c *gin.Context) {
		rows, e := s.PendingMaintenance(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, gin.H{"items": rows}, e)
	})
	g.POST("/maintenance/:id", middleware.RequirePerm("release.write"), func(c *gin.Context) {
		var in service.Takeover
		if !decodeWorkspaceJSON(c, &in) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		out, e := s.TakeMaintenance(c.Request.Context(), currentUserID(c), workspaceID(c), in)
		deskReply(c, out, e)
	})
	g.GET("/guide/:id/inventory", func(c *gin.Context) {
		out, e := s.Inventory(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, out, e)
	})
	g.GET("/guide/:id", func(c *gin.Context) {
		out, e := s.Progress(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, out, e)
	})
	g.POST("/guide/:id/bind", middleware.RequirePerm("instance.operate"), func(c *gin.Context) {
		if !middleware.IsPlatformAdmin(c) {
			deskReply(c, nil, gitops.ErrForbidden)
			return
		}
		var req service.GuideBinding
		if !decodeWorkspaceJSON(c, &req) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		out, e := s.BindGuide(c.Request.Context(), currentUserID(c), workspaceID(c), req)
		deskReply(c, out, e)
	})
	g.POST("/guide/:id/draft", middleware.RequirePerm("workspace.write"), func(c *gin.Context) {
		var req service.GuideSeed
		if !decodeWorkspaceJSON(c, &req) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		out, e := s.GuideDraft(c.Request.Context(), currentUserID(c), workspaceID(c), req)
		deskReply(c, out, e)
	})
	g.GET("/deployment", func(c *gin.Context) {
		d := s.Deployment()
		if d == nil {
			deskReply(c, nil, service.ErrPlaneMismatch)
			return
		}
		out := *d
		if !middleware.IsPlatformAdmin(c) {
			out.PublicKey = ""
		}
		deskReply(c, out, nil)
	})
	g.GET("/orders/:id/proof", func(c *gin.Context) {
		out, e := s.ExportProof(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, out, e)
	})
	g.GET("/waves", func(c *gin.Context) {
		id, err := strconv.ParseUint(c.Query("target"), 10, 32)
		if err != nil || id == 0 {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		items, e := s.Waves(c.Request.Context(), currentUserID(c), uint(id))
		deskReply(c, gin.H{"items": items}, e)
	})
	g.GET("/waves/:id", func(c *gin.Context) {
		out, e := s.Wave(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, out, e)
	})
	g.POST("/waves", middleware.RequirePerm("release.write"), func(c *gin.Context) {
		var req service.WaveRequest
		if !decodeWorkspaceJSON(c, &req) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		out, e := s.PrepareWave(c.Request.Context(), currentUserID(c), req)
		if e == nil {
			c.Set("deskID", fmt.Sprint(out.ID))
		}
		deskReply(c, out, e)
	})
	g.POST("/waves/:id/:action", middleware.RequirePerm("release.write"), func(c *gin.Context) {
		var req service.WaveAction
		if !decodeWorkspaceJSON(c, &req) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		out, e := s.WaveAct(c.Request.Context(), currentUserID(c), workspaceID(c), c.Param("action"), req)
		if out.State == "blocked" {
			c.Set("deskCode", "WAVE_BLOCKED")
		}
		deskReply(c, out, e)
	})
	g.POST("/import", middleware.RequirePerm("workspace.write"), func(c *gin.Context) {
		if !canCreateArtifactLock(getAccess(c)) {
			deskReply(c, nil, gitops.ErrForbidden)
			return
		}
		in, files, err := readDeskUpload(c)
		if err != nil {
			deskReply(c, nil, err)
			return
		}
		c.Set("deskID", fmt.Sprint(in.WorkspaceID))
		out, err := s.Import(c.Request.Context(), currentUserID(c), in.WorkspaceID, in.Target, in.Revision, files, in.Digest, in.Selected)
		deskReply(c, out, err)
	})
	g.GET("/versions/:id", middleware.RequirePerm("workspace.read"), func(c *gin.Context) {
		rows, e := s.Versions(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, gin.H{"items": rows}, e)
	})
	g.GET("/live/:id", middleware.RequirePerm("file.read"), func(c *gin.Context) {
		v, e := s.Live(c.Request.Context(), currentUserID(c), workspaceID(c), c.Query("path"))
		deskReply(c, v, e)
	})
	g.GET("/orders", func(c *gin.Context) {
		id, err := strconv.ParseUint(c.Query("target"), 10, 32)
		if err != nil || id == 0 {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		rows, e := s.List(c.Request.Context(), currentUserID(c), uint(id))
		deskReply(c, gin.H{"items": rows}, e)
	})
	g.GET("/orders/:id", func(c *gin.Context) {
		row, e := s.Detail(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, row, e)
	})
	g.POST("/orders", middleware.RequirePerm("release.write"), func(c *gin.Context) {
		var in service.DeskRequest
		if !decodeWorkspaceJSON(c, &in) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		out, e := s.Request(c.Request.Context(), currentUserID(c), in)
		if e == nil {
			c.Set("deskID", fmt.Sprint(out.ID))
		}
		deskReply(c, out, e)
	})
	g.POST("/orders/:id/backport", middleware.RequirePerm("workspace.write"), func(c *gin.Context) {
		var body struct {
			WorkspaceID uint   `json:"workspaceId"`
			Revision    uint64 `json:"revision"`
			Digest      string `json:"digest"`
		}
		if !decodeWorkspaceJSON(c, &body) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		w, err := s.Backport(c.Request.Context(), currentUserID(c), workspaceID(c), body.WorkspaceID, body.Revision, body.Digest)
		if err != nil {
			deskReply(c, nil, err)
			return
		}
		deskReply(c, gin.H{"id": w.ID, "revision": w.Revision}, nil)
	})
	g.POST("/orders/:id/:action", middleware.RequirePerm("release.write"), func(c *gin.Context) {
		var in service.DeskAction
		action := c.Param("action")
		if !isDeskAction(action) || !decodeWorkspaceJSON(c, &in) || in.Digest == "" {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		out, e := s.Act(c.Request.Context(), currentUserID(c), workspaceID(c), action, in)
		if e == nil && out.State == "failed" {
			c.Set("deskCode", out.Failure)
		}
		deskReply(c, out, e)
	})
}

func isDeskAction(a string) bool {
	switch a {
	case "approve", "reject", "execute", "sync", "cancel", "next", "pause":
		return true
	}
	return false
}
