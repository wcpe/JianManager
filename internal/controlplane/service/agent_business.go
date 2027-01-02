package service

/**
 * 业务桥（JBIS）的 Agent 侧授权与能力分类。
 *
 * 两个问题在这里一起回答：
 *
 * 1. **一把 key 能对哪些服务器做哪些事**——`scopedInstanceIds` 决定「哪几台」，
 *    能力（capability）决定「哪些事」。业务桥把后者从「一个 instance.read」拉细到
 *    configure / command / write / destructive 四档，否则只能要么全开要么全关。
 * 2. **未知动作怎么办**——落到 `instance.destructive`（最严），也就是默认拒绝。
 *    业务域会持续长新动作，不维护就会默默变宽，这是最不能接受的失效模式。
 */

// AgentCapabilityInfo 一个能力的展示元信息（管理端 UI 的「缺什么权限」提示用）。
type AgentCapabilityInfo struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Operation   string `json:"operation"` // read / write / destructive
	Resource    string `json:"resource"`  // instance / node / bot …
}

// AgentCapabilityGroup 能力分类。分类是给「人做选择」用的：
// 丢一个平铺清单给人勾，结果往往是全选；分三档之后大多数 key 只需要第一档。
type AgentCapabilityGroup struct {
	Key          string                `json:"key"`
	Label        string                `json:"label"`
	Description  string                `json:"description"`
	Capabilities []AgentCapabilityInfo `json:"capabilities"`
}

// AgentCapabilityCatalog 返回按「只读 / 运维 / 高危」分组的完整能力目录。
//
// 分组口径：
//   - read：只能看，不产生任何副作用；
//   - operate：改变运行中状态（启停、改配置、发命令），但不直接毁数据；
//   - danger：能删东西或让人当场掉线（删实例/节点资料、踢人封人、卸世界）。
func AgentCapabilityCatalog() []AgentCapabilityGroup {
	return []AgentCapabilityGroup{
		{
			Key:         "read",
			Label:       "只读",
			Description: "看看状态、指标、玩家与配置，不改变任何东西",
			Capabilities: []AgentCapabilityInfo{
				{Key: AgentCapabilityInstanceRead, Label: "实例读取", Description: "实例列表/详情、业务只读动作", Operation: AgentOperationRead, Resource: AgentResourceInstance},
				{Key: AgentCapabilityFileRead, Label: "文件读取", Description: "读取实例文件与差异，不含写入", Operation: AgentOperationRead, Resource: AgentResourceInstance},
				{Key: AgentCapabilityConfigRead, Label: "配置读取", Description: "发现、读取和校验实例配置，不含写入", Operation: AgentOperationRead, Resource: AgentResourceInstance},
				{Key: AgentCapabilityPluginRead, Label: "插件读取", Description: "查看实例插件制品与启用状态", Operation: AgentOperationRead, Resource: AgentResourceInstance},
				{Key: AgentCapabilitySecretMetadata, Label: "密钥元数据", Description: "查看密钥引用的类型、版本与可用性，不含明文", Operation: AgentOperationRead, Resource: AgentResourceInstance},
				{Key: AgentCapabilityObservabilityRead, Label: "观测读取", Description: "指标、日志、崩溃诊断", Operation: AgentOperationRead, Resource: AgentResourceInstance},
				{Key: AgentCapabilityNodeRead, Label: "节点读取", Description: "节点列表与节点指标", Operation: AgentOperationRead, Resource: AgentResourceNode},
				{Key: AgentCapabilityBotRead, Label: "Bot 读取", Description: "Bot 列表与运行状态", Operation: AgentOperationRead, Resource: AgentResourceBot},
				{Key: AgentCapabilitySystemRead, Label: "系统总览", Description: "查看授权范围内的集群和系统聚合状态", Operation: AgentOperationRead, Resource: AgentResourceNone},
				{Key: AgentCapabilityTaskRead, Label: "任务简报", Description: "查看授权范围内的任务摘要与状态", Operation: AgentOperationRead, Resource: AgentResourceNone},
				{Key: AgentCapabilityAlertRead, Label: "告警简报", Description: "查看授权范围内的未解决告警摘要", Operation: AgentOperationRead, Resource: AgentResourceNone},
			},
		},
		{
			Key:         "operate",
			Label:       "运维",
			Description: "启停实例、改运行参数、发命令广播、改世界时间天气",
			Capabilities: []AgentCapabilityInfo{
				{Key: AgentCapabilityInstanceLife, Label: "启停/重启", Description: "启动、停止、重启、批量动作", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityInstanceCommand, Label: "发送命令", Description: "控制台命令、全服广播、对玩家的即时干预", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityInstanceConfigure, Label: "修改配置", Description: "运行设置、配置文件、白名单、游戏规则、世界天气时间", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityInstanceWrite, Label: "结构性修改", Description: "创建/卸载世界、插件启停、标签与分组", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityInstanceProvision, Label: "开通实例", Description: "创建、导入、克隆、重建实例", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityInstanceContent, Label: "更新内容", Description: "写入实例目录内容与制品", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityFileWrite, Label: "文件写入", Description: "写入、重命名与调整实例文件权限", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityConfigWrite, Label: "配置写入", Description: "整份或按字段修改实例配置", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityConfigRollback, Label: "配置回滚", Description: "回滚实例配置到指定版本", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityPluginWrite, Label: "插件写入", Description: "从制品部署插件及切换启用状态", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilitySecretReveal, Label: "密钥揭示", Description: "申请并一次性消费受审批保护的密钥明文", Operation: AgentOperationWrite, Resource: AgentResourceInstance},
				{Key: AgentCapabilityNodeOperate, Label: "节点运维", Description: "节点维护、下线", Operation: AgentOperationWrite, Resource: AgentResourceNode},
				{Key: AgentCapabilityMcbotInstall, Label: "安装机器人制品", Description: "向指定空闲节点安装管理员预先批准的 mcbot", Operation: AgentOperationWrite, Resource: AgentResourceNode},
				{Key: AgentCapabilityBotManage, Label: "Bot 管理", Description: "创建/改行为/发命令", Operation: AgentOperationWrite, Resource: AgentResourceBot},
				{Key: AgentCapabilityBotLoad, Label: "压测管理", Description: "压测模板与任务", Operation: AgentOperationWrite, Resource: AgentResourceBot},
			},
		},
		{
			Key:         "danger",
			Label:       "高危",
			Description: "踢人封人、删实例/节点资料、卸世界——默认一律不给",
			Capabilities: []AgentCapabilityInfo{
				{Key: AgentCapabilityInstanceDestructive, Label: "破坏性实例操作", Description: "删除实例、杀进程、踢人/封禁、卸载世界、清背包", Operation: AgentOperationDestructive, Resource: AgentResourceInstance},
				{Key: AgentCapabilityFileDestructive, Label: "破坏性文件操作", Description: "删除或回滚实例文件", Operation: AgentOperationDestructive, Resource: AgentResourceInstance},
				{Key: AgentCapabilityPluginDestructive, Label: "破坏性插件操作", Description: "删除实例插件（不可恢复）", Operation: AgentOperationDestructive, Resource: AgentResourceInstance},
				{Key: AgentCapabilityNodeDestructive, Label: "破坏性节点操作", Description: "清理归档节点数据", Operation: AgentOperationDestructive, Resource: AgentResourceNode},
			},
		},
	}
}

// BusinessCapabilityFor 解析业务动作所需能力；未知一律按最严处理。
func BusinessCapabilityFor(domain, action string) string {
	if domain != "serverops" {
		// 非内置域不归 JM 维护：保守要求最严能力，让运维显式开。
		return AgentCapabilityInstanceDestructive
	}
	if cap, ok := serverOpsCapabilities[action]; ok {
		return cap
	}
	return AgentCapabilityInstanceDestructive
}

// AuthorizeBusinessCall 业务下发的最终授权：先 scope，再按动作对应的能力。
//
// 与 `Authorize` 的区别：资源归属判定一样，但能力不是取 catalog 里的单一条目，
// 而是按 (domain, action) 解析——这样“读一眼”与“踢一个人”能落到不同档。
// 返回的 Capability 是**实际生效**的那个，供调用流水记录与 UI 解释。
func AuthorizeBusinessCall(p *AgentPrincipal, instanceID, nodeID uint, domain, action string) (AgentAuthorization, error) {
	capability := BusinessCapabilityFor(domain, action)
	if p == nil {
		return AgentAuthorization{Capability: capability}, ErrAgentForbidden
	}
	// V1（白名单式）没有业务能力的表达能力：默认不给业务通道，避免绕开能力模型。
	if p.PolicyVersion != AgentPolicyVersionV2 {
		return AgentAuthorization{Capability: capability}, ErrAgentForbidden
	}
	if !principalCanAccessInstance(p, instanceID, nodeID) {
		return AgentAuthorization{Capability: capability}, ErrAgentForbidden
	}
	if !principalHasCapability(p, capability) {
		return AgentAuthorization{Capability: capability}, ErrAgentForbidden
	}
	return AgentAuthorization{Capability: capability}, nil
}
