package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 业务桥（JBIS）的授权原语测试。
//
// 这里守的是**失效方向**：漏登记一个动作的后果不是「少给一点权限」，
// 而是落进「未知动作 ⇒ instance.destructive」——默认拒绝。
// 所以正向用例（只读动作应放行）与反向用例（未登记动作应拒）同等重要。

// consoleServerOpsActions 是「服务器运维」卡片（ServerOpsSegment）实际下发的动作集合。
//
// 与前端代码逐字对齐。前两项曾漏登记：config.catalog 与 whitelist 都不在这张表里，
// 于是这两次只读查询会要求 instance.destructive —— 人类面板看不出差别（走 JWT），
// 但持有 Agent Token 的调用方会拿到 403「这个动作需要更高的能力档位」。
var consoleServerOpsActions = []string{
	"status", "players", "whitelist", "config.catalog", "config.read",
	"config.set", "config.unset", "settings.runtime", "setting.set",
	"world.update", "whitelist.update", "player.action",
}

// TestBusinessCapabilityFor_KnownActions 动作 → 能力档位的映射。
func TestBusinessCapabilityFor_KnownActions(t *testing.T) {
	cases := []struct {
		action string
		want   string
	}{
		// 只读：看一眼不改任何东西
		{"status", AgentCapabilityInstanceRead},
		{"players", AgentCapabilityInstanceRead},
		{"player.detail", AgentCapabilityInstanceRead},
		{"settings.runtime", AgentCapabilityInstanceRead},
		{"config.read", AgentCapabilityInstanceRead},
		{"config.list", AgentCapabilityInstanceRead},
		{"config.catalog", AgentCapabilityInstanceRead},
		{"whitelist", AgentCapabilityInstanceRead},
		{"gamerule.list", AgentCapabilityInstanceRead},
		{"plugin.list", AgentCapabilityInstanceRead},
		{"world.list", AgentCapabilityInstanceRead},
		{"tick.samples", AgentCapabilityInstanceRead},
		{"chunk.heat", AgentCapabilityInstanceRead},
		{"plugin.health", AgentCapabilityInstanceRead},
		{"scoreboard.read", AgentCapabilityInstanceRead},

		// 运维：改配置 / 改运行参数
		{"setting.set", AgentCapabilityInstanceConfigure},
		{"config.set", AgentCapabilityInstanceConfigure},
		{"config.unset", AgentCapabilityInstanceConfigure},
		{"gamerule.set", AgentCapabilityInstanceConfigure},
		{"whitelist.update", AgentCapabilityInstanceConfigure},
		{"world.update", AgentCapabilityInstanceConfigure},
		{"world.save", AgentCapabilityInstanceConfigure},
		{"world.viewdistance", AgentCapabilityInstanceConfigure},
		{"server.save", AgentCapabilityInstanceConfigure},

		// 运维：命令与广播
		{"command.execute", AgentCapabilityInstanceCommand},
		{"server.broadcast", AgentCapabilityInstanceCommand},
		{"server.title", AgentCapabilityInstanceCommand},
		{"server.actionbar", AgentCapabilityInstanceCommand},

		// 结构性修改
		{"world.create", AgentCapabilityInstanceWrite},
		{"plugin.toggle", AgentCapabilityInstanceWrite},
		{"chunk.forceload", AgentCapabilityInstanceWrite},

		// 高危
		{"world.unload", AgentCapabilityInstanceDestructive},
		{"player.action", AgentCapabilityInstanceDestructive},
		{"player.admin", AgentCapabilityInstanceDestructive},
		{"player.clear", AgentCapabilityInstanceDestructive},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, BusinessCapabilityFor("serverops", c.action), "action=%s", c.action)
	}
}

// TestBusinessCapabilityFor_UnknownFailsClosed 未登记动作与非内置域一律落最严档。
//
// 业务域会持续长新动作；不维护这张表时必须**变窄**而不是变宽。
func TestBusinessCapabilityFor_UnknownFailsClosed(t *testing.T) {
	assert.Equal(t, AgentCapabilityInstanceDestructive, BusinessCapabilityFor("serverops", "action.that.does.not.exist"))
	assert.Equal(t, AgentCapabilityInstanceDestructive, BusinessCapabilityFor("serverops", ""))
	// 非内置域不归 JM 维护，保守要求最严能力让运维显式开。
	assert.Equal(t, AgentCapabilityInstanceDestructive, BusinessCapabilityFor("economy", "balance"))
	assert.Equal(t, AgentCapabilityInstanceDestructive, BusinessCapabilityFor("inventory", "writeBasicAttrs"))
}

// TestBusinessCapabilityFor_ConsolePanelActionsAreNotOvertightened
// 服务器运维卡片下发的每个动作都必须是**已登记**的（不得落进未知动作）。
//
// 这是一条回归钉子：config.catalog 与 whitelist 曾经都不在表里，
// 只读面板因此被要求最高档能力。若将来前端新增动作而忘了登记，本用例会红。
func TestBusinessCapabilityFor_ConsolePanelActionsAreNotOvertightened(t *testing.T) {
	for _, action := range consoleServerOpsActions {
		got := BusinessCapabilityFor("serverops", action)
		_, registered := serverOpsCapabilities[action]
		assert.True(t, registered, "面板动作未登记能力档位（会落进 destructive）: "+action)
		// 面板里确实有高危动作（player.action），所以这里只断言「登记了」，
		// 不要求全部非高危；但要钉住只读那些确实是只读。
		switch action {
		case "status", "players", "whitelist", "config.catalog", "config.read", "settings.runtime":
			assert.Equal(t, AgentCapabilityInstanceRead, got, "只读动作不得要求写能力: "+action)
		}
	}
}

// bizPrincipal 造一个 V2 主体。capabilities 为 nil 时给只读。
func bizPrincipal(instanceID, nodeID uint, caps ...string) *AgentPrincipal {
	if caps == nil {
		caps = []string{AgentCapabilityInstanceRead}
	}
	return &AgentPrincipal{
		TokenID:           1,
		Name:              "biz-agent",
		PolicyVersion:     AgentPolicyVersionV2,
		ScopedInstanceIDs: []uint{instanceID},
		ScopedNodeIDs:     []uint{nodeID},
		Capabilities:      caps,
	}
}

// TestAuthorizeBusinessCall_ReadActionNeedsOnlyRead 只读动作持 instance.read 即可。
func TestAuthorizeBusinessCall_ReadActionNeedsOnlyRead(t *testing.T) {
	p := bizPrincipal(7, 3)
	auth, err := AuthorizeBusinessCall(p, 7, 3, "serverops", "players")
	require.NoError(t, err)
	assert.Equal(t, AgentCapabilityInstanceRead, auth.Capability)
}

// TestAuthorizeBusinessCall_DestructiveActionNeedsDestructive 高危动作要单独授权。
//
// 这条是「查一眼 TPS」与「踢掉一个玩家」在授权上可区分的关键：
// 两者都走同一条透传通道，只靠 write 标志位分不开。
func TestAuthorizeBusinessCall_DestructiveActionNeedsDestructive(t *testing.T) {
	// 只有运维档：读能过，踢人不能过。
	p := bizPrincipal(7, 3, AgentCapabilityInstanceRead, AgentCapabilityInstanceConfigure, AgentCapabilityInstanceCommand)
	_, err := AuthorizeBusinessCall(p, 7, 3, "serverops", "config.set")
	assert.NoError(t, err, "运维档应能改配置")

	auth, err := AuthorizeBusinessCall(p, 7, 3, "serverops", "player.action")
	assert.ErrorIs(t, err, ErrAgentForbidden, "踢人须单独授权")
	assert.Equal(t, AgentCapabilityInstanceDestructive, auth.Capability,
		"被拒时也要回报实际生效的档位，供调用方解释缺什么")

	// 补上高危档后可过。
	p.Capabilities = append(p.Capabilities, AgentCapabilityInstanceDestructive)
	auth, err = AuthorizeBusinessCall(p, 7, 3, "serverops", "player.action")
	require.NoError(t, err)
	assert.Equal(t, AgentCapabilityInstanceDestructive, auth.Capability)
}

// TestAuthorizeBusinessCall_UnknownActionRequiresDestructive 未知动作要最严档。
func TestAuthorizeBusinessCall_UnknownActionRequiresDestructive(t *testing.T) {
	p := bizPrincipal(7, 3) // 只有 instance.read
	_, err := AuthorizeBusinessCall(p, 7, 3, "serverops", "brand.new.action")
	assert.ErrorIs(t, err, ErrAgentForbidden, "未登记动作默认拒绝")

	p.Capabilities = []string{AgentCapabilityInstanceRead, AgentCapabilityInstanceDestructive}
	auth, err := AuthorizeBusinessCall(p, 7, 3, "serverops", "brand.new.action")
	require.NoError(t, err)
	assert.Equal(t, AgentCapabilityInstanceDestructive, auth.Capability)
}

// TestAuthorizeBusinessCall_ScopeIsCheckedBeforeCapability 能力够但实例不在 scope 内仍拒。
//
// 注意 V2 的节点 scope 会继承该节点上的实例（与列表可见性同一口径），
// 所以「越界」必须连节点一起越界才测得出来——只换个实例 id 仍是同一节点，依然合法。
func TestAuthorizeBusinessCall_ScopeIsCheckedBeforeCapability(t *testing.T) {
	p := bizPrincipal(7, 3, AgentCapabilityInstanceRead, AgentCapabilityInstanceDestructive)

	// 同节点但未显式列出的实例：V2 节点 scope 继承 ⇒ 允许（钉住继承语义）。
	_, err := AuthorizeBusinessCall(p, 99, 3, "serverops", "status")
	assert.NoError(t, err, "V2 节点 scope 应继承该节点上的实例")

	// 节点也不在 scope 内：拒绝。
	_, err = AuthorizeBusinessCall(p, 99, 8, "serverops", "status")
	assert.ErrorIs(t, err, ErrAgentForbidden, "scope 外的实例与节点不得访问")

	// 列出的实例恒可用（哪怕节点不在 scope 内）。
	_, err = AuthorizeBusinessCall(p, 7, 8, "serverops", "status")
	assert.NoError(t, err, "显式 scope 的实例应可用")
}

// TestAuthorizeBusinessCall_V1AlwaysRejected V1 白名单表达不了业务动作粒度，一律拒绝。
//
// 否则「换个 Token 版本」就成了绕过能力模型的路径。
func TestAuthorizeBusinessCall_V1AlwaysRejected(t *testing.T) {
	p := &AgentPrincipal{
		TokenID:           2,
		Name:              "v1-agent",
		PolicyVersion:     AgentPolicyVersionV1,
		ScopedInstanceIDs: []uint{7},
		WriteAllowlist:    []string{AgentWriteInstanceLife},
	}
	for _, action := range []string{"status", "config.set", "player.action"} {
		auth, err := AuthorizeBusinessCall(p, 7, 3, "serverops", action)
		assert.ErrorIs(t, err, ErrAgentForbidden, "V1 不得走业务通道: "+action)
		assert.NotEmpty(t, auth.Capability, "被拒时仍回报所需档位")
	}
}

// TestAuthorizeBusinessCall_NilPrincipal nil 主体不 panic 且拒绝。
func TestAuthorizeBusinessCall_NilPrincipal(t *testing.T) {
	auth, err := AuthorizeBusinessCall(nil, 7, 3, "serverops", "status")
	assert.ErrorIs(t, err, ErrAgentForbidden)
	assert.Equal(t, AgentCapabilityInstanceRead, auth.Capability)
}

// TestAgentCapabilityCatalog_CoversEveryCapability 能力目录与能力常量一一对应。
//
// 漏一项的后果是「能力能授予但 UI 里勾不到」（或反之），
// 这两种都会让人以为权限系统坏了。用常量清单反向核对，新增常量必须同步进目录。
func TestAgentCapabilityCatalog_CoversEveryCapability(t *testing.T) {
	all := []string{
		AgentCapabilityNodeRead, AgentCapabilityNodeOperate, AgentCapabilityNodeDestructive,
		AgentCapabilityInstanceRead, AgentCapabilityFileRead, AgentCapabilityInstanceWrite, AgentCapabilityInstanceLife,
		AgentCapabilityInstanceCommand, AgentCapabilityInstanceProvision,
		AgentCapabilityInstanceConfigure, AgentCapabilityInstanceContent,
		AgentCapabilityInstanceDestructive,
		AgentCapabilityBotRead, AgentCapabilityBotManage, AgentCapabilityBotLoad,
		AgentCapabilityObservabilityRead,
	}

	seen := map[string]int{}
	for _, g := range AgentCapabilityCatalog() {
		assert.NotEmpty(t, g.Key)
		assert.NotEmpty(t, g.Label)
		assert.NotEmpty(t, g.Description)
		require.NotEmpty(t, g.Capabilities, "分组不得为空: "+g.Key)
		for _, c := range g.Capabilities {
			seen[c.Key]++
			assert.NotEmpty(t, c.Label, "能力缺展示名: "+c.Key)
			assert.NotEmpty(t, c.Description, "能力缺说明: "+c.Key)
			assert.NotEmpty(t, c.Resource, "能力缺资源类型: "+c.Key)
		}
	}

	for _, cap := range all {
		assert.Equal(t, 1, seen[cap], "能力必须在目录里且只出现一次: "+cap)
	}
	assert.Len(t, seen, len(all), "目录里出现了未登记的凭空能力")
}

// TestAgentCapabilityCatalog_GroupsAreThreeTiers 目录固定三档，且档位键与前端一致。
func TestAgentCapabilityCatalog_GroupsAreThreeTiers(t *testing.T) {
	groups := AgentCapabilityCatalog()
	require.Len(t, groups, 3)
	assert.Equal(t, []string{"read", "operate", "danger"},
		[]string{groups[0].Key, groups[1].Key, groups[2].Key},
		"前端按这三个键分组渲染，改键名要同步 AgentTokensPageView")

	// 分组口径：read 只读不产生副作用；danger 能毁数据。
	for _, c := range groups[0].Capabilities {
		assert.Equal(t, AgentOperationRead, c.Operation, "只读档里混进了写能力: "+c.Key)
	}
	for _, c := range groups[2].Capabilities {
		assert.Equal(t, AgentOperationDestructive, c.Operation, "高危档里混进了非破坏能力: "+c.Key)
	}
}

// TestAgentCapabilityCatalog_OperationMatchesSuffix 能力的 Operation 与键名后缀一致。
//
// 前端 agentTokens.ts 的 capabilityGroupOf() 就是按后缀推分组的；
// 后端若给出不符的 Operation，前后端会对同一个能力说两种话。
func TestAgentCapabilityCatalog_OperationMatchesSuffix(t *testing.T) {
	wantOperation := func(key string) string {
		switch {
		case strings.HasSuffix(key, ".destructive"):
			return AgentOperationDestructive
		case strings.HasSuffix(key, ".read"):
			return AgentOperationRead
		default:
			return AgentOperationWrite
		}
	}
	for _, g := range AgentCapabilityCatalog() {
		for _, c := range g.Capabilities {
			assert.Equal(t, wantOperation(c.Key), c.Operation, "Operation 与键名后缀不一致: "+c.Key)
		}
	}
}
