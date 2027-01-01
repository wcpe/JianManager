package router

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// BotHandler Bot 路由处理器。
type BotHandler struct {
	botSvc *service.BotService
	authz  *service.AuthzService
}

// NewBotHandler 创建 Bot 路由处理器。
func NewBotHandler(botSvc *service.BotService, authz *service.AuthzService) *BotHandler {
	return &BotHandler{botSvc: botSvc, authz: authz}
}

// parseBotFilter 从查询参数构造 Bot 筛选条件（列表/摘要/批量共用）。
func parseBotFilter(c *gin.Context) service.BotFilter {
	var f service.BotFilter
	if kind := model.BotKind(c.Query("kind")); kind != "" {
		f.Kind = &kind
	}
	if v := c.Query("instanceId"); v != "" {
		if id, err := strconv.ParseUint(v, 10, 64); err == nil {
			u := uint(id)
			f.InstanceID = &u
		}
	}
	if v := c.Query("nodeId"); v != "" {
		if id, err := strconv.ParseUint(v, 10, 64); err == nil {
			u := uint(id)
			f.NodeID = &u
		}
	}
	if v := c.Query("status"); v != "" {
		s := model.BotStatus(v)
		f.Status = &s
	}
	if v := c.Query("behavior"); v != "" {
		b := v
		f.Behavior = &b
	}
	f.Keyword = c.Query("q")
	return f
}

// List Bot 列表，分页 + 多维筛选。
// 平台管理员返回全部；其余按其可访问实例集合在 SQL 层收敛。
func (h *BotHandler) List(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermBotRead) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}

	scopeIDs, scope, err := h.authz.AccessibleInstanceIDs(access)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}

	page := parseIntDefault(c.Query("page"), 0)
	pageSize := parseIntDefault(c.Query("pageSize"), 0)
	query := service.BotListQuery{Filter: parseBotFilter(c), Page: page, PageSize: pageSize}

	res, err := h.botSvc.ListPaged(query, scopeIDs, scope)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}
	c.JSON(http.StatusOK, res)
}

// Summary Bot 计数聚合（全局或按 groupBy 分组），不返回逐条 Bot。
func (h *BotHandler) Summary(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermBotRead) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}

	groupBy := c.Query("groupBy")
	switch groupBy {
	case "", "instance", "node", "status", "behavior":
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "不支持的分组维度"})
		return
	}

	scopeIDs, scope, err := h.authz.AccessibleInstanceIDs(access)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}

	summary, err := h.botSvc.Summary(parseBotFilter(c), groupBy, scopeIDs, scope)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}
	c.JSON(http.StatusOK, summary)
}

type batchRequest struct {
	Action   string               `json:"action"`
	IDs      []uint               `json:"ids"`
	Filter   *service.BotFilterIn `json:"filter"`
	Behavior string               `json:"behavior"`
	Target   *string              `json:"target"`
}

// purgeRequest 清理历史 Bot 的请求体。
//
// 与 /bots/batch 的分工见 service.BotPurgeInput 的注释：batch 受 Fleet 归属保护，
// purge 是唯一能回收压测残留的入口，因此它要求 confirm=true 且只处理非 running 的 Bot。
type purgeRequest struct {
	Confirm       bool   `json:"confirm"`
	Kind          string `json:"kind"`
	Keyword       string `json:"q"`
	InstanceID    *uint  `json:"instanceId"`
	CreatedBefore string `json:"createdBefore"`
}

// Purge 批量回收历史 Bot（默认只清临时 Bot，且只清非运行中的）。
func (h *BotHandler) Purge(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermBotManage) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}

	var req purgeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}

	scopeIDs, scope, err := h.authz.AccessibleInstanceIDs(access)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "SCOPE_FAILED", "message": err.Error()})
		return
	}

	in := service.BotPurgeInput{
		Confirm:    req.Confirm,
		Keyword:    req.Keyword,
		InstanceID: req.InstanceID,
	}
	if req.Kind != "" {
		kind := model.BotKind(req.Kind)
		if kind != model.BotKindTemporary && kind != model.BotKindPersistent {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "kind 只能是 temporary 或 persistent"})
			return
		}
		in.Kind = &kind
	}
	if req.CreatedBefore != "" {
		parsed, err := time.Parse(time.RFC3339, req.CreatedBefore)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "createdBefore 需为 RFC3339 时间"})
			return
		}
		in.CreatedBefore = parsed
	}

	result, err := h.botSvc.PurgeTemporary(in, scopeIDs, scope)
	if err != nil {
		if errors.Is(err, service.ErrBotPurgeNotConfirmed) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "CONFIRM_REQUIRED", "message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "PURGE_FAILED", "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}

// Batch 批量执行 set-behavior/start/stop/delete，经 gRPC 委托对应 Worker。
func (h *BotHandler) Batch(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermBotManage) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}

	var req batchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}

	action := service.BotBatchAction(req.Action)
	switch action {
	case service.BotBatchSetBehavior, service.BotBatchStart, service.BotBatchStop, service.BotBatchDelete:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "不支持的批量动作"})
		return
	}
	if len(req.IDs) == 0 && req.Filter == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "需指定 ids 或 filter"})
		return
	}
	if action == service.BotBatchSetBehavior && req.Behavior == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "set-behavior 需指定 behavior"})
		return
	}

	scopeIDs, scope, err := h.authz.AccessibleInstanceIDs(access)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}

	svcReq := service.BotBatchRequest{
		Action:   action,
		IDs:      req.IDs,
		Behavior: req.Behavior,
		Target:   req.Target,
	}
	if req.Filter != nil {
		f := req.Filter.ToFilter()
		svcReq.Filter = &f
	}

	res, err := h.botSvc.Batch(svcReq, scopeIDs, scope)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// Get Bot 详情。
func (h *BotHandler) Get(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}

	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		return
	}
	ok, err := h.authz.CanAccessBot(access, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "Bot 不存在"})
		return
	}

	bot, err := h.botSvc.GetByID(id)
	if err != nil {
		if errors.Is(err, service.ErrBotNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "Bot 不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	c.JSON(http.StatusOK, bot)
}

// Create 创建 Bot。非平台管理员只能为自己可访问实例创建。
func (h *BotHandler) Create(c *gin.Context) {
	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	if !access.HasPermission(service.PermBotManage) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}

	var req service.CreateBotRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}

	if !access.IsPlatformAdmin {
		ok, err := h.authz.CanAccessInstance(access, req.InstanceID)
		if err != nil || !ok {
			c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "无权为该实例创建 Bot"})
			return
		}
	}

	bot, err := h.botSvc.Create(req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "创建 Bot 失败"})
		return
	}
	c.JSON(http.StatusCreated, bot)
}

// Delete 删除 Bot。
//
// 与 UpdateBehavior / SendCommand / Batch 同口径：先过 `bot.manage` **权限节点**，
// 再过 CanManageBot（资源级 = 实例组归属）。
//
// 只做 CanManageBot 是不够的：它最终落到 CanManageInstance，而那个只看
// IsPlatformAdmin || CanAccessGroup，**根本不看 bot:manage**——缺这一行时，
// 只有 bot.read 的同组 viewer 也能删除 Bot（真会停连 + 软删记录）。
func (h *BotHandler) Delete(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}

	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		return
	}
	if !access.HasPermission(service.PermBotManage) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	ok, err := h.authz.CanManageBot(access, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "Bot 不存在"})
		return
	}

	if err := h.botSvc.Delete(id); err != nil {
		if errors.Is(err, service.ErrGameBusy) {
			gameError(c, err)
			return
		}
		if errors.Is(err, service.ErrBotFleetManaged) {
			c.JSON(http.StatusConflict, gin.H{"error": service.BotFleetManagedErrorCode, "message": err.Error()})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "DELETE_FAILED", "message": "未能停止 Bot，删除未完成"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

type updateBehaviorRequest struct {
	Behavior string  `json:"behavior" binding:"required"`
	Target   *string `json:"target"`
}

// UpdateBehavior 切换 Bot 行为模式。
func (h *BotHandler) UpdateBehavior(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}

	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		return
	}
	// 权限节点闸：与 Batch / Create 同口径（docs/API.md 声明 behavior 需 `bot:manage`）。
	//
	// 只做 CanManageBot（资源级）是不够的：它最终落到 CanManageInstance，
	// 而那个只看 IsPlatformAdmin || CanAccessGroup，**根本不看 bot:manage**。
	// 缺这一行时，有实例组访问权但未授予 bot:manage 的普通组员可以发消息/切行为，
	// 而同样操作走 /bots/batch 却被拒——同一类能力两条路一开一闭。
	if !access.HasPermission(service.PermBotManage) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	ok, err := h.authz.CanManageBot(access, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "Bot 不存在"})
		return
	}

	var req updateBehaviorRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	target := ""
	if req.Target != nil {
		target = *req.Target
	}
	if err := h.botSvc.UpdateBehavior(id, req.Behavior, target, req.Target != nil); err != nil {
		if errors.Is(err, service.ErrGameBusy) {
			gameError(c, err)
			return
		}
		if errors.Is(err, service.ErrBotFleetManaged) {
			c.JSON(http.StatusConflict, gin.H{"error": service.BotFleetManagedErrorCode, "message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已更新"})
}

type sendBotCommandRequest struct {
	Command string `json:"command" binding:"required"`
}

// SendCommand 向 Bot 下发聊天/控制命令。
func (h *BotHandler) SendCommand(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}

	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		return
	}
	// 权限节点闸：与 Batch / Create 同口径（docs/API.md 声明 command 需 `bot:manage`）。
	// 这是**下发游戏内命令**的路径，越权代价比读类接口高得多，因此不能只靠资源级判定。
	if !access.HasPermission(service.PermBotManage) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	ok, err := h.authz.CanManageBot(access, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "Bot 不存在"})
		return
	}

	var req sendBotCommandRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}

	if err := h.botSvc.SendCommand(id, req.Command); err != nil {
		if errors.Is(err, service.ErrGameBusy) {
			gameError(c, err)
			return
		}
		if errors.Is(err, service.ErrBotFleetManaged) {
			c.JSON(http.StatusConflict, gin.H{"error": service.BotFleetManagedErrorCode, "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrBotNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "Bot 不存在"})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "COMMAND_FAILED", "message": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已发送"})
}

// Events SSE 推送单个 Bot 的实时状态、聊天和行为事件。
func (h *BotHandler) Events(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}

	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermBotRead) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	ok, err := h.authz.CanAccessBot(access, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "Bot 不存在"})
		return
	}

	bot, grpcStream, err := h.botSvc.StreamEvents(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, service.ErrBotNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "Bot 不存在"})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "STREAM_UNAVAILABLE", "message": err.Error()})
		return
	}

	initBytes, err := json.Marshal(gin.H{"botId": bot.ID, "botUuid": bot.UUID})
	if err != nil {
		slog.Error("序列化 Bot SSE 初始帧失败", "botId", bot.ID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	fmt.Fprintf(c.Writer, "event: init\ndata: %s\n\n", initBytes)
	c.Writer.Flush()

	for {
		evt, err := grpcStream.Recv()
		if err != nil {
			slog.Debug("Bot 事件流结束", "botID", id, "err", err)
			return
		}
		payload := json.RawMessage(evt.Data)
		if !json.Valid(payload) {
			payload = json.RawMessage("{}")
		}
		data, err := json.Marshal(gin.H{
			"botId":     bot.ID,
			"botUuid":   evt.BotUuid,
			"type":      evt.Type,
			"data":      payload,
			"timestamp": evt.Timestamp,
		})
		if err != nil {
			continue
		}
		if _, err := fmt.Fprintf(c.Writer, "event: bot\ndata: %s\n\n", data); err != nil {
			slog.Debug("Bot 事件 SSE 写入失败", "botID", id, "err", err)
			return
		}
		c.Writer.Flush()
	}
}

func (h *BotHandler) RegisterRoutes(rg *gin.RouterGroup) {
	bots := rg.Group("/bots")
	{
		bots.GET("", h.List)
		bots.GET("/summary", h.Summary)
		bots.POST("", h.Create)
		bots.POST("/batch", h.Batch)
		// 静态路由必须先于 /bots/:id 注册，否则 "purge" 会被当成 id 吃掉。
		bots.POST("/purge", h.Purge)
		bots.GET("/:id/events", h.Events)
		bots.GET("/:id", h.Get)
		bots.DELETE("/:id", h.Delete)
		bots.POST("/:id/behavior", h.UpdateBehavior)
		bots.POST("/:id/command", h.SendCommand)
	}
}
