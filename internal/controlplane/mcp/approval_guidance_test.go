package mcp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestApprovalGuidanceMatchesAvailableTools(t *testing.T) {
	r := newConfirmationRig(t)
	r.p.Capabilities = append(r.p.Capabilities, service.AgentCapabilityInstanceRead)
	args := map[string]any{"id": 11, "confirmInstanceName": "Room"}
	result := CallTool(t.Context(), r.deps, r.p, "instance_kill", args)
	require.False(t, result.IsError, firstText(result))
	var receipt struct {
		Status, RequestID, Message, ExpiresAt string
		TicketID                              uint
		Executed                              *bool
		CanWithdraw                           bool
		Policy                                struct {
			Scope, Mode, Tool, Reason string
			DevMode                   *bool
		}
		NextSteps map[string]map[string]any
	}
	require.NoError(t, json.Unmarshal([]byte(firstText(result)), &receipt))
	require.Equal(t, "awaiting_approval", receipt.Status)
	require.Contains(t, receipt.Message, "申请已提交，操作尚未执行")
	require.Contains(t, receipt.Message, "请勿重复提交")
	require.NotEmpty(t, receipt.RequestID)
	require.NotZero(t, receipt.TicketID)
	require.NotEmpty(t, receipt.ExpiresAt)
	require.NotNil(t, receipt.Executed)
	require.False(t, *receipt.Executed)
	require.Equal(t, "jianmanager.mcp", receipt.Policy.Scope)
	require.Equal(t, "manual", receipt.Policy.Mode)
	require.Equal(t, "instance_kill", receipt.Policy.Tool)
	require.NotNil(t, receipt.Policy.DevMode)
	require.False(t, *receipt.Policy.DevMode)
	require.Equal(t, service.ApprovalDecisionFor("instance_kill"), receipt.Policy.Reason)
	require.True(t, receipt.CanWithdraw)
	for _, tool := range []string{"approval_get", "approval_list", "approval_withdraw"} {
		require.Contains(t, receipt.NextSteps, tool)
		require.Contains(t, receipt.Message, tool)
		if tool != "approval_list" {
			require.Equal(t, float64(receipt.TicketID), receipt.NextSteps[tool]["id"])
		}
		res := CallTool(t.Context(), r.deps, r.p, tool, receipt.NextSteps[tool])
		require.False(t, res.IsError, firstText(res))
		require.Contains(t, firstText(res), receipt.RequestID)
		if tool == "approval_withdraw" {
			require.Contains(t, firstText(res), "withdrawn")
		}
	}
	r.checkCalls(t)
}

func TestApprovalGuidanceDoesNotPromiseInaccessibleTools(t *testing.T) {
	r := newConfirmationRig(t)
	args := map[string]any{"id": 11, "confirmInstanceName": "Room"}
	result := CallTool(t.Context(), r.deps, r.p, "instance_kill", args)
	require.False(t, result.IsError, firstText(result))
	require.Contains(t, firstText(result), "awaiting_approval")
	require.Contains(t, firstText(result), `"canWithdraw":false`)
	for _, tool := range []string{"approval_get", "approval_list", "approval_withdraw"} {
		require.NotContains(t, firstText(result), tool)
		denied := CallTool(t.Context(), r.deps, r.p, tool, map[string]any{"id": 1})
		require.True(t, denied.IsError)
		require.NotContains(t, firstText(denied), "requestId")
	}
	r.p.Capabilities = nil
	denied := CallTool(t.Context(), r.deps, r.p, "instance_kill", args)
	require.True(t, denied.IsError)
	require.NotContains(t, firstText(denied), "ticketId")
	r.checkCalls(t)
}

func TestApprovalGuidanceDirectKeepsToolResult(t *testing.T) {
	r := newConfirmationRig(t)
	r.deps.DevMode = true
	res := CallTool(t.Context(), r.deps, r.p, "instance_kill", map[string]any{"id": 11, "confirmInstanceName": "Room"})
	require.False(t, res.IsError, firstText(res))
	require.NotContains(t, firstText(res), "awaiting_approval")
	raw, err := json.Marshal(res)
	require.NoError(t, err)
	var envelope struct {
		Meta map[string]map[string]any `json:"_meta"`
	}
	require.NoError(t, json.Unmarshal(raw, &envelope))
	policy := envelope.Meta["jianmanager/approval"]
	require.Equal(t, "direct", policy["mode"])
	require.Equal(t, true, policy["devMode"])
	require.Equal(t, "server.dev_mode", policy["reason"])
	require.Equal(t, "jianmanager.mcp", policy["scope"])
	r.checkNoTicket(t)
	r.checkCalls(t, "kill:room")
}

func TestApprovalGuidanceWithdrawRefreshesDecision(t *testing.T) {
	deps, ticket := approvalTestDeps(t)
	_, err := deps.Approval.Decide(t.Context(), service.DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 2, Approve: true})
	require.NoError(t, err)
	args := map[string]any{"id": float64(ticket.ID)}
	res := CallTool(t.Context(), deps, tokenPrincipal(9), "approval_withdraw", args)
	require.True(t, res.IsError)
	require.Contains(t, firstText(res), "不可撤回")
	require.Contains(t, firstText(res), `"status":"executing"`)
	require.NotContains(t, firstText(res), "payload")
	other := CallTool(t.Context(), deps, tokenPrincipal(8), "approval_withdraw", args)
	require.True(t, other.IsError)
	require.NotContains(t, firstText(other), "executing")
	require.NotContains(t, firstText(other), ticket.UUID)
}

func TestApprovalGuidanceConcurrentWithdrawAndApprove(t *testing.T) {
	db := newStatelessTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ApprovalTicket{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	deps := ToolDeps{Approval: service.NewApprovalService(db)}
	for i := range 8 {
		ticket, _, err := deps.Approval.SubmitApproval(service.SubmitApprovalParams{
			ApplicantUserID: 1, ApplicantKind: model.ApprovalApplicantAgent, TokenID: "9",
			Action: "instance_stop", Payload: map[string]any{"id": i + 1}, Reason: "并发决策",
		})
		require.NoError(t, err)
		start := make(chan struct{})
		withdrawn := make(chan ToolResult, 1)
		go func() {
			<-start
			withdrawn <- CallTool(t.Context(), deps, tokenPrincipal(9), "approval_withdraw", map[string]any{"id": float64(ticket.ID)})
		}()
		close(start)
		_, decisionErr := deps.Approval.Decide(t.Context(), service.DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 2, Approve: true})
		res := <-withdrawn
		latest, err := deps.Approval.GetApproval(ticket.ID, nil)
		require.NoError(t, err)
		if decisionErr == nil {
			require.True(t, res.IsError)
			require.Equal(t, model.ApprovalStatusExecuting, latest.Status)
		} else {
			require.ErrorIs(t, decisionErr, service.ErrApprovalNotPending)
			require.False(t, res.IsError, firstText(res))
			require.Equal(t, model.ApprovalStatusWithdrawn, latest.Status)
		}
		require.Contains(t, firstText(res), latest.Status)
	}
}

func TestApprovalGuidanceRequiresTokenEvenWithReadCapability(t *testing.T) {
	p := tokenPrincipal(0)
	p.ActAsUserID = 1
	res := awaitingApproval(p, "instance_stop", "维护", service.ApprovalInterceptResult{TicketID: 7})
	require.Contains(t, firstText(res), `"nextSteps":{}`)
	require.Contains(t, firstText(res), `"canWithdraw":false`)
	require.NotContains(t, firstText(res), "approval_get")
	require.NotContains(t, firstText(res), "approval_withdraw")
}

func TestApprovalGuidanceExecutionOutcomeIsNotTheWithdrawalResult(t *testing.T) {
	for _, tc := range []struct{ status, summary string }{
		{model.ApprovalStatusSucceeded, "执行成功"}, {model.ApprovalStatusFailed, "执行失败"},
		{model.ApprovalStatusRejected, "已驳回"}, {model.ApprovalStatusExpired, "已过期"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			db := newStatelessTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.ApprovalTicket{}))
			ticket := &model.ApprovalTicket{ApplicantKind: model.ApprovalApplicantAgent, TokenID: "9", Status: tc.status, Action: "instance_stop", FailureReason: "private-detail"}
			require.NoError(t, db.Create(ticket).Error)
			deps := ToolDeps{Approval: service.NewApprovalService(db)}
			args := map[string]any{"id": float64(ticket.ID)}
			get := CallTool(t.Context(), deps, tokenPrincipal(9), "approval_get", args)
			require.False(t, get.IsError)
			require.Contains(t, firstText(get), tc.summary)
			withdraw := CallTool(t.Context(), deps, tokenPrincipal(9), "approval_withdraw", args)
			require.True(t, withdraw.IsError)
			require.Contains(t, firstText(withdraw), tc.summary)
			require.Contains(t, firstText(withdraw), "不可撤回")
			require.NotContains(t, firstText(withdraw), "private-detail")
		})
	}
}
