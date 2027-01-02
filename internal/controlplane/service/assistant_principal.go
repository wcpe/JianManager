package service

import (
	"fmt"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 助手调用 MCP 工具的身份派生。
//
// ## 安全前提：绝不造「超级身份」
//
// MCP 的 `Authorize()` 只认 `AgentPrincipal`（capabilities + scope）。
// 助手面对的是人类用户，若为了「让助手能用全部工具」而造一个全能力、全 scope 的
// principal，就等于给任何能聊天的用户开了一条提权通道——他能通过助手执行
// 他自己本没有权限做的操作，而审批链路只看到「一个合法 principal」。
//
// 因此这里的做法是**降权派生**：把用户的 RBAC 权限节点翻译成 agent 能力，
// 把用户可见的实例/节点翻译成 scope。助手做不了用户本人做不了的事。
//
// ## 为什么用白名单映射而不是「有任意权限就给全部能力」
//
// 能力名与权限节点名并不一一对应（`node.manage` vs `node.operate`、
// `instance.operate` vs `instance.life`）。映射写松了会放开越权，
// 写松一处就是一个洞；因此**只列已知对应关系，未列出的一律不给**。

// agentCapabilitiesForPermissions 把 RBAC 权限节点映射为 agent 能力。
//
// 映射依据「该权限节点允许用户通过面板做这件事」，因此对应能力也必须给——
// 否则会出现「用户在面板能停实例、在助手里却不行」的不一致。
//
// 未列出的权限节点**不产生能力**（默认拒绝）。新增权限节点时若忘了加映射，
// 表现是「助手用不了某个工具」，属安全的一侧；反过来则会静默放开，那不可接受。
var agentCapabilitiesForPermissions = map[string][]string{
	// 实例
	//
	// 【`instance.write` 为什么**不**给 `instance.configure`】
	// `instance.configure` 对应的 action 包含 `instance_update_config`，它能改 `startCommand`
	// ——等价任意命令执行，平台为此单设了高风险节点 `instance.launchspec.write` 并只给组管理员。
	// 而 `instance.write` 是**组员就有**的普通写权限（改名/标签/资源限额等）。
	// 把两者接在一起，就等于让普通组员经助手改启动命令，绕过 launchspec 门禁。
	// 因此配置类能力只由 `instance.launchspec.write` 授予（见下方）。
	"instance.read":             {AgentCapabilityInstanceRead, AgentCapabilityObservabilityRead, AgentCapabilitySystemRead},
	"instance.write":            {AgentCapabilityInstanceRead, AgentCapabilityInstanceWrite},
	"instance.operate":          {AgentCapabilityInstanceRead, AgentCapabilityInstanceLife, AgentCapabilityInstanceCommand},
	"instance.create":           {AgentCapabilityInstanceProvision},
	"instance.delete":           {AgentCapabilityInstanceDestructive},
	"instance.launchspec.write": {AgentCapabilityInstanceConfigure, AgentCapabilityConfigWrite, AgentCapabilityConfigRollback},
	"instance.business.write":   {AgentCapabilityInstanceContent},

	// 节点
	"node.read":   {AgentCapabilityNodeRead, AgentCapabilityObservabilityRead},
	"node.manage": {AgentCapabilityNodeRead, AgentCapabilityNodeOperate},

	// 系统概览沿用实例读取权限，任务和告警仍各自要求独立的用户权限。
	"log.read":     {AgentCapabilityObservabilityRead},
	"monitor.read": {AgentCapabilityObservabilityRead},
	"stats.read":   {AgentCapabilityObservabilityRead},
	"task.read":    {AgentCapabilityTaskRead},
	"alert.read":   {AgentCapabilityAlertRead},

	// 文件/配置读有独立能力：instance.read 只看实例元数据，不能绕过面板 file.read 读内容。
	"file.read":  {AgentCapabilityFileRead, AgentCapabilityConfigRead, AgentCapabilityPluginRead, AgentCapabilitySecretMetadata},
	"file.write": {AgentCapabilityInstanceContent, AgentCapabilityFileWrite, AgentCapabilityFileDestructive, AgentCapabilityPluginWrite, AgentCapabilityPluginDestructive, AgentCapabilitySecretReveal},

	// Bot 与压测
	"bot.read":   {AgentCapabilityBotRead},
	"bot.manage": {AgentCapabilityBotRead, AgentCapabilityBotManage, AgentCapabilityBotLoad},

	// 拓扑与注册（agent 能力目录同样没有 network.*：按实例读/写收敛）
	"network.read":   {AgentCapabilityInstanceRead},
	"network.manage": {AgentCapabilityInstanceWrite},
}

// capabilityRequiredPermissions 是「agent 能力 → 必需 RBAC 权限节点」的反查表。
//
// 【为什么必须有这张表】
// agent 能力名（`instance.life` / `instance.configure` / `node.operate` …）与 RBAC 权限
// 节点名（`instance.operate` / `instance.launchspec.write` / `node.manage` …）是**两套
// 独立的命名空间**，只有 5 个名字偶然重合（instance.read / instance.write / node.read /
// bot.read / bot.manage）。修复前，执行期直接 `access.Can(tool.Capability)`，效果是：
//   - 非平台管理员对几乎全部写工具永久 403（拿能力名去查节点，永远查不到）；
//   - 而那 5 个重合名又“碰巧能过”，于是权限判定看起来时灵时不灵。
//
// 语义：**拥有该能力所需的全部权限节点**（any-of）。空切片表示“平台管理员专属”
// （目前没有这种能力，留着便于将来显式表达）。
var capabilityRequiredPermissions = map[string][]string{
	AgentCapabilityNodeRead:            {"node.read"},
	AgentCapabilityNodeOperate:         {"node.manage"},
	AgentCapabilityMcbotInstall:        {"node.manage"},
	AgentCapabilityNodeDestructive:     {"node.manage"},
	AgentCapabilityInstanceRead:        {"instance.read"},
	AgentCapabilityFileRead:            {"file.read"},
	AgentCapabilityConfigRead:          {"file.read"},
	AgentCapabilityConfigWrite:         {"instance.launchspec.write"},
	AgentCapabilityConfigRollback:      {"instance.launchspec.write"},
	AgentCapabilityFileWrite:           {"file.write"},
	AgentCapabilityFileDestructive:     {"file.write"},
	AgentCapabilityPluginRead:          {"file.read"},
	AgentCapabilityPluginWrite:         {"file.write"},
	AgentCapabilityPluginDestructive:   {"file.write"},
	AgentCapabilitySecretMetadata:      {"file.read"},
	AgentCapabilitySecretReveal:        {"file.write"},
	AgentCapabilityInstanceWrite:       {"instance.write"},
	AgentCapabilityInstanceLife:        {"instance.operate"},
	AgentCapabilityInstanceCommand:     {"instance.operate"},
	AgentCapabilityInstanceProvision:   {"instance.create"},
	AgentCapabilityInstanceConfigure:   {"instance.launchspec.write"},
	AgentCapabilityInstanceContent:     {"file.write", "instance.business.write"},
	AgentCapabilityInstanceDestructive: {"instance.delete"},
	AgentCapabilityBotRead:             {"bot.read"},
	AgentCapabilityBotManage:           {"bot.manage"},
	AgentCapabilityBotLoad:             {"bot.manage"},
	AgentCapabilityObservabilityRead:   {"monitor.read", "log.read", "stats.read"},
	AgentCapabilitySystemRead:          {"instance.read"},
	AgentCapabilityTaskRead:            {"task.read"},
	AgentCapabilityAlertRead:           {"alert.read"},
}

// RequiredPermissionsForCapability 返回能力对应的 RBAC 权限节点候选。
// 返回 nil 表示未知能力；调用方必须按 fail-closed 处理。
func RequiredPermissionsForCapability(capability string) []string {
	return capabilityRequiredPermissions[capability]
}

// CanWithCapability 判断用户是否具备某个 agent 能力（按反查表落到权限节点）。
//
// 判据是 any-of：反查表里任一节点命中即放行。这与 `agentCapabilitiesForPermissions`
// 的授予侧是镜像关系（那里是“有节点 → 给能力”，这里是“要能力 → 需节点”）。
//
// **表里没有的能力一律拒绝**（fail-closed）：新增能力时忘了登记，
// 表现是“助手用不了”，而不是静默放开。
func (a *UserAccess) CanWithCapability(capability string) bool {
	if a == nil {
		return false
	}
	if a.IsPlatformAdmin {
		return true
	}
	nodes, ok := capabilityRequiredPermissions[capability]
	if !ok {
		return false
	}
	for _, n := range nodes {
		if a.HasNode(n) {
			return true
		}
	}
	return false
}

// AssistantPrincipalForOwner 由用户 ID 派生 MCP 调用身份。
//
// 返回 nil 表示该用户不应获得任何工具能力（调用方据此不下发工具、也拒绝执行）。
//
// 平台管理员：能力全开、scope 覆盖全部实例与节点。
// 注意不能靠「capabilities 全开 + 空 scope」——空 scope 会让实例类工具
// **不可发现**（principalHasPotentialScope），表现为「管理员没有工具可看」，
// 那是配置错觉而非安全收益。因此这里显式枚举全部 id。
func AssistantPrincipalForOwner(authz *AuthzService, owner uint) (*AgentPrincipal, error) {
	if authz == nil || owner == 0 {
		return nil, nil
	}
	access, err := authz.LoadUserAccess(owner)
	if err != nil {
		// 装不出权限就等于没有权限：不能凭猜测放行。
		return nil, fmt.Errorf("加载用户权限失败: %w", err)
	}
	if access == nil {
		return nil, nil
	}

	caps := map[string]struct{}{}
	if access.IsPlatformAdmin {
		for _, list := range agentCapabilitiesForPermissions {
			for _, c := range list {
				caps[c] = struct{}{}
			}
		}
	} else {
		// UserAccess 只暴露 HasNode（不暴露节点集合）：逐项探测已知映射节点。
		// 这样映射表就是唯一真源——新增节点必须显式加进表里才会被授予能力。
		for node, grants := range agentCapabilitiesForPermissions {
			if !access.HasNode(node) {
				continue
			}
			for _, c := range grants {
				caps[c] = struct{}{}
			}
		}
	}
	if len(caps) == 0 {
		return nil, nil
	}
	capList := make([]string, 0, len(caps))
	for c := range caps {
		capList = append(capList, c)
	}

	// scope：实例按可访问组收敛；节点按用户可管理的节点收敛。
	//
	// 平台管理员：全部实例 + 全部节点（显式枚举，理由见函数注释）。
	instanceIDs := []uint{}
	nodeIDs := []uint{}

	if access.IsPlatformAdmin {
		var ids []uint
		if err := authz.db.Model(&model.Instance{}).Pluck("id", &ids).Error; err != nil {
			return nil, fmt.Errorf("查询实例列表失败: %w", err)
		}
		instanceIDs = ids
		var nids []uint
		if err := authz.db.Model(&model.Node{}).Unscoped().Pluck("id", &nids).Error; err != nil {
			return nil, fmt.Errorf("查询节点列表失败: %w", err)
		}
		nodeIDs = nids
	} else {
		ids, _, ierr := authz.AccessibleInstanceIDs(access)
		if ierr != nil {
			return nil, ierr
		}
		instanceIDs = ids
		// UserAccess.Nodes 装的是 RBAC 权限名（node.read 等），不是 Worker 节点标识。
		// 节点面板对该权限的语义是可见节点列表，因此这里按权限枚举真实节点；
		// 同时标记节点 scope 不继承实例，实例权限仍只来自实例/组授权。
		if access.HasNode("node.read") || access.HasNode("node.manage") {
			var ids []uint
			if err := authz.db.Model(&model.Node{}).Unscoped().Pluck("id", &ids).Error; err != nil {
				return nil, fmt.Errorf("查询可访问节点失败: %w", err)
			}
			nodeIDs = ids
		}
		nodeIDs = compactNonZero(nodeIDs)
	}

	return &AgentPrincipal{
		Name: "assistant:" + fmt.Sprint(owner),
		// ActAsUserID 让下游（尤其是审批票的申请人字段）知道这次调用代表谁。
		// 没有它，助手触发的写操作落到审批层时申请人恒为 0。
		ActAsUserID: owner,
		// PolicyVersion 用当前策略版本：助手身份不走 Token 策略演进，
		// 但确认票据会记版本，写一个真实值以便区分「策略变更前的旧确认」。
		PolicyVersion:     AgentPolicyVersionV2,
		ScopedInstanceIDs: instanceIDs,
		ScopedNodeIDs:     nodeIDs,
		// 平台管理员已显式持有全部实例 scope，节点继承不会扩大权限；
		// 关闭继承只保护非管理员，避免 node.read 可见性反向授予实例访问。
		NodeScopeNoInstanceInheritance: !access.IsPlatformAdmin,
		Capabilities:                   capList,
	}, nil
}

// compactNonZero 去掉 0 与重复，保持输入顺序稳定（便于断言与排障）。
func compactNonZero(in []uint) []uint {
	seen := make(map[uint]struct{}, len(in))
	out := in[:0]
	for _, v := range in {
		if v == 0 {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
