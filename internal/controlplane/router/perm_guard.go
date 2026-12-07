package router

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
)

// requireNodes 校验当前用户命中任一权限节点；平台管理员恒通过。
// 写路径必须传写节点（如 instance.operate），禁止只传 *.read。
func requireNodes(c *gin.Context, nodes ...string) bool {
	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "无权限"})
		return false
	}
	if access.IsPlatformAdmin {
		return true
	}
	for _, n := range nodes {
		if access.HasNode(n) {
			return true
		}
	}
	c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足", "nodes": nodes})
	return false
}

// requireUserTokenCapability 对用户令牌做细粒度能力复核。
// RBAC 节点比 agent 能力粗（例如 instance.operate 同时覆盖启停与控制台命令），
// 仅靠 Nodes 收窄会把「只选启停」放大成「也能发命令」。JWT 与平台管理员不受此限。
func requireUserTokenCapability(c *gin.Context, capability string) bool {
	p := middleware.GetUserTokenPrincipal(c)
	access := getAccess(c)
	if p == nil || access == nil || access.IsPlatformAdmin || !p.CapabilitiesRestricted {
		return true
	}
	for _, granted := range p.Capabilities {
		if granted == capability {
			return true
		}
	}
	c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "用户令牌未授权该能力", "capability": capability})
	return false
}
