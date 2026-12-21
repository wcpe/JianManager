package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestDiagnosticsToolsRegisteredWithBoundedSchemas(t *testing.T) {
	want := map[string]bool{
		"node_health_list":         false,
		"instance_health_list":     false,
		"instance_problem_summary": false,
	}
	for _, def := range RegisteredTools() {
		if _, ok := want[def.Name]; ok {
			want[def.Name] = true
			require.NotNil(t, def.InputSchema)
			require.NotEmpty(t, def.Description)
		}
	}
	for name, found := range want {
		require.True(t, found, "工具未注册: %s", name)
	}
}

func TestDiagnosticsToolsCapabilityAndV1Visibility(t *testing.T) {
	v2Node := &service.AgentPrincipal{
		PolicyVersion: service.AgentPolicyVersionV2,
		ScopedNodeIDs: []uint{1},
		Capabilities:  []string{service.AgentCapabilityObservabilityRead},
	}
	v2Instance := &service.AgentPrincipal{
		PolicyVersion:     service.AgentPolicyVersionV2,
		ScopedInstanceIDs: []uint{1},
		Capabilities:      []string{service.AgentCapabilityObservabilityRead},
	}
	v1 := &service.AgentPrincipal{
		PolicyVersion:     service.AgentPolicyVersionV1,
		ScopedNodeIDs:     []uint{1},
		ScopedInstanceIDs: []uint{1},
		WriteAllowlist:    []string{service.AgentWriteInstanceLife},
	}

	nodeNames := toolNameSet(ToolsForPrincipal(v2Node))
	require.True(t, nodeNames["node_health_list"])
	require.True(t, nodeNames["instance_health_list"])
	require.True(t, nodeNames["instance_problem_summary"])

	instanceNames := toolNameSet(ToolsForPrincipal(v2Instance))
	require.False(t, instanceNames["node_health_list"])
	require.True(t, instanceNames["instance_health_list"])
	require.True(t, instanceNames["instance_problem_summary"])

	v1Names := toolNameSet(ToolsForPrincipal(v1))
	require.False(t, v1Names["node_health_list"])
	require.False(t, v1Names["instance_health_list"])
	require.False(t, v1Names["instance_problem_summary"])
}

func TestDiagnosticsRequestParsingRejectsUnboundedOrInvalidInput(t *testing.T) {
	_, err := parseNodeHealthRequest(map[string]any{"limit": float64(101)})
	require.Error(t, err)
	_, err = parseNodeHealthRequest(map[string]any{"nodeIds": []any{float64(1), float64(1)}})
	require.Error(t, err)
	_, err = parseInstanceHealthRequest(map[string]any{"status": "bogus"})
	require.Error(t, err)
	_, err = parseProblemSummaryRequest(map[string]any{"instanceId": float64(1), "window": "30d"})
	require.Error(t, err)
	_, err = parseProblemSummaryRequest(map[string]any{"instanceId": float64(1), "taskLimit": float64(21)})
	require.Error(t, err)
}

func TestDiagnosticsToolReturnsFixedUnavailableError(t *testing.T) {
	p := &service.AgentPrincipal{
		PolicyVersion:     service.AgentPolicyVersionV2,
		ScopedInstanceIDs: []uint{1},
		Capabilities:      []string{service.AgentCapabilityObservabilityRead},
	}
	res := CallTool(context.Background(), ToolDeps{}, p, "instance_health_list", map[string]any{})
	require.True(t, res.IsError)
	require.Equal(t, "排查服务不可用", res.Content[0].Text)
}
