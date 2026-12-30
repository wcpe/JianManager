package router

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func registerTopologyOverview(protected *gin.RouterGroup, svc *service.TopologyReleaseService) {
	g := protected.Group("/gitops/topology", middleware.RequirePerm("instance.read"), middleware.RequirePerm("release.read"))
	g.GET("/namespaces", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"namespaces": svc.Namespaces()})
	})
	g.GET("/overview", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		ns := c.Query("namespace")
		if !manifestQueryClean(c, "namespace") || len(c.Request.URL.Query()["namespace"]) != 1 || !svc.AllowsNamespace(ns) {
			topologyError(c, service.ErrTopologyForbidden)
			return
		}
		view, err := svc.Overview(c.Request.Context(), ns, getAccess(c))
		if err != nil {
			topologyError(c, err)
			return
		}
		c.JSON(http.StatusOK, view)
	})
}
