package router

import (
	"github.com/gin-gonic/gin"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func registerOperations(g *gin.RouterGroup, s *service.ReleaseDesk) {
	g.GET("/operations/:id", func(c *gin.Context) {
		items, err := s.Operations(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, gin.H{"items": items}, err)
	})
	g.GET("/archives", func(c *gin.Context) {
		if !middleware.IsPlatformAdmin(c) {
			deskReply(c, nil, gitops.ErrForbidden)
			return
		}
		items, e := s.ArchivedOperations(c.Request.Context(), currentUserID(c))
		deskReply(c, gin.H{"items": items}, e)
	})
	g.GET("/archive-jobs", func(c *gin.Context) {
		items, e := s.ArchiveJobs(c.Request.Context(), currentUserID(c))
		deskReply(c, gin.H{"items": items}, e)
	})
	g.GET("/archives/:id/locations", func(c *gin.Context) {
		locations, e := s.ArchiveLocations(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, gin.H{"items": locations}, e)
	})
	archive := g.Group("/archive-jobs", middleware.RequirePerm("release.write"))
	archive.POST("/:id", func(c *gin.Context) {
		var in service.ArchiveInput
		if !decodeWorkspaceJSON(c, &in) || (c.Param("id") != "preview" && c.Param("id") != "request") {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		v, e := s.PlanArchive(c.Request.Context(), currentUserID(c), in, c.Param("id") == "request")
		deskReply(c, v, e)
	})
	archive.POST("/:id/:action", func(c *gin.Context) {
		var in service.ArchiveInput
		if !decodeWorkspaceJSON(c, &in) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		v, e := s.ActArchive(c.Request.Context(), currentUserID(c), workspaceID(c), c.Param("action"), in)
		deskReply(c, v, e)
	})
	write := g.Group("/operations", middleware.RequirePerm("release.write"))
	write.POST("/:id", func(c *gin.Context) {
		var in service.OperationInput
		act := c.Param("id")
		if (act != "preview" && act != "request") || !decodeWorkspaceJSON(c, &in) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		if in.Kind == "retire" && !middleware.IsPlatformAdmin(c) {
			deskReply(c, nil, gitops.ErrForbidden)
			return
		}
		out, e := s.PreviewOperation(c.Request.Context(), currentUserID(c), in, act == "request")
		deskReply(c, out, e)
	})
	write.POST("/:id/:action", func(c *gin.Context) {
		var in service.OperationInput
		if !decodeWorkspaceJSON(c, &in) {
			deskReply(c, nil, gitops.ErrInvalidRequest)
			return
		}
		action := c.Param("action")
		if (action == "archive" || action == "detach" || action == "verify") && !middleware.IsPlatformAdmin(c) {
			deskReply(c, nil, gitops.ErrForbidden)
			return
		}
		if action == "verify" {
			v, e := s.VerifyRetired(c.Request.Context(), currentUserID(c), workspaceID(c), in)
			deskReply(c, v, e)
			return
		}
		out, e := s.ActOperation(c.Request.Context(), currentUserID(c), workspaceID(c), action, in)
		deskReply(c, out, e)
	})
}
