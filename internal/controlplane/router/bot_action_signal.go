package router

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// BotActionSignalHandler 把外部探针事件注入指定 Bot 正在等待的场景动作。
type BotActionSignalHandler struct {
	svc *service.ScenarioActionEventService
}

// NewBotActionSignalHandler 创建动作信号注入处理器。
func NewBotActionSignalHandler(svc *service.ScenarioActionEventService) *BotActionSignalHandler {
	return &BotActionSignalHandler{svc: svc}
}

type botActionSignalRequest struct {
	BotUUID string          `json:"botUuid"`
	StepID  string          `json:"stepId"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// Inject 处理 POST /bots/stress-sessions/:id/signals。
func (h *BotActionSignalHandler) Inject(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermBotManage) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	var req botActionSignalRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	req.BotUUID = strings.TrimSpace(req.BotUUID)
	req.StepID = strings.TrimSpace(req.StepID)
	req.Type = strings.TrimSpace(req.Type)
	if req.BotUUID == "" || req.StepID == "" || req.Type == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "botUuid、stepId、type 不能为空"})
		return
	}
	if len(req.Payload) > 0 && !json.Valid(req.Payload) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "payload 不是有效 JSON"})
		return
	}
	report, err := h.svc.InjectSignal(c.Request.Context(), id, req.BotUUID, req.StepID, req.Type, req.Payload)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrActionSignalNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "注入动作信号失败"})
		}
		return
	}
	c.JSON(http.StatusAccepted, report)
}

// RegisterRoutes 注册动作信号注入路由；权限在 handler 内按 bot.manage 再校验一次。
func (h *BotActionSignalHandler) RegisterRoutes(rg *gin.RouterGroup) {
	rg.POST("/bots/stress-sessions/:id/signals", h.Inject)
}
