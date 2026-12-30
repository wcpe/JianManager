package router

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// AgentTokenHandler 管理员面：Agent Token 颁发/列表/吊销 + 调用流水查询（JWT + 平台管理员）。
type AgentTokenHandler struct {
	svc     *service.AgentTokenService
	audit   *service.AuditService
	callLog *service.AgentCallLogService
}

// NewAgentTokenHandler 创建处理器（callLog 可为 nil，则列表无 callCount24h、无 call-logs 路由）。
func NewAgentTokenHandler(svc *service.AgentTokenService, audit *service.AuditService, callLog *service.AgentCallLogService) *AgentTokenHandler {
	return &AgentTokenHandler{svc: svc, audit: audit, callLog: callLog}
}

// RegisterAdminRoutes 挂到 JWT protected 组。
//
// 【读写必须分开守】调用方传进来的是 any-of 的读侧节点（agent.token.read | manage），
// 那只够「看列表」。签发与吊销是**扩大/收回他人权限**的动作：
//   - 只持 read 的人若能签发，就可以自行指定 scopedInstanceIds 与 capabilities，
//     拿到超出自己资源范围的能力；也能吊销别人正在用的令牌。
//
// 因此写动作在 handler 内另行要求 agent.token.manage，不接受 read 顶替。
func (h *AgentTokenHandler) RegisterAdminRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/agent/tokens")
	g.POST("", h.Issue)
	g.GET("", h.List)
	g.DELETE("/:id", h.Revoke)
	// 能力目录：给签发表单用（按只读/运维/高危分组 + 每项说明），
	// 让「给这个 key 开哪些能力」在一屏内能选完，而不是背 15 个字符串。
	g.GET("/catalog", h.CapabilityCatalog)
	// 调用流水查询
	rg.GET("/agent/call-logs", h.ListCallLogs)
}

// requireAgentTokenWrite 签发 / 吊销的写侧门禁：必须持有 agent.token.manage。
//
// 不复用 requireNodes("agent.token.read","agent.token.manage")：那仍是 any-of，
// read 会顶替 manage 放行，正是要修的问题。
func requireAgentTokenWrite(c *gin.Context) bool {
	access := getAccess(c)
	if access == nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": "无权限"})
		return false
	}
	if access.IsPlatformAdmin {
		return true
	}
	if access.HasNode("agent.token.manage") {
		return true
	}
	c.JSON(http.StatusForbidden, gin.H{
		"error": "FORBIDDEN", "message": "权限不足", "nodes": []string{"agent.token.manage"},
	})
	return false
}

// CapabilityCatalog GET /api/v1/agent/tokens/catalog
func (h *AgentTokenHandler) CapabilityCatalog(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"groups": service.AgentCapabilityCatalog()})
}

type issueAgentTokenRequest struct {
	Name              string          `json:"name"`
	ScopedInstanceIDs []uint          `json:"scopedInstanceIds"`
	ScopedNodeIDs     []uint          `json:"scopedNodeIds"`
	WriteAllowlist    json.RawMessage `json:"writeAllowlist"`
	Capabilities      json.RawMessage `json:"capabilities"`
	PolicyVersion     *int            `json:"policyVersion"`
	TTLDays           int             `json:"ttlDays"`
}

// agentTokenView 管理面 Token 投影：capabilities 以数组返回，兼容旧 writeAllowlist 文本字段。
type agentTokenView struct {
	ID                uint       `json:"id"`
	Name              string     `json:"name"`
	TokenPrefix       string     `json:"tokenPrefix"`
	ScopedInstanceIDs string     `json:"scopedInstanceIds"`
	ScopedNodeIDs     string     `json:"scopedNodeIds"`
	WriteAllowlist    string     `json:"writeAllowlist"`
	PolicyVersion     int        `json:"policyVersion"`
	Capabilities      []string   `json:"capabilities"`
	ExpiresAt         time.Time  `json:"expiresAt"`
	Revoked           bool       `json:"revoked"`
	LastUsedAt        *time.Time `json:"lastUsedAt"`
	CreatedAt         time.Time  `json:"createdAt"`
	CreatedBy         uint       `json:"createdBy"`
	CallCount24h      int64      `json:"callCount24h,omitempty"`
}

func projectAgentToken(tok *model.AgentToken) agentTokenView {
	if tok == nil {
		return agentTokenView{}
	}
	caps := []string{}
	if tok.PolicyVersion == service.AgentPolicyVersionV2 && tok.Capabilities != "" {
		if err := json.Unmarshal([]byte(tok.Capabilities), &caps); err != nil {
			slog.Warn("解析 Agent Token 能力集失败", "tokenId", tok.ID, "error", err)
		}
		if caps == nil {
			caps = []string{}
		}
	}
	pv := tok.PolicyVersion
	if pv == 0 {
		pv = service.AgentPolicyVersionV1
	}
	return agentTokenView{
		ID:                tok.ID,
		Name:              tok.Name,
		TokenPrefix:       tok.TokenPrefix,
		ScopedInstanceIDs: tok.ScopedInstanceIDs,
		ScopedNodeIDs:     tok.ScopedNodeIDs,
		WriteAllowlist:    tok.WriteAllowlist,
		PolicyVersion:     pv,
		Capabilities:      caps,
		ExpiresAt:         tok.ExpiresAt,
		Revoked:           tok.Revoked,
		LastUsedAt:        tok.LastUsedAt,
		CreatedAt:         tok.CreatedAt,
		CreatedBy:         tok.CreatedBy,
	}
}

// Issue POST /api/v1/agent/tokens
func (h *AgentTokenHandler) Issue(c *gin.Context) {
	if !requireAgentTokenWrite(c) {
		return
	}
	var req issueAgentTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "请求体无效"})
		return
	}
	uid, _ := c.Get(middleware.CtxUserID)
	userID, _ := uid.(uint)

	issueReq := service.IssueAgentTokenRequest{
		Name:              req.Name,
		ScopedInstanceIDs: req.ScopedInstanceIDs,
		ScopedNodeIDs:     req.ScopedNodeIDs,
		TTLDays:           req.TTLDays,
		CreatedBy:         userID,
	}
	if req.PolicyVersion != nil {
		issueReq.PolicyVersion = *req.PolicyVersion
	}
	if len(req.WriteAllowlist) > 0 {
		var allow []string
		if err := json.Unmarshal(req.WriteAllowlist, &allow); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "writeAllowlist 须为字符串数组"})
			return
		}
		issueReq.WriteAllowlist = allow
		issueReq.WriteAllowlistProvided = true
	}
	if len(req.Capabilities) > 0 {
		var caps []string
		if err := json.Unmarshal(req.Capabilities, &caps); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "capabilities 须为字符串数组"})
			return
		}
		issueReq.Capabilities = caps
		issueReq.CapabilitiesProvided = true
	}

	tok, plain, err := h.svc.Issue(issueReq)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": err.Error()})
		return
	}
	if h.audit != nil {
		detail := marshalAuditDetail(map[string]any{
			"tokenId": tok.ID, "tokenPrefix": tok.TokenPrefix, "name": tok.Name,
		})
		h.audit.RecordResultSafe(userID, "agent.token.create", "agent_token", strconv.FormatUint(uint64(tok.ID), 10), detail, c.ClientIP(), true, "")
	}
	c.JSON(http.StatusCreated, gin.H{
		"token":     projectAgentToken(tok),
		"plaintext": plain, // 仅此一次
	})
}

// List GET /api/v1/agent/tokens
// 响应含 lastUsedAt（模型字段）与 callCount24h（24h 聚合）。
func (h *AgentTokenHandler) List(c *gin.Context) {
	list, err := h.svc.List()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询失败"})
		return
	}
	ids := make([]uint, 0, len(list))
	for i := range list {
		ids = append(ids, list[i].ID)
	}
	counts := map[uint]int64{}
	if h.callLog != nil {
		if m, err := h.callLog.Count24hMap(ids); err == nil {
			counts = m
		}
	}
	out := make([]agentTokenView, 0, len(list))
	for i := range list {
		view := projectAgentToken(&list[i])
		view.CallCount24h = counts[list[i].ID]
		out = append(out, view)
	}
	c.JSON(http.StatusOK, out)
}

// Revoke DELETE /api/v1/agent/tokens/:id
func (h *AgentTokenHandler) Revoke(c *gin.Context) {
	if !requireAgentTokenWrite(c) {
		return
	}
	id, err := parseResourceID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "id 无效"})
		return
	}
	if err := h.svc.Revoke(uint(id)); err != nil {
		if errors.Is(err, service.ErrAgentTokenNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "token 不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "吊销失败"})
		return
	}
	uid, _ := c.Get(middleware.CtxUserID)
	userID, _ := uid.(uint)
	if h.audit != nil {
		h.audit.RecordResultSafe(userID, "agent.token.revoke", "agent_token", c.Param("id"), "", c.ClientIP(), true, "")
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ListCallLogs GET /api/v1/agent/call-logs
// 查询参数：tokenId、action、client、success、from、to、page、pageSize。
func (h *AgentTokenHandler) ListCallLogs(c *gin.Context) {
	if h.callLog == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "调用流水未启用"})
		return
	}
	filter := service.AgentCallLogFilter{
		Page:     queryInt(c, "page", 1),
		PageSize: queryInt(c, "pageSize", 50),
	}
	if v := c.Query("tokenId"); v != "" {
		id, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "tokenId 无效"})
			return
		}
		tid := uint(id)
		filter.TokenID = &tid
	}
	if v := c.Query("action"); v != "" {
		filter.Action = &v
	}
	if v := c.Query("client"); v != "" {
		filter.Client = &v
	}
	if v := c.Query("success"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "success 须为 true/false"})
			return
		}
		filter.Success = &b
	}
	if v := c.Query("from"); v != "" {
		t, err := parseQueryTime(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "from 时间格式无效"})
			return
		}
		filter.From = &t
	}
	if v := c.Query("to"); v != "" {
		t, err := parseQueryTime(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "to 时间格式无效"})
			return
		}
		filter.To = &t
	}
	page, err := h.callLog.List(filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询调用流水失败"})
		return
	}
	c.JSON(http.StatusOK, page)
}

func queryInt(c *gin.Context, key string, def int) int {
	v := c.Query(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func parseQueryTime(v string) (time.Time, error) {
	// 支持 RFC3339 与日期 YYYY-MM-DD
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	return time.ParseInLocation("2006-01-02", v, time.Local)
}

// AgentOpsHandler Agent 运维面（Bearer Agent Token）。
type AgentOpsHandler struct {
	testLeases  *service.TestLeaseService
	agentSvc    *service.AgentTokenService
	instanceSvc *service.InstanceService
	nodeSvc     *service.NodeService
	audit       *service.AuditService
	callLog     *service.AgentCallLogService
	// approval 审批服务。nil 时需审的 action **失败关闭**（拒绝执行），
	// 与 MCP 侧 Approval=nil 的语义一致：放行一个该审的操作是安全事故，拒绝只是功能不可用。
	approval *service.ApprovalService
	// bizSvc 业务桥（JBIS）：Agent Token 在 scope 内读能力清单/下发业务命令。
	// 可为 nil（未装配业务服务时对应路由不注册）。
	bizSvc *service.BusinessService
	// devMode 开发模式（server.dev_mode）：true 时审批闸整体让路（与 MCP 侧一致）。
	// 只能经启动配置注入，运行时不可翻转。
	devMode bool
}

// NewAgentOpsHandler 创建运维处理器（callLog 可为 nil，则不记流水）。
func NewAgentOpsHandler(agent *service.AgentTokenService, inst *service.InstanceService, node *service.NodeService, audit *service.AuditService, callLog *service.AgentCallLogService) *AgentOpsHandler {
	return &AgentOpsHandler{agentSvc: agent, instanceSvc: inst, nodeSvc: node, audit: audit, callLog: callLog}
}

// SetApproval 注入审批服务（装配层调用）。
//
// 存在的理由：要求 CLI / MCP / curl **三入口同策略**。此前审批拦截只接在
// MCP 的 CallTool 上，`POST /agent/instances/:id/stop` 会直接执行——
// 同一个 Agent Token 换用 curl 即可跳过人工审批，等于审批机制只堵了一半的门口。
func (h *AgentOpsHandler) SetApproval(a *service.ApprovalService) { h.approval = a }

// SetBusiness 注入业务桥服务（装配层调用）。nil 时 /agent/instances/:id/business* 不注册，
// 而不是注册了再 503——路由表本身就是能力清单，不存在的能力不该出现在上面。
func (h *AgentOpsHandler) SetBusiness(biz *service.BusinessService) { h.bizSvc = biz }

// SetDevMode 注入开发模式开关（装配层调用，取启动配置 server.dev_mode）。
// 运行时不可经 API 翻转——开启即免审批，生产配置不得为 true。
func (h *AgentOpsHandler) SetDevMode(devMode bool) { h.devMode = devMode }

// RegisterOpsRoutes 挂在已通过 AgentAuth 的组上。
func (h *AgentOpsHandler) RegisterOpsRoutes(rg *gin.RouterGroup) {
	g := rg.Group("/agent")
	g.GET("/whoami", h.Whoami)
	g.GET("/capabilities", h.Capabilities)
	g.GET("/nodes", h.ListNodes)
	g.GET("/instances", h.ListInstances)
	g.GET("/instances/:id", h.GetInstance)
	g.GET("/instances/:id/metrics", h.GetMetrics)
	g.POST("/instances/:id/start", h.Start)
	g.POST("/instances/:id/stop", h.Stop)
	g.POST("/instances/:id/restart", h.Restart)
	if h.testLeases != nil {
		g.GET("/instances/:id/test-lease", h.testLease)
		g.POST("/instances/:id/test-lease/:operation", h.testLease)
	}
	if h.bizSvc != nil {
		g.GET("/instances/:id/business/manifest", h.BusinessManifest)
		g.POST("/instances/:id/business", h.BusinessCall)
	}
	g.POST("/nodes/:id/maintenance/enter", h.MaintenanceEnter)
	g.POST("/nodes/:id/maintenance/leave", h.MaintenanceLeave)
}

func (h *AgentOpsHandler) principal(c *gin.Context) *service.AgentPrincipal {
	return middleware.GetAgentPrincipal(c)
}

func (h *AgentOpsHandler) forbid(c *gin.Context, msg string) {
	c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN", "message": msg})
}

func (h *AgentOpsHandler) auditAgent(c *gin.Context, p *service.AgentPrincipal, action, targetType, targetID string, ok bool, errMsg string) {
	if h.audit == nil || p == nil {
		return
	}
	detail := marshalAuditDetail(map[string]any{"actorKind": "agent", "agentName": p.Name, "tokenId": p.TokenID})
	h.audit.RecordResultSafe(p.TokenID, action, targetType, targetID, detail, c.ClientIP(), ok, errMsg)
}

// auditAgentBusiness 业务下发的 Agent 审计：在通用 agent 审计之上补通道维度。
//
// 为什么单独一个方法而不改 auditAgent：通道维度只对业务动作有意义（启停/维护那类
// 没有 domain/verb 可填），给通用路径加三个「永远为空」的参数只会让人误以为能填。
func (h *AgentOpsHandler) auditAgentBusiness(
	c *gin.Context, p *service.AgentPrincipal, targetID string, ok bool, errMsg, domain, verb string, res *service.BusinessResult,
) {
	if h.audit == nil || p == nil {
		return
	}
	detail := businessAuditDetail(domain, verb, res)
	detail["actorKind"], detail["tokenId"] = "agent", p.TokenID
	// 用户列仅归属到已认证 Token 的签发者；未知时保留 0，不能拿机器 ID 代替用户。
	var issuerID uint
	if h.agentSvc != nil {
		issuerID = h.agentSvc.TokenOwnerUserID(p.TokenID)
	}
	h.audit.RecordChannelSafe(
		issuerID, service.AgentActionInstanceBusinessCall, "instance", targetID,
		marshalAuditDetail(detail), c.ClientIP(), ok, errMsg,
		service.BusinessFact(domain, verb).WithChannel(service.AuditChannelAgent),
	)
}

// recordCall 写入 agent 调用流水（读+写+403）；失败只 WARN 不阻断。仅成功鉴权后调用。
func (h *AgentOpsHandler) recordCall(c *gin.Context, p *service.AgentPrincipal, action, capability, targetType, targetID string, success bool, errMsg string) {
	if h.callLog == nil || p == nil {
		return
	}
	h.callLog.RecordSafe(service.AgentCallRecord{
		TokenID:    p.TokenID,
		TokenName:  p.Name,
		Action:     action,
		Capability: capability,
		Client:     middleware.GetAgentClient(c),
		Transport:  "http",
		TargetType: targetType,
		TargetID:   targetID,
		Success:    success,
		Error:      errMsg,
		LatencyMs:  middleware.AgentCallLatencyMs(c),
		IP:         c.ClientIP(),
	})
}

// Whoami GET /api/v1/agent/whoami
func (h *AgentOpsHandler) Whoami(c *gin.Context) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	if _, err := service.CanDiscover(p, service.AgentActionWhoami); err != nil {
		h.recordCall(c, p, service.AgentActionWhoami, "", "", "", false, "forbidden")
		h.forbid(c, "操作被拒绝")
		return
	}
	h.recordCall(c, p, service.AgentActionWhoami, "", "", "", true, "")
	c.JSON(http.StatusOK, gin.H{
		"kind":              "agent",
		"name":              p.Name,
		"tokenId":           p.TokenID,
		"policyVersion":     p.PolicyVersion,
		"scopedInstanceIds": p.ScopedInstanceIDs,
		"scopedNodeIds":     p.ScopedNodeIDs,
		"writeAllowlist":    p.WriteAllowlist,
		"capabilities":      p.Capabilities,
	})
}

// ListNodes GET /api/v1/agent/nodes
func (h *AgentOpsHandler) ListNodes(c *gin.Context) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	auth, err := service.CanDiscover(p, service.AgentActionListNodes)
	if err != nil {
		h.recordCall(c, p, service.AgentActionListNodes, "", "node", "", false, "forbidden")
		h.forbid(c, "无节点 scope 或操作被拒绝")
		return
	}
	var out []model.Node
	for _, id := range p.ScopedNodeIDs {
		n, err := h.nodeSvc.GetByID(id)
		if err != nil {
			continue
		}
		out = append(out, *n)
	}
	h.recordCall(c, p, service.AgentActionListNodes, auth.Capability, "node", "", true, "")
	c.JSON(http.StatusOK, out)
}

// ListInstances GET /api/v1/agent/instances
// V1 仅显式实例 scope；V2 为显式实例 ∪ 授权节点当前实例。
func (h *AgentOpsHandler) ListInstances(c *gin.Context) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	var nodeFilter *uint
	if nid := c.Query("nodeId"); nid != "" {
		want, err := strconv.ParseUint(nid, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "nodeId 无效"})
			return
		}
		w := uint(want)
		nodeFilter = &w
	}
	out, err := h.agentSvc.ListAccessibleInstances(p, nodeFilter)
	if err != nil {
		h.recordCall(c, p, service.AgentActionListInstances, "", "instance", "", false, "forbidden")
		h.forbid(c, "无实例 scope 或操作被拒绝")
		return
	}
	auth, discoverErr := service.CanDiscover(p, service.AgentActionListInstances)
	if discoverErr != nil {
		h.recordCall(c, p, service.AgentActionListInstances, "", "instance", "", false, "forbidden")
		h.forbid(c, "无实例 scope 或操作被拒绝")
		return
	}
	h.recordCall(c, p, service.AgentActionListInstances, auth.Capability, "instance", "", true, "")
	c.JSON(http.StatusOK, out)
}

// GetInstance GET /api/v1/agent/instances/:id
func (h *AgentOpsHandler) GetInstance(c *gin.Context) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	id, err := parseResourceID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "id 无效"})
		return
	}
	auth, inst, err := h.agentSvc.AuthorizeInstanceAction(p, service.AgentActionGetInstance, uint(id))
	if err != nil {
		// scope 外与不存在收敛为同一拒绝语义，不泄露存在性。
		h.recordCall(c, p, service.AgentActionGetInstance, "", "instance", c.Param("id"), false, "forbidden")
		h.forbid(c, "实例不在 scope 或操作被拒绝")
		return
	}
	h.recordCall(c, p, service.AgentActionGetInstance, auth.Capability, "instance", c.Param("id"), true, "")
	// 仅本路径（get_instance 的响应体会被序列化出去）挂能力画像（§2.4）；
	// 其它实例级动作不附加无用字段，故画像不在 ResolveInstanceTarget 内统一加。
	service.AttachCapabilities(inst)
	c.JSON(http.StatusOK, inst)
}

// GetMetrics GET /api/v1/agent/instances/:id/metrics
func (h *AgentOpsHandler) GetMetrics(c *gin.Context) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	id, err := parseResourceID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "id 无效"})
		return
	}
	auth, _, err := h.agentSvc.AuthorizeInstanceAction(p, service.AgentActionGetInstanceMetrics, uint(id))
	if err != nil {
		h.recordCall(c, p, service.AgentActionGetInstanceMetrics, "", "instance", c.Param("id"), false, "forbidden")
		h.forbid(c, "实例不在 scope 或操作被拒绝")
		return
	}
	m, err := h.instanceSvc.GetMetrics(uint(id))
	if err != nil {
		h.recordCall(c, p, service.AgentActionGetInstanceMetrics, auth.Capability, "instance", c.Param("id"), false, err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询指标失败"})
		return
	}
	h.recordCall(c, p, service.AgentActionGetInstanceMetrics, auth.Capability, "instance", c.Param("id"), true, "")
	c.JSON(http.StatusOK, m)
}

func (h *AgentOpsHandler) lifecycle(c *gin.Context, action string, fn func(id, expectedNodeID uint) error) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	id, err := parseResourceID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "id 无效"})
		return
	}
	auth, inst, err := h.agentSvc.AuthorizeInstanceAction(p, action, uint(id))
	if err != nil {
		h.auditAgent(c, p, action, "instance", c.Param("id"), false, "forbidden")
		h.recordCall(c, p, action, "", "instance", c.Param("id"), false, "forbidden")
		h.forbid(c, "能力/scope 不足或操作被拒绝")
		return
	}
	// 审批闸：与 MCP 同策略。
	//
	// 位置在授权之后、执行之前：越权请求不应变成一张等人批准的票
	// （审批是「有权限的人决定要不要做」，不是给没有权限的人开后门）。
	var claim *service.TestLeaseClaim
	if h.testLeases != nil {
		claim, err = h.testLeases.Begin(c.Request.Context(), p, action, []uint{inst.ID}, c.GetHeader(leaseHeader))
		if err != nil {
			h.recordCall(c, p, action, auth.Capability, "instance", c.Param("id"), false, service.TestLeaseMessage(err))
			testLeaseError(c, err)
			return
		}
		defer claim.Done()
	}
	if h.gateApproval(c, p, action, service.AgentResourceInstance, uint(id), claim) {
		return
	}
	// 授权通过后携带可信归属执行；派发前锁内重验归属。
	if err := fn(uint(id), inst.NodeID); err != nil {
		h.auditAgent(c, p, action, "instance", c.Param("id"), false, err.Error())
		h.recordCall(c, p, action, auth.Capability, "instance", c.Param("id"), false, err.Error())
		c.JSON(http.StatusConflict, gin.H{"error": "CONFLICT", "message": err.Error()})
		return
	}
	h.auditAgent(c, p, action, "instance", c.Param("id"), true, "")
	h.recordCall(c, p, action, auth.Capability, "instance", c.Param("id"), true, "")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Start POST .../start
func (h *AgentOpsHandler) Start(c *gin.Context) {
	h.lifecycle(c, service.AgentActionInstanceStart, h.instanceSvc.StartForExpectedNode)
}

// Stop POST .../stop
func (h *AgentOpsHandler) Stop(c *gin.Context) {
	h.lifecycle(c, service.AgentActionInstanceStop, h.instanceSvc.StopForExpectedNode)
}

// Restart POST .../restart
func (h *AgentOpsHandler) Restart(c *gin.Context) {
	h.lifecycle(c, service.AgentActionInstanceRestart, h.instanceSvc.RestartForExpectedNode)
}

// agentBusinessRequest Agent 侧业务下发请求体。
//
// 操作者来自受信 Token；旧客户端的 write 字段不影响授权或下发。
type agentBusinessRequest struct {
	Domain      string `json:"domain"`
	Action      string `json:"action"`
	Payload     string `json:"payload"`
	OperationID string `json:"operationId"`
	Reason      string `json:"reason"`
}

// Capabilities GET /api/v1/agent/capabilities
//
// 返回按「只读 / 运维 / 高危」分组的能力目录 + 本 token 实际持有的能力。
//
// 【消费者是持有 Token 的程序本身，不是第三方业务面板】调用方（CLI / MCP 客户端 /
// AI 助手 / CI 脚本，见 docs/specs/agent-token/spec.md）需要在**动手之前**就能自查
// 「我这个 key 缺哪一档权限」，而不是操作失败了才收到 403。
//
// 与 GET /agent/tokens/catalog 的区别：那个是**人类**签发表单用的候选清单
// （只有 groups，走 agent.token.read 权限）；本端点额外回报 policyVersion 与
// 当前 token 实际持有的 capabilities，故必须持 Token 才能读。
//
// 不要能力门：这是身份自述的一部分（与 whoami 同级），拿着 token 才能读。
func (h *AgentOpsHandler) Capabilities(c *gin.Context) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	h.recordCall(c, p, "agent.capabilities", "", "", "", true, "")
	c.JSON(http.StatusOK, gin.H{
		"policyVersion": p.PolicyVersion,
		"capabilities":  p.Capabilities,
		"groups":        service.AgentCapabilityCatalog(),
	})
}

// BusinessManifest GET /api/v1/agent/instances/:id/business/manifest
//
// 业务能力清单（探针声明自己支持哪些 domain.action）。只读发现：
// 要求实例在 scope 内 + instance.read，与人类侧 Manifest 同权限面。
func (h *AgentOpsHandler) BusinessManifest(c *gin.Context) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	id, err := parseResourceID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "id 无效"})
		return
	}
	if h.bizSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "UNAVAILABLE", "message": "业务桥未装配"})
		return
	}
	auth, inst, err := h.agentSvc.AuthorizeInstanceAction(p, service.AgentActionInstanceBusinessManifest, uint(id))
	if err != nil {
		h.recordCall(c, p, service.AgentActionInstanceBusinessManifest, "", "instance", c.Param("id"), false, "forbidden")
		h.forbidCapability(c, "能力/scope 不足或操作被拒绝", service.AgentCapabilityInstanceRead, c.Param("id"))
		return
	}
	res, err := h.bizSvc.Manifest(inst.ID)
	if err != nil {
		h.recordCall(c, p, service.AgentActionInstanceBusinessManifest, auth.Capability, "instance", c.Param("id"), false, businessDispatchErrorStatus(err))
		if errors.Is(err, service.ErrInstanceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "业务能力清单获取失败"})
		return
	}
	ok, outcome := res.AuditOutcome()
	h.recordCall(c, p, service.AgentActionInstanceBusinessManifest, auth.Capability, "instance", c.Param("id"), ok, outcome)
	c.JSON(http.StatusOK, res)
}

// BusinessCall POST /api/v1/agent/instances/:id/business
//
// 先校验实例范围与基础能力，再校验服务端动作策略与原有 V2 细粒度能力；不能用单发确认破坏性动作。
func (h *AgentOpsHandler) BusinessCall(c *gin.Context) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	id, err := parseResourceID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "id 无效"})
		return
	}
	var req agentBusinessRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "请求参数错误"})
		return
	}
	if req.Domain == "" || req.Action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "缺 domain 或 action"})
		return
	}
	if h.bizSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "UNAVAILABLE", "message": "业务桥未装配"})
		return
	}

	base, inst, err := h.agentSvc.AuthorizeInstanceAction(p, service.AgentActionInstanceBusinessCall, uint(id))
	if err != nil {
		h.recordCall(c, p, service.AgentActionInstanceBusinessCall, base.Capability, "instance", c.Param("id"), false, "forbidden")
		h.forbidCapability(c, "能力/scope 不足或操作被拒绝", base.Capability, c.Param("id"))
		return
	}
	targetID := strconv.FormatUint(uint64(inst.ID), 10)
	resolved, err := h.bizSvc.ResolveAction(inst.ID, req.Domain, req.Action)
	required := service.BusinessCapabilityFor(resolved.Domain, resolved.Action)
	if err == nil && resolved.Risk != service.BusinessActionRiskRead && resolved.Risk != service.BusinessActionRiskWrite {
		err = service.ErrBusinessActionForbidden
	}
	if err != nil {
		outcome := businessDispatchErrorStatus(err)
		h.auditAgentBusiness(c, p, targetID, false, outcome, resolved.Domain, resolved.Action, nil)
		h.recordCall(c, p, service.AgentActionInstanceBusinessCall, required, "instance", targetID, false, outcome)
		respondBusinessDispatchError(c, err, required)
		return
	}
	// 策略登记不取代 Agent 能力。第三方动作仍要求既有的最高权限门槛。
	auth, err := service.AuthorizeBusinessCall(p, inst.ID, inst.NodeID, resolved.Domain, resolved.Action)
	if err != nil {
		h.auditAgentBusiness(c, p, targetID, false, "forbidden", resolved.Domain, resolved.Action, nil)
		h.recordCall(c, p, service.AgentActionInstanceBusinessCall, auth.Capability, "instance", targetID, false, "forbidden")
		h.forbidCapability(c, "这个动作需要更高的能力档位", auth.Capability, targetID)
		return
	}

	var res *service.BusinessResult
	if resolved.Risk == service.BusinessActionRiskWrite {
		if h.testLeases != nil {
			claim, err := h.testLeases.Begin(c.Request.Context(), p, service.AgentActionInstanceBusinessCall, []uint{inst.ID}, c.GetHeader(leaseHeader))
			if err != nil {
				testLeaseError(c, err)
				return
			}
			defer claim.Done()
		}
		res, err = h.bizSvc.DispatchWrite(inst.ID, resolved.Domain, resolved.Action, req.Payload, service.WriteContext{
			TaskID:     req.OperationID,
			Operator:   "agent:" + p.Name,
			OperatorID: p.TokenID,
			Reason:     req.Reason,
		})
	} else {
		res, err = h.bizSvc.Dispatch(inst.ID, resolved.Domain, resolved.Action, req.Payload)
	}
	if err != nil {
		outcome := businessDispatchErrorStatus(err)
		h.auditAgentBusiness(c, p, targetID, false, outcome, resolved.Domain, resolved.Action, nil)
		h.recordCall(c, p, service.AgentActionInstanceBusinessCall, auth.Capability, "instance", targetID, false, outcome)
		respondBusinessDispatchError(c, err, auth.Capability)
		return
	}
	ok, outcome := res.AuditOutcome()
	h.auditAgentBusiness(c, p, targetID, ok, outcome, resolved.Domain, resolved.Action, res)
	h.recordCall(c, p, service.AgentActionInstanceBusinessCall, auth.Capability, "instance", targetID, ok, outcome)
	c.JSON(http.StatusOK, res)
}

// forbidCapability 403 且带上「缺哪个能力」：调用方据此直接给出中文提示，
// 不用把能力表在前端再存一份（两份表一定会漂）。
func (h *AgentOpsHandler) forbidCapability(c *gin.Context, msg, capability, instanceID string) {
	c.JSON(http.StatusForbidden, gin.H{
		"error":              "FORBIDDEN",
		"message":            msg,
		"requiredCapability": capability,
		"instanceId":         instanceID,
	})
}

// gateApproval 对需审的 agent 运维 action 做审批拦截（的 HTTP/CLI 入口）。
//
// 返回 true 表示已被拦截，调用方**必须直接返回**、不得执行——
// 这是「未审批零副作用」在这条入口上的落点。
//
// targetType 由调用方按动作所属资源给出（instance / node），与 action 目录里的
// `ResourceType` 一致：审批票据的目标、证据快照、审计与调用流水都据此落库，
// 不能一律写成 instance——节点维护动作的 id 是节点 ID，写错类型会让批准人
// 看到错误的目标、也会让目标漂移校验取错资源。
//
// ## 与 MCP 侧的差异
//
// MCP 返回 `{status:"awaiting_approval", requestId}`；HTTP 用 **202 Accepted** 承载同一语义：
// 请求已被接受处理，但业务动作尚未发生。不用 200，是因为 200 会被调用方当作「已完成」；
// 不用 4xx，是因为这不是拒绝，而是等待人工决定。
func (h *AgentOpsHandler) gateApproval(c *gin.Context, p *service.AgentPrincipal, action, targetType string, id uint, claim *service.TestLeaseClaim) bool {
	// 开发模式（server.dev_mode）：审批体系整体让路——与 MCP 侧 interceptApproval 的
	// dev 旁路同口径（高危操作直接执行、不落票据）。身份授权（能力/scope）与动作名称
	// 校验不在此放行：它们决定「能不能操作目标」，不是审批语义。
	if h.devMode {
		return false
	}
	toolName, needs := service.AgentActionNeedsApproval(action)
	if !needs {
		return false
	}
	targetID := strconv.FormatUint(uint64(id), 10)
	// 需审但审批服务未装配 → 失败关闭（与 MCP 侧 Approval=nil 同一取向）。
	if h.approval == nil {
		h.auditAgent(c, p, action, targetType, targetID, false, "approval unavailable")
		h.recordCall(c, p, action, "", targetType, targetID, false, "approval unavailable")
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error":   "APPROVAL_UNAVAILABLE",
			"message": "审批服务未装配，该高危操作已被拒绝（失败关闭）",
		})
		return true
	}

	res := h.approval.InterceptForApproval(service.ApprovalInterceptParams{
		ToolName:        toolName,
		Action:          action,
		Operation:       service.AgentOperationWrite,
		TargetType:      targetType,
		TargetID:        targetID,
		Payload:         claim.BindApproval(map[string]any{"id": id}),
		Evidence:        service.CaptureTargetSnapshot(h.instanceSvc, h.nodeSvc, targetType, targetID),
		ApplicantUserID: h.agentSvc.TokenOwnerUserID(p.TokenID),
		ApplicantKind:   model.ApprovalApplicantAgent,
		TokenID:         strconv.FormatUint(uint64(p.TokenID), 10),
	})
	if !res.Blocked {
		return false
	}
	if res.Err != nil {
		h.auditAgent(c, p, action, targetType, targetID, false, res.Message)
		h.recordCall(c, p, action, "", targetType, targetID, false, res.Message)
		c.JSON(http.StatusForbidden, gin.H{"error": "APPROVAL_REJECTED", "message": res.Message})
		return true
	}
	// 已落票：零副作用，返回 requestId 供轮询。
	h.auditAgent(c, p, action, targetType, targetID, false, "awaiting approval")
	h.recordCall(c, p, action, "", targetType, targetID, false, "awaiting approval")
	c.JSON(http.StatusAccepted, gin.H{
		"status":    "awaiting_approval",
		"requestId": res.RequestID,
		"ticketId":  res.TicketID,
		"message":   res.Message,
	})
	return true
}

func (h *AgentOpsHandler) maintenance(c *gin.Context, action string, enabled bool) {
	p := h.principal(c)
	if p == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "UNAUTHORIZED", "message": "需要 Agent Token"})
		return
	}
	id, err := parseResourceID(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "BAD_REQUEST", "message": "id 无效"})
		return
	}
	auth, err := h.agentSvc.AuthorizeNodeAction(p, action, uint(id))
	if err != nil {
		h.auditAgent(c, p, action, "node", c.Param("id"), false, "forbidden")
		h.recordCall(c, p, action, "", "node", c.Param("id"), false, "forbidden")
		h.forbid(c, "能力/scope 不足或操作被拒绝")
		return
	}
	// 审批闸：与实例生命周期同口径（进入维护在需审名单里，离开维护免审）。
	// 此前这里漏了调用，同一张 Token 走 HTTP 就能绕过 MCP 侧对
	// node_maintenance_enter 的审批——三入口同策略只落实了两条。
	if h.gateApproval(c, p, action, service.AgentResourceNode, uint(id), nil) {
		return
	}
	if _, err := h.nodeSvc.SetMaintenance(uint(id), enabled); err != nil {
		h.auditAgent(c, p, action, "node", c.Param("id"), false, err.Error())
		h.recordCall(c, p, action, auth.Capability, "node", c.Param("id"), false, err.Error())
		c.JSON(http.StatusConflict, gin.H{"error": "CONFLICT", "message": err.Error()})
		return
	}
	h.auditAgent(c, p, action, "node", c.Param("id"), true, "")
	h.recordCall(c, p, action, auth.Capability, "node", c.Param("id"), true, "")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// MaintenanceEnter POST .../maintenance/enter
func (h *AgentOpsHandler) MaintenanceEnter(c *gin.Context) {
	h.maintenance(c, service.AgentActionNodeMaintenanceEnter, true)
}

// MaintenanceLeave POST .../maintenance/leave
func (h *AgentOpsHandler) MaintenanceLeave(c *gin.Context) {
	h.maintenance(c, service.AgentActionNodeMaintenanceLeave, false)
}
