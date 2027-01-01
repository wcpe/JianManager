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
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// BotStressSessionHandler Bot 压测会话路由处理器。
type BotStressSessionHandler struct {
	routeFiles service.BotRouteFiles
	svc        *service.BotStressSessionService
	authz      *service.AuthzService
	preflight  *service.BotLoadPreflightService
	execution  *service.BotLoadExecutionService
	report     *service.BotLoadReportService
	metrics    *service.BotLoadMetricSampler
	projection *service.BotLoadProjectionService
	actions    *service.ActionResultService
	audit      *service.AuditService
}

// NewBotStressSessionHandler 创建 Bot 压测会话路由处理器。
// report 可为 nil：此时 report/stream 端点返回 404 功能未启用。
// metrics 可为 nil：此时 metrics 端点返回 404。
// projection 可为 nil：此时 failures/events 端点返回 404。
// actions 可为 nil：此时 actions 端点返回 404。
func NewBotStressSessionHandler(svc *service.BotStressSessionService, authz *service.AuthzService, preflight *service.BotLoadPreflightService, execution *service.BotLoadExecutionService, report *service.BotLoadReportService, metrics *service.BotLoadMetricSampler, projection *service.BotLoadProjectionService, actions *service.ActionResultService, audit *service.AuditService) *BotStressSessionHandler {
	return &BotStressSessionHandler{svc: svc, authz: authz, preflight: preflight, execution: execution, report: report, metrics: metrics, projection: projection, actions: actions, audit: audit}
}

// Create 创建压测会话。
func (h *BotStressSessionHandler) Create(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermBotManage) {
		err := errors.New("权限不足")
		h.recordRunAudit(c, "bot_load.run.create", 0, createRunAuditDetail(c, nil), err)
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}

	var req service.CreateBotStressSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		auditErr := service.ErrBotStressSessionInvalid
		h.recordRunAudit(c, "bot_load.run.create", 0, createRunAuditDetail(c, &req), auditErr)
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	if !access.IsPlatformAdmin {
		ok, err := h.authz.CanManageInstance(access, req.InstanceID)
		if err != nil || !ok {
			auditErr := errors.New("无权为该实例创建压测会话")
			h.recordRunAudit(c, "bot_load.run.create", 0, createRunAuditDetail(c, &req), auditErr)
			c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "无权为该实例创建压测会话"})
			return
		}
	}

	if _, ok := h.validateRoute(c, req.InstanceID, string(req.Config)); !ok {
		return
	}
	view, err := h.svc.Create(req)
	targetID := uint(0)
	if view != nil {
		targetID = view.ID
	}
	h.recordRunAudit(c, "bot_load.run.create", targetID, createRunAuditDetail(c, &req), err)
	if err != nil {
		writeBotStressSessionError(c, err)
		return
	}
	c.JSON(http.StatusCreated, view)
}

// List 查询压测会话列表。
func (h *BotStressSessionHandler) List(c *gin.Context) {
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
	query := service.BotStressSessionListQuery{Page: page, PageSize: pageSize, Q: strings.TrimSpace(c.Query("q")), RunState: c.Query("runState")}
	if raw := c.Query("instanceId"); raw != "" {
		id, parseErr := strconv.ParseUint(raw, 10, 63)
		if parseErr != nil || id == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "实例编号无效"})
			return
		}
		query.InstanceID = uint(id)
	}
	if utf8.RuneCountInString(query.Q) > 128 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "搜索条件过长"})
		return
	}
	res, err := h.svc.List(query, scopeIDs, scope)
	if errors.Is(err, service.ErrBotStressSessionInvalid) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "会话筛选无效"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}
	c.JSON(http.StatusOK, res)
}

// Get 查询压测会话详情。
func (h *BotStressSessionHandler) Get(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !h.canReadSession(c, id) {
		return
	}
	view, err := h.svc.Get(id)
	if err != nil {
		writeBotStressSessionError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

type botLoadPreflightRequest struct {
	ExecutorNodeIDs             []uint `json:"executorNodeIds"`
	ConnectRatePerSecondPerNode int    `json:"connectRatePerSecondPerNode"`
}

// Preflight 校验请求并调用共享预检核心，容量不足仍返回 200 ready=false。
func (h *BotStressSessionHandler) Preflight(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	session, ok := h.loadManagedSession(c, id)
	if !ok {
		return
	}
	if session.Status != model.BotStressSessionPending && session.Status != model.BotStressSessionError {
		writeBotLoadError(c, fmt.Errorf("%w: 当前状态为 %s", service.ErrBotLoadInvalidState, session.Status))
		return
	}
	localNodeID, ok := h.validateRoute(c, session.InstanceID, session.Config)
	if !ok {
		return
	}
	var req botLoadPreflightRequest
	if err := bindOptionalJSON(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	nodeIDs, err := normalizeExecutorNodeIDs(req.ExecutorNodeIDs)
	if err != nil || (req.ConnectRatePerSecondPerNode != 0 && (req.ConnectRatePerSecondPerNode < 1 || req.ConnectRatePerSecondPerNode > 50)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "预检参数无效"})
		return
	}
	if localNodeID != 0 {
		if len(nodeIDs) > 0 && (len(nodeIDs) != 1 || nodeIDs[0] != localNodeID) {
			c.JSON(http.StatusConflict, gin.H{"error": "BOT_ROUTE_CHANGED", "message": "代理只监听回环地址，请在代理所在节点发压"})
			return
		}
		nodeIDs = []uint{localNodeID}
	}
	result, err := h.preflight.Preflight(c.Request.Context(), session, service.BotLoadPreflightInput{
		TargetBots: session.BotCount, ExecutorNodeIDs: nodeIDs,
		ConnectRatePerSecondPerNode: req.ConnectRatePerSecondPerNode,
		Probe:                       service.BotLoadProbeStatus{InstanceID: session.InstanceID, InstanceUUID: session.Instance.UUID},
	})
	h.recordRunAudit(c, "bot_load.run.preflight", id, preflightAuditDetail(result, nodeIDs, req.ConnectRatePerSecondPerNode), err)
	if err != nil {
		writeBotLoadError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

type botLoadStartRequest struct {
	PlanToken string `json:"planToken"`
}

// Start 使用短期计划令牌启动；旧 V1 空 body 仅允许内部目标节点单节点预检。
func (h *BotStressSessionHandler) Start(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	if h.preflight == nil || h.execution == nil {
		h.startLegacyService(c, id)
		return
	}
	session, ok := h.loadManagedSession(c, id)
	if !ok {
		return
	}
	localNodeID, ok := h.validateRoute(c, session.InstanceID, session.Config)
	if !ok {
		return
	}
	if localNodeID != 0 {
		plan, planErr := service.DecodeBotLoadAllocationPlan(session.AllocationPlan)
		if planErr != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "BOT_ROUTE_CHANGED", "message": "请在代理所在节点重新预检"})
			return
		}
		for _, a := range plan.Allocations {
			if a.ExecutorNodeID != localNodeID {
				c.JSON(http.StatusConflict, gin.H{"error": "BOT_ROUTE_CHANGED", "message": "代理节点已变化，请重新预检"})
				return
			}
		}
	}
	var req botLoadStartRequest
	if err := bindOptionalJSON(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	legacyCompat := false
	if strings.TrimSpace(req.PlanToken) == "" {
		if !service.IsLegacyBotStressSession(session) {
			err = service.ErrBotLoadCapacityChanged
		} else {
			legacyCompat = true
			req.PlanToken, err = h.preflightLegacySession(c, session)
		}
	}
	if err == nil {
		_, err = h.execution.Start(c.Request.Context(), id, req.PlanToken)
	}
	if err != nil {
		h.recordRunAudit(c, "bot_load.run.start", id, gin.H{"legacyCompat": legacyCompat}, err)
		writeBotLoadError(c, err)
		return
	}
	view, err := h.svc.Get(id)
	h.recordRunAudit(c, "bot_load.run.start", id, startAuditDetail(view, legacyCompat), err)
	if err != nil {
		writeBotLoadError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, view)
}

type botLoadStopRequest struct {
	Reason string `json:"reason"`
}

// Stop 接受可选原因并调用分布式执行服务后台按节点停止。
func (h *BotStressSessionHandler) Stop(c *gin.Context) {
	h.endRun(c, false)
}

// Cancel 保留取消意图，运行中会话回收完成后应为 cancelled 而非 completed。
func (h *BotStressSessionHandler) Cancel(c *gin.Context) {
	h.endRun(c, true)
}

func (h *BotStressSessionHandler) endRun(c *gin.Context, cancelRun bool) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	if h.execution == nil && !cancelRun {
		h.stopLegacyService(c, id)
		return
	}
	if _, ok := h.loadManagedSession(c, id); !ok {
		return
	}
	if h.execution == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "NOT_IMPLEMENTED", "message": "分布式执行服务未装配"})
		return
	}
	var req botLoadStopRequest
	if err := bindOptionalJSON(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	if utf8.RuneCountInString(req.Reason) > 255 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "reason 最长 255 个字符"})
		return
	}
	action := "bot_load.run.stop"
	if cancelRun {
		action = "bot_load.run.cancel"
		_, err = h.execution.Cancel(c.Request.Context(), id, req.Reason)
	} else {
		_, err = h.execution.Stop(c.Request.Context(), id, req.Reason)
	}
	if err != nil {
		h.recordRunAudit(c, action, id, gin.H{"reasonLength": utf8.RuneCountInString(req.Reason)}, err)
		writeBotLoadError(c, err)
		return
	}
	view, err := h.svc.Get(id)
	detail := gin.H{"reasonLength": utf8.RuneCountInString(req.Reason)}
	if view != nil {
		detail["status"] = view.Status
		detail["batchCount"] = len(view.Batches)
	}
	h.recordRunAudit(c, action, id, detail, err)
	if err != nil {
		writeBotLoadError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, view)
}

// RetryFailed 只重试失败 Bot 子集；requestId 审计幂等。
func (h *BotStressSessionHandler) RetryFailed(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	if h.execution == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "NOT_IMPLEMENTED", "message": "分布式执行服务未装配"})
		return
	}
	if _, ok := h.loadManagedSession(c, id); !ok {
		return
	}
	var req service.BotLoadRetryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	result, err := h.execution.RetryFailed(c.Request.Context(), id, req)
	// 这里**不再**用同一 action/target/requestId 补写审计。
	//
	// service 已经写过一条带完整 result 的幂等审计；handler 再写一条同名但无 result 的记录，
	// 会让「同 requestId 重放」按 id DESC 取到后者，解出零值回执（看起来像什么都没做，
	// 实际第一次已经下发）。失败路径 service 也会写（failed=true），这里同样不需要重复。
	if err != nil {
		writeBotLoadError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, result)
}

func (h *BotStressSessionHandler) preflightLegacySession(c *gin.Context, session *model.BotStressSession) (string, error) {
	result, err := h.preflight.Preflight(c.Request.Context(), session, service.BotLoadPreflightInput{
		TargetBots: session.BotCount, ExecutorNodeIDs: []uint{session.Instance.NodeID},
		Probe: service.BotLoadProbeStatus{InstanceID: session.InstanceID, InstanceUUID: session.Instance.UUID},
	})
	if err != nil {
		return "", err
	}
	if result.Ready {
		return result.PlanToken, nil
	}
	return "", botLoadBlockerError(result.Blockers)
}

func botLoadBlockerError(blockers []service.BotLoadIssue) error {
	if len(blockers) == 0 {
		return service.ErrBotLoadCapacityChanged
	}
	blocker := blockers[0]
	switch blocker.Code {
	case service.BotLoadCapacityInsufficientCode:
		return fmt.Errorf("%w: %s", service.ErrBotLoadCapacityInsufficient, blocker.Message)
	case service.BotLoadNodeUnavailableCode:
		return fmt.Errorf("%w: %s", service.ErrBotLoadNodeUnavailable, blocker.Message)
	case service.BotLoadProbeRequiredCode:
		return &botLoadHTTPError{status: http.StatusUnprocessableEntity, code: service.BotLoadProbeRequiredCode, message: blocker.Message}
	default:
		return service.ErrBotLoadCapacityChanged
	}
}

func normalizeExecutorNodeIDs(ids []uint) ([]uint, error) {
	seen := make(map[uint]struct{}, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			return nil, service.ErrBotLoadPreflightInvalid
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) > 256 {
		return nil, service.ErrBotLoadPreflightInvalid
	}
	return out, nil
}

func bindOptionalJSON(c *gin.Context, target any) error {
	err := c.ShouldBindJSON(target)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (h *BotStressSessionHandler) loadManagedSession(c *gin.Context, id uint) (*model.BotStressSession, bool) {
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermBotManage) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return nil, false
	}
	session, err := h.svc.LoadForBotLoad(c.Request.Context(), id)
	if err != nil {
		writeBotStressSessionError(c, err)
		return nil, false
	}
	ok, err := h.authz.CanManageInstance(access, session.InstanceID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return nil, false
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "压测会话不存在"})
		return nil, false
	}
	return session, true
}

func (h *BotStressSessionHandler) canReadSession(c *gin.Context, id uint) bool {
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermBotRead) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return false
	}
	session, err := h.svc.LoadForBotLoad(c.Request.Context(), id)
	if err != nil {
		writeBotStressSessionError(c, err)
		return false
	}
	ok, err := h.authz.CanAccessInstance(access, session.InstanceID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return false
	}
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "压测会话不存在"})
		return false
	}
	return true
}

func (h *BotStressSessionHandler) startLegacyService(c *gin.Context, id uint) {
	if !h.canManageSession(c, id) {
		return
	}
	view, err := h.svc.Start(id)
	if err != nil {
		writeBotStressSessionError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (h *BotStressSessionHandler) stopLegacyService(c *gin.Context, id uint) {
	if !h.canManageSession(c, id) {
		return
	}
	view, err := h.svc.Stop(id)
	if err != nil {
		writeBotStressSessionError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (h *BotStressSessionHandler) canManageSession(c *gin.Context, id uint) bool {
	_, ok := h.loadManagedSession(c, id)
	return ok
}

func preflightAuditDetail(result *service.BotLoadPreflightResult, nodeIDs []uint, rate int) gin.H {
	detail := gin.H{"executorNodeCount": len(nodeIDs), "connectRatePerSecondPerNode": rate}
	if result == nil {
		return detail
	}
	codes := make([]string, 0, len(result.Blockers))
	for _, blocker := range result.Blockers {
		codes = append(codes, blocker.Code)
	}
	detail["ready"] = result.Ready
	detail["targetBots"] = result.TargetBots
	detail["allocationCount"] = len(result.Allocations)
	detail["blockers"] = codes
	return detail
}

func startAuditDetail(view *service.BotStressSessionView, legacyCompat bool) gin.H {
	detail := gin.H{"legacyCompat": legacyCompat}
	if view != nil {
		detail["status"] = view.Status
		detail["allocationCount"] = len(view.Allocations)
		detail["batchCount"] = len(view.Batches)
	}
	return detail
}

func createRunAuditDetail(c *gin.Context, req *service.CreateBotStressSessionRequest) gin.H {
	detail := gin.H{"endpoint": "canonical"}
	if c != nil && strings.HasSuffix(c.FullPath(), "/stress-test") {
		detail["endpoint"] = "alias"
	}
	if req != nil {
		detail["instanceId"] = req.InstanceID
		detail["targetBots"] = req.Count
	}
	return detail
}

func (h *BotStressSessionHandler) recordRunAudit(c *gin.Context, action string, id uint, detail any, operationErr error) {
	if h.audit == nil {
		return
	}
	errMessage := ""
	if operationErr != nil {
		errMessage = operationErr.Error()
	}
	h.audit.RecordResultSafe(getUserID(c), action, "bot_load_run", strconv.FormatUint(uint64(id), 10), marshalAuditDetail(detail), c.ClientIP(), operationErr == nil, errMessage)
}

type botLoadHTTPError struct {
	status  int
	code    string
	message string
}

func (e *botLoadHTTPError) Error() string { return e.message }

func writeBotLoadError(c *gin.Context, err error) {
	var responseErr *botLoadHTTPError
	var scenarioErr *service.ScenarioValidationError
	switch {
	case errors.As(err, &scenarioErr):
		writeBotScenarioValidationError(c, scenarioErr)
	case errors.As(err, &responseErr):
		c.JSON(responseErr.status, gin.H{"error": responseErr.code, "message": responseErr.message})
	case errors.Is(err, service.ErrBotStressSessionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "压测会话不存在"})
	case errors.Is(err, service.ErrBotLoadInvalidState), errors.Is(err, service.ErrBotStressSessionInvalid):
		c.JSON(http.StatusConflict, gin.H{"error": "BOT_LOAD_INVALID_STATE", "message": err.Error()})
	case errors.Is(err, service.ErrBotLoadCapacityChanged):
		c.JSON(http.StatusConflict, gin.H{"error": service.BotLoadCapacityChangedCode, "message": "容量计划已变化，请重新预检"})
	case errors.Is(err, service.ErrBotLoadCapacityInsufficient):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": service.BotLoadCapacityInsufficientCode, "message": err.Error()})
	case errors.Is(err, service.ErrBotLoadNodeUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": service.BotLoadNodeUnavailableCode, "message": err.Error()})
	case errors.Is(err, service.ErrBotLoadPreflightInvalid), errors.Is(err, service.ErrBotLoadConfigInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
	default:
		// botLoadValidationError 等参数错误映射 400。
		if err != nil && (strings.Contains(err.Error(), "requestId") || strings.Contains(err.Error(), "不能为空") || strings.Contains(err.Error(), "必须是")) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "Bot 负载操作失败"})
	}
}

func writeBotStressSessionError(c *gin.Context, err error) {
	var scenarioErr *service.ScenarioValidationError
	var commandErr *service.CommandScheduleValidationError
	switch {
	case errors.As(err, &scenarioErr):
		writeBotScenarioValidationError(c, scenarioErr)
	case errors.As(err, &commandErr):
		writeBotCommandScheduleValidationError(c, commandErr)
	case errors.Is(err, service.ErrBotLoadProfileInvalid):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": service.BotLoadProfileInvalidCode, "message": err.Error()})
	case errors.Is(err, service.ErrBotLoadThresholdsInvalid):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": service.BotLoadThresholdsInvalidCode, "message": err.Error()})
	case errors.Is(err, service.ErrBotStressSessionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "压测会话不存在"})
	case errors.Is(err, service.ErrBotStressSessionInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "压测会话操作失败"})
	}
}

func writeBotScenarioValidationError(c *gin.Context, err *service.ScenarioValidationError) {
	c.JSON(http.StatusUnprocessableEntity, gin.H{
		"error":   service.BotLoadScenarioInvalidCode,
		"message": "场景校验失败",
		"details": gin.H{"path": err.Path, "message": err.Message},
	})
}

func writeBotCommandScheduleValidationError(c *gin.Context, err *service.CommandScheduleValidationError) {
	c.JSON(http.StatusUnprocessableEntity, gin.H{
		"error":   service.BotLoadScenarioInvalidCode,
		"message": "命令计划校验失败",
		"details": gin.H{"path": err.Path, "message": err.Message},
	})
}

// RegisterRoutes 注册压测会话路由。
func (h *BotStressSessionHandler) RegisterRoutes(rg *gin.RouterGroup) {
	rg.GET("/bots/route-check", h.RouteCheck)
	rg.POST("/bots/stress-test", h.Create)
	sessions := rg.Group("/bots/stress-sessions")
	{
		sessions.POST("", h.Create)
		sessions.GET("", h.List)
		sessions.GET("/:id", h.Get)
		if h.preflight != nil {
			sessions.POST("/:id/preflight", h.Preflight)
		}
		sessions.POST("/:id/start", h.Start)
		sessions.POST("/:id/stop", h.Stop)
		sessions.POST("/:id/cancel", h.Cancel)
		if h.execution != nil {
			sessions.POST("/:id/retry-failed", h.RetryFailed)
		}
		// 终态报告 + SSE + 指标 + bots/failures/events 投影。
		sessions.GET("/:id/report", h.Report)
		sessions.GET("/:id/stream", h.Stream)
		sessions.GET("/:id/metrics", h.Metrics)
		sessions.GET("/:id/bots", h.Bots)
		sessions.GET("/:id/actions", h.Actions)
		sessions.GET("/:id/failures", h.Failures)
		sessions.GET("/:id/events", h.Events)
	}
}

// Bots 投影会话关联 Bot 列表。
func (h *BotStressSessionHandler) Bots(c *gin.Context) {
	if h.projection == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "Bot 投影未启用"})
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !h.canReadSession(c, id) {
		return
	}
	q := service.ListBotsQuery{
		Page: parseQueryInt(c, "page", 1), PageSize: parseQueryInt(c, "pageSize", 20),
		Q: c.Query("q"), Status: c.Query("status"), StepID: c.Query("stepId"), ErrorCode: c.Query("errorCode"),
	}
	if raw := strings.TrimSpace(c.Query("executorNodeId")); raw != "" {
		if n, pErr := strconv.ParseUint(raw, 10, 64); pErr == nil {
			u := uint(n)
			q.ExecutorNodeID = &u
		}
	}
	res, perr := h.projection.ListBots(c.Request.Context(), id, q)
	if perr != nil {
		writeBotLoadProjectionError(c, perr)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Actions 投影会话动作账本：每个 Bot 每步的尝试、状态与 Worker 回执原文。
func (h *BotStressSessionHandler) Actions(c *gin.Context) {
	if h.actions == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "动作账本未启用"})
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !h.canReadSession(c, id) {
		return
	}
	q := service.BotLoadActionFilter{
		Page: parseQueryInt(c, "page", 1), PageSize: parseQueryInt(c, "pageSize", 20),
		BotUUID: c.Query("botUuid"), StepID: c.Query("stepId"), Status: c.Query("status"),
	}
	res, listErr := h.actions.ListActions(c.Request.Context(), id, q)
	if listErr != nil {
		writeBotStressSessionError(c, listErr)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Failures 投影会话失败项。
func (h *BotStressSessionHandler) Failures(c *gin.Context) {
	if h.projection == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "失败投影未启用"})
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !h.canReadSession(c, id) {
		return
	}
	q := service.ListFailuresQuery{
		Page: parseQueryInt(c, "page", 1), PageSize: parseQueryInt(c, "pageSize", 20),
		Category: c.Query("category"), ErrorCode: c.Query("errorCode"),
		BotUUID: c.Query("botUuid"), StepID: c.Query("stepId"),
	}
	if raw := strings.TrimSpace(c.Query("executorNodeId")); raw != "" {
		if n, pErr := strconv.ParseUint(raw, 10, 64); pErr == nil {
			u := uint(n)
			q.ExecutorNodeID = &u
		}
	}
	if from, to, ok := parseOptionalTimeRange(c); !ok {
		return
	} else {
		q.From, q.To = from, to
	}
	res, err := h.projection.ListFailures(c.Request.Context(), id, q)
	if err != nil {
		writeBotLoadProjectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Events 投影运行历史事件。
func (h *BotStressSessionHandler) Events(c *gin.Context) {
	if h.projection == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "事件投影未启用"})
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !h.canReadSession(c, id) {
		return
	}
	q := service.ListEventsQuery{
		Page: parseQueryInt(c, "page", 1), PageSize: parseQueryInt(c, "pageSize", 20),
		Type: c.Query("type"), EventID: c.Query("eventId"), ActionRunID: c.Query("actionRunId"),
		BotUUID: c.Query("botUuid"), StepID: c.Query("stepId"), SnapshotEventID: c.Query("snapshotEventId"),
	}
	if raw := strings.TrimSpace(c.Query("executorNodeId")); raw != "" {
		if n, pErr := strconv.ParseUint(raw, 10, 64); pErr == nil {
			u := uint(n)
			q.ExecutorNodeID = &u
		}
	}
	if from, to, ok := parseOptionalTimeRange(c); !ok {
		return
	} else {
		q.From, q.To = from, to
	}
	res, err := h.projection.ListEvents(c.Request.Context(), id, q)
	if err != nil {
		writeBotLoadProjectionError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func parseQueryInt(c *gin.Context, key string, def int) int {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}

func parseOptionalTimeRange(c *gin.Context) (from, to *time.Time, ok bool) {
	if raw := strings.TrimSpace(c.Query("from")); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "from 须为 RFC3339"})
			return nil, nil, false
		}
		from = &t
	}
	if raw := strings.TrimSpace(c.Query("to")); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "to 须为 RFC3339"})
			return nil, nil, false
		}
		to = &t
	}
	return from, to, true
}

func writeBotLoadProjectionError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrBotStressSessionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "压测会话不存在"})
	case errors.Is(err, service.ErrBotStressSessionInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
	}
}

// Metrics 读取 5s 聚合指标样本：?from&to&resolution=raw|15s|1m|5m。
func (h *BotStressSessionHandler) Metrics(c *gin.Context) {
	if h.metrics == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "指标功能未启用"})
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !h.canReadSession(c, id) {
		return
	}
	var fromPtr, toPtr *time.Time
	if raw := strings.TrimSpace(c.Query("from")); raw != "" {
		t, pErr := time.Parse(time.RFC3339, raw)
		if pErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "from 须为 RFC3339"})
			return
		}
		fromPtr = &t
	}
	if raw := strings.TrimSpace(c.Query("to")); raw != "" {
		t, pErr := time.Parse(time.RFC3339, raw)
		if pErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "to 须为 RFC3339"})
			return
		}
		toPtr = &t
	}
	res, err := h.metrics.ListMetrics(c.Request.Context(), id, fromPtr, toPtr, c.Query("resolution"))
	if err != nil {
		if errors.Is(err, service.ErrBotStressSessionNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "压测会话不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询指标失败"})
		return
	}
	c.JSON(http.StatusOK, res)
}

// Report 导出终态运行报告：?format=json|csv 必填。
func (h *BotStressSessionHandler) Report(c *gin.Context) {
	if h.report == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "报告功能未启用"})
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	format := strings.ToLower(strings.TrimSpace(c.Query("format")))
	if format != "json" && format != "csv" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "format 必填且仅支持 json 或 csv"})
		return
	}
	if !h.canReadSession(c, id) {
		return
	}
	rep, err := h.report.BuildJSON(id)
	if err != nil {
		h.recordRunAudit(c, "bot_load.report.export", id, gin.H{"format": format}, err)
		writeBotLoadReportError(c, err)
		return
	}
	switch format {
	case "json":
		h.recordRunAudit(c, "bot_load.report.export", id, gin.H{
			"format": format, "runState": rep.Run.RunState, "verdict": rep.Run.Verdict,
		}, nil)
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="bot-load-%s.json"`, rep.Run.UUID))
		c.JSON(http.StatusOK, rep)
	case "csv":
		raw, err := service.BuildBotLoadReportCSV(rep)
		if err != nil {
			h.recordRunAudit(c, "bot_load.report.export", id, gin.H{"format": format}, err)
			writeBotLoadReportError(c, err)
			return
		}
		h.recordRunAudit(c, "bot_load.report.export", id, gin.H{
			"format": format, "runState": rep.Run.RunState, "verdict": rep.Run.Verdict,
		}, nil)
		c.Header("Content-Type", "text/csv; charset=utf-8")
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="bot-load-%s.csv"`, rep.Run.UUID))
		c.Data(http.StatusOK, "text/csv; charset=utf-8", raw)
	}
}

// Stream 会话 SSE（372）：对齐前端 init/counts/metric/complete。
func (h *BotStressSessionHandler) Stream(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !h.canReadSession(c, id) {
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	writeSSE := func(event string, payload any) bool {
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			return false
		}
		if _, wErr := fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event, raw); wErr != nil {
			return false
		}
		c.Writer.Flush()
		return true
	}

	// 兼容旧客户端：仍发 connected 握手帧。
	if !writeSSE("connected", gin.H{"sessionId": id, "ts": time.Now().UTC().UnixMilli()}) {
		return
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	ctx := c.Request.Context()
	var lastMetricTS string
	var lastHistoryID uint
	// 首帧立即推 init + counts（+ metric 若有）。
	if done := h.writeSessionStreamAligned(c, id, writeSSE, &lastMetricTS, true); done {
		return
	}
	// 首帧也推送已有 history（init 之后）。
	lastHistoryID = h.pushHistoryFrames(c, id, writeSSE, lastHistoryID)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if done := h.writeSessionStreamAligned(c, id, writeSSE, &lastMetricTS, false); done {
				return
			}
			lastHistoryID = h.pushHistoryFrames(c, id, writeSSE, lastHistoryID)
		}
	}
}

// pushHistoryFrames 推送 id > lastID 的运行事件为 history 帧，返回新的最大 eventId。
func (h *BotStressSessionHandler) pushHistoryFrames(c *gin.Context, id uint, writeSSE func(string, any) bool, lastID uint) uint {
	if h.projection == nil {
		return lastID
	}
	events, err := h.projection.RecentEvents(c.Request.Context(), id, 50)
	if err != nil || len(events) == 0 {
		return lastID
	}
	// RecentEvents 按 id DESC 返回；反转后按 id 升序推送，便于前端追加。
	maxID := lastID
	pending := make([]model.BotLoadRunEvent, 0, len(events))
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].ID <= lastID {
			continue
		}
		pending = append(pending, events[i])
	}
	for _, ev := range pending {
		frame := gin.H{
			"eventId":   strconv.FormatUint(uint64(ev.ID), 10),
			"runId":     id,
			"runUuid":   ev.RunUUID,
			"timestamp": ev.OccurredAt.UTC().Format(time.RFC3339Nano),
			"type":      string(ev.Type),
			"payload":   json.RawMessage(ev.PayloadJSON),
		}
		if !writeSSE("history", frame) {
			return maxID
		}
		if ev.ID > maxID {
			maxID = ev.ID
		}
	}
	return maxID
}

// writeSessionStreamAligned 推送契约帧；返回 true 表示应关闭流（终态 complete 或硬错误）。
func (h *BotStressSessionHandler) writeSessionStreamAligned(c *gin.Context, id uint, writeSSE func(string, any) bool, lastMetricTS *string, first bool) bool {
	view, err := h.svc.Get(id)
	if err != nil {
		if errors.Is(err, service.ErrBotStressSessionNotFound) {
			_ = writeSSE("error", gin.H{"error": "NOT_FOUND", "message": "压测会话不存在"})
			return true
		}
		slog.Debug("压测 SSE 读取会话失败", "id", id, "err", err)
		return false
	}

	// 无 metrics 采样器时退回旧 snapshot，避免空指针。
	if h.metrics == nil {
		return !h.writeSessionStreamSnapshot(c, id, writeSSE)
	}

	snap, err := h.metrics.ProjectStreamSnapshot(c.Request.Context(), id, view)
	if err != nil {
		slog.Debug("压测 SSE 投影失败", "id", id, "err", err)
		return false
	}
	ts := snap.Timestamp.UTC().Format(time.RFC3339Nano)

	if first {
		if !writeSSE("init", gin.H{
			"run":         snap.Run,
			"lastEventId": "0",
		}) {
			return true
		}
	} else if snap.RunState != "" {
		// 周期同步 run-state，便于前端状态条刷新。
		if !writeSSE("run-state", gin.H{
			"runState":       snap.RunState,
			"verdict":        snap.Verdict,
			"verdictReasons": snap.VerdictReasons,
			"currentStage":   snap.CurrentStage,
			"timestamp":      ts,
		}) {
			return true
		}
	}

	if !writeSSE("counts", gin.H{
		"counts":        snap.LoadCounts,
		"commandCounts": map[string]any{"command-schedule": snap.CommandTotal},
		"barrier":       snap.Barrier,
		"timestamp":     ts,
	}) {
		return true
	}

	if snap.Metric != nil {
		metricTS := snap.Metric.Timestamp.UTC().Format(time.RFC3339Nano)
		if lastMetricTS == nil || *lastMetricTS != metricTS {
			if !writeSSE("metric", service.MetricPointSSEPayload(*snap.Metric)) {
				return true
			}
			if lastMetricTS != nil {
				*lastMetricTS = metricTS
			}
		}
	}

	if snap.Terminal {
		payload := gin.H{
			"runState":       snap.RunState,
			"verdict":        snap.Verdict,
			"verdictReasons": snap.VerdictReasons,
			"reportReady":    snap.ReportReady,
			"disclaimer":     "命令发送成功仅表示 bot.chat 未同步抛错，不证明服务器接受或业务效果。",
			"timestamp":      ts,
		}
		_ = writeSSE("complete", payload)
		return true
	}
	return false
}

func (h *BotStressSessionHandler) writeSessionStreamSnapshot(c *gin.Context, id uint, writeSSE func(string, any) bool) bool {
	view, err := h.svc.Get(id)
	if err != nil {
		if errors.Is(err, service.ErrBotStressSessionNotFound) {
			_ = writeSSE("error", gin.H{"error": "NOT_FOUND", "message": "压测会话不存在"})
			return false
		}
		slog.Debug("压测 SSE 读取会话失败", "id", id, "err", err)
		return true // 瞬时失败不关流
	}
	payload := gin.H{
		"sessionId":  view.ID,
		"uuid":       view.UUID,
		"status":     view.Status,
		"botCount":   view.Count,
		"counts":     view.Counts,
		"ts":         time.Now().UTC().UnixMilli(),
		"disclaimer": "命令发送成功仅表示 bot.chat 未同步抛错，不证明服务器接受或业务效果。",
	}
	return writeSSE("snapshot", payload)
}

func writeBotLoadReportError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrBotStressSessionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "压测会话不存在"})
	case errors.Is(err, service.ErrBotLoadReportNotReady):
		c.JSON(http.StatusConflict, gin.H{
			"error":   service.BotLoadReportNotReadyCode,
			"message": "运行未终态，报告尚未就绪",
		})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "导出报告失败"})
	}
}
