package service

import (
	"fmt"
	"sort"
	"strings"
)

// Agent 策略版本与 V2 能力常量。
const (
	AgentPolicyVersionV1 = 1
	AgentPolicyVersionV2 = 2

	AgentCapabilityNodeRead            = "node.read"
	AgentCapabilityNodeOperate         = "node.operate"
	AgentCapabilityMcbotInstall        = "node.mcbot.install"
	AgentCapabilityNodeDestructive     = "node.destructive"
	AgentCapabilityInstanceRead        = "instance.read"
	AgentCapabilityFileRead            = "file.read"
	AgentCapabilityInstanceWrite       = "instance.write"
	AgentCapabilityInstanceLife        = "instance.life"
	AgentCapabilityInstanceCommand     = "instance.command"
	AgentCapabilityInstanceProvision   = "instance.provision"
	AgentCapabilityInstanceConfigure   = "instance.configure"
	AgentCapabilityInstanceContent     = "instance.content"
	AgentCapabilityInstanceDestructive = "instance.destructive"
	// 配置、文件、插件与密钥细粒度能力。
	AgentCapabilityConfigRead        = "config.read"
	AgentCapabilityConfigWrite       = "config.write"
	AgentCapabilityConfigRollback    = "config.rollback"
	AgentCapabilityFileWrite         = "file.write"
	AgentCapabilityFileDestructive   = "file.destructive"
	AgentCapabilityPluginRead        = "plugin.read"
	AgentCapabilityPluginWrite       = "plugin.write"
	AgentCapabilityPluginDestructive = "plugin.destructive"
	AgentCapabilitySecretMetadata    = "secret.metadata"
	AgentCapabilitySecretReveal      = "secret.reveal"
	AgentCapabilityBotRead           = "bot.read"
	AgentCapabilityBotManage         = "bot.manage"
	AgentCapabilityBotLoad           = "bot.load"
	AgentCapabilityObservabilityRead = "observability.read"
	AgentCapabilitySystemRead        = "system.read"
	AgentCapabilityTaskRead          = "task.read"
	AgentCapabilityAlertRead         = "alert.read"

	// V1 流水兼容标签（非授权来源）。
	AgentLegacyCapabilityRead            = "legacy.read"
	AgentLegacyCapabilityInstanceLife    = "legacy.instance.life"
	AgentLegacyCapabilityNodeMaintenance = "legacy.node.maintenance"

	AgentResourceNone     = "none"
	AgentResourceNode     = "node"
	AgentResourceInstance = "instance"
	// Bot 与压测运行资源；授权均回落到所属实例（botrun 另叠加 executor 节点校验）。
	AgentResourceBot    = "bot"
	AgentResourceBotRun = "botrun"

	AgentOperationRead        = "read"
	AgentOperationWrite       = "write"
	AgentOperationDestructive = "destructive"
)

// AgentActionDescriptor 统一 action 目录条目。
type AgentActionDescriptor struct {
	Action          string
	V2Capability    string
	ResourceType    string
	Operation       string
	V1Allowed       bool
	V1WriteAllow    string
	HTTPMethod      string
	HTTPPath        string
	HTTPInContract  bool
	RequiresConfirm bool // 工具要求精确确认目标，与平台审批相互独立
	ConfirmField    string
	// ConfirmFields 仅在有多种等价确认方式时提供，首项作为兼容的 ConfirmField。
	ConfirmFields []string
	// ProductionApprovalRequired 描述生产策略，不随开发模式或助手本人确认而变化。
	ProductionApprovalRequired bool

	// Summary 是一句话摘要，供 MCP tool Description 使用。
	Summary string
	// RiskLevel 是客户端展示用的风险分级；不替代服务端授权和审批。
	RiskLevel string
	// ApprovalMode 是当前 action 的执行策略摘要：none/direct/confirm/approval。
	ApprovalMode string
	// OutputClass 是输出敏感度摘要：none/summary/sensitive/credential。
	OutputClass string
	// RequiredPermissions 是用户 RBAC 读取该 action 所需的权限节点；空表示仅使用 capability/scope。
	RequiredPermissions []string

	// AgentSubjectOnly 该 action **只能由 Agent 主体发起**，人类不可申请、不可代签。
	//
	// 【为什么需要这个字段，而不是「没有 HTTP 端点就等于人类申请不了」】
	// 后者是**隐含**约束：今天人类没有入口，靠的是没人去加；一旦有人给人类侧
	// 加一个「顺便也能申请」的端点，约束就无声消失了，而代码里没有任何地方
	// 表达过「这不该给人类」。把边界写成数据后：
	//   - 出票阶段就拒绝人类主体（见 approval_intercept.go），不是等批准后才炸；
	//   - 执行期另有兜底（见 approval_adapters.go 的 loadTicketPrincipal）；
	//   - 目录本身可被测试断言，新增入口若绕过会被用例抓到。
	//
	// 【判据】该动作的产出物是否为「一把只能由 Token 消费的凭据」。
	// 传输票据是典型：Consume 时会按 claims.TokenID 重建主体重跑授权
	// （见 agent_transfer_ticket.go），人类没有 TokenID，硬造一个假身份
	// 恰恰是被明令禁止的事。
	AgentSubjectOnly bool
}

// IsDestructive 报告该 action 是否为破坏性操作。
// destructive 操作在 MCP 层须带 destructiveHint 标注，客户端据此在调用前征求用户确认。
func (d AgentActionDescriptor) IsDestructive() bool {
	return d.Operation == AgentOperationDestructive
}

// IsReadOnly 报告该 action 是否只读。

// WithDerivedMetadata 用统一目录为旧条目补齐风险、审批和输出分类元数据。
// 这些字段用于 MCP/助手披露和审计提示，不会替代最终授权、审批或服务层脱敏。
func (d AgentActionDescriptor) WithDerivedMetadata() AgentActionDescriptor {
	if d.RiskLevel == "" {
		switch d.Operation {
		case AgentOperationRead:
			d.RiskLevel = "low"
		case AgentOperationDestructive:
			d.RiskLevel = "critical"
		default:
			d.RiskLevel = "medium"
		}
	}
	// 确认只决定兼容字段的展示优先级，不替代生产审批。登记表使用去掉入口前缀的工具名。
	need, err := ClassifyApprovalRequirement(strings.TrimPrefix(d.Action, "agent."), d.Operation == AgentOperationWrite || d.IsDestructive())
	d.ProductionApprovalRequired = err == nil && need.Required
	if len(d.ConfirmFields) > 0 {
		d.ConfirmFields = append([]string(nil), d.ConfirmFields...)
		d.ConfirmField = d.ConfirmFields[0]
	}
	if d.ApprovalMode == "" {
		switch {
		case d.RequiresConfirm:
			d.ApprovalMode = "confirm"
		case d.IsReadOnly():
			d.ApprovalMode = "none"
		case d.ProductionApprovalRequired:
			d.ApprovalMode = "approval"
		default:
			d.ApprovalMode = "direct"
		}
	}
	if d.OutputClass == "" {
		d.OutputClass = "none"
		if d.Operation == AgentOperationRead {
			d.OutputClass = "summary"
		}
		if strings.Contains(d.Action, "env") || strings.Contains(d.Action, "config_read") ||
			strings.Contains(d.Action, "config_diff") || strings.Contains(d.Action, "file_read") ||
			strings.Contains(d.Action, "instance_logs") || strings.Contains(d.Action, "probe_") ||
			strings.Contains(d.Action, "crash") {
			d.OutputClass = "sensitive"
		}
		if strings.Contains(d.Action, "transfer_ticket") || strings.Contains(d.Action, "secret") {
			d.OutputClass = "credential"
		}
	}
	return d
}
func (d AgentActionDescriptor) IsReadOnly() bool {
	return d.Operation == AgentOperationRead
}

// AgentAuthorization 授权结果；Capability 供调用流水记录。
type AgentAuthorization struct {
	Capability string
}

// AgentTrustedTarget 由 CP 可信数据解析后的目标；客户端不得伪造归属。
type AgentTrustedTarget struct {
	ResourceType string
	InstanceID   uint
	NodeID       uint
}

var agentKnownCapabilities = map[string]struct{}{
	AgentCapabilityNodeRead:            {},
	AgentCapabilityNodeOperate:         {},
	AgentCapabilityMcbotInstall:        {},
	AgentCapabilityNodeDestructive:     {},
	AgentCapabilityInstanceRead:        {},
	AgentCapabilityFileRead:            {},
	AgentCapabilityInstanceWrite:       {},
	AgentCapabilityInstanceLife:        {},
	AgentCapabilityInstanceCommand:     {},
	AgentCapabilityInstanceProvision:   {},
	AgentCapabilityInstanceConfigure:   {},
	AgentCapabilityInstanceContent:     {},
	AgentCapabilityInstanceDestructive: {},
	AgentCapabilityConfigRead:          {},
	AgentCapabilityConfigWrite:         {},
	AgentCapabilityConfigRollback:      {},
	AgentCapabilityFileWrite:           {},
	AgentCapabilityFileDestructive:     {},
	AgentCapabilityPluginRead:          {},
	AgentCapabilityPluginWrite:         {},
	AgentCapabilityPluginDestructive:   {},
	AgentCapabilitySecretMetadata:      {},
	AgentCapabilitySecretReveal:        {},
	AgentCapabilityBotRead:             {},
	AgentCapabilityBotManage:           {},
	AgentCapabilityBotLoad:             {},
	AgentCapabilityObservabilityRead:   {},
	AgentCapabilitySystemRead:          {},
	AgentCapabilityTaskRead:            {},
	AgentCapabilityAlertRead:           {},
}

// agentActionCatalog 是 action→capability→scope 的唯一真源。
var agentActionCatalog = map[string]AgentActionDescriptor{
	AgentActionWhoami: {
		Action: AgentActionWhoami, ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		V1Allowed: true, HTTPMethod: "GET", HTTPPath: "/api/v1/agent/whoami", HTTPInContract: true,
		Summary: "显示当前 Agent Token 的身份、策略版本与能力",
	},
	AgentActionListNodes: {
		Action: AgentActionListNodes, V2Capability: AgentCapabilityNodeRead,
		ResourceType: AgentResourceNode, Operation: AgentOperationRead,
		V1Allowed: true, HTTPMethod: "GET", HTTPPath: "/api/v1/agent/nodes", HTTPInContract: true,
		Summary: "列出 Token scope 内的节点",
	},
	AgentActionListInstances: {
		Action: AgentActionListInstances, V2Capability: AgentCapabilityInstanceRead,
		ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		V1Allowed: true, HTTPMethod: "GET", HTTPPath: "/api/v1/agent/instances", HTTPInContract: true,
		Summary: "列出 Token scope 内的实例",
	},
	AgentActionGetInstance: {
		Action: AgentActionGetInstance, V2Capability: AgentCapabilityInstanceRead,
		ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		V1Allowed: true, HTTPMethod: "GET", HTTPPath: "/api/v1/agent/instances/:id", HTTPInContract: true,
		Summary: "查看实例当前状态",
	},
	AgentActionGetInstanceMetrics: {
		Action: AgentActionGetInstanceMetrics, V2Capability: AgentCapabilityObservabilityRead,
		ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		V1Allowed: true, HTTPMethod: "GET", HTTPPath: "/api/v1/agent/instances/:id/metrics", HTTPInContract: true,
		Summary: "读取实例运行指标",
	},
	AgentActionGetInstanceLogs: {
		Action: AgentActionGetInstanceLogs, V2Capability: AgentCapabilityObservabilityRead,
		ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		V1Allowed: true, // MCP 专属，不进 HTTP 契约投影
		Summary:   "读取实例日志（仅 MCP）",
	},
	// 助手概览类只读：ResourceType=none，只按能力把关。
	AgentActionClusterOverview: {
		Action: AgentActionClusterOverview, V2Capability: AgentCapabilitySystemRead,
		ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		V1Allowed:           true, // 只读聚合，MCP 专属，不进 HTTP 契约投影
		RequiredPermissions: []string{"instance.read"},
		Summary:             "汇总集群概览（仅 MCP）",
	},
	AgentActionListTasksBrief: {
		Action: AgentActionListTasksBrief, V2Capability: AgentCapabilityTaskRead,
		ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		V1Allowed:           true, // 只读聚合，MCP 专属，不进 HTTP 契约投影
		RequiredPermissions: []string{"task.read"},
		Summary:             "列出任务简报（仅 MCP）",
	},
	AgentActionListAlertsBrief: {
		Action: AgentActionListAlertsBrief, V2Capability: AgentCapabilityAlertRead,
		ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		V1Allowed:           true, // 只读聚合，MCP 专属，不进 HTTP 契约投影
		RequiredPermissions: []string{"alert.read"},
		Summary:             "列出告警简报（仅 MCP）",
	},
	AgentActionSystemOverview: {
		Action: AgentActionSystemOverview, V2Capability: AgentCapabilitySystemRead,
		ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		V1Allowed:           true, // 只读聚合，MCP 专属，不进 HTTP 契约投影
		RequiredPermissions: []string{"task.read", "alert.read"},
		Summary:             "汇总系统状态（仅 MCP）",
	},
	AgentActionNodeHealthList: {
		Action: AgentActionNodeHealthList, V2Capability: AgentCapabilityObservabilityRead,
		ResourceType: AgentResourceNode, Operation: AgentOperationRead,
		V1Allowed: false, Summary: "列出节点健康摘要（仅 MCP）",
	},
	AgentActionInstanceHealthList: {
		Action: AgentActionInstanceHealthList, V2Capability: AgentCapabilityObservabilityRead,
		ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		V1Allowed: false, Summary: "列出实例健康摘要（仅 MCP）",
	},
	AgentActionInstanceProblemSummary: {
		Action: AgentActionInstanceProblemSummary, V2Capability: AgentCapabilityObservabilityRead,
		ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		V1Allowed: false, Summary: "查看实例问题摘要（仅 MCP）",
	},
	AgentActionInstanceStart: {
		Action: AgentActionInstanceStart, V2Capability: AgentCapabilityInstanceLife,
		ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		V1Allowed: true, V1WriteAllow: AgentWriteInstanceLife,
		HTTPMethod: "POST", HTTPPath: "/api/v1/agent/instances/:id/start", HTTPInContract: true,
		Summary: "启动实例",
	},
	AgentActionInstanceStop: {
		Action: AgentActionInstanceStop, V2Capability: AgentCapabilityInstanceLife,
		ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		V1Allowed: true, V1WriteAllow: AgentWriteInstanceLife,
		HTTPMethod: "POST", HTTPPath: "/api/v1/agent/instances/:id/stop", HTTPInContract: true,
		Summary: "优雅停止实例",
	},
	AgentActionInstanceRestart: {
		Action: AgentActionInstanceRestart, V2Capability: AgentCapabilityInstanceLife,
		ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		V1Allowed: true, V1WriteAllow: AgentWriteInstanceLife,
		HTTPMethod: "POST", HTTPPath: "/api/v1/agent/instances/:id/restart", HTTPInContract: true,
		Summary: "重启实例",
	},
	AgentActionNodeMaintenanceEnter: {
		Action: AgentActionNodeMaintenanceEnter, V2Capability: AgentCapabilityNodeOperate,
		ResourceType: AgentResourceNode, Operation: AgentOperationWrite,
		V1Allowed: true, V1WriteAllow: AgentWriteNodeMaintenance,
		HTTPMethod: "POST", HTTPPath: "/api/v1/agent/nodes/:id/maintenance/enter", HTTPInContract: true,
		Summary: "让节点进入维护模式",
	},
	AgentActionNodeMaintenanceLeave: {
		Action: AgentActionNodeMaintenanceLeave, V2Capability: AgentCapabilityNodeOperate,
		ResourceType: AgentResourceNode, Operation: AgentOperationWrite,
		V1Allowed: true, V1WriteAllow: AgentWriteNodeMaintenance,
		HTTPMethod: "POST", HTTPPath: "/api/v1/agent/nodes/:id/maintenance/leave", HTTPInContract: true,
		Summary: "让节点退出维护模式",
	},
}

// capabilityDomainActions 是节点/实例扩展 action，经 init 注入 catalog，
// 保持 map 字面量本体不被并行分支争用（与其它域的追加风格一致）。
var capabilityDomainActions = []AgentActionDescriptor{
	{Action: AgentActionTestLeaseStatus, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, AgentSubjectOnly: true, Summary: "查看测试区占用"},
	{Action: AgentActionTestLeaseAcquire, V2Capability: AgentCapabilityInstanceLife, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, AgentSubjectOnly: true, OutputClass: "credential", Summary: "申请测试区租约"},
	{Action: AgentActionTestLeaseRecover, V2Capability: AgentCapabilityInstanceLife, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, AgentSubjectOnly: true, OutputClass: "credential", Summary: "恢复原任务的测试区租约"},
	{Action: AgentActionTestLeaseRenew, V2Capability: AgentCapabilityInstanceLife, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, AgentSubjectOnly: true, Summary: "续租测试区"},
	{Action: AgentActionTestLeaseRelease, V2Capability: AgentCapabilityInstanceLife, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, AgentSubjectOnly: true, Summary: "释放测试区"},
	{Action: AgentActionNodeGet, V2Capability: AgentCapabilityNodeRead, ResourceType: AgentResourceNode, Operation: AgentOperationRead,
		Summary: "查看节点详情"},
	{Action: AgentActionNodeGetMetrics, V2Capability: AgentCapabilityObservabilityRead, ResourceType: AgentResourceNode, Operation: AgentOperationRead,
		Summary: "读取节点运行指标"},
	{Action: AgentActionNodeMcbotCheck, V2Capability: AgentCapabilityNodeOperate, ResourceType: AgentResourceNode, Operation: AgentOperationRead,
		Summary: "检查节点的 mcbot 稳定版"},
	{Action: AgentActionNodeMcbotUpdate, V2Capability: AgentCapabilityNodeOperate, ResourceType: AgentResourceNode, Operation: AgentOperationWrite,
		Summary: "校验并更新节点空闲的 mcbot"},
	{Action: AgentActionNodeMcbotUpload, V2Capability: AgentCapabilityMcbotInstall, ResourceType: AgentResourceNode, Operation: AgentOperationWrite,
		AgentSubjectOnly: true, RiskLevel: "high", Summary: "安装节点管理员已批准的机器人制品"},
	{Action: AgentActionNodeCheckDocker, V2Capability: AgentCapabilityNodeOperate, ResourceType: AgentResourceNode, Operation: AgentOperationRead,
		Summary: "检查节点 Docker 环境"},
	{Action: AgentActionNodeDrain, V2Capability: AgentCapabilityNodeOperate, ResourceType: AgentResourceNode, Operation: AgentOperationWrite,
		Summary: "排空节点上的实例"},
	{Action: AgentActionNodeListArchived, V2Capability: AgentCapabilityNodeRead, ResourceType: AgentResourceNode, Operation: AgentOperationRead,
		Summary: "列出已归档节点"},
	{Action: AgentActionNodePurgeArchived, V2Capability: AgentCapabilityNodeDestructive, ResourceType: AgentResourceNode, Operation: AgentOperationDestructive, RequiresConfirm: true,
		ConfirmField: "confirmNodeName", Summary: "永久清除已归档节点（不可恢复）"},
	{Action: AgentActionInstanceSearch, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		Summary: "在 Token scope 内搜索实例"},
	{Action: AgentActionInstanceGetEnv, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		Summary: "获取实例环境变量视图"},
	{Action: AgentActionInstanceListCrashSnapshots, V2Capability: AgentCapabilityObservabilityRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		Summary: "列出实例崩溃快照元数据"},
	// 创建类：目标资源类型按节点授权（创建前尚无实例），clone/rebuild 源实例仍走 instance。
	{Action: AgentActionInstanceCreate, V2Capability: AgentCapabilityInstanceProvision, ResourceType: AgentResourceNode, Operation: AgentOperationWrite,
		Summary: "在节点上创建新实例"},
	{Action: AgentActionInstanceProvisionServer, V2Capability: AgentCapabilityInstanceProvision, ResourceType: AgentResourceNode, Operation: AgentOperationWrite,
		Summary: "按服务端规格初始化实例"},
	{Action: AgentActionInstanceImportInspect, V2Capability: AgentCapabilityInstanceProvision, ResourceType: AgentResourceNode, Operation: AgentOperationRead,
		Summary: "导入前检视待导入实例"},
	{Action: AgentActionInstanceImport, V2Capability: AgentCapabilityInstanceProvision, ResourceType: AgentResourceNode, Operation: AgentOperationWrite,
		Summary: "导入既有实例"},
	{Action: AgentActionInstanceClone, V2Capability: AgentCapabilityInstanceProvision, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "克隆实例"},
	{Action: AgentActionInstanceRebuild, V2Capability: AgentCapabilityInstanceProvision, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "重建实例"},
	{Action: AgentActionInstanceUpdateConfig, V2Capability: AgentCapabilityInstanceConfigure, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "更新实例配置"},
	// 实例标签：权限面比 configure 更轻（instance.write），仅动 tags 字段。
	{Action: AgentActionArchiveStatus, V2Capability: AgentCapabilityNodeRead, ResourceType: AgentResourceNode, Operation: AgentOperationRead, OutputClass: "summary", Summary: "读取本人的归档副本位置和重建进度"},
	{Action: AgentActionArchivePreview, V2Capability: AgentCapabilityNodeRead, ResourceType: AgentResourceNode, Operation: AgentOperationRead, OutputClass: "summary", Summary: "预检归档副本、复核或重建目标"},
	{Action: AgentActionArchiveRequest, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceNode, Operation: AgentOperationWrite, OutputClass: "summary", Summary: "申请归档复制、复验或重建，独立复核与最终执行在 Web 进行"},
	{Action: AgentActionOpsSchedule, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, OutputClass: "summary", Summary: "读取授权目标的调度状态，隐藏命令及正文"},
	{Action: AgentActionOpsGuide, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, OutputClass: "summary", Summary: "读取接管和发布向导的进度及实例绑定"},
	{Action: AgentActionOpsInventoryFiles, V2Capability: AgentCapabilityInstanceContent, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, OutputClass: "sensitive", Summary: "按向导的白名单检查可接管的相对文件与制品"},
	{Action: AgentActionOpsReleaseDiff, V2Capability: AgentCapabilityInstanceContent, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, OutputClass: "sensitive", Summary: "核对本人的发布单文件差异摘要、版本与运行状态"},
	{Action: AgentActionOpsInventory, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, Summary: "查看本身份可发现的能力和实例权限"},
	{Action: AgentActionOpsPreview, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, Summary: "预检全部入口、后端和接收服或检查退役依赖"},
	{Action: AgentActionOpsRequest, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, Summary: "创建待复核维护或退役单并锁定成员，人工确认后才能执行"},
	{Action: AgentActionOpsAdvance, V2Capability: AgentCapabilityInstanceLife, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, RequiresConfirm: true, ConfirmField: "confirmation", OutputClass: "summary", RiskLevel: "critical", Summary: "独立审批并显式委托后由申请令牌推进指定维护步骤，Web 接手即停止委托"},
	{Action: AgentActionOpsStatus, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, Summary: "读取维护回执和归档进度"},
	{Action: AgentActionFleetStatus, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, Summary: "分批位置与目标回执"},
	{Action: AgentActionFleetPrepare, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, Summary: "创建待审晋级候选"},
	{Action: AgentActionFleetProof, V2Capability: AgentCapabilityInstanceContent, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, OutputClass: "sensitive", Summary: "读取可晋级签名回执"},
	{Action: AgentActionWindowPlan, V2Capability: AgentCapabilityInstanceLife, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, Summary: "提议专用测试入口维护，等待人类独立复核"},
	{Action: AgentActionWindowStatus, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, Summary: "查询维护与入口状态"},
	{Action: AgentActionMaintenancePropose, V2Capability: AgentCapabilityInstanceLife, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, Summary: "提议实例维护，需人工接手"},
	{Action: AgentActionMaintenanceStatus, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, Summary: "读取本身份的维护提议结果"},
	{Action: AgentActionReleasePropose, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, Summary: "提议测试发布或历史回退，需人工接手"},
	{Action: AgentActionReleaseStatus, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, Summary: "读取本人的发布和回退状态"},
	{Action: AgentActionInstanceUpdateTags, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "更新实例标签"},
	// task_get 无固定资源类型：先按 task 关联实例归属重验，再走 instance.read 能力。
	{Action: AgentActionTaskGet, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		Summary: "查询异步任务状态"},
	// 审批票据自查：无固定资源类型（按 TokenID 限域，见 ApprovalService 的按票过滤）。
	// list/get 是读；withdraw 是写但**不产生任何外部副作用**（只改自己的票状态），
	// 因此 V1WriteAllow 留空且 V1Allowed=false——V1 白名单里没有“审批”这一档，
	// 宁可让 V1 Token 用不了自查，也不给它新开口子。
	{Action: AgentActionApprovalList, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		Summary: "列出本 Token 名下的审批票据"},
	{Action: AgentActionApprovalGet, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		Summary: "查看审批票据详情"},
	{Action: AgentActionApprovalWithdraw, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceNone, Operation: AgentOperationWrite,
		Summary: "撤回自己发起的审批票据"},
	// 实例分组：分组自身无独立资源类型，按节点/实例 scope 判定可发现性（复用 instance 分支）。
	{Action: AgentActionInstanceGroupList, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		Summary: "列出实例分组"},
	{Action: AgentActionInstanceGroupRead, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		Summary: "查看实例分组详情"},
	{Action: AgentActionInstanceGroupCreate, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "创建实例分组"},
	{Action: AgentActionInstanceGroupUpdate, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "更新实例分组"},
	{Action: AgentActionInstanceGroupDelete, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationDestructive, RequiresConfirm: true,
		ConfirmField: "confirmGroupName", Summary: "删除实例分组（不可恢复）"},
	{Action: AgentActionInstanceGroupAddMembers, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "向实例分组添加成员"},
	{Action: AgentActionInstanceGroupRemoveMembers, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "从实例分组移除成员"},
	{Action: AgentActionInstanceSendCommand, V2Capability: AgentCapabilityInstanceCommand, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "向运行中实例下发控制台命令"},
	// 业务桥（JBIS）：让 Agent Token 在 scope 内读能力清单、下发业务命令。
	// 清单是纯发现，走 instance.read；下发的**基础门**也是 instance.read，
	// 真正的细粒度收窄在 handler 里按 BusinessCapabilityFor(domain, action) 再做一次
	// （未知动作落到 instance.destructive，即默认拒绝而不是默认放行）。
	//
	// 【为什么这两条 HTTPInContract=false】契约表（AgentOpsContract）表达的是
	// **V1 运维面**：CLI/MCP/curl 拿 WriteAllowlist 能直接调到的 HTTP 投影。
	// 而业务通道对 V1 恒拒绝——V1 的两个白名单项（instance.life / node.maintenance）
	// 表达不了业务动作粒度，强行投影只会让契约表出现「Kind=write 但 WriteAllow 为空」
	// 这种自相矛盾的行。放进契约表等于对外承诺一个 V1 永远调不通的端点。
	//
	// 两者仍保留 Operation/V2Capability：V2 的鉴权走 authorizeCapability 读 V2Capability，
	// 与是否进契约表无关。
	{Action: AgentActionInstanceBusinessManifest, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		HTTPMethod: "GET", HTTPPath: "/api/v1/agent/instances/:id/business/manifest", HTTPInContract: false,
		Summary: "读取实例业务能力清单"},
	{Action: AgentActionInstanceBusinessCall, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		HTTPMethod: "POST", HTTPPath: "/api/v1/agent/instances/:id/business", HTTPInContract: false,
		Summary: "下发实例业务动作"},
	{Action: AgentActionInstanceBatch, V2Capability: AgentCapabilityInstanceLife, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "批量下发实例生命周期操作"},
	{Action: AgentActionInstanceKill, V2Capability: AgentCapabilityInstanceDestructive, ResourceType: AgentResourceInstance, Operation: AgentOperationDestructive, RequiresConfirm: true,
		ConfirmField: "confirmInstanceName", Summary: "强制终止实例（不保证优雅退出）"},
	{Action: AgentActionInstanceDelete, V2Capability: AgentCapabilityInstanceDestructive, ResourceType: AgentResourceInstance, Operation: AgentOperationDestructive, RequiresConfirm: true,
		ConfirmField: "confirmInstanceName", Summary: "删除实例（不可恢复）"},
}

func init() {
	for _, d := range capabilityDomainActions {
		agentActionCatalog[d.Action] = d
	}
}

// networkDomainActions 是群组服 Network 软标签与代理注册的 MCP 专属 action。
// 与实例分组同权限面（读 instance.read、写 instance.write）：这些操作改的是实例间的归属
// 与代理注册关系，不是实例内容，故不占用 configure/content 等更细能力。
// 全部 V1Allowed=false、HTTPInContract=false（HTTP 侧另有 /networks、/topology 路由）。
var networkDomainActions = []AgentActionDescriptor{
	{Action: AgentActionNetworkList, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead},
	{Action: AgentActionNetworkRead, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead},
	{Action: AgentActionNetworkCreate, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
	{Action: AgentActionNetworkUpdate, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
	{Action: AgentActionNetworkDelete, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationDestructive, RequiresConfirm: true,
		ConfirmField: "confirmName"},
	{Action: AgentActionNetworkAddMembers, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
	{Action: AgentActionNetworkRemoveMember, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
	{Action: AgentActionTopologyGet, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead},
	{Action: AgentActionRegistrationList, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead},
	{Action: AgentActionRegistrationCreate, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
	{Action: AgentActionRegistrationDelete, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
}

func init() {
	for _, d := range networkDomainActions {
		agentActionCatalog[d.Action] = d
	}
}

// beaconDomainActions 是 Beacon 拓扑拉取的 MCP 专属 action。
// 权限面与实例分组一致（读 instance.read、写 instance.write）：拉取改的是分组树与实例标签
// （归属类信息），不是实例内容，故不占用 configure/content 等更细能力。
// 刻意不标 destructive——拉取是幂等对账（重复拉取不产生重复分组、不删本地数据），
// 与「删除分组」的破坏性语义不同；Beacon 不可达时更是一字节不改。
// 全部 V1Allowed=false、HTTPInContract=false（HTTP 侧另有 /beacon/topology 路由）。
var beaconDomainActions = []AgentActionDescriptor{
	{Action: AgentActionGitOpsTopologyPreview, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead, AgentSubjectOnly: true, RequiredPermissions: []string{"release.read"}},
	{Action: AgentActionGitOpsTopologyApply, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, AgentSubjectOnly: true, RiskLevel: "high", RequiresConfirm: true, ConfirmField: "planDigest", RequiredPermissions: []string{"release.read", "release.write"}},
	{Action: AgentActionBeaconTopologyPull, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
	{Action: AgentActionBeaconTopologyStatus, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead},
}

func init() {
	for _, d := range beaconDomainActions {
		agentActionCatalog[d.Action] = d
	}
}

// crashTrendDomainActions 是崩溃诊断增强的 MCP 专属 action：崩溃趋势读。
// 与既有 instance_list_crash_snapshots 同权限面（observability.read）——趋势是观测聚合，
// 不改实例，故只读。V1Allowed=false、HTTPInContract=false（HTTP 侧另有 /crash-trend 路由）。
var crashTrendDomainActions = []AgentActionDescriptor{
	{Action: AgentActionInstanceCrashTrend, V2Capability: AgentCapabilityObservabilityRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead},
}

func init() {
	for _, d := range crashTrendDomainActions {
		agentActionCatalog[d.Action] = d
	}
}

// versionDomainActions 是二进制/Beacon 版本管理的 MCP 专属 action。
// 读走 instance.read；升级/回滚改的是实例的二进制版本（影响可执行内容），
// 故走 instance.write（比 destructive 轻——不回数据、删文件，且可一级回滚）。
// V1Allowed=false、HTTPInContract=false（HTTP 侧另有 /binary-version 三端点）。
var versionDomainActions = []AgentActionDescriptor{
	{Action: AgentActionInstanceBinaryVersionGet, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead},
	{Action: AgentActionInstanceBinaryUpgrade, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
	{Action: AgentActionInstanceBinaryRollback, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
}

func init() {
	for _, d := range versionDomainActions {
		agentActionCatalog[d.Action] = d
	}
}

// quotaDomainActions 是运行期配额强制的 MCP 专属 action：配额与实时用量读。
// V1Allowed=false、HTTPInContract=false（HTTP 侧另有 /instances/:id/quota）。
var quotaDomainActions = []AgentActionDescriptor{
	{Action: AgentActionInstanceQuotaStatus, V2Capability: AgentCapabilityObservabilityRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead},
}

func init() {
	for _, d := range quotaDomainActions {
		agentActionCatalog[d.Action] = d
	}
}

// snapshotDomainActions 是实例整机快照的 MCP 专属 action。
// 列表走 instance.read；创建快照与一键回滚走 instance.write——回滚会覆盖工作目录，
// 但它是**可再回滚**的（强制 pre_rollback 快照），故不落 destructive；
// 真正的破坏性动作（删除快照）暂不通过 MCP 暴露。
// V1Allowed=false、HTTPInContract=false（HTTP 侧另有 /instances/:id/snapshots 等）。
var snapshotDomainActions = []AgentActionDescriptor{
	{Action: AgentActionInstanceSnapshotList, V2Capability: AgentCapabilityInstanceRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead},
	{Action: AgentActionInstanceSnapshotCreate, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite},
	{Action: AgentActionInstanceSnapshotRollback, V2Capability: AgentCapabilityInstanceWrite, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite, RequiresConfirm: true,
		ConfirmFields: []string{"confirmSnapshotId", "confirmName"}},
}

func init() {
	for _, d := range snapshotDomainActions {
		agentActionCatalog[d.Action] = d
	}
}

// botDomainActions 是 Bot 域 action 的紧凑声明：action → (capability, resource, operation)。
// 全部 V1Allowed=false、HTTPInContract=false，故不逐条重复这两个字段。
var botDomainActions = []AgentActionDescriptor{
	{Action: AgentActionBotList, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		Summary: "列出实例下的 Bot"},
	{Action: AgentActionBotGet, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceBot, Operation: AgentOperationRead,
		Summary: "查看单个 Bot 详情"},
	{Action: AgentActionBotCreate, V2Capability: AgentCapabilityBotManage, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "为实例创建 Bot"},
	{Action: AgentActionBotSetBehavior, V2Capability: AgentCapabilityBotManage, ResourceType: AgentResourceBot, Operation: AgentOperationWrite,
		Summary: "设置 Bot 行为参数"},
	{Action: AgentActionBotSendCommand, V2Capability: AgentCapabilityBotManage, ResourceType: AgentResourceBot, Operation: AgentOperationWrite,
		Summary: "向 Bot 下发指令"},
	{Action: AgentActionBotDelete, V2Capability: AgentCapabilityBotManage, ResourceType: AgentResourceBot, Operation: AgentOperationDestructive,
		RequiresConfirm: true, ConfirmField: "confirmBotName", Summary: "删除 Bot（不可恢复）"},

	// 模板不绑定实例：ResourceType=none，仅由 capability 把关（持 bot.load 即可管理全部模板）。
	{Action: AgentActionLoadTestTemplateList, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		Summary: "列出压测模板"},
	{Action: AgentActionLoadTestTemplateGet, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceNone, Operation: AgentOperationRead,
		Summary: "查看压测模板详情"},
	{Action: AgentActionLoadTestTemplateCreate, V2Capability: AgentCapabilityBotLoad, ResourceType: AgentResourceNone, Operation: AgentOperationWrite,
		Summary: "创建压测模板"},
	{Action: AgentActionLoadTestTemplateUpdate, V2Capability: AgentCapabilityBotLoad, ResourceType: AgentResourceNone, Operation: AgentOperationWrite,
		Summary: "更新压测模板"},
	{Action: AgentActionLoadTestTemplateDelete, V2Capability: AgentCapabilityBotLoad, ResourceType: AgentResourceNone, Operation: AgentOperationDestructive,
		RequiresConfirm: true, ConfirmField: "confirmTemplateName", Summary: "删除压测模板（不可恢复）"},

	{Action: AgentActionLoadTestRunCreate, V2Capability: AgentCapabilityBotLoad, ResourceType: AgentResourceInstance, Operation: AgentOperationWrite,
		Summary: "创建压测运行"},
	{Action: AgentActionLoadTestRunList, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceInstance, Operation: AgentOperationRead,
		Summary: "列出压测运行"},
	{Action: AgentActionLoadTestRunGet, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceBotRun, Operation: AgentOperationRead,
		Summary: "查看压测运行详情"},
	{Action: AgentActionLoadTestNodeCapacity, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceNode, Operation: AgentOperationRead,
		Summary: "查询节点压测容量"},
	{Action: AgentActionLoadTestRunPreflight, V2Capability: AgentCapabilityBotLoad, ResourceType: AgentResourceBotRun, Operation: AgentOperationWrite,
		Summary: "压测运行前置检查"},
	{Action: AgentActionLoadTestRunStart, V2Capability: AgentCapabilityBotLoad, ResourceType: AgentResourceBotRun, Operation: AgentOperationWrite,
		Summary: "启动压测运行"},
	{Action: AgentActionLoadTestRunStop, V2Capability: AgentCapabilityBotLoad, ResourceType: AgentResourceBotRun, Operation: AgentOperationWrite,
		Summary: "停止压测运行"},
	{Action: AgentActionLoadTestRunRetryFailed, V2Capability: AgentCapabilityBotLoad, ResourceType: AgentResourceBotRun, Operation: AgentOperationWrite,
		Summary: "重试压测中的失败 Bot"},

	{Action: AgentActionLoadTestRunBots, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceBotRun, Operation: AgentOperationRead,
		Summary: "列出压测运行中的 Bot"},
	{Action: AgentActionLoadTestRunFailures, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceBotRun, Operation: AgentOperationRead,
		Summary: "查看压测运行失败明细"},
	{Action: AgentActionLoadTestRunEvents, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceBotRun, Operation: AgentOperationRead,
		Summary: "查看压测运行事件流"},
	{Action: AgentActionLoadTestRunMetrics, V2Capability: AgentCapabilityObservabilityRead, ResourceType: AgentResourceBotRun, Operation: AgentOperationRead,
		Summary: "查看压测运行指标"},
	{Action: AgentActionLoadTestRunReport, V2Capability: AgentCapabilityBotRead, ResourceType: AgentResourceBotRun, Operation: AgentOperationRead,
		Summary: "生成压测运行报告"},
}

// init 把 Bot 域 action 追加进唯一真源目录，保持 catalog 的追加式演进。
func init() {
	for _, d := range botDomainActions {
		agentActionCatalog[d.Action] = d
	}
}

// init 追加内容运维 action（文件/配置/插件/传输票据/密钥）。
// 全部 V1Allowed=false、MCP 专属（无 HTTP 契约投影），实例内容按可信实例归属授权。
func init() {
	registerAgentInstanceActions(AgentCapabilityFileRead, AgentOperationRead,
		AgentActionFileList, AgentActionFileCheckAccess, AgentActionFileReadText,
		AgentActionFileVersions, AgentActionFileDiff,
	)
	registerAgentInstanceActions(AgentCapabilityConfigRead, AgentOperationRead,
		AgentActionConfigDiscover, AgentActionConfigRead, AgentActionConfigCrossCheck,
		AgentActionConfigVersions, AgentActionConfigDiff,
	)
	registerAgentInstanceActions(AgentCapabilityPluginRead, AgentOperationRead, AgentActionPluginList, AgentActionProxyProbeStatus)
	agentActionCatalog[AgentActionProxyProbeEnroll] = AgentActionDescriptor{
		Action: AgentActionProxyProbeEnroll, V2Capability: AgentCapabilityPluginWrite, ResourceType: AgentResourceInstance,
		Operation: AgentOperationWrite, RequiresConfirm: true, ConfirmField: "confirmInstanceName", Summary: "接入或补发已有代理的探针身份",
	}
	registerAgentInstanceActions(AgentCapabilityFileWrite, AgentOperationWrite,
		AgentActionFileWriteText, AgentActionFileRename, AgentActionFileChmod,
	)
	registerAgentInstanceActions(AgentCapabilityConfigWrite, AgentOperationWrite,
		AgentActionConfigWriteText, AgentActionConfigWriteFields,
	)
	registerAgentInstanceActions(AgentCapabilityPluginWrite, AgentOperationWrite,
		AgentActionPluginDeployFromAsset, AgentActionPluginToggle,
	)
	registerAgentInstanceActions(AgentCapabilityInstanceContent, AgentOperationWrite, AgentActionFileIssueTransferTicket)
	for _, item := range []struct{ action, capability, operation, field string }{
		{AgentActionFileDelete, AgentCapabilityFileDestructive, AgentOperationDestructive, "confirmPath"},
		{AgentActionFileRollback, AgentCapabilityFileDestructive, AgentOperationWrite, "confirmPath"},
		{AgentActionConfigRollback, AgentCapabilityConfigRollback, AgentOperationWrite, "confirmPath"},
		{AgentActionPluginDelete, AgentCapabilityPluginDestructive, AgentOperationDestructive, "confirmName"},
	} {
		agentActionCatalog[item.action] = AgentActionDescriptor{
			Action: item.action, V2Capability: item.capability, ResourceType: AgentResourceInstance,
			Operation: item.operation, RequiresConfirm: true, ConfirmField: item.field,
			Summary: agentActionFallbackSummary(item.action, item.operation),
		}
	}
	// 密钥引用由控制面按受控实例解析，不接受任意文件路径；只读元数据绝不返回凭据。
	agentActionCatalog[AgentActionSecretMetadataList] = AgentActionDescriptor{
		Action: AgentActionSecretMetadataList, V2Capability: AgentCapabilitySecretMetadata, ResourceType: AgentResourceInstance,
		Operation: AgentOperationRead, Summary: "列出密钥引用元数据（不含明文）", OutputClass: "summary",
	}
	agentActionCatalog[AgentActionSecretReveal] = AgentActionDescriptor{
		Action: AgentActionSecretReveal, V2Capability: AgentCapabilitySecretReveal, ResourceType: AgentResourceInstance,
		Operation: AgentOperationWrite, Summary: "申请一次性密钥揭示凭据", RiskLevel: "critical",
		RequiresConfirm: true, ConfirmField: "confirmSecretRef", OutputClass: "credential", AgentSubjectOnly: true,
	}
	agentActionCatalog[AgentActionSecretRevealConsume] = AgentActionDescriptor{
		Action: AgentActionSecretRevealConsume, V2Capability: AgentCapabilitySecretReveal, ResourceType: AgentResourceInstance,
		Operation: AgentOperationWrite, Summary: "消费一次性密钥揭示凭据", RiskLevel: "critical",
		OutputClass: "credential", AgentSubjectOnly: true,
	}
	// 差异、字段、校验与版本说明都可能含敏感值，不能按普通摘要展示。
	for _, action := range []string{AgentActionFileReadText, AgentActionFileVersions, AgentActionFileDiff, AgentActionConfigRead,
		AgentActionConfigCrossCheck, AgentActionConfigVersions, AgentActionConfigDiff} {
		d := agentActionCatalog[action]
		d.OutputClass = "sensitive"
		agentActionCatalog[action] = d
	}
	// ServerProbe 诊断代理：只读观测面，按 observability.read 把关。
	//
	// 刻意归 read 而不是 write：42 个工具里绝大多数是纯只读（指标/线程/GC/插件清单），
	// 少数带副作用的（arthas_redefine、server_command）由探针侧自己的策略把关。
	// CP 这一层不做二次判断——它不解析探针语义，只负责把请求转过去。
	registerAgentInstanceActions(AgentCapabilityObservabilityRead, AgentOperationRead,
		AgentActionProbeDiagnose,
	)

	// 只能由 Agent 主体发起的 action。
	//
	// 判据是「产出物为一把只能由 Token 消费的凭据」：传输票据在 Consume 时
	// 会按 claims.TokenID 重建主体并重跑授权，人类没有 TokenID，因此这张票
	// 对人类天然不可用——允许人类申请只会产出一张谁也消费不了的废票。
	// 人类要传大文件走 POST /instances/:id/files/upload（流式、无大小上限）。
	markAgentSubjectOnly(AgentActionFileIssueTransferTicket)
}

// registerAgentInstanceActions 批量登记同能力同操作等级的实例类 action。
func registerAgentInstanceActions(capability, operation string, actions ...string) {
	for _, action := range actions {
		agentActionCatalog[action] = AgentActionDescriptor{
			Action:       action,
			V2Capability: capability,
			ResourceType: AgentResourceInstance,
			Operation:    operation,
			Summary:      agentActionFallbackSummary(action, operation),
		}
	}
}

// markAgentSubjectOnly 把若干 action 标记为「只能由 Agent 主体发起」。
//
// 单独成函数而不用描述符字面量直接写：这些 action 大多由
// registerAgentInstanceActions 批量登记，逐条改写成字面量会丢掉
// 「同能力同等级」这个分组信息，也让后续新增同类 action 容易漏标。
func markAgentSubjectOnly(actions ...string) {
	for _, action := range actions {
		d, ok := agentActionCatalog[action]
		if !ok {
			// 登记顺序错了（在注册之前调用）会让标记静默失效——直接 panic，
			// 这种装配错误必须在启动时暴露，而不是留到运行期变成一条越权路径。
			panic("markAgentSubjectOnly: action 未在目录中登记: " + action)
		}
		d.AgentSubjectOnly = true
		agentActionCatalog[action] = d
	}
}

// agentActionFallbackSummary 为未逐条撰写摘要的批量 action 生成可读摘要。
// 优先取 agentActionSummaries 中的手写文案；缺失时按 action 名与操作等级兜底，
// 保证 MCP tool 描述与 CLI 帮助不出现空摘要。
func agentActionFallbackSummary(action, operation string) string {
	if s, ok := agentActionSummaries[action]; ok {
		return s
	}
	return summarizeActionName(action, operation)
}

// agentActionSummaries 为需要精确措辞的批量 action 提供手写摘要。
var agentActionSummaries = map[string]string{
	AgentActionFileDelete:              "删除实例内文件（不可恢复）",
	AgentActionPluginDelete:            "删除实例插件（不可恢复）",
	AgentActionFileRollback:            "回滚实例文件到指定版本",
	AgentActionFileIssueTransferTicket: "签发文件传输票据",
	AgentActionConfigRollback:          "回滚实例配置到指定版本",
	AgentActionConfigCrossCheck:        "交叉校验实例配置一致性",
	AgentActionPluginDeployFromAsset:   "从制品部署插件",
}

// summarizeActionName 从 action 名推导中文摘要兜底。
func summarizeActionName(action, operation string) string {
	name := strings.TrimPrefix(action, "agent.")
	name = strings.ReplaceAll(name, "_", " ")
	switch operation {
	case AgentOperationRead:
		return "读取 " + name
	case AgentOperationWrite:
		return "执行 " + name
	case AgentOperationDestructive:
		return "执行 " + name + "（破坏性，不可恢复）"
	default:
		return name
	}
}

// AgentKnownCapabilities 返回排序后的已知 V2 能力列表。
func AgentKnownCapabilities() []string {
	out := make([]string, 0, len(agentKnownCapabilities))
	for k := range agentKnownCapabilities {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// IsAgentKnownCapability 判断 capability 是否在固定集合内。
func IsAgentKnownCapability(cap string) bool {
	_, ok := agentKnownCapabilities[cap]
	return ok
}

// DescribeAgentAction 返回 action 描述；未知 action 返回 false。
//
// 摘要在此统一兜底：批量登记路径（networkDomainActions 等）不逐条写字，
// 但下游 MCP 工具描述与 Catalog 契约要求每项都有摘要，故在出口补全而不改登记点。
func DescribeAgentAction(action string) (AgentActionDescriptor, bool) {
	d, ok := agentActionCatalog[action]
	if !ok {
		return AgentActionDescriptor{}, false
	}
	if d.Summary == "" {
		d.Summary = agentActionFallbackSummary(d.Action, d.Operation)
	}
	return d.WithDerivedMetadata(), true
}

// AgentActionCatalog 返回全部已登记 action 描述（无序）。
func AgentActionCatalog() []AgentActionDescriptor {
	out := make([]AgentActionDescriptor, 0, len(agentActionCatalog))
	for _, d := range agentActionCatalog {
		if d.Summary == "" {
			d.Summary = agentActionFallbackSummary(d.Action, d.Operation)
		}
		out = append(out, d.WithDerivedMetadata())
	}
	return out
}

// ValidateAgentCapabilities 校验 V2 能力数组：去空、禁未知、禁重复。
func ValidateAgentCapabilities(caps []string) error {
	if caps == nil {
		return fmt.Errorf("capabilities 必须显式提交（可为空数组）")
	}
	seen := make(map[string]struct{}, len(caps))
	for _, c := range caps {
		if c == "" {
			return fmt.Errorf("capabilities 含空值")
		}
		if !IsAgentKnownCapability(c) {
			return fmt.Errorf("未知 capability: %s", c)
		}
		if _, ok := seen[c]; ok {
			return fmt.Errorf("重复 capability: %s", c)
		}
		seen[c] = struct{}{}
	}
	return nil
}

func resolveCapabilityLabel(p *AgentPrincipal, d AgentActionDescriptor) string {
	if p == nil {
		return ""
	}
	if p.PolicyVersion == AgentPolicyVersionV2 {
		return d.V2Capability
	}
	if d.Operation == AgentOperationWrite || d.Operation == AgentOperationDestructive {
		if d.V1WriteAllow == AgentWriteInstanceLife {
			return AgentLegacyCapabilityInstanceLife
		}
		if d.V1WriteAllow == AgentWriteNodeMaintenance {
			return AgentLegacyCapabilityNodeMaintenance
		}
	}
	if d.Action == AgentActionWhoami {
		return ""
	}
	return AgentLegacyCapabilityRead
}

// CapabilityForCallLog 返回流水应记录的 capability 标签；未知 action 返回空。
func CapabilityForCallLog(p *AgentPrincipal, action string) string {
	d, ok := DescribeAgentAction(action)
	if !ok {
		return ""
	}
	return resolveCapabilityLabel(p, d)
}

func principalHasCapability(p *AgentPrincipal, cap string) bool {
	if p == nil || cap == "" {
		return false
	}
	return containsStr(p.Capabilities, cap)
}

func principalHasPotentialScope(p *AgentPrincipal, resourceType string) bool {
	if p == nil {
		return false
	}
	switch resourceType {
	case AgentResourceNone:
		return true
	case AgentResourceNode:
		return len(p.ScopedNodeIDs) > 0
	case AgentResourceInstance, AgentResourceBot, AgentResourceBotRun:
		// bot/botrun 的可发现性复用实例分支：目标最终都回落到所属实例。
		if len(p.ScopedInstanceIDs) > 0 {
			return true
		}
		// 仅 V2 节点 scope 可继承实例。
		return p.PolicyVersion == AgentPolicyVersionV2 && len(p.ScopedNodeIDs) > 0 && !p.NodeScopeNoInstanceInheritance
	default:
		return false
	}
}

func principalCanAccessInstance(p *AgentPrincipal, instanceID, nodeID uint) bool {
	if p == nil || instanceID == 0 {
		return false
	}
	if agentContainsUint(p.ScopedInstanceIDs, instanceID) {
		return true
	}
	if p.PolicyVersion == AgentPolicyVersionV2 && !p.NodeScopeNoInstanceInheritance && nodeID != 0 && agentContainsUint(p.ScopedNodeIDs, nodeID) {
		return true
	}
	return false
}

func principalCanAccessNode(p *AgentPrincipal, nodeID uint) bool {
	if p == nil || nodeID == 0 {
		return false
	}
	return agentContainsUint(p.ScopedNodeIDs, nodeID)
}

// PrincipalCanAccessNode 导出节点 scope 判断，供 MCP 列表过滤等只读投影使用。
func PrincipalCanAccessNode(p *AgentPrincipal, nodeID uint) bool {
	return principalCanAccessNode(p, nodeID)
}

// PrincipalHasNodeScope 判断主体是否具备可继承实例的节点 scope。
//
// 供实例分组、群组等「非实例、非节点」目标的 destructive 授权使用：这类资源自身无独立资源类型
// （descriptor 复用 instance 以便按节点/实例 scope 判定可发现性），其 id 也不是实例 id，
// 无法按实例目标授权；改按节点 scope 判定（与可发现性口径一致），避免把分组/群组 id 误当实例 id
// 而导致授权恒拒。
func PrincipalHasNodeScope(p *AgentPrincipal) bool {
	return p != nil && p.PolicyVersion == AgentPolicyVersionV2 && len(p.ScopedNodeIDs) > 0 && !p.NodeScopeNoInstanceInheritance
}

// CanDiscover 判断 Token 是否可在 tools/list / 契约枚举中看到该 action。
func CanDiscover(p *AgentPrincipal, action string) (AgentAuthorization, error) {
	if p == nil {
		return AgentAuthorization{}, ErrAgentForbidden
	}
	d, ok := DescribeAgentAction(action)
	if !ok {
		return AgentAuthorization{}, ErrAgentForbidden
	}
	if err := authorizeCapability(p, d); err != nil {
		return AgentAuthorization{}, err
	}
	if !principalHasPotentialScope(p, d.ResourceType) {
		return AgentAuthorization{}, ErrAgentForbidden
	}
	return AgentAuthorization{Capability: resolveCapabilityLabel(p, d)}, nil
}

// Authorize 对可信目标执行最终授权。
func Authorize(p *AgentPrincipal, action string, target AgentTrustedTarget) (AgentAuthorization, error) {
	if p == nil {
		return AgentAuthorization{}, ErrAgentForbidden
	}
	d, ok := DescribeAgentAction(action)
	if !ok {
		return AgentAuthorization{}, ErrAgentForbidden
	}
	if err := authorizeCapability(p, d); err != nil {
		return AgentAuthorization{}, err
	}
	switch d.ResourceType {
	case AgentResourceNone:
		// whoami 等
	case AgentResourceNode:
		nodeID := target.NodeID
		if nodeID == 0 {
			return AgentAuthorization{}, ErrAgentForbidden
		}
		if !principalCanAccessNode(p, nodeID) {
			return AgentAuthorization{}, ErrAgentForbidden
		}
	case AgentResourceInstance, AgentResourceBot, AgentResourceBotRun:
		// bot/botrun 由 AuthorizeBotAction/AuthorizeBotRunAction 从 CP 数据解析出所属实例后传入；
		// executor 节点的逐一校验在那两个方法内追加，此处只做实例归属判断。
		if target.InstanceID == 0 {
			return AgentAuthorization{}, ErrAgentForbidden
		}
		if !principalCanAccessInstance(p, target.InstanceID, target.NodeID) {
			return AgentAuthorization{}, ErrAgentForbidden
		}
	default:
		return AgentAuthorization{}, ErrAgentForbidden
	}
	return AgentAuthorization{Capability: resolveCapabilityLabel(p, d)}, nil
}

func authorizeCapability(p *AgentPrincipal, d AgentActionDescriptor) error {
	if p.PolicyVersion == AgentPolicyVersionV2 {
		// whoami 与知识读取不涉及业务资源，任何有效 Token 均可访问。
		if isResourceFreeReadAction(d.Action) {
			return nil
		}
		// 密钥明文 action 只能由 Agent Token 主体发起；传输票据沿用既有出票拦截语义。
		if isSecretRevealAction(d.Action) && d.AgentSubjectOnly && p.TokenID == 0 {
			return ErrAgentForbidden
		}
		if d.V2Capability == "" || (!principalHasCapability(p, d.V2Capability) && !hasLegacyContentCapability(p, d.Action)) {
			return ErrAgentForbidden
		}
		return nil
	}
	// V1
	if !d.V1Allowed {
		return ErrAgentForbidden
	}
	if d.Operation == AgentOperationWrite || d.Operation == AgentOperationDestructive {
		if d.V1WriteAllow == "" || !containsStr(p.WriteAllowlist, d.V1WriteAllow) {
			return ErrAgentForbidden
		}
	}
	return nil
}

// isSecretRevealAction 判断是否属于密钥明文揭示链路。
func isSecretRevealAction(action string) bool {
	return action == AgentActionSecretReveal || action == AgentActionSecretRevealConsume
}

// hasLegacyContentCapability 仅兼容旧版内容域已经授权的动作，不向新动作或密钥域扩权。
// 按动作逐项列举，不按能力前缀推断；新工具必须显式决定授权边界。
func hasLegacyContentCapability(p *AgentPrincipal, action string) bool {
	switch action {
	case AgentActionConfigDiscover, AgentActionConfigRead, AgentActionConfigCrossCheck,
		AgentActionConfigVersions, AgentActionConfigDiff, AgentActionPluginList:
		return principalHasCapability(p, AgentCapabilityFileRead)
	case AgentActionConfigWriteText, AgentActionConfigWriteFields, AgentActionConfigRollback:
		return principalHasCapability(p, AgentCapabilityInstanceConfigure)
	case AgentActionFileWriteText, AgentActionFileRename, AgentActionFileChmod, AgentActionFileDelete,
		AgentActionFileRollback, AgentActionPluginDeployFromAsset, AgentActionPluginToggle, AgentActionPluginDelete:
		return principalHasCapability(p, AgentCapabilityInstanceContent)
	default:
		return false
	}
}

// isResourceFreeReadAction 判定无需 capability 的只读 action。
// 仅限不触达任何业务资源、且内容公开给所有 Token 的入口；
// 新增成员必须同时满足「ResourceType=none」与「Operation=read」。
func isResourceFreeReadAction(action string) bool {
	switch action {
	case AgentActionWhoami:
		return true
	default:
		return false
	}
}
