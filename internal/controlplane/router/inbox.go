package router

import (
	"github.com/gin-gonic/gin"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"net/http"
	"slices"
	"strconv"
	"time"
)

func registerInbox(group *gin.RouterGroup, s *service.NotificationFeedService, auth *service.AuthzService, executor *service.ApprovalExecutor) {
	g := group.Group("/inbox")
	g.Use(func(c *gin.Context) {
		if middleware.GetAgentPrincipal(c) != nil || middleware.GetUserTokenPrincipal(c) != nil || getAccess(c) == nil || currentUserID(c) == 0 || getAccess(c).UserID != currentUserID(c) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
	})
	scope := func(c *gin.Context) service.InboxScope {
		a := getAccess(c)
		return service.InboxScope{Access: a, Auth: auth, Supports: executor.Supports,
			Review: func(auth *service.AuthzService, owner uint, ids []uint, paired bool) bool {
				if paired && (len(ids) != 1 || !JarApplicantAuthorized(auth, owner, ids[0])) {
					return false
				}
				return executor.Supports("gitops.delivery.apply") && DeliveryActorsAuthorized(auth, owner, a.UserID, ids)
			},
			ReviewRollback: func(auth *service.AuthzService, owner uint, ids []uint, paired bool) bool {
				if paired && (len(ids) != 1 || !JarApplicantAuthorized(auth, owner, ids[0])) {
					return false
				}
				return rollbackActorsAuthorized(auth, owner, a.UserID, ids, a)
			},
		}
	}
	g.GET("", func(c *gin.Context) {
		f := service.InboxFilter{View: c.DefaultQuery("view", "summary"), Environment: c.Query("environment"), Priority: c.Query("priority"), Kind: c.Query("kind"), Key: c.Query("key")}
		page, e1 := strconv.Atoi(c.DefaultQuery("page", "1"))
		size, e2 := strconv.Atoi(c.DefaultQuery("size", "30"))
		instance, e3 := strconv.ParseUint(c.DefaultQuery("instance", "0"), 10, 32)
		if e1 != nil || e2 != nil || e3 != nil || page < 1 || page > 100000 || size < 1 || size > 100 || !slices.Contains([]string{"summary", "all", "todo", "active", "updates", "unread", "archive", "pipelines"}, f.View) {
			c.AbortWithStatus(400)
			return
		}
		f.Page, f.Size, f.Instance = page, size, uint(instance)
		out, err := s.Inbox(c.Request.Context(), scope(c), f)
		if err != nil {
			c.JSON(503, gin.H{"error": "INBOX_UNAVAILABLE"})
			return
		}
		c.JSON(200, out)
	})
	g.POST("/batch", func(c *gin.Context) {
		var in []service.InboxMarkRequest
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32768)
		if c.ShouldBindJSON(&in) != nil || len(in) == 0 || len(in) > 100 {
			c.AbortWithStatus(400)
			return
		}
		if err := s.MarkInboxBatch(c.Request.Context(), scope(c), in); err != nil {
			c.AbortWithStatus(409)
			return
		}
		c.Status(204)
	})
	g.POST("/mark", func(c *gin.Context) {
		var in struct {
			Key, Version string
			Archived     bool
		}
		if c.ShouldBindJSON(&in) != nil || in.Key == "" || len(in.Key) > 100 || len(in.Version) != 64 {
			c.AbortWithStatus(400)
			return
		}
		if err := s.MarkInbox(c.Request.Context(), scope(c), in.Key, in.Version, in.Archived); err != nil {
			c.JSON(409, gin.H{"error": "ITEM_CHANGED"})
			return
		}
		c.Status(204)
	})
	g.POST("/preferences", func(c *gin.Context) {
		var pref model.InboxPreference
		if c.ShouldBindJSON(&pref) != nil || pref.QuietUntil != nil && pref.QuietUntil.After(time.Now().Add(24*time.Hour)) {
			c.AbortWithStatus(400)
			return
		}
		if err := s.SavePreferences(currentUserID(c), pref); err != nil {
			c.AbortWithStatus(500)
			return
		}
		c.Status(204)
	})
}
