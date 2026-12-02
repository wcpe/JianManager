package router

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// BusinessBatchHandler 业务批量命令与跨区二次确认路由。
//
// 契约见 docs/openapi/paths/business.yaml：
//
//	POST /api/v1/business/batch/preview  解析目标 + 风险评估 + 签发 confirmToken（无副作用）
//	POST /api/v1/business/batch          执行；Accept: text/event-stream 时流式推送进度
//
// 权限：执行走 instance:business:write（批量下发业务命令属于高危写，与单实例写动作同级），
// 预览只解析目标不产生副作用，走 instance:operate 即可。
type BusinessBatchHandler struct {
	batch *service.BusinessBatchService
	authz *service.AuthzService
	audit *service.AuditService
}

// NewBusinessBatchHandler 创建业务批量路由处理器。audit 可为 nil（无审计设施时静默跳过）。
func NewBusinessBatchHandler(batch *service.BusinessBatchService, authz *service.AuthzService, audit *service.AuditService) *BusinessBatchHandler {
	return &BusinessBatchHandler{batch: batch, authz: authz, audit: audit}
}

// RegisterRoutes 注册业务批量路由（加性追加，前缀由调用方的权限组提供）。
func (h *BusinessBatchHandler) RegisterRoutes(rg *gin.RouterGroup) {
	rg.POST("/business/batch/preview", h.Preview)
	rg.POST("/business/batch", h.Execute)
}

// businessTargetIn 目标选择请求体（对应 BatchTarget schema）。
//
// 与 service.BusinessTarget 字段一致，单独定义是为了把 JSON 绑定的关注点留在路由层，
// 服务层结构体不背 json tag 之外的传输语义。
type businessTargetIn struct {
	GroupIDs           []uint                       `json:"groupIds"`
	IncludeDescendants bool                         `json:"includeDescendants"`
	InstanceIDs        []uint                       `json:"instanceIds"`
	Filters            *service.BusinessBatchFilter `json:"filters"`
}

// toService 转为服务层目标结构。
func (in businessTargetIn) toService() service.BusinessTarget {
	return service.BusinessTarget{
		GroupIDs:           in.GroupIDs,
		IncludeDescendants: in.IncludeDescendants,
		InstanceIDs:        in.InstanceIDs,
		Filters:            in.Filters,
	}
}

// businessBatchPreviewRequest 预览请求体（对应 BatchPreviewRequest schema）。
type businessBatchPreviewRequest struct {
	Target businessTargetIn `json:"target"`
	Domain string           `json:"domain"`
	Action string           `json:"action"`
}

// businessBatchExecuteRequest 执行请求体（对应 BatchExecuteRequest schema）。
type businessBatchExecuteRequest struct {
	ConfirmToken string          `json:"confirmToken"`
	Domain       string          `json:"domain"`
	Action       string          `json:"action"`
	Payload      json.RawMessage `json:"payload"`
	RequestID    string          `json:"requestId"`
	Reason       string          `json:"reason"`
	// Target 带票据时可省略；提供时必须与确认目标选择一致。
	Target *businessTargetIn `json:"target"`
}

// bindStrictBusinessJSON 只接受一个完整 JSON 值；允许尾部空白，不接受多余内容。
func bindStrictBusinessJSON(c *gin.Context, dst any) error {
	decoder := json.NewDecoder(c.Request.Body)
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("请求体必须仅包含一个完整 JSON 值")
	}
	return nil
}

// businessBatchResolvedView 预览响应中的 resolved 段。
type businessBatchResolvedView struct {
	InstanceCount int    `json:"instanceCount"`
	Online        int    `json:"online"`
	Offline       int    `json:"offline"`
	InstanceIDs   []uint `json:"instanceIds,omitempty"`
	Truncated     bool   `json:"truncated"`
}

// businessBatchPreviewResponse 预览响应体（对应 BatchPreviewResponse schema）。
type businessBatchPreviewResponse struct {
	Resolved businessBatchResolvedView      `json:"resolved"`
	Groups   []service.BusinessGroupRef     `json:"groups,omitempty"`
	Risk     service.BusinessRiskAssessment `json:"risk"`
	// ConfirmToken 仅在风险 high/critical 时签发；低风险为空（前端据此跳过确认步骤）。
	ConfirmToken string `json:"confirmToken,omitempty"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
}

// Preview POST /business/batch/preview — 解析目标并评估风险，必要时签发确认令牌。
//
// 无副作用、可重复调用（§7.1）。
func (h *BusinessBatchHandler) Preview(c *gin.Context) {
	if h.batch == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "BATCH_UNAVAILABLE", "message": "业务批量未启用"})
		return
	}
	access := getAccess(c)
	if access == nil || (!access.HasPermission(service.PermInstanceOperate) && !access.HasPermission(service.PermInstanceBusinessWrite)) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	var req businessBatchPreviewRequest
	if err := bindStrictBusinessJSON(c, &req); err != nil {
		writeBusinessBatchError(c, fmt.Errorf("%w: 请求体不是合法 JSON", service.ErrInvalidBusinessCommand))
		return
	}

	scope, ok := h.targetScope(c)
	if !ok {
		return
	}
	preview, err := h.batch.Preview(req.Target.toService(), req.Domain, req.Action, businessBatchIssuerKey(c), scope)
	if err != nil {
		writeBusinessBatchError(c, err)
		return
	}

	view := businessBatchResolvedView{}
	if resolved := preview.Resolved; resolved != nil {
		view.InstanceCount = resolved.Count()
		view.Online, view.Offline = resolved.OnlineOffline()
		view.InstanceIDs, view.Truncated = truncateInstanceIDs(resolved.InstanceIDs)
	}
	resp := businessBatchPreviewResponse{
		Resolved: view,
		Groups:   preview.Resolved.Groups,
		Risk:     preview.Risk,
	}
	if preview.ConfirmToken != "" {
		resp.ConfirmToken = preview.ConfirmToken
		resp.ExpiresAt = preview.ExpiresAt.UTC().Format(time.RFC3339)
	}
	c.JSON(http.StatusOK, resp)
}

// truncateInstanceIDs 按 §3.1 的口径截断预览里的实例 ID 列表：
// 超过 500 个只返回前 100 个并标记 truncated，避免响应体过大。
func truncateInstanceIDs(ids []uint) ([]uint, bool) {
	if len(ids) <= service.BusinessTargetPreviewMaxIDs() {
		return ids, false
	}
	head := service.BusinessTargetPreviewHeadIDs()
	if head > len(ids) {
		head = len(ids)
	}
	return ids[:head], true
}

// Execute POST /business/batch — 执行批量业务命令。
//
// 按 Accept 分流：
// text/event-stream → SSE 推送 progress / done 帧
//   - 其余              → 同步返回完整结果（HTTP 200，部分失败不整体失败）
//
// **token 校验在流开始前完成**：失败一律返回 JSON 错误（不是 SSE 帧），
// 因为确认是「执行前」的门槛，不该进入流式阶段才校验（§4）。
func (h *BusinessBatchHandler) Execute(c *gin.Context) {
	if h.batch == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "BATCH_UNAVAILABLE", "message": "业务批量未启用"})
		return
	}
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermInstanceBusinessWrite) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	var req businessBatchExecuteRequest
	if err := bindStrictBusinessJSON(c, &req); err != nil {
		writeBusinessBatchError(c, fmt.Errorf("%w: 请求体不是合法 JSON", service.ErrInvalidBusinessCommand))
		return
	}
	if strings.TrimSpace(req.RequestID) == "" {
		writeBusinessBatchError(c, fmt.Errorf("%w: requestId 必填", service.ErrInvalidBusinessCommand))
		return
	}

	scope, ok := h.targetScope(c)
	if !ok {
		return
	}

	svcReq := service.BusinessBatchRequest{
		ConfirmToken: req.ConfirmToken,
		Domain:       req.Domain,
		Action:       req.Action,
		Payload:      req.Payload,
		RequestID:    strings.TrimSpace(req.RequestID),
		Reason:       strings.TrimSpace(req.Reason),
		IssuerKey:    businessBatchIssuerKey(c),
		Operator:     getUsername(c),
		OperatorID:   getUserID(c),
	}
	if req.Target != nil {
		svcReq.Target = req.Target.toService()
		svcReq.TargetProvided = true
	}

	if wantsEventStream(c) {
		h.executeStream(c, svcReq, scope)
		return
	}
	h.executeSync(c, svcReq, scope)
}

// executeSync 同步执行并返回完整 JSON。
func (h *BusinessBatchHandler) executeSync(c *gin.Context, req service.BusinessBatchRequest, scope service.BusinessTargetScope) {
	resp, err := h.batch.Execute(c.Request.Context(), req, scope)
	if err != nil {
		h.recordRejectedAudit(c, err)
		writeBusinessBatchError(c, err)
		return
	}
	// X-Total-Count 是契约声明的响应头，便于调用方在不解包 body 时先拿到规模。
	c.Header("X-Total-Count", strconv.Itoa(resp.Total))
	h.recordAudit(c, req, resp)
	c.JSON(http.StatusOK, resp)
}

// executeStream 流式执行并推送 progress / done。
//
// 断开语义（§5）：客户端断开 **≠ 取消执行**。已下发的实例会继续完成，只是结果不再推送；
// 因此这里的执行使用与请求解耦的 context，写失败只结束推送、不打断执行。
//
// 【并发约束】执行结果只经 `finished` 这一个带缓冲 channel 交回本协程，
// 不通过共享变量传递——否则读结果与执行协程的写结果之间没有 happens-before 关系。
func (h *BusinessBatchHandler) executeStream(c *gin.Context, req service.BusinessBatchRequest, scope service.BusinessTargetScope) {
	// 有界缓冲 + 非阻塞投递：执行协程永远不该被一个慢客户端卡住。
	frames := make(chan service.BusinessBatchProgress, 64)

	// streamResult 是执行协程的最终产物，经 finished 单次交回。
	type streamResult struct {
		resp *service.BusinessBatchResponse
		err  error
	}
	finished := make(chan streamResult, 1)

	ctx := context.Background()
	go func() {
		resp, err := h.batch.ExecuteWithProgress(ctx, req, scope, func(p service.BusinessBatchProgress) {
			select {
			case frames <- p:
			default:
				// 客户端跟不上：丢弃这一帧进度。进度可丢（终态 done 帧必发），
				// 而丢弃绝不允许反压执行本身。
			}
		})
		close(frames)
		finished <- streamResult{resp: resp, err: err}
	}()

	// await 取执行终态。调用前必须已把 frames 排干（channel 已关闭），否则会阻塞。
	await := func() streamResult { return <-finished }

	// 首帧只允许在共享前置校验完成后发送，不能用固定定时器提前提交 HTTP 200。
	started := false
	for p := range frames {
		if !started {
			h.streamHeaders(c)
			started = true
		}
		if !h.writeSSE(c, "progress", p) {
			// 写失败：不再推送，但等执行收尾以便审计（不取消执行）。
			h.drainFrames(frames)
			h.recordAudit(c, req, await().resp)
			return
		}
	}
	res := await()
	if res.err != nil {
		h.recordRejectedAudit(c, res.err)
		if started {
			h.writeSSE(c, "error", errorPayload(res.err))
		} else {
			writeBusinessBatchError(c, res.err)
		}
		return
	}
	if !started {
		h.streamHeaders(c)
	}
	h.writeSSE(c, "done", donePayload(res.resp))
	h.recordAudit(c, req, res.resp)
}

// drainFrames 排空并丢弃剩余进度帧，让执行协程能继续投递直到结束。
func (h *BusinessBatchHandler) drainFrames(frames <-chan service.BusinessBatchProgress) {
	for range frames {
	}
}

// donePayload 构造 done 帧正文：终态计数 + 完整逐实例结果。
func donePayload(resp *service.BusinessBatchResponse) map[string]any {
	if resp == nil {
		return map[string]any{"total": 0, "succeeded": 0, "failed": 0, "offline": 0, "results": []any{}}
	}
	return map[string]any{
		"requestId": resp.RequestID,
		"total":     resp.Total,
		"succeeded": resp.Succeeded,
		"failed":    resp.Failed,
		"offline":   resp.Offline,
		"timeout":   resp.Timeout,
		"skipped":   resp.Skipped,
		"results":   resp.Results,
	}
}

// errorPayload 构造 SSE error 帧正文（`{"code":...,"message":...}`）。
func errorPayload(err error) map[string]any {
	code, _ := service.BusinessBatchErrorCode(err)
	return map[string]any{"code": code, "message": err.Error()}
}

// streamHeaders 写出 SSE 响应头。**一旦调用，状态码就已确定为 200**，
// 因此所有需要非 200 的错误都必须在调用它之前返回。
func (h *BusinessBatchHandler) streamHeaders(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	// 禁用代理缓冲是硬要求：Nginx 默认会缓冲 SSE，导致进度成批到达甚至超时断连。
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
}

// writeSSE 写一帧 `event: <name>\ndata: <json>\n\n` 并 flush，返回是否成功。
func (h *BusinessBatchHandler) writeSSE(c *gin.Context, event string, payload any) bool {
	raw, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("序列化批量 SSE 帧失败", "event", event, "error", err)
		return false
	}
	if _, err := fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event, raw); err != nil {
		return false
	}
	if err := http.NewResponseController(c.Writer).Flush(); err != nil {
		return false
	}
	return true
}

// wantsEventStream 判断调用方是否要求流式响应。
//
// 按 strings.Contains 而非全等：Accept 可能带 q 值或多类型（`text/event-stream, application/json`）。
func wantsEventStream(c *gin.Context) bool {
	return strings.Contains(strings.ToLower(c.GetHeader("Accept")), "text/event-stream")
}

// targetScope 解析当前调用方的可访问实例范围。
//
// 返回 (scope, ok)；ok=false 表示已经写过错误响应，调用方应立即返回。
func (h *BusinessBatchHandler) targetScope(c *gin.Context) (service.BusinessTargetScope, bool) {
	access := getAccess(c)
	if h.authz == nil || access == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "BATCH_UNAVAILABLE", "message": "业务批量权限范围不可用"})
		return service.BusinessTargetScope{}, false
	}
	ids, scoped, err := h.authz.AccessibleInstanceIDs(access)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询可访问实例失败"})
		return service.BusinessTargetScope{}, false
	}
	return service.BusinessTargetScope{IDs: ids, Scoped: scoped}, true
}

// recordAudit 记录批量执行的 JM 侧审计。
//
// 审计只记核验后的通道与计数，不记录业务正文、回执或下游错误。
func (h *BusinessBatchHandler) recordAudit(c *gin.Context, req service.BusinessBatchRequest, resp *service.BusinessBatchResponse) {
	if h.audit == nil || resp == nil || resp.IdempotentReplay {
		return
	}
	detail := map[string]any{
		"domain":               resp.Action.Domain,
		"action":               resp.Action.Action,
		"instanceSetHash":      resp.InstancesHash,
		"requestIdFingerprint": fmt.Sprintf("%x", sha256.Sum256([]byte(req.RequestID))),
		"reasonProvided":       req.Reason != "",
		"risk":                 resp.Risk.Level,
		"actionRisk":           resp.Action.Risk,
		"total":                resp.Total,
		"succeeded":            resp.Succeeded,
		"failed":               resp.Failed,
		"offline":              resp.Offline,
		"timeout":              resp.Timeout,
		"skipped":              resp.Skipped,
	}
	success := resp.Succeeded == resp.Total
	outcome := ""
	if resp.Timeout > 0 {
		outcome = service.BusinessOutcomeUnknown
	} else if !success {
		outcome = "partial_or_unavailable"
	}
	targetID := resp.InstancesHash
	targetType := "business"
	if len(resp.Results) == 1 {
		// 单实例写经批量确认链执行时仍保留实例级审计目标；批量集合才使用集合指纹。
		// 目标类型同步归为 instance:按实例筛选审计时这类写入不应漏掉。
		targetID = strconv.FormatUint(uint64(resp.Results[0].InstanceID), 10)
		targetType = "instance"
	}
	h.audit.RecordChannelSafe(getUserID(c), "business.batch", targetType, targetID,
		marshalAuditDetail(detail), c.ClientIP(), success, outcome, businessBatchAuditFact(c, resp.Action))
}

// recordRejectedAudit 单独记录已拒绝的通道结果，不写未获认可的客户端字段或错误正文。
func (h *BusinessBatchHandler) recordRejectedAudit(c *gin.Context, err error) {
	if h.audit == nil {
		return
	}
	code, _ := service.BusinessBatchErrorCode(err)
	h.audit.RecordChannelSafe(getUserID(c), "business.batch.rejected", "business", "", "", c.ClientIP(),
		false, code, businessBatchAuditFact(c, service.BusinessAction{}))
}

func businessBatchAuditFact(c *gin.Context, action service.BusinessAction) service.AuditChannelFact {
	fact := service.BusinessFact(action.Domain, action.Action)
	if middleware.GetAgentPrincipal(c) != nil {
		return fact.WithChannel(service.AuditChannelAgent)
	}
	return fact
}

// businessBatchIssuerKey 构造确认令牌归属键与幂等作用域键。
//
// Agent Token 用 token ID，人类 JWT 用 user ID，前缀区分以避免两个 ID 空间重叠。
func businessBatchIssuerKey(c *gin.Context) string {
	if p := middleware.GetAgentPrincipal(c); p != nil {
		return "agent:" + strconv.FormatUint(uint64(p.TokenID), 10)
	}
	if uid := getUserID(c); uid > 0 {
		return "user:" + strconv.FormatUint(uint64(uid), 10)
	}
	return ""
}

// writeBusinessBatchError 统一输出批量相关错误（§8 错误码表）。
//
// 用 code 而非 error 字段表达机器可读错误码，与 business.yaml 引用的 ErrorBase 一致；
// 同时保留 message 供人阅读。
func writeBusinessBatchError(c *gin.Context, err error) {
	code, status := service.BusinessBatchErrorCode(err)
	if errors.Is(err, service.ErrBusinessTargetUnspecified) {
		code = "TARGET_EMPTY"
	}
	c.JSON(status, gin.H{"code": code, "message": err.Error(), "error": code})
}
