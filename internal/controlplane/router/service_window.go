package router

import (
	"github.com/gin-gonic/gin"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func registerWindows(g *gin.RouterGroup, s *service.ReleaseDesk) {
	group := g.Group("/windows")
	group.GET("/target/:id", func(c *gin.Context) {
		out, e := s.Window(c.Request.Context(), currentUserID(c), workspaceID(c))
		deskReply(c, out, e)
	})
	group.Use(middleware.RequirePerm("release.write"), func(c *gin.Context) {
		if !middleware.IsPlatformAdmin(c) && !(c.FullPath() == "/api/v1/gitops/desk/windows/:id/approve" && getAccess(c).Can("approval.decide")) {
			deskReply(c, nil, gitops.ErrForbidden)
			return
		}
		c.Next()
	})
	for _, op := range []string{"preview", "request"} {
		group.POST("/"+op, func(c *gin.Context) {
			var in service.WindowInput
			if !decodeWorkspaceJSON(c, &in) {
				deskReply(c, nil, gitops.ErrInvalidRequest)
				return
			}
			out, e := s.PlanWindow(c.Request.Context(), currentUserID(c), in, op == "request")
			deskReply(c, out, e)
		})
	}
	group.POST("/:id/bundle", func(c *gin.Context) {
		in, files, err := readDeskUpload(c, true)
		if err != nil {
			deskReply(c, nil, err)
			return
		}
		out, e := s.WindowBundle(c.Request.Context(), currentUserID(c), workspaceID(c), in.Target, in.Revision, files, in.Digest)
		deskReply(c, out, e)
	})
	for _, op := range []string{"approve", "cancel", "close", "notice", "stop", "backup", "restore", "start", "open", "finish"} {
		group.POST("/:id/"+op, func(c *gin.Context) {
			var in service.WindowInput
			if !decodeWorkspaceJSON(c, &in) {
				deskReply(c, nil, gitops.ErrInvalidRequest)
				return
			}
			out, e := s.ActWindow(c.Request.Context(), currentUserID(c), workspaceID(c), op, in)
			deskReply(c, out, e)
		})
	}
}
