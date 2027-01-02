package mcp

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestNodeMcbotToolsUseNodeScope(t *testing.T) {
	require.Contains(t, ToolNames(), "node_mcbot_check")
	require.Contains(t, ToolNames(), "node_mcbot_update")
	deps := ToolDeps{Agent: &service.AgentTokenService{}}
	p := &service.AgentPrincipal{PolicyVersion: service.AgentPolicyVersionV2, ScopedNodeIDs: []uint{5}, Capabilities: []string{service.AgentCapabilityNodeOperate}}
	for _, action := range []string{service.AgentActionNodeMcbotCheck, service.AgentActionNodeMcbotUpdate} {
		args := map[string]any{"id": float64(4), "version": "v1.0.1", "sha256": strings.Repeat("1", 64)}
		denied := execNodeMcbot(t.Context(), deps, p, action, args)
		require.True(t, denied.IsError)
		require.NotContains(t, denied.Content[0].Text, "节点服务不可用")
		args["id"] = float64(5)
		allowed := execNodeMcbot(t.Context(), deps, p, action, args)
		require.Contains(t, allowed.Content[0].Text, "节点服务不可用")
		limited := *p
		limited.Capabilities = []string{service.AgentCapabilityNodeRead}
		blocked := execNodeMcbot(t.Context(), deps, &limited, action, args)
		require.True(t, blocked.IsError)
		require.NotContains(t, blocked.Content[0].Text, "节点服务不可用")
	}
}

func TestMcbotImportRequiresOptInAndDedicatedGrant(t *testing.T) {
	const name = "node_mcbot_upload"
	const action = service.AgentActionNodeMcbotUpload
	p := &service.AgentPrincipal{TokenID: 1, PolicyVersion: service.AgentPolicyVersionV2, ScopedNodeIDs: []uint{2}, Capabilities: []string{service.AgentCapabilityMcbotInstall}}
	svc := service.NewNodeService(nil)
	deps := ToolDeps{Node: svc, Agent: &service.AgentTokenService{}}
	require.False(t, principalToolAllowed(deps, p, action, nil, true))
	svc.SetMcbotImportDir(t.TempDir())
	require.True(t, principalToolAllowed(deps, p, action, nil, true))
	_, discoveryErr := service.CanDiscover(p, action)
	require.NoError(t, discoveryErr)
	plain := *p
	plain.Capabilities = []string{service.AgentCapabilityNodeOperate}
	_, discoveryErr = service.CanDiscover(&plain, action)
	require.Error(t, discoveryErr)
	_, err := deps.Agent.AuthorizeNodeAction(&plain, action, 2)
	require.Error(t, err)
	_, err = deps.Agent.AuthorizeNodeAction(p, action, 3)
	require.Error(t, err)
	_, err = deps.Agent.AuthorizeNodeAction(p, action, 2)
	require.NoError(t, err)
	args := map[string]any{"id": float64(2), "version": "v1.0.2", "sha256": strings.Repeat("a", 64), "path": "unexpected"}
	require.True(t, CallTool(t.Context(), deps, p, name, args).IsError)
	p.TokenID = 0
	require.False(t, principalToolAllowed(deps, p, action, nil, true))
}
