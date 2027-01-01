package mcp

import (
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"testing"
)

// Discovery and execution must use the same registered operation.
func TestPolicyInventoryCoversEveryTransportTool(t *testing.T) {
	rows := PolicyCatalog(nil, true)
	require.Len(t, rows, len(RegisteredTools()))
	seen := map[string]bool{}
	for _, row := range rows {
		require.False(t, seen[row.Name], row.Name)
		seen[row.Name] = true
		a, ok := toolActionByName(row.Name)
		require.True(t, ok, row.Name)
		d, ok := service.DescribeAgentAction(a)
		require.True(t, ok, row.Name)
		require.NotEmpty(t, row.Operation, row.Name)
		require.Equal(t, d.Operation, row.Operation)
		require.NotEmpty(t, row.Approval, row.Name)
		if row.Name == "approval_withdraw" || row.Name == "maintenance_propose" {
			require.False(t, d.IsReadOnly())
		}
	}
}

func TestDelegatedOperationsRequireLeaseAndHumanBoundary(t *testing.T) {
	require.True(t, leaseGuarded("operations_advance"))
	for _, v := range []string{"operations_approve", "operations_detach", "operations_open", "operations_delete", "private_access_policy"} {
		_, ok := toolActionByName(v)
		require.False(t, ok)
	}
	d, ok := service.DescribeAgentAction(service.AgentActionOpsAdvance)
	require.True(t, ok)
	require.False(t, d.IsReadOnly())
	require.Equal(t, "critical", d.RiskLevel)
	require.True(t, d.RequiresConfirm)
	require.Equal(t, "confirmation", d.ConfirmField)
	require.Equal(t, "confirm", d.ApprovalMode)
}
