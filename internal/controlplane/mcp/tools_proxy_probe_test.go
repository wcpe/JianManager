package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestProxyProbeToolPolicy(t *testing.T) {
	deps, p, id := setupContentToolsDeps(t)
	p.Capabilities = []string{service.AgentCapabilityPluginRead}
	tools := func() map[string]bool {
		seen := map[string]bool{}
		for _, td := range ToolsForPrincipal(p) {
			seen[td.Name] = true
		}
		return seen
	}
	require.True(t, tools()["probe_proxy_status"])
	require.False(t, tools()["probe_proxy_enroll"])
	require.True(t, leaseGuarded("probe_proxy_enroll"))
	require.False(t, leaseGuarded("probe_proxy_status"))
	p.Capabilities = append(p.Capabilities, service.AgentCapabilityPluginWrite)
	require.True(t, tools()["probe_proxy_enroll"])
	params := map[string]any{"id": float64(id), "platform": "velocity", "mode": "attach", "expectedRevision": strings.Repeat("a", 64), "confirmInstanceName": "other"}
	a := service.ApprovalAdapterDeps{Agent: deps.Agent}
	_, err := a.CheckApprovalConfirmation(p, service.AgentActionProxyProbeEnroll, params)
	require.Error(t, err)
	params["confirmInstanceName"] = "i"
	c, err := a.CheckApprovalConfirmation(p, service.AgentActionProxyProbeEnroll, params)
	require.NoError(t, err)
	require.Equal(t, "instance", c.TargetType)
	result := CallTool(context.Background(), deps, p, "probe_proxy_enroll", params)
	b, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(b), "credential")
	require.Contains(t, string(b), "approval")
	p.ScopedInstanceIDs = []uint{id + 5}
	_, err = a.CheckApprovalConfirmation(p, service.AgentActionProxyProbeEnroll, params)
	require.ErrorIs(t, err, service.ErrAgentForbidden)
}
