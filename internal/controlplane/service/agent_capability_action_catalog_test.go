package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 四域只读动作按细粒度读取能力登记，不再共用 file.read。
var catalogReadGroups = map[string][]string{
	AgentCapabilityFileRead: {
		AgentActionFileList, AgentActionFileCheckAccess, AgentActionFileReadText,
		AgentActionFileVersions, AgentActionFileDiff,
	},
	AgentCapabilityConfigRead: {
		AgentActionConfigDiscover, AgentActionConfigRead, AgentActionConfigCrossCheck,
		AgentActionConfigVersions, AgentActionConfigDiff,
	},
	AgentCapabilityPluginRead:     {AgentActionPluginList},
	AgentCapabilitySecretMetadata: {AgentActionSecretMetadataList},
}

// 写与破坏动作按 FR-612 细分能力登记，旧能力仅通过显式动作别名兼容。
var catalogWriteGroups = map[string][]string{
	AgentCapabilityInstanceContent:   {AgentActionFileIssueTransferTicket},
	AgentCapabilityFileWrite:         {AgentActionFileWriteText, AgentActionFileRename, AgentActionFileChmod},
	AgentCapabilityFileDestructive:   {AgentActionFileDelete, AgentActionFileRollback},
	AgentCapabilityConfigWrite:       {AgentActionConfigWriteText, AgentActionConfigWriteFields},
	AgentCapabilityConfigRollback:    {AgentActionConfigRollback},
	AgentCapabilityPluginWrite:       {AgentActionPluginDeployFromAsset, AgentActionPluginToggle},
	AgentCapabilityPluginDestructive: {AgentActionPluginDelete},
	AgentCapabilitySecretReveal:      {AgentActionSecretReveal, AgentActionSecretRevealConsume},
}

func catalogAllActions() []string {
	var out []string
	for _, actions := range catalogReadGroups {
		out = append(out, actions...)
	}
	for _, actions := range catalogWriteGroups {
		out = append(out, actions...)
	}
	return out
}

func catalogAllReadActions() []string {
	var out []string
	for _, actions := range catalogReadGroups {
		out = append(out, actions...)
	}
	return out
}

func catalogAllWriteActions() []string {
	var out []string
	for _, actions := range catalogWriteGroups {
		out = append(out, actions...)
	}
	return out
}

func TestActionCatalogDescriptors(t *testing.T) {
	for capability, actions := range catalogReadGroups {
		for _, action := range actions {
			d, ok := DescribeAgentAction(action)
			require.True(t, ok, "action 应已登记: %s", action)
			assert.Equal(t, capability, d.V2Capability, "action %s 能力不符", action)
			assert.Equal(t, AgentResourceInstance, d.ResourceType, "action %s 资源类型应为 instance", action)
			assert.Equal(t, AgentOperationRead, d.Operation, "action %s 应为只读", action)
			assert.False(t, d.V1Allowed, "action %s 不得对 V1 Token 开放", action)
			assert.Empty(t, d.V1WriteAllow, "action %s 不应有 V1 写白名单", action)
			assert.False(t, d.HTTPInContract, "action %s 不进 HTTP 契约投影", action)
		}
	}
	for capability, actions := range catalogWriteGroups {
		for _, action := range actions {
			d, ok := DescribeAgentAction(action)
			require.True(t, ok, "action 应已登记: %s", action)
			assert.Equal(t, capability, d.V2Capability, "action %s 能力不符", action)
			assert.Equal(t, AgentResourceInstance, d.ResourceType, "action %s 资源类型应为 instance", action)
			assert.NotEqual(t, AgentOperationRead, d.Operation, "action %s 不应为只读", action)
			assert.False(t, d.V1Allowed, "action %s 不得对 V1 Token 开放", action)
			assert.Empty(t, d.V1WriteAllow, "action %s 不应有 V1 写白名单", action)
			assert.False(t, d.HTTPInContract, "action %s 不进 HTTP 契约投影", action)
		}
	}
	for _, action := range []string{AgentActionFileDelete, AgentActionPluginDelete} {
		d, _ := DescribeAgentAction(action)
		assert.Equal(t, AgentOperationDestructive, d.Operation, "action %s 应为 destructive", action)
	}
}

func TestActionCatalog_HighRiskApprovalsAndMetadata(t *testing.T) {
	for _, action := range []string{
		AgentActionConfigWriteText, AgentActionConfigWriteFields, AgentActionConfigRollback,
		AgentActionFileRename, AgentActionFileChmod, AgentActionFileDelete, AgentActionFileRollback,
		AgentActionFileIssueTransferTicket, AgentActionPluginDeployFromAsset, AgentActionPluginToggle,
		AgentActionPluginDelete, AgentActionSecretReveal,
	} {
		d, ok := DescribeAgentAction(action)
		require.True(t, ok, "action 未登记: %s", action)
		assert.True(t, d.ProductionApprovalRequired, "action %s 生产模式必须审批", action)
		wantMode := "approval"
		if d.RequiresConfirm {
			wantMode = "confirm"
		}
		assert.Equal(t, wantMode, d.ApprovalMode, "action %s 审批模式与确认披露不符", action)
	}
	for action, field := range map[string]string{
		AgentActionFileDelete: "confirmPath", AgentActionFileRollback: "confirmPath",
		AgentActionConfigRollback: "confirmPath", AgentActionPluginDelete: "confirmName",
		AgentActionSecretReveal: "confirmSecretRef",
	} {
		d, _ := DescribeAgentAction(action)
		assert.True(t, d.RequiresConfirm, "action %s 需要精确确认", action)
		assert.Equal(t, field, d.ConfirmField, "action %s 确认字段不符", action)
	}
	for _, action := range []string{AgentActionSecretReveal, AgentActionSecretRevealConsume} {
		d, _ := DescribeAgentAction(action)
		assert.True(t, d.AgentSubjectOnly, "action %s 只能由 Agent Token 发起", action)
		assert.Equal(t, "credential", d.OutputClass, "action %s 输出必须按凭据保护", action)
	}
	for _, action := range []string{AgentActionSecretReveal, AgentActionFileIssueTransferTicket} {
		d, _ := DescribeAgentAction(action)
		assert.Equal(t, "credential", d.OutputClass, "action %s 输出必须按凭据保护", action)
	}
	for _, action := range []string{AgentActionConfigRead, AgentActionFileReadText, AgentActionFileDiff} {
		d, _ := DescribeAgentAction(action)
		assert.Equal(t, "sensitive", d.OutputClass, "action %s 输出应按敏感内容保护", action)
	}
}

func TestV1TokenDeniedAll(t *testing.T) {
	p := &AgentPrincipal{
		PolicyVersion:     AgentPolicyVersionV1,
		ScopedInstanceIDs: []uint{1},
		ScopedNodeIDs:     []uint{1},
		WriteAllowlist:    []string{AgentWriteInstanceLife, AgentWriteNodeMaintenance},
	}
	for _, action := range catalogAllActions() {
		_, err := CanDiscover(p, action)
		assert.ErrorIs(t, err, ErrAgentForbidden, "V1 Token 不得发现 %s", action)
		_, err = Authorize(p, action, AgentTrustedTarget{ResourceType: AgentResourceInstance, InstanceID: 1})
		assert.ErrorIs(t, err, ErrAgentForbidden, "V1 Token 不得调用 %s", action)
	}
}

func TestV2CapabilityMatrix(t *testing.T) {
	instanceRead := &AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{1}, Capabilities: []string{AgentCapabilityInstanceRead}}
	for _, action := range catalogAllActions() {
		_, err := CanDiscover(instanceRead, action)
		assert.ErrorIs(t, err, ErrAgentForbidden, "instance.read 不应隐式放行四域动作 %s", action)
	}
	for capability, actions := range catalogReadGroups {
		p := &AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{1}, Capabilities: []string{capability}}
		for _, action := range actions {
			_, err := CanDiscover(p, action)
			assert.NoError(t, err, "%s 应可发现 %s", capability, action)
		}
		for _, action := range catalogAllWriteActions() {
			_, err := CanDiscover(p, action)
			assert.ErrorIs(t, err, ErrAgentForbidden, "%s 不得发现写类 %s", capability, action)
		}
	}
	for capability, actions := range catalogWriteGroups {
		p := &AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{1}, TokenID: 1, Capabilities: []string{capability}}
		for _, action := range actions {
			_, err := CanDiscover(p, action)
			assert.NoError(t, err, "%s 应可发现 %s", capability, action)
		}
	}
}

func TestLegacyCapabilityAliasesAreExplicitCompatibilityOnly(t *testing.T) {
	// 旧能力名仍可驱动旧动作，但不能借此获得新细分能力或密钥域权限。
	fileRead := &AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{1}, Capabilities: []string{AgentCapabilityFileRead}}
	for _, action := range []string{AgentActionConfigRead, AgentActionConfigDiff, AgentActionPluginList} {
		_, err := CanDiscover(fileRead, action)
		assert.NoError(t, err, "file.read 兼容旧动作 %s", action)
	}
	for _, action := range []string{AgentActionSecretMetadataList, AgentActionPluginDeployFromAsset, AgentActionConfigWriteText} {
		_, err := CanDiscover(fileRead, action)
		assert.ErrorIs(t, err, ErrAgentForbidden, "file.read 不得扩权到 %s", action)
	}
	configure := &AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{1}, Capabilities: []string{AgentCapabilityInstanceConfigure}}
	_, err := CanDiscover(configure, AgentActionConfigWriteText)
	assert.NoError(t, err, "instance.configure 兼容旧配置写动作")
	_, err = CanDiscover(configure, AgentActionConfigRollback)
	assert.NoError(t, err, "旧配置能力保留既有回滚动作的显式兼容")
	_, err = CanDiscover(configure, AgentActionConfigDiscover)
	assert.ErrorIs(t, err, ErrAgentForbidden, "旧配置能力不得扩权到配置读取")
	content := &AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{1}, Capabilities: []string{AgentCapabilityInstanceContent}}
	for _, action := range []string{AgentActionFileWriteText, AgentActionFileDelete, AgentActionPluginDelete} {
		_, err := CanDiscover(content, action)
		assert.NoError(t, err, "instance.content 兼容旧内容动作 %s", action)
	}
	_, err = CanDiscover(content, AgentActionSecretReveal)
	assert.ErrorIs(t, err, ErrAgentForbidden, "旧内容能力不得扩权到密钥揭示")
}

func TestSecretActionsRequireAgentTokenAndRevokeCapabilities(t *testing.T) {
	userPrincipal := &AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{1}, TokenID: 0, Capabilities: []string{AgentCapabilitySecretReveal}}
	for _, action := range []string{AgentActionSecretReveal, AgentActionSecretRevealConsume} {
		_, err := CanDiscover(userPrincipal, action)
		assert.ErrorIs(t, err, ErrAgentForbidden, "非 Agent Token 不得发现 %s", action)
		_, err = Authorize(userPrincipal, action, AgentTrustedTarget{ResourceType: AgentResourceInstance, InstanceID: 1})
		assert.ErrorIs(t, err, ErrAgentForbidden, "非 Agent Token 不得调用 %s", action)
	}
	tokenPrincipal := &AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{1}, TokenID: 9, Capabilities: []string{AgentCapabilitySecretReveal}}
	_, err := Authorize(tokenPrincipal, AgentActionSecretReveal, AgentTrustedTarget{ResourceType: AgentResourceInstance, InstanceID: 1})
	assert.NoError(t, err)
}

func TestSecretCapabilitiesAreIssuable(t *testing.T) {
	for _, capability := range []string{AgentCapabilitySecretMetadata, AgentCapabilitySecretReveal} {
		assert.True(t, IsAgentKnownCapability(capability), "FR-612 新能力必须可签发: %s", capability)
	}
	assert.NoError(t, ValidateAgentCapabilities([]string{AgentCapabilitySecretMetadata, AgentCapabilitySecretReveal}))
}

func TestScopeOutsideDenied(t *testing.T) {
	p := &AgentPrincipal{
		PolicyVersion:     AgentPolicyVersionV2,
		ScopedInstanceIDs: []uint{1},
		Capabilities: []string{
			AgentCapabilityInstanceRead, AgentCapabilityFileRead, AgentCapabilityConfigRead, AgentCapabilityPluginRead,
			AgentCapabilitySecretMetadata, AgentCapabilitySecretReveal, AgentCapabilityPluginWrite, AgentCapabilityFileWrite,
			AgentCapabilityFileDestructive, AgentCapabilityConfigRollback, AgentCapabilityPluginDestructive,
		},
	}
	for _, action := range catalogAllActions() {
		_, err := Authorize(p, action, AgentTrustedTarget{ResourceType: AgentResourceInstance, InstanceID: 99})
		assert.ErrorIs(t, err, ErrAgentForbidden, "scope 外应拒绝 %s", action)
	}
}

func TestTransferConsumeNotDiscoverable(t *testing.T) {
	// 消费只是流水标签，不得成为可授权/可发现的 action。
	_, ok := DescribeAgentAction(AgentActionFileTransferConsume)
	assert.False(t, ok, "agent.file_transfer_consume 不得进 action 目录")
}
