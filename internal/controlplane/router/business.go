package router

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// BusinessHandler JBIS 业务对接下发路由处理器。
// 把前端发起的业务动作（domain.action + payload）经探针桥下发到目标实例的业务对接层；
// CP 插件无关，仅转发信封、透传结果。探针未连/域不可用由 service 层降级（200 + available=false）。
//
// 读写通道由服务端动作策略决定，通用单发不接受需要确认的破坏性动作。
//
// 本文件只保留 Dispatch 与 Manifest 两个通道端点。JM 不做任何业务——
// 不认识 domain 语义、不为任何业务域做特判，四个业务读接口（events / economy.*）已退役。
type BusinessHandler struct {
	bizSvc *service.BusinessService
	authz  *service.AuthzService
	audit  *service.AuditService
}

// NewBusinessHandler 创建业务对接下发路由处理器。
// audit 可为 nil（无审计设施时静默跳过业务写留痕，不阻断下发）。
func NewBusinessHandler(bizSvc *service.BusinessService, authz *service.AuthzService, audit *service.AuditService) *BusinessHandler {
	return &BusinessHandler{bizSvc: bizSvc, authz: authz, audit: audit}
}

// businessDispatchRequest 业务命令下发请求体。
type businessDispatchRequest struct {
	Domain  string `json:"domain"`
	Action  string `json:"action"`
	Payload string `json:"payload"` // 结构化业务参数 JSON 字符串（CP 不解析，原样下发）
	// 旧客户端的 write 字段可继续传送，但不会被绑定或使用。
	// OperationID 写动作幂等标识（前端生成的稳定 UUID，对同一逻辑操作的重试不变）。
	// CP 原样注入 payload taskId；缺省时 service 兜底生成（但失去重试去重）。
	OperationID string `json:"operationId"`
	// Reason 操作原因（可选，与写上下文一同透传；审计不记录原文）。
	Reason string `json:"reason"`
}

// Dispatch POST /instances/:id/business — 向某实例下发一条业务命令并取回结果。
//
// 策略 READ 要求 instance:operate，策略 WRITE 要求 instance:business:write；两者均须实例可访问。
func (h *BusinessHandler) Dispatch(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	var req businessDispatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		// 中间件不再兜底业务审计,拒绝路径必须自行留痕——谁在尝试下发属于安全审计事实。
		h.recordBusinessRejectedAudit(c, "invalid_request")
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}

	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	if !canAccessInstance(c, h.authz, id) {
		// 越权/越界访问尝试同样留痕;目标类型仍记 instance(若存在)以便按实例维度审计。
		h.recordBusinessRejectedAudit(c, "not_found")
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}

	resolved, err := h.bizSvc.ResolveAction(id, req.Domain, req.Action)
	if err == nil && resolved.Risk != service.BusinessActionRiskRead && resolved.Risk != service.BusinessActionRiskWrite {
		err = service.ErrBusinessActionForbidden
	}
	if err != nil {
		h.recordBusinessAudit(c, id, resolved, nil, false, businessDispatchErrorStatus(err))
		respondBusinessDispatchError(c, err, "")
		return
	}
	write := resolved.Risk == service.BusinessActionRiskWrite
	requiredPerm := service.PermInstanceOperate
	if write {
		requiredPerm = service.PermInstanceBusinessWrite
	}
	if !access.HasPermission(requiredPerm) {
		h.recordBusinessAudit(c, id, resolved, nil, false, "forbidden")
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}

	var res *service.BusinessResult
	if write {
		res, err = h.bizSvc.DispatchUserWrite(id, resolved.Domain, resolved.Action, req.Payload, service.WriteContext{
			TaskID:     req.OperationID,
			Operator:   getUsername(c),
			OperatorID: getUserID(c),
			Reason:     req.Reason,
		})
	} else {
		res, err = h.bizSvc.DispatchUserRead(id, resolved.Domain, resolved.Action, req.Payload, getUsername(c), getUserID(c))
	}
	if err != nil {
		h.recordBusinessAudit(c, id, resolved, nil, false, businessDispatchErrorStatus(err))
		respondBusinessDispatchError(c, err, "")
		return
	}
	ok, outcome := res.AuditOutcome()
	h.recordBusinessAudit(c, id, resolved, res, ok, outcome)
	c.JSON(http.StatusOK, res)
}

func respondBusinessDispatchError(c *gin.Context, err error, requiredCapability string) {
	switch {
	case errors.Is(err, service.ErrBusinessActionForbidden):
		body := gin.H{"error": "BUSINESS_ACTION_FORBIDDEN", "message": "业务动作未获策略授权或须使用已确认的专用流程"}
		if requiredCapability != "" {
			body["requiredCapability"] = requiredCapability
			body["instanceId"] = c.Param("id")
		}
		c.JSON(http.StatusForbidden, body)
	case errors.Is(err, service.ErrInstanceNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
	case errors.Is(err, service.ErrInvalidBusinessCommand):
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "缺少 domain 或 action，或写信封非法"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "业务命令下发失败"})
	}
}

// businessDispatchErrorStatus 将下发错误压缩为固定的审计分类，不透传内部错误原文。
func businessDispatchErrorStatus(err error) string {
	switch {
	case errors.Is(err, service.ErrBusinessActionForbidden):
		return "business_action_forbidden"
	case errors.Is(err, service.ErrInstanceNotFound):
		return "instance_not_found"
	case errors.Is(err, service.ErrInvalidBusinessCommand):
		return "invalid_request"
	default:
		return service.BusinessOutcomeUnknown
	}
}

// recordBusinessAudit 只记录已知通道结果及实例目标，不记录业务正文、回执或原因原文。
func (h *BusinessHandler) recordBusinessAudit(c *gin.Context, instanceID uint, resolved service.BusinessAction, res *service.BusinessResult, success bool, outcome string) {
	if h.audit == nil {
		return
	}
	action := "business.call"
	switch resolved.Risk {
	case service.BusinessActionRiskRead:
		action = "business.read"
	case service.BusinessActionRiskWrite:
		action = "business.write"
	}
	detail := businessAuditDetail(resolved.Domain, resolved.Action, res)
	h.audit.RecordChannelSafe(
		getUserID(c), action, "instance", strconv.FormatUint(uint64(instanceID), 10),
		marshalAuditDetail(detail), c.ClientIP(), success, outcome,
		service.BusinessFact(resolved.Domain, resolved.Action),
	)
}

// recordBusinessRejectedAudit 记录未进入下发阶段的拒绝(畸形请求/无权访问)。
// 中间件兜底取消后,这类尝试不再有任何留痕;拒绝审计只记固定分类码,不带请求正文。
func (h *BusinessHandler) recordBusinessRejectedAudit(c *gin.Context, outcome string) {
	if h.audit == nil {
		return
	}
	id, _ := strconv.ParseUint(c.Param("id"), 10, 64)
	h.audit.RecordChannelSafe(
		getUserID(c), "business.rejected", "instance", strconv.FormatUint(id, 10),
		"", c.ClientIP(), false, outcome,
		service.BusinessFact("", ""),
	)
}

// businessAuditDetail 只允许标准 UUID 格式的操作号入审计，免把任意客户端文本带入留痕。
func businessAuditDetail(domain, verb string, res *service.BusinessResult) map[string]any {
	detail := map[string]any{"domain": domain, "action": verb}
	if res != nil {
		detail["available"] = res.Available
		if op := res.OperationID(); len(op) == 36 && uuid.Validate(op) == nil {
			detail["operationId"] = op
		}
	}
	return detail
}

// getUserID 取当前操作用户 ID。
func getUserID(c *gin.Context) uint {
	v, _ := c.Get(middleware.CtxUserID)
	id, _ := v.(uint)
	return id
}

// getUsername 取当前操作用户名（用作业务写 operator 透传进插件流水）。
func getUsername(c *gin.Context) string {
	v, _ := c.Get(middleware.CtxUsername)
	name, _ := v.(string)
	return name
}

// Manifest GET /instances/:id/business/manifest — 取某实例的业务能力清单（JBIS 元查询）。
// 只读发现，权限 instance:read 且实例须可访问。探针未连/无业务 Provider 由 service 降级（200 + available=false）。
func (h *BusinessHandler) Manifest(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	access := getAccess(c)
	if access == nil || !access.HasPermission(service.PermInstanceRead) {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "权限不足"})
		return
	}
	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	res, err := h.bizSvc.Manifest(id)
	if err != nil {
		if errors.Is(err, service.ErrInstanceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "业务能力清单获取失败"})
		return
	}
	c.JSON(http.StatusOK, res)
}

// RegisterRoutes 注册业务对接路由（加性追加）。
func (h *BusinessHandler) RegisterRoutes(rg *gin.RouterGroup) {
	rg.POST("/instances/:id/business", h.Dispatch)
	rg.GET("/instances/:id/business/manifest", h.Manifest)
}
