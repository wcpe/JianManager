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
	for _, name := range []string{"test_lease_status", "test_lease_acquire", "test_lease_recover", "test_lease_renew", "test_lease_release"} {
		require.True(t, names[name], name)
	}
	p.TokenID = 0
	for _, def := range ToolsForPrincipal(p) {
		require.False(t, strings.HasPrefix(def.Name, "test_lease_"))
	}
}

// 丢失原会话后，公开编号和相同的 Agent 身份只能用于查询，不能证明任务归属。
func TestTestLeaseMCPLostSession(t *testing.T) {
	_, deps, p := newTestLeaseTools(t)
	call := func(op string) string {
		return CallTool(context.Background(), deps, p, "test_lease_"+op, map[string]any{"id": 1}).Content[0].Text
	}
	require.Contains(t, call("acquire"), "leaseKey")
	status := call("status")
	require.Contains(t, status, `"occupied":true`)
	require.Contains(t, status, `"inFlight":false`)
	require.NotContains(t, status, "leaseKey")
	require.Contains(t, call("acquire"), "TEST_LEASE_BUSY")
	require.Contains(t, status, "remainingSeconds")
	require.Contains(t, status, "/api/v1/gitops/test-leases/")
}

func TestTestLeaseMCPRecoverAfterDisconnect(t *testing.T) {
	db, deps, p := newTestLeaseTools(t)
	proof := strings.Repeat("a3", 32)
	call := func(op, header string, args map[string]any) ToolResult {
		t.Helper()
		// 每次用独立的无状态处理器，模拟中断后的新客户端。
		h := NewHandler(NewSSEConnRegistry(), deps, service.NewAgentCallLogService(db))
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "test_lease_" + op, "arguments": args}})
		require.NoError(t, err)
		c, w := newMCPContext("POST", "/api/v1/mcp", string(body), "", p)
		c.Request.Header.Set(service.TestLeaseRecoveryHeader, header)
		h.HandleStreamablePOST(c)
		require.Equal(t, 200, w.Code)
		require.NotContains(t, w.Body.String(), proof)
		if op == "recover" || op == "acquire" {
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		}
		var rpc struct{ Result ToolResult }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rpc))
		require.Len(t, rpc.Result.Content, 1)
		return rpc.Result
	}
	read := func(result ToolResult) service.TestLeaseView {
		t.Helper()
		require.False(t, result.IsError, result.Content[0].Text)
		var v service.TestLeaseView
		require.NoError(t, json.Unmarshal([]byte(result.Content[0].Text), &v))
		return v
	}
	args := map[string]any{"id": 1}
	old := read(call("acquire", proof, args))
	status := read(call("status", "", args))
	require.Empty(t, status.Key)
	require.Equal(t, old.LeaseID, status.LeaseID)
	recoverArgs := map[string]any{"id": 1, "leaseId": status.LeaseID}
	for _, key := range []string{"", strings.Repeat("47", 32), old.Key} {
		require.Equal(t, "TEST_LEASE_EXPIRED_OR_INVALID", call("recover", key, recoverArgs).Content[0].Text)
	}
	require.True(t, call("recover", "", map[string]any{"id": 1, "leaseId": status.LeaseID, "recoveryKey": proof}).IsError)
	next := read(call("recover", proof, recoverArgs))
	require.Len(t, next.Key, 64)
	require.NotEqual(t, old.Key, next.Key)
	require.NotEqual(t, old.LeaseID, next.LeaseID)
	require.True(t, old.ExpiresAt.Equal(*next.ExpiresAt))
	require.True(t, call("recover", proof, recoverArgs).IsError)
	require.True(t, call("recover", proof, map[string]any{"id": 1, "leaseId": next.LeaseID}).IsError)
	require.True(t, call("renew", "", map[string]any{"id": 1, "leaseKey": old.Key}).IsError)
	require.False(t, call("release", "", map[string]any{"id": 1, "leaseKey": next.Key}).IsError)
	var logs []model.AgentCallLog
	require.NoError(t, db.Find(&logs).Error)
	require.NotEmpty(t, logs)
	var events []model.TestLeaseEvent
	require.NoError(t, db.Find(&events).Error)
	var actions []string
	for _, event := range events {
		actions = append(actions, event.Action)
	}
	require.Contains(t, actions, "recover_denied")
	require.Contains(t, actions, "recover")
	b, err := json.Marshal([]any{logs, events})
	require.NoError(t, err)
	for _, secret := range []string{old.Key, next.Key, proof} {
		require.NotContains(t, string(b), secret)
	}
}
