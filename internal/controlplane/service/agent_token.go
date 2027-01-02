package service

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// Agent 写白名单与动作常量。
const (
	AgentWriteInstanceLife    = "instance.life"
	AgentWriteNodeMaintenance = "node.maintenance"

	AgentActionWhoami             = "agent.whoami"
	AgentActionListNodes          = "agent.list_nodes"
	AgentActionListInstances      = "agent.list_instances"
	AgentActionArchiveStatus      = "agent.archive_status"
	AgentActionArchivePreview     = "agent.archive_preview"
	AgentActionArchiveRequest     = "agent.archive_request"
	AgentActionOpsSchedule        = "agent.schedule_status"
	AgentActionOpsGuide           = "agent.onboarding_status"
	AgentActionOpsInventoryFiles  = "agent.onboarding_inventory"
	AgentActionOpsReleaseDiff     = "agent.gitops_order_diff"
	AgentActionOpsInventory       = "agent.operations_capabilities"
	AgentActionOpsPreview         = "agent.operations_preview"
	AgentActionOpsRequest         = "agent.operations_request"
	AgentActionOpsAdvance         = "agent.operations_advance"
	AgentActionOpsStatus          = "agent.operations_status"
	AgentActionFleetStatus        = "agent.gitops_fleet_status"
	AgentActionFleetPrepare       = "agent.gitops_fleet_prepare"
	AgentActionFleetProof         = "agent.gitops_verified_proof"
	AgentActionWindowPlan         = "agent.service_window_request"
	AgentActionWindowStatus       = "agent.service_window_status"
	AgentActionMaintenancePropose = "agent.maintenance_propose"
	AgentActionMaintenanceStatus  = "agent.maintenance_status"
	AgentActionReleasePropose     = "agent.gitops_release_propose"
	AgentActionReleaseStatus      = "agent.gitops_release_status"
	AgentActionGetInstance        = "agent.get_instance"
	AgentActionGetInstanceMetrics = "agent.get_instance_metrics"
	AgentActionGetInstanceLogs    = "agent.get_instance_logs"
	// 助手概览类只读（补回）：只回聚合值、按调用者权限收敛，不暴露逐台明细。
	// 它们不属于 Agent Token 运维面（HTTPInContract=false），只给助手经 MCP 目录使用。
	AgentActionClusterOverview      = "agent.cluster_overview"
	AgentActionListTasksBrief       = "agent.list_tasks_brief"
	AgentActionListAlertsBrief      = "agent.list_alerts_brief"
	AgentActionSystemOverview       = "agent.system_overview"
	AgentActionTestLeaseStatus      = "agent.test_lease_status"
	AgentActionTestLeaseAcquire     = "agent.test_lease_acquire"
	AgentActionTestLeaseRecover     = "agent.test_lease_recover"
	AgentActionTestLeaseRenew       = "agent.test_lease_renew"
	AgentActionTestLeaseRelease     = "agent.test_lease_release"
	AgentActionInstanceStart        = "agent.instance_start"
	AgentActionInstanceStop         = "agent.instance_stop"
	AgentActionInstanceRestart      = "agent.instance_restart"
	AgentActionNodeMaintenanceEnter = "agent.node_maintenance_enter"
	AgentActionNodeMaintenanceLeave = "agent.node_maintenance_leave"

	// 节点与实例全生命周期扩展 action。
	AgentActionNodeGet                    = "agent.node_get"
	AgentActionNodeGetMetrics             = "agent.node_get_metrics"
	AgentActionNodeMcbotCheck             = "agent.node_mcbot_check"
	AgentActionNodeMcbotUpdate            = "agent.node_mcbot_update"
	AgentActionNodeMcbotUpload            = "agent.node_mcbot_upload"
	AgentActionNodeCheckDocker            = "agent.node_check_docker"
	AgentActionNodeDrain                  = "agent.node_drain"
	AgentActionNodeListArchived           = "agent.node_list_archived"
	AgentActionNodePurgeArchived          = "agent.node_purge_archived"
	AgentActionInstanceSearch             = "agent.instance_search"
	AgentActionInstanceGetEnv             = "agent.instance_get_env"
	AgentActionInstanceListCrashSnapshots = "agent.instance_list_crash_snapshots"
	// 崩溃趋势读（同类聚合/根因/日粒度），观测面只读。
	AgentActionInstanceCrashTrend      = "agent.instance_crash_trend"
	AgentActionInstanceCreate          = "agent.instance_create"
	AgentActionInstanceProvisionServer = "agent.instance_provision_server"
	AgentActionInstanceImportInspect   = "agent.instance_import_inspect"
	AgentActionInstanceImport          = "agent.instance_import"
	AgentActionInstanceClone           = "agent.instance_clone"
	AgentActionInstanceRebuild         = "agent.instance_rebuild"
	AgentActionInstanceUpdateConfig    = "agent.instance_update_config"
	// 实例二进制/Beacon 版本读取与受控升级/一级回滚。
	AgentActionInstanceBinaryVersionGet = "agent.instance_binary_version_get"
	AgentActionInstanceBinaryUpgrade    = "agent.instance_binary_upgrade"
	AgentActionInstanceBinaryRollback   = "agent.instance_binary_rollback"
	// 实例运行期配额与实时用量读取。
	AgentActionInstanceQuotaStatus = "agent.instance_quota_status"
	// 实例整机快照列表 / 创建 / 一键回滚。
	AgentActionInstanceSnapshotList     = "agent.instance_snapshot_list"
	AgentActionInstanceSnapshotCreate   = "agent.instance_snapshot_create"
	AgentActionInstanceSnapshotRollback = "agent.instance_snapshot_rollback"
	// 实例标签维护：与 UpdateConfig 分离为独立动作，使打标签与改配置各有清晰授权面
	// （UpdateConfig 走 instance.configure，本动作走 instance.write，语义更轻）。
	AgentActionInstanceUpdateTags = "agent.instance_update_tags"
	AgentActionTaskGet            = "agent.task_get"
	// 审批票据自查（spec §8.4 补齐）：Agent 提交高危操作后能自己查票据结果，
	// 而不是「提交完只能盲等」。按 TokenID 严格限域——同一用户的多把 Token
	// 互相看不到对方的票（比按 applicant 更窄，避免越界）。
	AgentActionApprovalList        = "agent.approval_list"
	AgentActionApprovalGet         = "agent.approval_get"
	AgentActionApprovalWithdraw    = "agent.approval_withdraw"
	AgentActionInstanceSendCommand = "agent.instance_send_command"
	// 业务桥（JBIS）：让持有 Agent Token 的程序（CLI / MCP 客户端 / AI 助手 / CI 脚本，
	// 见 docs/specs/agent-token/spec.md）能在 scope 内读能力清单、下发业务命令，
	// 而不必持有平台管理员账密。具体 domain.action 再按 serverOps 动作表细分到
	// configure/command/write/destructive（见 agent_business.go）。
	//
	// 仅对 V2 Token 开放：V1 的两个白名单项（instance.life / node.maintenance）
	// 表达不了业务动作的粒度，故 AuthorizeBusinessCall 对 V1 一律拒绝。
	AgentActionInstanceBusinessManifest = "agent.instance_business_manifest"
	AgentActionInstanceBusinessCall     = "agent.instance_business_call"
	// 实例分组：分组仅承载运维归类，读走 instance.read、写走 instance.write。
	AgentActionInstanceGroupList          = "agent.instance_group_list"
	AgentActionInstanceGroupRead          = "agent.instance_group_read"
	AgentActionInstanceGroupCreate        = "agent.instance_group_create"
	AgentActionInstanceGroupUpdate        = "agent.instance_group_update"
	AgentActionInstanceGroupDelete        = "agent.instance_group_delete"
	AgentActionInstanceGroupAddMembers    = "agent.instance_group_add_members"
	AgentActionInstanceGroupRemoveMembers = "agent.instance_group_remove_members"
	// Beacon 拓扑拉取：手动触发把 Beacon 区服结构树映射为
	// 本地分组树并补 region:/zone:/role: 标签。改的是实例归属与分组，故与实例分组同权限面
	// （instance.write）；不做 destructive——它是幂等对账而非删除语义。
	AgentActionGitOpsTopologyPreview = "agent.gitops_topology_preview"
	AgentActionGitOpsTopologyApply   = "agent.gitops_topology_apply"
	AgentActionBeaconTopologyPull    = "agent.beacon_topology_pull"
	AgentActionBeaconTopologyStatus  = "agent.beacon_topology_status"
	// 群组服 Network 软标签与代理注册：仅承载运维归类与代理↔后端关系，
	// 读走 instance.read、写走 instance.write（与实例分组同权限面）。
	AgentActionNetworkList         = "agent.network_list"
	AgentActionNetworkRead         = "agent.network_read"
	AgentActionNetworkCreate       = "agent.network_create"
	AgentActionNetworkUpdate       = "agent.network_update"
	AgentActionNetworkDelete       = "agent.network_delete"
	AgentActionNetworkAddMembers   = "agent.network_add_members"
	AgentActionNetworkRemoveMember = "agent.network_remove_member"
	AgentActionTopologyGet         = "agent.topology_get"
	AgentActionRegistrationList    = "agent.registration_list"
	AgentActionRegistrationCreate  = "agent.registration_create"
	AgentActionRegistrationDelete  = "agent.registration_delete"
	AgentActionInstanceBatch       = "agent.instance_batch"
	AgentActionInstanceKill        = "agent.instance_kill"
	AgentActionInstanceDelete      = "agent.instance_delete"

	// 文件域 action（MCP 专属，不进 HTTP 契约投影）。
	AgentActionFileList                = "agent.file_list"
	AgentActionFileCheckAccess         = "agent.file_check_access"
	AgentActionFileReadText            = "agent.file_read_text"
	AgentActionFileWriteText           = "agent.file_write_text"
	AgentActionFileRename              = "agent.file_rename"
	AgentActionFileChmod               = "agent.file_chmod"
	AgentActionFileDelete              = "agent.file_delete"
	AgentActionFileVersions            = "agent.file_versions"
	AgentActionFileDiff                = "agent.file_diff"
	AgentActionFileRollback            = "agent.file_rollback"
	AgentActionFileIssueTransferTicket = "agent.file_issue_transfer_ticket"

	// AgentActionFileTransferConsume 仅作票据消费的调用流水标签，
	// 刻意不进 action 目录：它不可被授权、不可被发现，凭据是票据本身。
	AgentActionFileTransferConsume = "agent.file_transfer_consume"

	// 配置域 action。
	AgentActionConfigDiscover    = "agent.config_discover"
	AgentActionConfigRead        = "agent.config_read"
	AgentActionConfigWriteText   = "agent.config_write_text"
	AgentActionConfigWriteFields = "agent.config_write_fields"
	AgentActionConfigCrossCheck  = "agent.config_cross_check"
	AgentActionConfigVersions    = "agent.config_versions"
	AgentActionConfigDiff        = "agent.config_diff"
	AgentActionConfigRollback    = "agent.config_rollback"

	// 插件域 action。
	AgentActionPluginList            = "agent.plugin_list"
	AgentActionPluginDeployFromAsset = "agent.plugin_deploy_from_asset"
	AgentActionPluginToggle          = "agent.plugin_toggle"
	AgentActionPluginDelete          = "agent.plugin_delete"

	// 密钥域 action。明文揭示只允许 Agent Token 主体通过一次性消费链路完成。
	AgentActionSecretMetadataList  = "agent.secret_metadata_list"
	AgentActionSecretReveal        = "agent.secret_reveal"
	AgentActionSecretRevealConsume = "agent.secret_reveal_consume"

	// MCP 排查只读摘要 action；只返回固定字段投影，不透传底层回执。
	AgentActionNodeHealthList         = "agent.node_health_list"
	AgentActionInstanceHealthList     = "agent.instance_health_list"
	AgentActionInstanceProblemSummary = "agent.instance_problem_summary"

	// ServerProbe 诊断代理 action（经探针桥下发）。
	//
	// 为什么要走 MCP 代理而不是让调用方直连探针：托管模式下探针**零监听**，
	// 9267/9943/9945 一个端口都不开，外部没有任何办法直连它。
	// 唯一可达路径就是 Worker 上的反向 WS 桥，而 CP 是那座桥的持有者。
	// 把 42 个诊断工具经 CP 代理出去，调用方只需一个 MCP 端点。
	AgentActionProbeDiagnose = "agent.probe_diagnose"

	// 普通 Bot 舰队 action（resource=bot）。
	AgentActionBotList        = "agent.bot_list"
	AgentActionBotGet         = "agent.bot_get"
	AgentActionBotCreate      = "agent.bot_create"
	AgentActionBotSetBehavior = "agent.bot_set_behavior"
	AgentActionBotSendCommand = "agent.bot_send_command"
	AgentActionBotDelete      = "agent.bot_delete"

	// 压测模板 action（resource=none，平台级视角，附注）。
	AgentActionLoadTestTemplateList   = "agent.loadtest_template_list"
	AgentActionLoadTestTemplateGet    = "agent.loadtest_template_get"
	AgentActionLoadTestTemplateCreate = "agent.loadtest_template_create"
	AgentActionLoadTestTemplateUpdate = "agent.loadtest_template_update"
	AgentActionLoadTestTemplateDelete = "agent.loadtest_template_delete"

	// 压测运行编排与观测 action（resource=botrun）。
	AgentActionLoadTestRunCreate      = "agent.loadtest_run_create"
	AgentActionLoadTestRunList        = "agent.loadtest_run_list"
	AgentActionLoadTestRunGet         = "agent.loadtest_run_get"
	AgentActionLoadTestNodeCapacity   = "agent.loadtest_node_capacity"
	AgentActionLoadTestRunPreflight   = "agent.loadtest_run_preflight"
	AgentActionLoadTestRunStart       = "agent.loadtest_run_start"
	AgentActionLoadTestRunStop        = "agent.loadtest_run_stop"
	AgentActionLoadTestRunRetryFailed = "agent.loadtest_run_retry_failed"
	AgentActionLoadTestRunBots        = "agent.loadtest_run_bots"
	AgentActionLoadTestRunFailures    = "agent.loadtest_run_failures"
	AgentActionLoadTestRunEvents      = "agent.loadtest_run_events"
	AgentActionLoadTestRunMetrics     = "agent.loadtest_run_metrics"
	AgentActionLoadTestRunReport      = "agent.loadtest_run_report"

	// 硬拒绝示例 action（永不对 agent 开放；ResolveAction 显式 deny）
	AgentHardDenyUserWrite      = "user.write"
	AgentHardDenyGroupWrite     = "group.write"
	AgentHardDenyPlatformSet    = "platform.settings"
	AgentHardDenyDBBrowse       = "db.browse"
	AgentHardDenySelfUpdate     = "selfupdate"
	AgentHardDenyInstanceDelete = "instance.delete"
	AgentHardDenyNodeDelete     = "node.delete"
	AgentHardDenyInstanceKill   = "instance.kill"
	AgentHardDenyAuditDelete    = "audit.delete"
)

var (
	// ErrAgentTokenNotFound 令牌不存在。
	ErrAgentTokenNotFound = errors.New("agent token 不存在")
	// ErrAgentTokenInvalid 令牌无效（不存在/过期/已吊销）。
	ErrAgentTokenInvalid = errors.New("agent token 无效")
	// ErrAgentForbidden 策略拒绝（scope / 写白名单 / 硬拒绝）。
	ErrAgentForbidden = errors.New("agent 操作被拒绝")
)

const (
	agentTokenPlaintextPrefix = "jmat_"
	agentTokenPrefixLen       = 9
	defaultAgentTTLDays       = 90
	maxAgentTTLDays           = 365
)

// 硬拒绝 action 集合（永不 allow）。
// 起生产授权以 action 目录为准；本集合继续供契约与兼容测试枚举。
var agentHardDeny = map[string]struct{}{
	AgentHardDenyUserWrite:      {},
	AgentHardDenyGroupWrite:     {},
	AgentHardDenyPlatformSet:    {},
	AgentHardDenyDBBrowse:       {},
	AgentHardDenySelfUpdate:     {},
	AgentHardDenyInstanceDelete: {},
	AgentHardDenyNodeDelete:     {},
	AgentHardDenyInstanceKill:   {},
	AgentHardDenyAuditDelete:    {},
	// 常见管理面路径别名
	"user.create": {}, "user.update": {}, "user.delete": {},
	"group.create": {}, "group.update": {}, "group.delete": {},
	"settings.write": {}, "db.query": {}, "system.update": {},
}

// AgentOpsAction 运维面可暴露的 action 契约行。
type AgentOpsAction struct {
	// Action 策略引擎动作名。
	Action string
	// Method HTTP 方法。
	Method string
	// PathTemplate 路径模板（:id 占位）。
	PathTemplate string
	// Kind read|write。
	Kind string
	// WriteAllow 写动作所需 V1 白名单项；读为空。
	WriteAllow string
	// Capability 写动作/读动作所需 V2 能力；whoami 为空。
	Capability string
	// Scope instance|node|none。
	Scope string
	// HTTPDeny 策略拒绝时期望的 HTTP 状态（运维面统一 403）。
	HTTPDeny int
}

// AgentOpsContract 返回 CLI/MCP/curl 共享的运维 action 契约表。
// 由 action 目录投影，仅包含带 HTTP 投影的条目。
func AgentOpsContract() []AgentOpsAction {
	items := make([]AgentOpsAction, 0, len(agentActionCatalog))
	for _, d := range agentActionCatalog {
		if !d.HTTPInContract {
			continue
		}
		kind := d.Operation
		if kind == AgentOperationDestructive {
			kind = AgentOperationWrite
		}
		items = append(items, AgentOpsAction{
			Action:       d.Action,
			Method:       d.HTTPMethod,
			PathTemplate: d.HTTPPath,
			Kind:         kind,
			WriteAllow:   d.V1WriteAllow,
			Capability:   d.V2Capability,
			Scope:        d.ResourceType,
			HTTPDeny:     403,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].PathTemplate == items[j].PathTemplate {
			return items[i].Method < items[j].Method
		}
		return items[i].PathTemplate < items[j].PathTemplate
	})
	return items
}

// AgentHardDenyList 返回硬拒绝 action 列表（排序无关，供契约/测试枚举）。
func AgentHardDenyList() []string {
	out := make([]string, 0, len(agentHardDeny))
	for k := range agentHardDeny {
		out = append(out, k)
	}
	return out
}

// IsAgentHardDeny 判断 action 是否在硬拒绝集合。
func IsAgentHardDeny(action string) bool {
	_, ok := agentHardDeny[action]
	return ok
}

// AgentPrincipal 鉴权后注入上下文的 agent 主体。
type AgentPrincipal struct {
	TokenID uint
	Name    string
	// ActAsUserID 该 principal 代表哪个**人类用户**行事。
	//
	// Agent Token 使用 token.CreatedBy；OAuth/助手使用授权用户 id。统一保留在
	// principal 上，概览、审批和审计都不得再从 Name 猜测调用者。
	ActAsUserID uint
	// TokenPrefix 明文前缀（如 jmat_ab12），供 MCP 会话列表展示；不泄露全文。
	TokenPrefix string
	// CredentialID 是非持久化凭证的唯一会话标识（OAuth access token 的 jti）。
	// TokenID 只能隔离 Agent Token；OAuth 没有 Token 行，靠它隔离同用户同客户端的不同授权会话。
	CredentialID      string
	PolicyVersion     int
	ScopedInstanceIDs []uint
	ScopedNodeIDs     []uint
	// NodeScopeNoInstanceInheritance 为真时，节点 scope 只用于节点资源本身。
	// 用户委托身份（助手/OAuth）按面板权限可见节点，但实例权限仍必须来自实例/组授权；
	// 自动化 Agent Token 保持零值，继续享有 V2 节点 scope 继承实例的既有语义。
	NodeScopeNoInstanceInheritance bool
	WriteAllowlist                 []string
	Capabilities                   []string
}

// SubjectUserID 返回 principal 代表的人类用户 ID。
//
// 新身份统一使用 ActAsUserID；为兼容历史助手 principal，仍接受 assistant:<userId>
// 作为只读回退。普通 Agent Token 不应再依赖 Name 解析，Authenticate 会直接填充该字段。
func (p *AgentPrincipal) SubjectUserID() uint {
	if p == nil {
		return 0
	}
	if p.ActAsUserID != 0 {
		return p.ActAsUserID
	}
	if !strings.HasPrefix(p.Name, "assistant:") {
		return 0
	}
	id, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(p.Name, "assistant:")), 10, 64)
	if err != nil {
		return 0
	}
	return uint(id)
}

// AgentTokenService Agent Token 管理与策略引擎。
type AgentTokenService struct {
	db *gorm.DB
}

// NewAgentTokenService 创建服务。
func NewAgentTokenService(db *gorm.DB) *AgentTokenService {
	return &AgentTokenService{db: db}
}

// IssueAgentTokenRequest 签发请求。
// WriteAllowlistProvided / CapabilitiesProvided 用于区分「字段缺省」与「显式空数组」。
type IssueAgentTokenRequest struct {
	Name                   string
	ScopedInstanceIDs      []uint
	ScopedNodeIDs          []uint
	WriteAllowlist         []string
	WriteAllowlistProvided bool
	Capabilities           []string
	CapabilitiesProvided   bool
	// PolicyVersion 1=V1，2=V2；0 视为 V1。
	PolicyVersion int
	// TTLDays 有效天数；<=0 默认 90，上限 365。
	TTLDays   int
	CreatedBy uint
}

// Issue 签发 Agent Token：落库只存 hash，明文一次性返回。
func (s *AgentTokenService) Issue(req IssueAgentTokenRequest) (*model.AgentToken, string, error) {
	name := req.Name
	if name == "" {
		return nil, "", fmt.Errorf("name 不能为空")
	}
	ttlDays := req.TTLDays
	if ttlDays <= 0 {
		ttlDays = defaultAgentTTLDays
	}
	if ttlDays > maxAgentTTLDays {
		ttlDays = maxAgentTTLDays
	}

	policyVersion := req.PolicyVersion
	if policyVersion == 0 {
		policyVersion = AgentPolicyVersionV1
	}
	if policyVersion != AgentPolicyVersionV1 && policyVersion != AgentPolicyVersionV2 {
		return nil, "", fmt.Errorf("policyVersion 仅支持 1 或 2")
	}

	var allow []string
	var caps []string
	switch policyVersion {
	case AgentPolicyVersionV1:
		if req.CapabilitiesProvided {
			return nil, "", fmt.Errorf("V1 Token 不得提交 capabilities")
		}
		if req.WriteAllowlistProvided {
			allow = req.WriteAllowlist
			if allow == nil {
				allow = []string{}
			}
		} else {
			// 默认写白名单：仅生命周期 + 维护态
			allow = []string{AgentWriteInstanceLife, AgentWriteNodeMaintenance}
		}
		caps = []string{}
	case AgentPolicyVersionV2:
		if req.WriteAllowlistProvided {
			return nil, "", fmt.Errorf("V2 Token 不得提交 writeAllowlist")
		}
		if !req.CapabilitiesProvided {
			return nil, "", fmt.Errorf("V2 Token 必须显式提交 capabilities（可为空数组）")
		}
		if err := ValidateAgentCapabilities(req.Capabilities); err != nil {
			return nil, "", err
		}
		caps = append([]string(nil), req.Capabilities...)
		allow = []string{}
	}

	instJSON, err := json.Marshal(req.ScopedInstanceIDs)
	if err != nil {
		return nil, "", err
	}
	nodeJSON, err := json.Marshal(req.ScopedNodeIDs)
	if err != nil {
		return nil, "", err
	}
	allowJSON, err := json.Marshal(allow)
	if err != nil {
		return nil, "", err
	}
	capsJSON, err := json.Marshal(caps)
	if err != nil {
		return nil, "", err
	}

	plaintext, hash, prefix, err := generateAgentToken()
	if err != nil {
		return nil, "", err
	}
	tok := &model.AgentToken{
		Name:              name,
		TokenHash:         hash,
		TokenPrefix:       prefix,
		ScopedInstanceIDs: string(instJSON),
		ScopedNodeIDs:     string(nodeJSON),
		WriteAllowlist:    string(allowJSON),
		PolicyVersion:     policyVersion,
		Capabilities:      string(capsJSON),
		ExpiresAt:         time.Now().Add(time.Duration(ttlDays) * 24 * time.Hour),
		CreatedBy:         req.CreatedBy,
	}
	if err := s.db.Create(tok).Error; err != nil {
		return nil, "", fmt.Errorf("签发 agent token 失败: %w", err)
	}
	return tok, plaintext, nil
}

// List 列出全部 agent token 元数据（无明文）。
// TokenOwnerUserID 查 Token 的签发人（：审批申请人要落到一个真实的人）。
//
// 查不到返回 0 而不是报错：审批仍会落票，只是申请人显示为未知。
// **不能**因为查不到归属就跳过审批——那是把「数据缺失」变成「安全豁免」。
func (s *AgentTokenService) TokenOwnerUserID(tokenID uint) uint {
	if tokenID == 0 {
		return 0
	}
	var tok model.AgentToken
	if err := s.db.Select("created_by").First(&tok, tokenID).Error; err != nil {
		return 0
	}
	return tok.CreatedBy
}

func (s *AgentTokenService) List() ([]model.AgentToken, error) {
	var tokens []model.AgentToken
	if err := s.db.Order("created_at DESC").Find(&tokens).Error; err != nil {
		return nil, fmt.Errorf("查询 agent token 失败: %w", err)
	}
	return tokens, nil
}

// Revoke 吊销 token。
func (s *AgentTokenService) Revoke(id uint) error {
	var tok model.AgentToken
	err := s.db.First(&tok, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrAgentTokenNotFound
	}
	if err != nil {
		return fmt.Errorf("查询 agent token 失败: %w", err)
	}
	if err := s.db.Model(&tok).Update("revoked", true).Error; err != nil {
		return fmt.Errorf("吊销 agent token 失败: %w", err)
	}
	return nil
}

// Authenticate 校验明文 token，返回主体；失败返回 ErrAgentTokenInvalid。
func (s *AgentTokenService) Authenticate(plaintext string) (*AgentPrincipal, error) {
	if plaintext == "" {
		return nil, ErrAgentTokenInvalid
	}
	hash := sha256Hex(plaintext)
	var tok model.AgentToken
	err := s.db.Where("token_hash = ?", hash).First(&tok).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAgentTokenInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("查询 agent token 失败: %w", err)
	}
	if tok.Revoked || !time.Now().Before(tok.ExpiresAt) {
		return nil, ErrAgentTokenInvalid
	}
	p, err := principalFromToken(&tok)
	if err != nil {
		return nil, err
	}
	// 异步更新 last_used 可后续优化；MVP 同步轻量更新
	now := time.Now()
	// 写放大防护（2026-09-28 生产实测）：MCP 代理每秒轮询 /api/v1/mcp，每次都会走到这里，
	// 对 SQLite 造成每秒一次写（观测到 250ms 级慢 SQL）。改为**降频落库**：距上次记录
	// 超过阈值才写；token 校验仍逐次进行，只有「最近使用时间」这一统计字段被降频。
	const lastUsedAtRefresh = time.Minute
	if tok.LastUsedAt == nil || now.Sub(*tok.LastUsedAt) >= lastUsedAtRefresh {
		_ = s.db.Model(&tok).Update("last_used_at", &now).Error
		tok.LastUsedAt = &now
	}
	return p, nil
}

// PrincipalByID 按 Token ID 实时重建主体（票据消费重验用）：
// 吊销或过期一律返回 ErrAgentTokenInvalid，无需票据撤销列表。
func (s *AgentTokenService) PrincipalByID(tokenID uint) (*AgentPrincipal, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("agent token service 未初始化")
	}
	var tok model.AgentToken
	err := s.db.First(&tok, tokenID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAgentTokenInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("查询 agent token 失败: %w", err)
	}
	if tok.Revoked || !time.Now().Before(tok.ExpiresAt) {
		return nil, ErrAgentTokenInvalid
	}
	return principalFromToken(&tok)
}

// ResolveAction 兼容包装：将显式 instanceID/nodeID 视为可信目标。
// 生产 HTTP/MCP 应优先走 Authorize + CP 可信目标解析；本函数保留 V1 测试与旧调用方。
func ResolveAction(p *AgentPrincipal, action string, instanceID, nodeID uint) error {
	if p == nil {
		return ErrAgentForbidden
	}
	if IsAgentHardDeny(action) {
		return ErrAgentForbidden
	}
	d, ok := DescribeAgentAction(action)
	if !ok {
		return ErrAgentForbidden
	}
	// 无具体目标的发现类 action（whoami/list）走 CanDiscover。
	if d.Action == AgentActionWhoami || d.Action == AgentActionListInstances || d.Action == AgentActionListNodes {
		_, err := CanDiscover(p, action)
		return err
	}
	target := AgentTrustedTarget{ResourceType: d.ResourceType}
	switch d.ResourceType {
	case AgentResourceNone:
		// 无目标
	case AgentResourceNode:
		target.NodeID = nodeID
	case AgentResourceInstance:
		// 兼容旧调用：仅传 instanceID 时，V1 只看显式实例 scope；
		// V2 若未提供 nodeID，仅在显式实例 scope 命中时放行，不猜测归属。
		target.InstanceID = instanceID
		target.NodeID = nodeID
	}
	_, err := Authorize(p, action, target)
	return err
}

func principalFromToken(tok *model.AgentToken) (*AgentPrincipal, error) {
	var instIDs, nodeIDs []uint
	var allow []string
	var caps []string
	if tok.ScopedInstanceIDs != "" {
		if err := json.Unmarshal([]byte(tok.ScopedInstanceIDs), &instIDs); err != nil {
			return nil, fmt.Errorf("解析 scoped_instance_ids 失败: %w", err)
		}
	}
	if tok.ScopedNodeIDs != "" {
		if err := json.Unmarshal([]byte(tok.ScopedNodeIDs), &nodeIDs); err != nil {
			return nil, fmt.Errorf("解析 scoped_node_ids 失败: %w", err)
		}
	}
	if tok.WriteAllowlist != "" {
		if err := json.Unmarshal([]byte(tok.WriteAllowlist), &allow); err != nil {
			return nil, fmt.Errorf("解析 write_allowlist 失败: %w", err)
		}
	}
	policyVersion := tok.PolicyVersion
	if policyVersion == 0 {
		policyVersion = AgentPolicyVersionV1
	}
	if policyVersion == AgentPolicyVersionV2 {
		if tok.Capabilities != "" {
			if err := json.Unmarshal([]byte(tok.Capabilities), &caps); err != nil {
				return nil, fmt.Errorf("解析 capabilities 失败: %w", err)
			}
		}
		if caps == nil {
			caps = []string{}
		}
	} else {
		caps = []string{}
	}
	return &AgentPrincipal{
		TokenID:           tok.ID,
		Name:              tok.Name,
		ActAsUserID:       tok.CreatedBy,
		TokenPrefix:       tok.TokenPrefix,
		PolicyVersion:     policyVersion,
		ScopedInstanceIDs: instIDs,
		ScopedNodeIDs:     nodeIDs,
		WriteAllowlist:    allow,
		Capabilities:      caps,
	}, nil
}

// PrincipalForUser 为「代表人类用户行事」的场景构造 principal（当前用于 OAuth）。
//
// 与 Token 派生的 principal 有两点本质区别：
//  1. TokenID 恒为 0 —— 这条路径没有 Agent Token 记录，任何按 TokenID 反查的
//     逻辑都必须改看 ActAsUserID（审批拦截层已如此处理）。
//  2. scope 与能力来自**用户自身的 RBAC**，而不是令牌上的收窄字段。因此这里
//     不设 ScopedInstanceIDs/ScopedNodeIDs（nil 表示不收窄），能力清单也留空，
//     由 Authorize 在每次请求时按用户权限判定——权限一改立即生效。
func (s *AgentTokenService) PrincipalForUser(userID uint) (*AgentPrincipal, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("agent token service 未初始化")
	}
	if userID == 0 {
		return nil, ErrAgentTokenInvalid
	}
	var u model.User
	if err := s.db.First(&u, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAgentTokenInvalid
		}
		return nil, fmt.Errorf("查询用户失败: %w", err)
	}
	// 停用账号不得再通过任何派生凭证行事。
	if u.Status == model.UserStatusDisabled {
		return nil, ErrAgentTokenInvalid
	}
	return &AgentPrincipal{
		TokenID:       0,
		Name:          "oauth",
		ActAsUserID:   userID,
		TokenPrefix:   "oauth",
		PolicyVersion: AgentPolicyVersionV2,
	}, nil
}

func generateAgentToken() (plaintext, hash, prefix string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", "", fmt.Errorf("生成 agent token 失败: %w", err)
	}
	plaintext = agentTokenPlaintextPrefix + base64.RawURLEncoding.EncodeToString(b)
	hash = sha256Hex(plaintext)
	prefix = plaintext
	if len(prefix) > agentTokenPrefixLen {
		prefix = prefix[:agentTokenPrefixLen]
	}
	return plaintext, hash, prefix, nil
}

func agentContainsUint(ss []uint, v uint) bool {
	for _, x := range ss {
		if x == v {
			return true
		}
	}
	return false
}

func containsStr(ss []string, v string) bool {
	for _, x := range ss {
		if x == v {
			return true
		}
	}
	return false
}
