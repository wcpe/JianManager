package router

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// RouteCheck 只读核对 JM 注册与 Worker 文件，不写代理配置或尝试建立玩家连接。
func (h *BotStressSessionHandler) RouteCheck(c *gin.Context) {
	backend, err := parseRequiredQueryID(c, "instanceId")
	proxy, err2 := parseRequiredQueryID(c, "proxyId")
	if err != nil || err2 != nil || backend == proxy {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "代理和子服编号无效"})
		return
	}
	if !requireNodes(c, "bot.read") {
		return
	}
	if check := h.readRoute(c, proxy, backend); check != nil {
		c.JSON(http.StatusOK, check)
	}
}

func (h *BotStressSessionHandler) readRoute(c *gin.Context, proxy, backend uint) *service.BotRouteCheck {
	if !requireNodes(c, "network.read", "network.manage") || !requireNodes(c, "file.read") {
		return nil
	}
	if h.routeFiles == nil || !canAccessInstance(c, h.authz, proxy) || !canAccessInstance(c, h.authz, backend) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "代理或子服不可用"})
		return nil
	}
	result, err := h.svc.CheckBotRoute(h.routeFiles, proxy, backend)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "未找到子服对应的代理注册"})
		return nil
	}
	return result
}

// 关联代理的快照在预检和启动时都要复核，丢失权限或改过映射时不派发。停止不受此检查影响。
func (h *BotStressSessionHandler) validateRoute(c *gin.Context, backend uint, raw string) (uint, bool) {
	var config struct {
		ProxyID    uint   `json:"proxyId"`
		ProxyAlias string `json:"proxyAlias"`
		Server     string `json:"server"`
		Port       int    `json:"port"`
	}
	if raw == "" {
		return 0, true
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "连接配置无效"})
		return 0, false
	}
	if config.ProxyID == 0 && config.ProxyAlias == "" {
		return 0, true
	}
	result := h.readRoute(c, config.ProxyID, backend)
	if result == nil {
		return 0, false
	}
	if !result.Ready || config.ProxyAlias != result.Alias || !strings.EqualFold(config.Server, result.Server) || config.Port != result.Port {
		c.JSON(http.StatusConflict, gin.H{"error": "BOT_ROUTE_CHANGED", "message": service.ErrBotRouteChanged.Error(), "blockers": result.Blockers})
		return 0, false
	}
	return result.LocalNodeID, true
}
