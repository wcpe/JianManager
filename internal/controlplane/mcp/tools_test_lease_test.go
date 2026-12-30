package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func newTestLeaseTools(t *testing.T) (*gorm.DB, ToolDeps, *service.AgentPrincipal) {
	t.Helper()
	db := newStatelessTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Instance{}, &model.ApprovalTicket{}, &model.ApprovalReceipt{}, &model.TestLeaseNamespace{}, &model.TestZoneLease{}, &model.TestLeaseEvent{}))
	for i, zone := range []string{"a", "a", "b"} {
		require.NoError(t, db.Create(&model.Instance{ID: uint(i + 1), UUID: uuid.NewString(), Name: "fixture", NodeID: 1, Tags: `["environment:dev","namespace:dev","zone:` + zone + `"]`}).Error)
	}
	deps := ToolDeps{DevMode: true, TestLeases: service.NewTestLeaseService(db), Agent: service.NewAgentTokenService(db), Instance: service.NewInstanceService(db, service.NewGroupService(db), nil), Approval: service.NewApprovalService(db)}
	tok, _, err := deps.Agent.Issue(service.IssueAgentTokenRequest{Name: "example", CreatedBy: 1, PolicyVersion: service.AgentPolicyVersionV2, ScopedNodeIDs: []uint{1},
		CapabilitiesProvided: true, Capabilities: []string{service.AgentCapabilityInstanceRead, service.AgentCapabilityInstanceWrite, service.AgentCapabilityInstanceLife, service.AgentCapabilityConfigWrite, service.AgentCapabilityInstanceContent, service.AgentCapabilityObservabilityRead}})
	require.NoError(t, err)
	p, err := deps.Agent.PrincipalByID(tok.ID)
	require.NoError(t, err)
	return db, deps, p
}

func TestTestLeaseMCPEnforcesWholeBatchAndConfig(t *testing.T) {
	_, deps, p := newTestLeaseTools(t)
	call := func(name string, args map[string]any) ToolResult {
		return CallTool(context.Background(), deps, p, name, args)
	}
	for _, test := range []struct {
		name string
		args map[string]any
	}{
		{"instance_restart", map[string]any{"id": 1}},
		{"config_write_fields", map[string]any{"id": 1}},
		{"file_issue_transfer_ticket", map[string]any{"id": 2, "direction": "upload"}},
		{"instance_batch", map[string]any{"ids": []any{1, 2}, "op": "stop"}},
		{"probe_diagnose", map[string]any{"id": 1, "tool": "server_command"}},
	} {
		require.Contains(t, call(test.name, test.args).Content[0].Text, "TEST_LEASE_REQUIRED", test.name)
	}
	require.NotContains(t, call("probe_diagnose", map[string]any{"id": 1, "tool": "server_status"}).Content[0].Text, "TEST_LEASE")
	result := call("test_lease_acquire", map[string]any{"id": 1, "ttlSeconds": 120})
	require.False(t, result.IsError)
	var owner service.TestLeaseView
	require.NoError(t, json.Unmarshal([]byte(result.Content[0].Text), &owner))
	require.Len(t, owner.Key, 64)
	require.Contains(t, call("test_lease_acquire", map[string]any{"id": 2}).Content[0].Text, "TEST_LEASE_BUSY")
	require.NotContains(t, call("test_lease_status", map[string]any{"id": 2}).Content[0].Text, owner.Key)
	require.Contains(t, call("instance_batch", map[string]any{"id": 1, "ids": []any{1, 3}, "op": "restart", "leaseKey": owner.Key}).Content[0].Text, "TEST_LEASE_SCOPE_CONFLICT")
	require.Contains(t, call("instance_batch", map[string]any{"ids": []any{1, 1}, "op": "restart", "leaseKey": owner.Key}).Content[0].Text, "TEST_LEASE_INVALID_INPUT")
	require.Contains(t, call("instance_update_tags", map[string]any{"id": 1, "tags": []any{}, "leaseKey": owner.Key}).Content[0].Text, "TEST_LEASE_SCOPE_CONFLICT")
	require.Contains(t, call("instance_restart", map[string]any{"id": 1, service.TestLeaseReference: owner.LeaseID}).Content[0].Text, "TEST_LEASE_INVALID_INPUT")
	for _, op := range []string{"renew", "release"} {
		res := call("test_lease_"+op, map[string]any{"id": 1, "leaseKey": owner.Key})
		require.False(t, res.IsError)
		require.NotContains(t, res.Content[0].Text, owner.Key)
	}
}

func TestTestLeaseMCPApprovalRechecksAtExecution(t *testing.T) {
	for _, handoff := range []bool{true, false} {
		name := "active"
		if handoff {
			name = "handoff"
		}
		t.Run(name, func(t *testing.T) {
			db, deps, p := newTestLeaseTools(t)
			deps.DevMode = false
			ctx := context.Background()
			owner, err := deps.TestLeases.Manage(ctx, p, "acquire", service.TestLeaseInput{ID: 1})
			require.NoError(t, err)
			result := CallTool(ctx, deps, p, "instance_stop", map[string]any{"id": 1, "leaseKey": owner.Key})
			require.False(t, result.IsError)
			require.Contains(t, result.Content[0].Text, "awaiting_approval")
			var ticket model.ApprovalTicket
			require.NoError(t, db.First(&ticket).Error)
			require.NotContains(t, ticket.PayloadFrozen, owner.Key)
			require.Contains(t, ticket.PayloadFrozen, owner.LeaseID)
			if handoff {
				require.NoError(t, deps.TestLeases.Revoke(ctx, 2, "dev", owner.LeaseID))
				_, err = deps.TestLeases.Manage(ctx, p, "acquire", service.TestLeaseInput{ID: 1})
				require.NoError(t, err)
			}
			_, err = deps.Approval.Decide(ctx, service.DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 2, Approve: true})
			require.NoError(t, err)
			executor := service.NewApprovalExecutor(db, deps.Approval, nil)
			executor.SetTestLeases(deps.TestLeases)
			called := false
			executor.RegisterAdapter(ticket.Action, func(_ context.Context, _ *model.ApprovalTicket, payload map[string]any) error {
				require.NotContains(t, payload, service.TestLeaseReference)
				require.NotContains(t, payload, "leaseKey")
				called = true
				return nil
			})
			err = executor.Execute(ctx, ticket.ID)
			if handoff {
				require.ErrorIs(t, err, service.ErrTestLeaseLost)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, !handoff, called)
		})
	}
}

func TestTestLeaseMCPDiscoveryAndSchema(t *testing.T) {
	_, _, p := newTestLeaseTools(t)
	names := map[string]bool{}
	for _, def := range ToolsForPrincipal(p) {
		names[def.Name] = true
		if leaseGuarded(def.Name) {
			require.Contains(t, def.InputSchema["properties"], "leaseKey", def.Name)
		}
	}
	for _, name := range []string{"test_lease_status", "test_lease_acquire", "test_lease_renew", "test_lease_release"} {
		require.True(t, names[name], name)
	}
	p.TokenID = 0
	for _, def := range ToolsForPrincipal(p) {
		require.False(t, strings.HasPrefix(def.Name, "test_lease_"))
	}
}
