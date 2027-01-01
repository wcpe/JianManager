package router

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// SystemInfoHandler GET /system/info：服务器公开信息。
//
// 挂在公开组（无需认证）：返回的都是「藏住了也保护不了什么」的事实——
// devMode 是否开启、面板版本。攻击者想知道审批是否豁免，直接试调一次就知道了，
// 故公开它没有安全代价；收益是登录前（登录页）也能正确展示开发模式提示。
// 反过来，任何敏感信息（路径、配置值、内部拓扑）都不得进入这个响应。
type SystemInfoHandler struct {
	deployment string
	devMode    bool
	version    string
}

// NewSystemInfoHandler 创建处理器。devMode/version 取启动期快照，运行时不随设置变化。
func NewSystemInfoHandler(devMode bool, version string) *SystemInfoHandler {
	return &SystemInfoHandler{devMode: devMode, version: version}
}

// RegisterRoutes 注册 /system/info 到给定路由组（应挂公开组，不挂 protected）。
func (h *SystemInfoHandler) RegisterRoutes(rg *gin.RouterGroup) {
	rg.GET("/system/info", h.Info)
}

// Info 返回服务器公开信息。
func (h *SystemInfoHandler) Info(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"version": h.version,
		// 开发模式（server.dev_mode）：true 时 MCP 审批豁免、探针只读门禁放开。
		// 前端页眉据此常显警示徽标，防止开发者在开发态里误以为操作过了审批。
		"devMode":    h.devMode,
		"deployment": h.deployment,
	})
}
