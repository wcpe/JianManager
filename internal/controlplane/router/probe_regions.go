package router

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// ProbeRegionHandler 暴露实例级 Folia observed-region 实时快照。
type ProbeRegionHandler struct {
	business *service.BusinessService
	authz    *service.AuthzService
}

func NewProbeRegionHandler(business *service.BusinessService, authz *service.AuthzService) *ProbeRegionHandler {
	return &ProbeRegionHandler{business: business, authz: authz}
}

// RegisterRoutes 注册实例 region 快照端点。
func (h *ProbeRegionHandler) RegisterRoutes(group *gin.RouterGroup) {
	group.GET("/instances/:id/metrics/observed-regions", h.Get)
}

// Get 返回有界、脱敏的 Folia region 快照；不可用仍用 200 结构化降级。
func (h *ProbeRegionHandler) Get(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "实例 ID 无效"})
		return
	}
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermInstanceRead) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	if !canAccessInstance(c, h.authz, uint(id)) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	result, err := h.business.ProbeObservedRegions(uint(id))
	if err != nil {
		if errors.Is(err, service.ErrInstanceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
		c.JSON(http.StatusOK, service.ObservedRegionResult{
			Available:  false,
			Freshness:  "unavailable",
			Regions:    []service.ObservedRegionRecord{},
			ReasonCode: "UPSTREAM_ERROR",
		})
		return
	}
	c.JSON(http.StatusOK, result)
}
