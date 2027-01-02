package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wcpe/JianManager/internal/controlplane/privateaccess"
	"maps"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/logcoord"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// ToolDef MCP tools/list 中的工具描述。
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	// Annotations 由 catalog 的 Operation 自动派生，不手写。
	// 客户端据此在调用破坏性工具前征求用户确认。
	Annotations map[string]any `json:"annotations,omitempty"`
}

// ToolResult tools/call 返回结构（MCP 子集）。
type ToolResult struct {
	Content []ToolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
	// 写工具的直接执行策略独立于原始结果，避免改写已有工具的正文和错误语义。
	Meta map[string]any `json:"_meta,omitempty"`
}

// ToolContent 文本内容块。
type ToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolDeps 工具调用依赖的 CP 服务（禁止在此复制策略）。
type ToolDeps struct {
	ProbeUpdate   *service.ProbeUpdateService
	ReleaseDesk   *service.ReleaseDesk
	PrivateAccess *privateaccess.Manager
	TestLeases    *service.TestLeaseService
	Instance      *service.InstanceService
	Node          *service.NodeService
	// LogCoord 是日志联邦查询协调器（实例日志的真源在 Worker 的 VL 里）。
	//
	// 历史：这里原先是 *service.LogService（读 CP `logs` 表）。那张表正在废弃——
	// 它把日志正文与业务数据混在同一个库，且关键词检索是 LIKE 全表扫。
	// nil 时 agent_get_instance_logs 返回中文错误。
	LogCoord *logcoord.Coordinator
	Agent    *service.AgentTokenService // 可信目标解析与 scope 查询
	// 扩展依赖；nil 时对应工具返回中文「服务不可用」。
	Provision *service.ProvisionService
	Import    *service.ImportServerService
	Clone     *service.CloneService
	Batch     *service.InstanceBatchService
	Docker    *service.DockerImageService
	Crash     *service.CrashSnapshotService
	// BinaryVersion 二进制/Beacon 版本管理；nil 时对应工具返回中文「服务不可用」。
	BinaryVersion *service.BinaryVersionService
	// Quota 运行期配额强制；nil 时 instance_quota_status 返回中文「服务不可用」。
	Quota *service.QuotaEnforcer
	// Snapshot 实例整机快照与一键回滚；nil 时对应工具返回中文「服务不可用」。
	Snapshot *service.SnapshotService
	Task     *service.TaskService
	// 492 平台审批：nil 时高危操作**一律拒绝**（失败关闭，不是放行）。
	Approval *service.ApprovalService
	// AssistantOverview 助手概览类只读：集群概览 / 任务 / 告警的聚合摘要。
	// 按调用者 RBAC 收敛；nil 时三个概览工具返回「服务不可用」。
	AssistantOverview *service.AssistantOverviewService
	// Diagnostics MCP 排查只读摘要；nil 时诊断工具返回「排查服务不可用」。
	Diagnostics *service.AgentDiagnosticsService
	// 内容运维依赖；nil 时对应工具返回中文「服务不可用」。
	File        *service.FileService
	FileVersion *service.FileVersionService
	Config      *service.ConfigService
	Plugin      *service.PluginService
	Transfer    *service.AgentTransferTicketService
	Secret      *service.SecretRevealService
	// 实例分组；nil 时分组工具返回中文「服务不可用」。
	InstanceGroup *service.InstanceGroupService
	// BeaconSync Beacon 拓扑拉取映射；nil 时 beacon_topology_* 返回未启用提示。
	BeaconSync  *service.BeaconSyncService
	DevTopology *service.DevTopologyPublisher
	// 群组服 Network 软标签与代理注册；nil 时对应工具返回中文「服务不可用」。
	Network      *service.NetworkService
	Registration *service.RegistrationService
	// Bot 舰队与压测编排；任一为 nil 时对应工具返回中文「服务不可用」。
	Bot           *service.BotService
	LoadTemplate  *service.BotLoadTemplateService
	StressSession *service.BotStressSessionService
	Preflight     *service.BotLoadPreflightService
	Execution     BotLoadExecutor
	Projection    *service.BotLoadProjectionService
	Report        *service.BotLoadReportService
	Capacity      service.BotLoadCapacityProvider
	Metrics       *service.BotLoadMetricSampler
	// Business 经探针桥下发 ServerProbe 诊断命令（probe_* 工具代理）。
	// nil 时 probe_* 返回中文「服务不可用」。
	Business *service.BusinessService
	// DevMode 为 true（server.dev_mode）时进入开发模式：探针门禁整体放开
	// （probe_tools 不过滤、probe_diagnose 不做名单检查），server_command 等也可下发。
	// 该标志只能经启动配置注入，运行时不可翻转。
	DevMode bool
}

// toolExec 工具执行器：参数已校验过会话，action 已从 catalog 解析。
// 授权与确认由 CallTool 骨架统一处理，执行器只做参数解析 + 调 service。
type toolExec func(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult

// toolSpec 工具协议定义（静态注册）。
type toolSpec struct {
	Def          ToolDef
	Action       string
	Exec         toolExec // 可选；nil 时走 CallTool 内置 switch（兼容既有 11 工具）
	ConfirmField string   // destructive 确认参数名（如 confirmInstanceName）
}

// allToolSpecs 全量工具目录（静态；永久禁区不在此处）。
// 工具可见性由 ToolsForPrincipal 按能力动态裁剪；此处只是声明与 InputSchema。
var allToolSpecs = []toolSpec{
	{
		Def: ToolDef{
			Name:        "agent_whoami",
			Description: "查询当前 Agent Token 身份与策略版本、能力与 scope",
			InputSchema: emptySchema(),
		},
		Action: service.AgentActionWhoami,
	},
	{
		Def: ToolDef{
			Name:        "agent_list_nodes",
			Description: "列出 Token scope 内的节点",
			InputSchema: emptySchema(),
		},
		Action: service.AgentActionListNodes,
	},
	{
		Def: ToolDef{
			Name:        "agent_list_instances",
			Description: "列出 Token scope 内的实例；V2 Token 节点 scope 自动覆盖当前实例；可选按 nodeId 过滤",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"nodeId": resourceIDProp("可选：仅返回该节点上的实例"),
				},
			},
		},
		Action: service.AgentActionListInstances,
	},
	{
		Def: ToolDef{
			Name:        "agent_get_instance",
			Description: "获取指定实例详情（须在 scope 内）",
			InputSchema: idSchema("实例 ID"),
		},
		Action: service.AgentActionGetInstance,
	},
	{
		Def: ToolDef{
			Name:        "agent_get_instance_metrics",
			Description: "获取指定实例运行指标。livePlayers=true 时用本次 SLP 或 Query 的在线人数，不使用缓存（须在 scope 内）",
			InputSchema: objectSchema(map[string]any{"id": resourceIDProp("实例 ID"), "livePlayers": map[string]any{"type": "boolean", "description": "使用实时直探人数，缺测明确返回不可用"}}, []string{"id"}),
		},
		Action: service.AgentActionGetInstanceMetrics,
	},
	{
		Def: ToolDef{
			Name: "agent_get_instance_logs",
			Description: "查询指定实例日志（须在 scope 内）。日志来自 Worker 的 VictoriaLogs（经 CP 联邦查询），不读 CP 本地表。" +
				"支持时间范围（from/to，RFC3339）、LogsQL 过滤表达式（filter）与游标分页（cursor）。" +
				"filter 只做框架校验（引号/括号配对、禁管道与注释、≤8KB）后下推给 VictoriaLogs，只能收窄结果、不能越出该实例范围。" +
				"常用示例：filter=\"ERROR\"；filter=\"ERROR NOT DEBUG NOT TRACE\"（排除噪音）；filter=\"zip file closed\"。" +
				"按时间倒序返回。续页只需传原实例 id 和 cursor，省略的 limit、from、to、filter 沿用首屏条件，显式传入时须与首屏一致。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": resourceIDProp("实例 ID"),
					"limit": map[string]any{
						"type":        "number",
						"description": "返回条数上限，首屏默认 50，最大 200，续页省略时沿用首屏条数上限",
					},
					"from": map[string]any{
						"type":        "string",
						"description": "起始时间（RFC3339，含），如 2026-12-07T15:00:00Z，首屏省略表示不限",
					},
					"to": map[string]any{
						"type":        "string",
						"description": "结束时间（RFC3339，不含），如 2026-12-07T16:00:00Z，首屏省略表示到最新",
					},
					"filter": map[string]any{
						"type":        "string",
						"description": "LogsQL 过滤表达式，如 ERROR、level:WARN、\"zip file closed\"。不支持管道与注释",
					},
					"cursor": map[string]any{
						"type":        "string",
						"description": "将上一页的 nextCursor 原样传入，沿用原实例 id 和查询条件",
					},
					"maxMessageChars": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"description": "本页单条 message 的字符上限，按 rune 计数，截断时包含末尾的省略号。省略则本页不截断",
					},
				},
				"required": []string{"id"},
			},
		},
		Action: service.AgentActionGetInstanceLogs,
	},
	{
		Def: ToolDef{
			Name:        "instance_start",
			Description: "启动实例（须具备 instance.life 能力或 V1 写白名单）",
			InputSchema: idSchema("实例 ID"),
		},
		Action: service.AgentActionInstanceStart,
	},
	{
		Def: ToolDef{
			Name:        "instance_stop",
			Description: "停止实例（须具备 instance.life 能力或 V1 写白名单）",
			InputSchema: idSchema("实例 ID"),
		},
		Action: service.AgentActionInstanceStop,
	},
	{
		Def: ToolDef{
			Name:        "instance_restart",
			Description: "重启实例（须具备 instance.life 能力或 V1 写白名单）",
			InputSchema: idSchema("实例 ID"),
		},
		Action: service.AgentActionInstanceRestart,
	},
	{
		Def: ToolDef{
			Name:        "node_maintenance_enter",
			Description: "节点进入维护模式（须具备 node.operate 能力或 V1 写白名单）",
			InputSchema: idSchema("节点 ID"),
		},
		Action: service.AgentActionNodeMaintenanceEnter,
	},
	{
		Def: ToolDef{
			Name:        "node_maintenance_leave",
			Description: "节点离开维护模式（须具备 node.operate 能力或 V1 写白名单）",
			InputSchema: idSchema("节点 ID"),
		},
		Action: service.AgentActionNodeMaintenanceLeave,
	},
}

// init 追加内容运维工具（文件/配置/插件），保持各域声明在各自文件内。
func init() {
	allToolSpecs = append(allToolSpecs, fileToolSpecs...)
	allToolSpecs = append(allToolSpecs, configToolSpecs...)
	allToolSpecs = append(allToolSpecs, pluginToolSpecs...)
	allToolSpecs = append(allToolSpecs, secretToolSpecs...)
	// 审批票据自查（spec §8.4）：Agent 提交高危操作后能回读结果，不必盲等。
	allToolSpecs = append(allToolSpecs, approvalToolSpecs...)
}

// init 追加Bot 舰队与压测编排工具，保持 allToolSpecs 的追加式演进。
func init() {
	allToolSpecs = append(allToolSpecs, botToolSpecs()...)
	allToolSpecs = append(allToolSpecs, loadTestToolSpecs()...)
	allToolSpecs = append(allToolSpecs, loadTestQueryToolSpecs()...)
}

// RegisteredTools 返回全量工具目录（硬拒绝面与永久禁区永不出现）。
// 供全量测试用；生产 tools/list 调用 ToolsForPrincipal。
func RegisteredTools() []ToolDef {
	out := make([]ToolDef, 0, len(allToolSpecs))
	for _, s := range allToolSpecs {
		out = append(out, withAnnotations(s))
	}
	return out
}

// ToolNames 返回注册工具名称列表（单测用）。
func ToolNames() []string {
	out := make([]string, 0, len(allToolSpecs))
	for _, s := range allToolSpecs {
		out = append(out, s.Def.Name)
	}
	return out
}

// withAnnotations 按 catalog 的操作等级派生 MCP tool 标注。
//
// 标注是 catalog 的投影，不在 ToolDef 手写，避免与 Operation 漂移。
// 无法解析 action 时原样返回（如纯协议工具）。
func withAnnotations(s toolSpec) ToolDef {
	def := leaseToolSchema(s.Def)
	d, ok := service.DescribeAgentAction(s.Action)
	if !ok {
		return def
	}
	ann := map[string]any{
		"readOnlyHint":               d.IsReadOnly(),
		"destructiveHint":            d.IsDestructive(),
		"openWorldHint":              false,
		"operation":                  d.Operation,
		"riskLevel":                  d.RiskLevel,
		"approvalMode":               d.ApprovalMode,
		"productionApprovalRequired": d.ProductionApprovalRequired,
		"outputClass":                d.OutputClass,
		"resourceType":               d.ResourceType,
		"capability":                 d.V2Capability,
		"requiredPermissions":        d.RequiredPermissions,
	}
	// 部分确认由领域工具自行校验，不能只看统一执行入口的 spec.ConfirmField。
	if d.ConfirmField != "" {
		ann["confirmField"] = d.ConfirmField
	}
	if len(d.ConfirmFields) > 1 {
		ann["confirmFields"] = d.ConfirmFields
	}
	def.Annotations = ann
	return def
}

// ToolsForPrincipal 按 principal 的能力与潜在 scope 动态裁剪工具列表。
// V1 仅显示兼容解释器确实可能允许的工具；V2 按 capability 与 scope 可用性过滤。
func ToolsForPrincipal(p *service.AgentPrincipal) []ToolDef {
	return toolsForDeployment(p, false)
}

func toolsForDeployment(p *service.AgentPrincipal, devTopology bool) []ToolDef {
	if p == nil {
		return nil
	}
	out := make([]ToolDef, 0, len(allToolSpecs))
	for _, s := range allToolSpecs {
		if strings.HasPrefix(s.Action, "agent.test_lease_") && p.TokenID == 0 {
			continue
		}
		if (s.Action == service.AgentActionGitOpsTopologyPreview || s.Action == service.AgentActionGitOpsTopologyApply) && (!devTopology || p.TokenID == 0) {
			continue
		}
		if _, err := service.CanDiscover(p, s.Action); err == nil {
			out = append(out, withAnnotations(s))
		}
	}
	return out
}

// toolActionByName 通过工具名快速查 action。
func toolActionByName(name string) (string, bool) {
	for _, s := range allToolSpecs {
		if s.Def.Name == name {
			return s.Action, true
		}
	}
	return "", false
}

// toolTargetByName 从参数提取 target 类型与 ID 字符串（供流水记录）。
func toolTargetByName(name string, args map[string]any) (targetType, targetID string) {
	if args == nil {
		return "", ""
	}
	action, ok := toolActionByName(name)
	if !ok {
		return "", ""
	}
	d, ok := service.DescribeAgentAction(action)
	if !ok || d.ResourceType == service.AgentResourceNone {
		return "", ""
	}
	if action == service.AgentActionGitOpsTopologyPreview || action == service.AgentActionGitOpsTopologyApply {
		id, err := requireUintArg(args, "manifestId")
		if err != nil {
			return "", ""
		}
		return "release_manifest", strconv.FormatUint(uint64(id), 10)
	}
	id, ok := approvalTargetID(name, args)
	if !ok {
		return "", ""
	}
	// 流水只记录请求指定的快照。审批目标则是授权时查出的所属实例。
	if action == service.AgentActionInstanceSnapshotRollback {
		return "snapshot", strconv.FormatUint(uint64(id), 10)
	}
	return d.ResourceType, strconv.FormatUint(uint64(id), 10)
}

// CallTool 按名称分发工具调用；策略走 action 目录，可信目标由 Agent service 解析。
func CallTool(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, name string, args map[string]any) ToolResult {
	if p == nil {
		return toolErr("需要有效的 Agent Token")
	}
	if args == nil {
		args = map[string]any{}
	}
	// 调用方已断开（请求 ctx 取消）时不再执行工具
	select {
	case <-ctx.Done():
		return toolErr("MCP 调用已取消")
	default:
	}

	// 工具不在 catalog → 未知工具（永久禁区也不在 catalog）
	action, ok := toolActionByName(name)
	if !ok {
		if deps.PrivateAccess.SummaryOnly() {
			return toolErr("PRIVATE_POLICY_DENIED")
		}
		return toolErr("未知工具: " + name + "（硬拒绝面操作不会注册为 tool）")
	}

	if !principalToolAllowed(deps, p, action, args, false) {
		return toolErr("PRIVATE_POLICY_DENIED")
	}
	// 会话凭证只用于入口校验，不进入审批参数、适配器、下游 Worker 或响应元数据。
	if _, exists := args[service.TestLeaseReference]; exists {
		return toolErr("TEST_LEASE_INVALID_INPUT")
	}
	key, _ := args["leaseKey"].(string)
	if _, ok := args["leaseKey"]; ok && !strings.HasPrefix(action, "agent.test_lease_") {
		if !leaseGuarded(name) {
			return toolErr("TEST_LEASE_INVALID_INPUT")
		}
		args = maps.Clone(args)
		delete(args, "leaseKey")
	}
	claim, err := beginToolLease(ctx, deps, p, name, action, args, key)
	if err != nil {
		return toolErr(service.TestLeaseMessage(err))
	}
	defer claim.Done()

	// 审批拦截必须在**任何分发之前**。
	//
	// 位置关键——`callContentTool` 在下面先行处理文件/配置/插件域，
	// 若把拦截放在 switch 之后，`file_issue_transfer_ticket`（签票后可写盘的完整绕过路径）
	// 就已经执行完了，审批形同虚设。
	if blocked, res := interceptApproval(ctx, deps, p, name, action, claim.BindApproval(args)); blocked {
		return res
	}

	result := dispatchTool(claim.DispatchContext(ctx), deps, p, name, action, args)
	if isWriteOperation(service.ActionOperationOf(name)) {
		reason := "not_required"
		if deps.DevMode && (service.ApprovalDecisionFor(name) != "" || action == service.AgentActionGitOpsTopologyApply) {
			reason = "server.dev_mode"
		}
		mode := "direct"
		if action == service.AgentActionOpsAdvance {
			mode = "confirm"
			reason = "human_delegation_required"
		}
		result.Meta = map[string]any{"jianmanager/approval": toolApprovalPolicy(name, mode, reason, deps.DevMode)}
	}
	return result
}

func dispatchTool(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, name, action string, args map[string]any) ToolResult {

	// 内容运维域（文件/配置/插件）在独立文件内分发。
	if res, handled := callContentTool(deps, p, name, action, args); handled {
		return res
	}

	switch name {
	case "agent_whoami":
		if _, err := service.CanDiscover(p, action); err != nil {
			return toolForbidden(err)
		}
		return toolOK(map[string]any{
			"kind":              "agent",
			"name":              p.Name,
			"tokenId":           p.TokenID,
			"tokenPrefix":       p.TokenPrefix,
			"policyVersion":     p.PolicyVersion,
			"scopedInstanceIds": p.ScopedInstanceIDs,
			"scopedNodeIds":     p.ScopedNodeIDs,
			"writeAllowlist":    p.WriteAllowlist,
			"capabilities":      p.Capabilities,
		})

	case "agent_list_nodes":
		if _, err := service.CanDiscover(p, action); err != nil {
			return toolForbidden(err)
		}
		if deps.Node == nil {
			return toolErr("节点服务不可用")
		}
		var out []model.Node
		for _, id := range p.ScopedNodeIDs {
			n, err := deps.Node.GetByID(id)
			if err != nil {
				continue
			}
			out = append(out, *n)
		}
		return toolOK(out)

	case "agent_list_instances":
		if deps.Agent == nil {
			return toolErr("策略服务不可用")
		}
		if deps.Instance == nil {
			return toolErr("实例服务不可用")
		}
		var nodeFilter *uint
		if v, ok := args["nodeId"]; ok {
			nid, err := resourceID(v)
			if err != nil {
				return toolErr("参数 nodeId 无效: " + err.Error())
			}
			nodeFilter = &nid
		}
		list, err := deps.Agent.ListAccessibleInstances(p, nodeFilter)
		if err != nil {
			return toolForbidden(err)
		}
		return toolOK(projectMCPInstances(list))

	case "agent_get_instance":
		id, e := requireID(args)
		if e != nil {
			return toolErr(e.Error())
		}
		if deps.Agent == nil {
			return toolErr("策略服务不可用")
		}
		_, inst, err := deps.Agent.AuthorizeInstanceAction(p, action, id)
		if err != nil {
			return toolForbidden(err)
		}
		// 详情查询在序列化前附加能力画像，与 HTTP GET /instances/:id 同口径。
		// 仅在真正会把它序列化出去的 get_instance 路径附加，不塞回 ResolveInstanceTarget，
		// 以免启停/命令等所有实例级动作都携带无用字段。
		service.AttachCapabilities(inst)
		return toolOK(projectMCPInstance(inst))

	case "agent_get_instance_metrics":
		id, e := requireID(args)
		if e != nil {
			return toolErr(e.Error())
		}
		if deps.Agent == nil {
			return toolErr("策略服务不可用")
		}
		if _, _, err := deps.Agent.AuthorizeInstanceAction(p, action, id); err != nil {
			return toolForbidden(err)
		}
		if deps.Instance == nil {
			return toolErr("实例服务不可用")
		}
		live, argErr := optionalBoolArg(args, "livePlayers")
		if argErr != nil {
			return toolErr(argErr.Error())
		}
		m, err := deps.Instance.GetMetricsWithObservedRegions(ctx, id, false)
		if err != nil {
			return toolErr("查询指标失败: " + err.Error())
		}
		return projectInstanceMetrics(m, live, deps.PrivateAccess.SummaryOnly())

	case "agent_get_instance_logs":
		id, e := requireID(args)
		if e != nil {
			return toolErr(e.Error())
		}
		if deps.Agent == nil {
			return toolErr("策略服务不可用")
		}
		if _, _, err := deps.Agent.AuthorizeInstanceAction(p, action, id); err != nil {
			return toolForbidden(err)
		}
		if deps.LogCoord == nil {
			return toolErr("日志服务不可用")
		}
		limit := 50
		if v, ok := args["limit"]; ok {
			n, err := toUint(v)
			if err != nil || n == 0 {
				return toolErr("参数 limit 无效")
			}
			limit = int(min(n, 200))
		}
		// 查询会触发 Worker 读取并写入缓存，先校验只影响本页展示的字符上限。
		maxChars := 0
		if v, ok := args["maxMessageChars"]; ok {
			n, err := toUint(v)
			if err != nil || n == 0 || n > math.MaxInt {
				return toolErr("参数 maxMessageChars 无效，须为正整数")
			}
			maxChars = int(n)
		}
		// 可选参数：时间范围、LogsQL 过滤、分页游标。
		// 在查询端按时间和表达式过滤，避免只取最新几条时遗漏较早的日志。
		fromUTC, err := optionalString(args, "from")
		if err != nil {
			return toolErr("参数 from 无效，需 RFC3339 时间字符串")
		}
		toUTC, err := optionalString(args, "to")
		if err != nil {
			return toolErr("参数 to 无效，需 RFC3339 时间字符串")
		}
		cursor, err := optionalString(args, "cursor")
		if err != nil {
			return toolErr("参数 cursor 无效")
		}
		filterExpr, err := optionalString(args, "filter")
		if err != nil {
			return toolErr("参数 filter 无效")
		}
		// filter 必须独立校验后再下推：校验失败一律拒绝整个查询，不得退化为
		// 「忽略 filter 继续查」——静默忽略会让调用方以为过滤生效，进而误判
		// 「没有这类日志」。校验只保证框架安全（引号/括号配对、禁管道与注释、≤8KB），
		// 语义由 VictoriaLogs 解析；授权目标另经 AuthorizedTargetIDs 结构性隔离，
		// 不依赖 filter 内容，因此 filter 只能收窄、无法越出该实例。
		if strings.TrimSpace(filterExpr) != "" {
			if err := logcoord.ValidateFilterExpression(filterExpr); err != nil {
				return toolErr(err.Error())
			}
		}
		if fromUTC != "" {
			if _, err := time.Parse(time.RFC3339, fromUTC); err != nil {
				return toolErr("参数 from 需为 RFC3339 时间，如 2026-12-07T15:00:00Z")
			}
		}
		if toUTC != "" {
			if _, err := time.Parse(time.RFC3339, toUTC); err != nil {
				return toolErr("参数 to 需为 RFC3339 时间，如 2026-12-07T16:00:00Z")
			}
		}
		// 走联邦查询：实例日志的权威副本在 Worker 的 VL 里，CP 只做授权与归集。
		// 目标集合仅含已通过 AuthorizeInstanceAction 校验的这一个实例（inst:<id>），
		// 不扩到其他实例，也不读 CP 本地任何表。
		query := logcoord.Query{
			RequestID:           fmt.Sprintf("mcp-instance-logs-%d", id),
			AuthorizedTargetIDs: []string{fmt.Sprintf("inst:%d", id)},
			PrincipalKey:        fmt.Sprintf("agent:%d", p.TokenID),
			Fast:                true,
			FromUTC:             fromUTC,
			ToUTC:               toUTC,
			Filter:              filterExpr,
			Cursor:              cursor,
			Budget:              logcoord.QueryBudget{Limit: limit},
		}
		if cursor != "" {
			if err := inheritInstanceLogPage(deps.LogCoord, args, &query); err != nil {
				return toolErr("查询日志失败: " + err.Error())
			}
		}
		resp, err := deps.LogCoord.Search(ctx, query)
		if err != nil {
			return toolErr("查询日志失败: " + err.Error())
		}
		// 协调器缓存完整事件，只截断本次响应的副本。
		items := resp.Items
		if maxChars > 0 {
			items = make([]logcoord.Event, len(resp.Items))
			copy(items, resp.Items)
			for i := range items {
				items[i].Message = truncateRunes(items[i].Message, maxChars)
			}
		}
		return toolOK(map[string]any{
			"sourceTag":  "federated",
			"items":      items,
			"coverage":   resp.Coverage,
			"nextCursor": resp.NextCursor,
			"exhausted":  resp.Exhausted,
		})

	case "instance_start", "instance_stop", "instance_restart":
		return callLifecycle(ctx, deps, p, action, args)

	case "node_maintenance_enter":
		return callMaintenance(deps, p, action, args, true)
	case "node_maintenance_leave":
		return callMaintenance(deps, p, action, args, false)

	default:
		// Bot 舰队与压测编排域由独立执行器分发。
		if exec, ok := botDomainExec(name); ok {
			return exec(ctx, deps, p, action, args)
		}
		// 扩展工具走注册表 Exec，CallTool 骨架统一处理确认参数。
		return callRegisteredTool(ctx, deps, p, name, action, args)
	}
}

// callRegisteredTool 按工具名查找带 Exec 的 toolSpec 并执行。
// destructive 工具在授权通过后、执行器之前统一校验精确确认参数。
func callRegisteredTool(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, name, action string, args map[string]any) ToolResult {
	spec, ok := findToolSpec(name)
	if !ok || spec.Exec == nil {
		return toolErr("未知工具: " + name)
	}
	// 精确确认会读取真实目标名称；必须先按 scope 授权，避免确认接口成为跨 scope 名称探针。
	if spec.ConfirmField != "" {
		if err := authorizeDestructiveTarget(deps, p, action, args); err != nil {
			return toolForbidden(err)
		}
	}
	// 精确确认：与目标当前名称比对（区分大小写，不 trim）。
	if field := spec.ConfirmField; field != "" {
		if err := verifyDestructiveConfirm(deps, action, args, field); err != nil {
			return toolErr(err.Error())
		}
	}
	return spec.Exec(ctx, deps, p, action, args)
}

func authorizeDestructiveTarget(deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) error {
	id, err := requireID(args)
	if err != nil {
		return err
	}
	d, ok := service.DescribeAgentAction(action)
	if !ok {
		return service.ErrAgentForbidden
	}
	// 实例分组 / 群组的确认目标既不是实例也不是节点——descriptor 复用 instance 资源类型
	// 只为按节点/实例 scope 判定可发现性，其 id 指向分组/群组自身。若沿用实例目标授权，
	// principalCanAccessInstance(分组id, 0) 因实例 scope 不含该 id（且 NodeID=0 使节点 scope 兜底失效）
	// 而恒为 false → 任何 token 都删不掉分组。这类「容器」目标改按节点 scope 授权。
	if isContainerTargetAction(action) {
		if !service.PrincipalHasNodeScope(p) {
			return service.ErrAgentForbidden
		}
		return nil
	}
	target := service.AgentTrustedTarget{ResourceType: d.ResourceType}
	switch d.ResourceType {
	case service.AgentResourceInstance:
		// 按当前归属校验节点范围继承，不能只比较实例编号。
		if deps.Agent == nil {
			return service.ErrAgentForbidden
		}
		_, _, err = deps.Agent.AuthorizeInstanceAction(p, action, id)
		return err
	case service.AgentResourceNode:
		target.NodeID = id
	default:
		return service.ErrAgentForbidden
	}
	_, err = service.Authorize(p, action, target)
	return err
}

// isContainerTargetAction 判定 action 的确认目标是否为「容器」资源（实例分组 / 群组）：
// 其 id 不是实例/节点 id，授权与精确确认均需按容器资源解析，不能当作实例。
// （network_delete 目前走 handler 内联确认，不经过本路径；此处一并纳入，避免同一类缺陷复发。）
func isContainerTargetAction(action string) bool {
	switch action {
	case service.AgentActionInstanceGroupDelete, service.AgentActionNetworkDelete:
		return true
	default:
		return false
	}
}

// findToolSpec 按工具名查找注册表条目。
func findToolSpec(name string) (toolSpec, bool) {
	for _, s := range allToolSpecs {
		if s.Def.Name == name {
			return s, true
		}
	}
	return toolSpec{}, false
}

// verifyDestructiveConfirm 从 args 取确认字段，与 CP 数据库中目标当前名称精确比对。
// 确认失败不进入 service 写路径；返回中文错误供 isError 投影。
func verifyDestructiveConfirm(deps ToolDeps, action string, args map[string]any, field string) error {
	raw, _ := args[field].(string)
	if raw == "" {
		return fmt.Errorf("缺少必填确认参数 %s", field)
	}
	id, err := requireID(args)
	if err != nil {
		return err
	}
	d, ok := service.DescribeAgentAction(action)
	if !ok {
		return fmt.Errorf("未知动作")
	}
	actual, err := confirmTargetName(deps, action, d.ResourceType, id)
	if err != nil {
		return err
	}
	if raw != actual {
		return fmt.Errorf("确认名称与目标不符")
	}
	return nil
}

// confirmTargetName 解析 destructive 目标的当前名称用于精确确认。
// 容器资源（实例分组 / 群组）优先按各自领域服务解析名称——其 id 是分组/群组 id 而非实例 id，
// 不能按实例解析（否则会命中同号实例的名称，误判「确认名称与目标不符」）；
// 其余按 descriptor 的资源类型解析实例 / 节点。
func confirmTargetName(deps ToolDeps, action, resourceType string, id uint) (string, error) {
	switch {
	case action == service.AgentActionInstanceGroupDelete:
		if deps.InstanceGroup == nil {
			return "", fmt.Errorf("实例分组服务不可用")
		}
		node, e := deps.InstanceGroup.Get(id)
		if e != nil {
			return "", fmt.Errorf("确认名称与目标不符")
		}
		return node.Name, nil
	case action == service.AgentActionNetworkDelete:
		if deps.Network == nil {
			return "", fmt.Errorf("群组服务不可用")
		}
		detail, e := deps.Network.Get(id)
		if e != nil {
			return "", fmt.Errorf("确认名称与目标不符")
		}
		return detail.Name, nil
	}
	switch resourceType {
	case service.AgentResourceInstance:
		if deps.Instance == nil {
			return "", fmt.Errorf("实例服务不可用")
		}
		inst, e := deps.Instance.GetByID(id)
		if e != nil {
			return "", fmt.Errorf("确认名称与目标不符")
		}
		return inst.Name, nil
	case service.AgentResourceNode:
		if deps.Node == nil {
			return "", fmt.Errorf("节点服务不可用")
		}
		if action == service.AgentActionNodePurgeArchived {
			archived, e := deps.Node.GetArchived(id)
			if e != nil {
				return "", fmt.Errorf("确认名称与目标不符")
			}
			return archived.GetName(), nil
		}
		active, e := deps.Node.GetByID(id)
		if e != nil {
			return "", fmt.Errorf("确认名称与目标不符")
		}
		return active.Name, nil
	default:
		return "", fmt.Errorf("确认参数仅适用于节点/实例目标")
	}
}

// registerToolSpecs 追加工具到全局目录（域文件 init 调用）。
func registerToolSpecs(specs ...toolSpec) {
	allToolSpecs = append(allToolSpecs, specs...)
}

// callLifecycle 实例生命周期工具调用：可信目标授权 + expected node 派发。
// 若 deps.Agent 为 nil（unit test 轻量场景），回退 ResolveAction 仅做主体内存判断。
func callLifecycle(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	_ = ctx
	id, e := requireID(args)
	if e != nil {
		return toolErr(e.Error())
	}
	// 有 Agent service → 可信目标授权 + expected node（生产路径）。
	if deps.Agent != nil {
		_, inst, err := deps.Agent.AuthorizeInstanceAction(p, action, id)
		if err != nil {
			return toolForbidden(err)
		}
		if deps.Instance == nil {
			return toolErr("实例服务不可用")
		}
		expectedNodeID := inst.NodeID
		var execErr error
		switch action {
		case service.AgentActionInstanceStart:
			execErr = deps.Instance.StartForExpectedNode(id, expectedNodeID)
		case service.AgentActionInstanceStop:
			execErr = deps.Instance.StopForExpectedNode(id, expectedNodeID)
		case service.AgentActionInstanceRestart:
			execErr = deps.Instance.RestartForExpectedNode(id, expectedNodeID)
		default:
			return toolErr("未知生命周期动作: " + action)
		}
		if execErr != nil {
			return toolErr(execErr.Error())
		}
		return toolOK(map[string]any{"ok": true})
	}
	// 无 Agent service → 先做主体内存策略判断，再检查服务可用性（unit test / legacy）。
	if err := service.ResolveAction(p, action, id, 0); err != nil {
		return toolForbidden(err)
	}
	if deps.Instance == nil {
		return toolErr("实例服务不可用")
	}
	var execErr error
	switch action {
	case service.AgentActionInstanceStart:
		execErr = deps.Instance.Start(id)
	case service.AgentActionInstanceStop:
		execErr = deps.Instance.Stop(id)
	case service.AgentActionInstanceRestart:
		execErr = deps.Instance.Restart(id)
	default:
		return toolErr("未知生命周期动作: " + action)
	}
	if execErr != nil {
		return toolErr(execErr.Error())
	}
	return toolOK(map[string]any{"ok": true})
}

// callMaintenance 节点维护工具调用。
func callMaintenance(deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any, enabled bool) ToolResult {
	id, e := requireID(args)
	if e != nil {
		return toolErr(e.Error())
	}
	if deps.Agent == nil {
		return toolErr("策略服务不可用")
	}
	if _, err := deps.Agent.AuthorizeNodeAction(p, action, id); err != nil {
		return toolForbidden(err)
	}
	if deps.Node == nil {
		return toolErr("节点服务不可用")
	}
	if _, err := deps.Node.SetMaintenance(id, enabled); err != nil {
		return toolErr(err.Error())
	}
	return toolOK(map[string]any{"ok": true})
}

func emptySchema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
}

func resourceIDProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "description": desc}
}

func idSchema(desc string) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id": resourceIDProp(desc),
		},
		"required": []string{"id"},
	}
}

func requireID(args map[string]any) (uint, error) {
	v, ok := args["id"]
	if !ok {
		return 0, fmt.Errorf("缺少必填参数 id")
	}
	return resourceID(v)
}

// 资源主键必须为正；偏移量、计数等非负参数仍使用 toUint。
func resourceID(value any) (uint, error) {
	id, err := toUint(value)
	if err != nil {
		return 0, err
	}
	if id == 0 {
		return 0, fmt.Errorf("须为正整数")
	}
	return id, nil
}

// inheritInstanceLogPage 只补齐省略的条件。显式空值也交给协调器比对，
// 主体、授权目标和游标始终来自当前请求，由 Search 重新校验。
func inheritInstanceLogPage(coord *logcoord.Coordinator, args map[string]any, q *logcoord.Query) error {
	page, err := logcoord.DecodePageCursor(q.Cursor)
	if err != nil {
		return fmt.Errorf("%w: %v", logcoord.ErrViewReuseMismatch, err)
	}
	view, ok := coord.GetView(page.ViewID)
	// 页长以服务端视图为准，不能通过同时修改游标和显式 limit 改变。
	if !ok || page.PageLimit != view.Budget.Limit {
		return fmt.Errorf("%w: 分页游标与原日志视图不匹配或已失效", logcoord.ErrViewReuseMismatch)
	}
	if _, supplied := args["limit"]; !supplied {
		q.Budget.Limit = view.Budget.Limit
	}
	if _, supplied := args["from"]; !supplied {
		q.FromUTC = view.FromUTC
	}
	if _, supplied := args["to"]; !supplied {
		q.ToUTC = view.ToUTC
	}
	if _, supplied := args["filter"]; !supplied {
		q.Filter = view.Filter
	}
	return nil
}

// truncateRunes 为省略号预留一个字符，避免提示本身超过消息上限。
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max-1]) + "…"
}

func toUint(v any) (uint, error) {
	switch n := v.(type) {
	case float64:
		if n < 0 || n != float64(uint64(n)) {
			return 0, fmt.Errorf("须为正整数")
		}
		return uint(n), nil
	case json.Number:
		i, err := n.Int64()
		if err != nil || i < 0 {
			return 0, fmt.Errorf("须为正整数")
		}
		return uint(i), nil
	case int:
		if n < 0 {
			return 0, fmt.Errorf("须为正整数")
		}
		return uint(n), nil
	case int64:
		if n < 0 {
			return 0, fmt.Errorf("须为正整数")
		}
		return uint(n), nil
	case string:
		i, err := strconv.ParseUint(n, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("须为正整数")
		}
		return uint(i), nil
	default:
		return 0, fmt.Errorf("类型无效")
	}
}

func toolOK(v any) ToolResult {
	text := "{}"
	if v != nil {
		b, err := json.Marshal(v)
		if err != nil {
			return toolErr("序列化结果失败: " + err.Error())
		}
		text = string(b)
	}
	return ToolResult{
		Content: []ToolContent{{Type: "text", Text: text}},
	}
}

func toolErr(msg string) ToolResult {
	return ToolResult{
		Content: []ToolContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}

func toolForbidden(err error) ToolResult {
	msg := "能力/scope 不足或操作被拒绝"
	if err != nil && !errors.Is(err, service.ErrAgentForbidden) {
		msg = err.Error()
	}
	return toolErr(msg)
}

func projectInstanceMetrics(m *service.MetricsData, live, summaryOnly bool) ToolResult {
	if m == nil || (live && (m.DirectOnlinePlayers == nil || *m.DirectOnlinePlayers < 0)) {
		return toolErr("当前节点未返回 SLP 或 Query 实时人数，请确认 Worker 版本和游戏端口")
	}
	data := *m
	if live {
		data.OnlinePlayers = *m.DirectOnlinePlayers
		data.PlayersAvailable = true
	}
	if summaryOnly {
		return toolOK(map[string]any{"onlinePlayers": data.OnlinePlayers, "playersAvailable": data.PlayersAvailable, "memoryMb": data.MemoryMB, "tps": data.TPS})
	}
	if !live {
		return toolOK(m)
	}
	return toolOK(struct {
		*service.MetricsData
		Source string `json:"onlinePlayersSource"`
	}{&data, "direct"})
}
