package router

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// sidebarFreeLayoutMaxBodyBytes 侧边栏自由布局请求体上限（512KiB）。
const sidebarFreeLayoutMaxBodyBytes = 512 * 1024

// SidebarFreeLayoutHandler 侧边栏自由布局（用户个人偏好）路由。
type SidebarFreeLayoutHandler struct {
	svc *service.SidebarFreeLayoutService
}

// NewSidebarFreeLayoutHandler 创建侧边栏自由布局路由处理器。
func NewSidebarFreeLayoutHandler(svc *service.SidebarFreeLayoutService) *SidebarFreeLayoutHandler {
	return &SidebarFreeLayoutHandler{svc: svc}
}

// resolveUserID 取当前登录用户；未登录返回 401。
func (h *SidebarFreeLayoutHandler) resolveUserID(c *gin.Context) (uint, bool) {
	userID := currentUserID(c)
	if userID == 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "未登录"})
		return 0, false
	}
	return userID, true
}

// Get GET /sidebar/free-layout
func (h *SidebarFreeLayoutHandler) Get(c *gin.Context) {
	userID, ok := h.resolveUserID(c)
	if !ok {
		return
	}
	layout, err := h.svc.GetFreeLayout(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, layout)
}

// Save PUT /sidebar/free-layout
func (h *SidebarFreeLayoutHandler) Save(c *gin.Context) {
	userID, ok := h.resolveUserID(c)
	if !ok {
		return
	}
	if c.Request.ContentLength > sidebarFreeLayoutMaxBodyBytes {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求体过大"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, sidebarFreeLayoutMaxBodyBytes)
	dec := json.NewDecoder(c.Request.Body)
	var layout service.FreeLayout
	if err := dec.Decode(&layout); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	// 拒绝 JSON 值之后的尾随内容（仅允许空白）。
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	saved, err := h.svc.SaveFreeLayout(userID, &layout)
	if err != nil {
		if errors.Is(err, service.ErrSidebarFreeLayoutInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, saved)
}

// RegisterRoutes 注册侧边栏自由布局路由（挂 /sidebar/free-layout）。
func (h *SidebarFreeLayoutHandler) RegisterRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/sidebar/free-layout")
	g.GET("", h.Get)
	g.PUT("", h.Save)
}
