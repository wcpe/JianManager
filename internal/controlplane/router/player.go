package router

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// PlayerHandler 玩家管理路由处理器（实时玩家事件）。
type PlayerHandler struct {
	playerSvc *service.PlayerService
	eventSvc  *service.PlayerEventService
	authz     *service.AuthzService
	audit     *service.AuditService
}

// NewPlayerHandler 创建玩家管理路由处理器。
// eventSvc 提供探针经反向 WS 实时上报的玩家事件流与在线名册。
func NewPlayerHandler(playerSvc *service.PlayerService, eventSvc *service.PlayerEventService, authz *service.AuthzService, audit *service.AuditService) *PlayerHandler {
	return &PlayerHandler{playerSvc: playerSvc, eventSvc: eventSvc, authz: authz, audit: audit}
}

// playerActionRequest 踢/封/解封请求体（范围与原因均可选）。
type playerActionRequest struct {
	RecordUUID string `json:"recordUuid,omitempty"`
	Native     bool   `json:"native,omitempty"`
	// InstanceID 仅作用于单后端子服（最高优先级）。
	InstanceID uint `json:"instanceId"`
	// NetworkID 作用于一个群组内的后端子服。
	NetworkID uint `json:"networkId"`
	// Reason 封禁/踢出原因。
	Reason string `json:"reason"`
}

// Online 在线玩家列表（聚合可达后端 RCON 的 list，标注所在子服）。
func (h *PlayerHandler) Online(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !(access.Can("player.read") || access.Can("instance.read")) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	scopeIDs, scoped, err := h.authz.AccessibleInstanceIDs(access)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}
	res, err := h.playerSvc.OnlinePlayers(scopeIDs, scoped)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询在线玩家失败"})
		return
	}
	c.JSON(http.StatusOK, res)
}

// Kick 踢出玩家。
func (h *PlayerHandler) Kick(c *gin.Context) {
	h.action(c, "kick")
}

// Ban 封禁玩家。
func (h *PlayerHandler) Ban(c *gin.Context) {
	h.action(c, "ban")
}

// Unban 解封玩家。
func (h *PlayerHandler) Unban(c *gin.Context) {
	h.action(c, "unban")
}

// action 处理踢/封/解封：权限校验 → 作用域校验 → 执行 → 显式审计。
// 破坏性操作（kick/ban）经显式审计记录玩家名/范围/原因（自动审计中间件不识别玩家路由）。
func (h *PlayerHandler) action(c *gin.Context, kind string) {
	access := getAccess(c)
	if access == nil || !(access.Can("instance.operate") || access.Can("player.manage")) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	player := c.Param("name")

	var req playerActionRequest
	if kind == "unban" {
		// 台账解封和原生解封互斥。拒绝缺参和多段请求，不能因解析失败扩大到全局。
		decoder := json.NewDecoder(c.Request.Body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
			(req.Native == (strings.TrimSpace(req.RecordUUID) != "")) ||
			(req.InstanceID > 0 && req.NetworkID > 0) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "解封须指定唯一的封禁记录或显式原生操作"})
			return
		}
	} else if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
			return
		}
	}

	// 指定单实例/群组时校验访问权限（非平台管理员不得越权操作不可见实例）。
	if req.InstanceID > 0 {
		ok, err := h.authz.CanAccessInstance(access, req.InstanceID)
		if err != nil || !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
	}

	scopeIDs, scoped, err := h.authz.AccessibleInstanceIDs(access)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}
	scope := service.PlayerActionScope{InstanceID: req.InstanceID, NetworkID: req.NetworkID, Reason: req.Reason, RecordUUID: req.RecordUUID, Native: req.Native}

	var res *service.PlayerActionResult
	switch kind {
	case "kick":
		res, err = h.playerSvc.Kick(player, scope, scopeIDs, scoped)
	case "ban":
		res, err = h.playerSvc.Ban(player, scope, h.actorID(c), scopeIDs, scoped)
	case "unban":
		res, err = h.playerSvc.Unban(player, scope, scopeIDs, scoped)
	}
	if err != nil {
		if errors.Is(err, service.ErrPlayerActionPending) {
			c.JSON(http.StatusConflict, gin.H{"error": "PLAYER_ACTION_PENDING", "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrBanNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "BAN_NOT_FOUND", "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrNoReachableBackend) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "NO_REACHABLE_BACKEND", "message": "没有可达的后端子服"})
			return
		}
		if errors.Is(err, service.ErrInstanceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "BUSINESS_ERROR", "message": err.Error()})
		return
	}

	h.recordAudit(c, "player."+kind, player, req)
	c.JSON(http.StatusOK, res)
}

// Whitelist 查询单后端白名单。
func (h *PlayerHandler) Whitelist(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	res, err := h.playerSvc.Whitelist(id)
	if err != nil {
		if errors.Is(err, service.ErrInstanceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询白名单失败"})
		return
	}
	c.JSON(http.StatusOK, res)
}

// whitelistActionRequest 白名单增删请求体。
type whitelistActionRequest struct {
	Action string `json:"action" binding:"required"` // add | remove
	Player string `json:"player" binding:"required"`
}

// WhitelistAction 单后端白名单增删。
//
// 白名单是**写**操作：读侧只要求 player.read/instance.read，写侧必须另行具备
// instance.write 或 player.manage（API 契约同要求）。此前这里只调 canManageInstance，
// 那只是「组归属」判定，不查任何写权限节点——组只读 viewer 也能改白名单。
func (h *PlayerHandler) WhitelistAction(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !(access.Can("instance.write") || access.Can("player.manage")) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !canManageInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	var req whitelistActionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	item, err := h.playerSvc.WhitelistAction(id, req.Action, req.Player)
	if err != nil {
		if errors.Is(err, service.ErrWhitelistReadOnly) {
			h.recordAudit(c, "player.whitelist."+req.Action+".failed", req.Player, map[string]any{"instanceId": id, "error": err.Error()})
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "WHITELIST_READ_ONLY", "message": err.Error()})
			return
		}
		if errors.Is(err, service.ErrInstanceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "BUSINESS_ERROR", "message": err.Error()})
		return
	}
	// 探针不可达/超时属于「命令没下达」，不能报成功：前端按 HTTP 成功提示并在添加时清空输入。
	// 这里把单项失败转成非 2xx，同时保留 item 让调用方看到具体原因。
	if item != nil && !item.OK {
		h.recordAudit(c, "player.whitelist."+req.Action+".failed", req.Player, map[string]any{"instanceId": id, "error": item.Error})
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error":   "PROBE_UNAVAILABLE",
			"message": "探针不可达，白名单未变更",
			"item":    item,
		})
		return
	}
	h.recordAudit(c, "player.whitelist."+req.Action, req.Player, map[string]any{"instanceId": id})
	c.JSON(http.StatusOK, item)
}

// Bans 封禁记录查询。
func (h *PlayerHandler) Bans(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !(access.Can("player.read") || access.Can("instance.read")) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	var filter service.BanFilter
	// 台账收敛到调用者可见范围：不传 ScopeIDs 时 ListBans 会把全平台的封禁记录
	// （含其他组的玩家名、原因、操作人）都返回给任意持有 player.read 的用户。
	scopeIDs, scoped, serr := h.authz.AccessibleInstanceIDs(access)
	if serr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}
	filter.ScopeIDs = scopeIDs
	filter.Scoped = scoped
	if v := c.Query("player"); v != "" {
		filter.PlayerName = &v
	}
	if c.Query("active") == "true" {
		filter.ActiveOnly = true
	}
	if v := c.Query("limit"); v != "" {
		if n, e := strconv.Atoi(v); e == nil {
			filter.Limit = n
		}
	}
	// 封禁台账是「谁对哪个范围封了谁」，必须按调用者可见范围收敛：
	// 否则只属于组 A 的用户能读到组 B 实例上的封禁、原因与操作者。
	scopeIDs, scoped, err := h.authz.AccessibleInstanceIDs(access)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}
	filter.ScopeIDs = scopeIDs
	filter.Scoped = scoped
	bans, err := h.playerSvc.ListBans(filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询封禁记录失败"})
		return
	}
	c.JSON(http.StatusOK, bans)
}

// PlayersEvents SSE 推送某实例（及其后端子服）的实时玩家事件（join/quit/chat/cross_server）。
// 仅订阅当前实例的事件（按实例 UUID 过滤），探针未连入时事件流为空，前端据此降级提示。
// 首帧附带当前在线名册快照，使前端打开即见在线列表（之后由事件流实时增量）。
func (h *PlayerHandler) PlayersEvents(c *gin.Context) {
	if h.eventSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "UNAVAILABLE", "message": "玩家事件服务未启用"})
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	instanceUUID, err := h.eventSvc.InstanceUUIDByID(c.Request.Context(), id)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "服务器内部错误"})
		return
	}
	if instanceUUID == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	ch, unsub := h.eventSvc.Subscribe(instanceUUID)
	defer unsub()

	// 初始帧：当前探针连接状态 + 在线名册快照，前端据此渲染初始在线列表与未连入提示。
	snapshot := h.eventSvc.LiveRoster(instanceUUID)
	initBytes, err := json.Marshal(snapshot)
	if err != nil {
		slog.Error("序列化玩家 SSE 初始帧失败", "instanceUUID", instanceUUID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	if _, err := fmt.Fprintf(c.Writer, "event: init\ndata: %s\n\n", initBytes); err != nil {
		return
	}
	c.Writer.Flush()

	if snapshot.Incomplete {
		h.eventSvc.RequestRosterSync(instanceUUID, h.playerSvc)
	}
	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			if evt.RosterReset || evt.Type == "connected" || evt.Type == "heartbeat" {
				h.eventSvc.RequestRosterSync(instanceUUID, h.playerSvc)
			}
			eventName, payload := "player", any(evt)
			if evt.Roster != nil {
				eventName, payload = "roster", evt.Roster
			}
			data, err := json.Marshal(payload)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", eventName, data); err != nil {
				slog.Debug("玩家事件 SSE 写入失败", "err", err)
				return
			}
			c.Writer.Flush()
		}
	}
}

// actorID 取当前操作用户 ID。
func (h *PlayerHandler) actorID(c *gin.Context) uint {
	uid, _ := c.Get(middleware.CtxUserID)
	id, _ := uid.(uint)
	return id
}

// recordAudit 记录玩家管理破坏性操作的审计日志（玩家名 + 范围/原因）。
func (h *PlayerHandler) recordAudit(c *gin.Context, action, player string, detail any) {
	if h.audit == nil {
		return
	}
	payload := map[string]any{"player": player, "detail": detail}
	h.audit.RecordSafe(h.actorID(c), action, "player", player, marshalAuditDetail(payload), c.ClientIP())
}

// RegisterRoutes 注册玩家管理路由。
func (h *PlayerHandler) RegisterRoutes(rg *gin.RouterGroup) {
	rg.GET("/players", h.Online)
	rg.GET("/instances/:id/players/events", h.PlayersEvents)
	rg.POST("/players/:name/kick", h.Kick)
	rg.POST("/players/:name/ban", h.Ban)
	rg.POST("/players/:name/unban", h.Unban)
	rg.GET("/instances/:id/whitelist", h.Whitelist)
	rg.POST("/instances/:id/whitelist", h.WhitelistAction)
	rg.GET("/bans", h.Bans)
}
