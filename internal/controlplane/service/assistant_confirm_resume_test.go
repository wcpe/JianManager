package service

/*
 * 确认决定之后 run 必须离开 waiting_confirmation（P0 回归）。
 *
 * 【为什么这组用例是必需的】
 * 修复前：用户点过批准/拒绝之后，run 永久停在 waiting_confirmation。
 * 而这个状态在 `AssistantRunActiveStatuses()` 里，占着 `ux_assistant_runs_active`
 * 部分唯一索引——后果是同一会话再发消息永远 409 CONVERSATION_BUSY，
 * 只能重启 CP 才能恢复。当时**零测试覆盖**，所以门禁全绿也发现不了。
 *
 * 这里不启动真实 executor（那要模型上游），而是直接断言「状态推进」与
 * 「工具消息写入」这两件确定性事实：它们才是解开会话锁的关键。
 */

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/ai"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
)

// seedWaitingRun 造一个停在确认态的会话 + run。
func seedWaitingRun(t *testing.T, svc *AssistantChatService) (*model.AssistantConversation, *model.AssistantRun) {
	t.Helper()
	conv := &model.AssistantConversation{OwnerUserID: 1, Title: "t"}
	require.NoError(t, svc.db.Create(conv).Error)
	run := &model.AssistantRun{
		OwnerUserID:    1,
		ConversationID: conv.ID,
		Status:         model.AssistantRunStatusWaitingConfirmation,
		RequestDigest:  strPtr("d"),
	}
	require.NoError(t, svc.db.Create(run).Error)
	require.NoError(t, svc.db.Model(conv).Update("active_run_id", run.ID).Error)
	return conv, run
}

// TestSweepStaleConfirmations_UnlocksConversation 过期票据被收口后，会话不再被占。
//
// 这是「用户关页面不处理确认」这条最常见的真实路径。
func TestSweepStaleConfirmations_UnlocksConversation(t *testing.T) {
	db := newConfirmTestDB(t)
	svc := NewAssistantChatService(db, nil)

	conv, run := seedWaitingRun(t, svc)
	tk := seedPending(t, db, run.ID, "call-1")
	// 把它改成已过期。
	require.NoError(t, db.Model(tk).Update("expires_at", time.Now().Add(-time.Minute)).Error)

	expired, _, err := svc.SweepStaleConfirmations(time.Now())
	require.NoError(t, err)
	require.Equal(t, 1, expired, "应有一张票据被收口为过期")

	var got model.AssistantConfirmation
	require.NoError(t, db.First(&got, tk.ID).Error)
	require.Equal(t, model.AssistantConfirmStatusExpired, got.Status)

	// 关键：run 不再处于活跃态，会话能被重新使用。
	active, err := svc.findActiveRun(conv.ID)
	require.NoError(t, err)
	require.Nil(t, active, "过期收口后不得再有活跃 run 占着会话槽")
}

// TestSweepStaleConfirmations_Idempotent 重复巡检不重复写工具消息。
func TestSweepStaleConfirmations_Idempotent(t *testing.T) {
	db := newConfirmTestDB(t)
	svc := NewAssistantChatService(db, nil)

	_, run := seedWaitingRun(t, svc)
	tk := seedPending(t, db, run.ID, "call-1")
	require.NoError(t, db.Model(tk).Update("expires_at", time.Now().Add(-time.Minute)).Error)

	first, _, err := svc.SweepStaleConfirmations(time.Now())
	require.NoError(t, err)
	require.Equal(t, 1, first)

	second, _, err := svc.SweepStaleConfirmations(time.Now())
	require.NoError(t, err)
	require.Equal(t, 0, second, "已终态的票据不应被再次选中")

	var toolMsgs int64
	require.NoError(t, db.Model(&model.AssistantMessage{}).
		Where("run_id = ? AND tool_call_id = ?", run.ID, "call-1").Count(&toolMsgs).Error)
	require.Equal(t, int64(1), toolMsgs, "同一张票据只能补一条 tool 消息")
}

// TestSweepStaleConfirmations_SkipsFreshTickets 未过期的票据不应被收口。
func TestSweepStaleConfirmations_SkipsFreshTickets(t *testing.T) {
	db := newConfirmTestDB(t)
	svc := NewAssistantChatService(db, nil)

	_, run := seedWaitingRun(t, svc)
	tk := seedPending(t, db, run.ID, "call-1") // 默认 expires_at = now+1m

	expired, _, err := svc.SweepStaleConfirmations(time.Now())
	require.NoError(t, err)
	require.Equal(t, 0, expired)

	var got model.AssistantConfirmation
	require.NoError(t, db.First(&got, tk.ID).Error)
	require.Equal(t, model.AssistantConfirmStatusPending, got.Status, "未过期不得被收口")

	// run 也不应被动过（它还在等人做决定）。
	var r model.AssistantRun
	require.NoError(t, db.First(&r, run.ID).Error)
	require.Equal(t, model.AssistantRunStatusWaitingConfirmation, r.Status)
}

// TestRecordConfirmationToolMessage_BuildHistoryKeepsRound 补的 tool 消息能让整轮不被丢弃。
//
// 这条直接盯着 `buildHistory` 的配对规则：若写入的 ToolCallID / RunID 不对，
// 它会把这轮当「不成对」丢掉——模型下一轮就看不到这次调用的结果。
func TestRecordConfirmationToolMessage_BuildHistoryKeepsRound(t *testing.T) {
	db := newConfirmTestDB(t)
	svc := NewAssistantChatService(db, nil)
	conv, run := seedWaitingRun(t, svc)

	// 一轮完整的形状：user → assistant(带 tool_call) → tool(结果)。
	require.NoError(t, db.Create(&model.AssistantMessage{
		ConversationID: conv.ID, Role: model.AssistantMessageRoleUser, Content: "停实例 1", Turn: 1,
		State: model.AssistantMessageStateComplete,
	}).Error)
	runID := run.ID
	asMsg := &model.AssistantMessage{
		ConversationID: conv.ID, RunID: &runID, Role: model.AssistantMessageRoleAssistant,
		Content: "", Turn: 1, State: model.AssistantMessageStateComplete,
	}
	require.NoError(t, db.Create(asMsg).Error)
	callID := "call-1"
	sink := newAssistantEventSink(db, run, svc.limits)
	require.NoError(t, sink.append(model.AssistantEventTypeToolCall, map[string]any{
		"callId": callID, "name": "instance_stop", "argsJson": `{"id":1}`,
	}, &asMsg.ID, &callID))

	// 决策后补上 tool 消息。
	svc.recordConfirmationToolMessage(&model.AssistantConfirmation{
		RunID: run.ID, ConversationID: conv.ID, CallID: callID, ID: 1,
	}, "用户已确认，操作已执行成功。")

	history, err := svc.buildHistory(t.Context(), conv.ID, sink, svc.limits)
	require.NoError(t, err)

	// 期望 user + assistant(tool_calls) + tool 三条都在。
	require.Len(t, history, 3, "补了 tool 消息后整轮不应被丢弃: %+v", history)
	require.Equal(t, "tool", history[2].Role)
	require.Equal(t, callID, history[2].ToolCallID)
}

// TestDecideConfirmation_BuiltinPlatformApproval 本人同意只消费确认，是否执行由内置工具的实际回执决定。
func TestDecideConfirmation_BuiltinPlatformApproval(t *testing.T) {
	injectTestMCPCatalog(t)
	for _, tc := range []struct {
		name, result, wantSummary, wantText string
	}{
		{
			name:        "平台受理",
			result:      `{"status":"awaiting_approval","ticketId":73,"requestId":"RAW_PRIVATE","message":"RAW_PRIVATE 已执行成功","payload":{"secret":"RAW_PRIVATE"}}`,
			wantSummary: `{"status":"awaiting_approval","ticketId":73}`,
			wantText:    "用户已确认，待平台审批，尚未执行（审批票号：73）。请勿重复提交。",
		},
		{
			name:        "异常票号不能污染回灌或误报成功",
			result:      `{"status":"awaiting_approval","ticketId":"73 RAW_PRIVATE","message":"RAW_PRIVATE"}`,
			wantSummary: `{"status":"awaiting_approval"}`,
			wantText:    "用户已确认，待平台审批，尚未执行。请勿重复提交。",
		},
		{
			name:     "直执结果中提及审批不等于受理",
			result:   `{"status":"ok","data":{"status":"awaiting_approval","ticketId":73},"message":"RAW_PRIVATE"}`,
			wantText: "用户已确认，操作已执行成功。",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newChatHarness(t, harnessOpt{})
			require.NoError(t, h.db.AutoMigrate(
				&model.AssistantConfirmation{}, &model.AssistantReceipt{}, &model.AuditLog{}, &model.AssistantSetting{},
				&model.User{}, &model.UserRoleBinding{}, &model.RoleTemplate{}, &model.UserPermissionOverride{},
			))
			require.NoError(t, h.db.Create(&model.User{
				ID: 1, Username: "approver", Role: model.RolePlatformAdmin, Status: model.UserStatusActive,
			}).Error)
			conv, run := seedWaitingRun(t, h.svc)
			sink := newAssistantEventSink(h.db, run, h.svc.limits)
			ex := &runExecutor{
				svc: h.svc, owner: 1, run: run, sink: sink, turn: 1,
				toolExec: &assistantDelegatedExecutor{svc: h.svc, owner: 1, runID: run.ID, conversationID: conv.ID, sink: sink},
			}
			calls := 0
			prev := assistantToolExecutor()
			SetAssistantToolExecutor(func(_ context.Context, owner uint, name string, args map[string]any) (string, error) {
				calls++
				assert.Equal(t, uint(1), owner)
				assert.Equal(t, "node_maintenance_enter", name)
				assert.Equal(t, map[string]any{"id": float64(5)}, args)
				return tc.result, nil
			})
			t.Cleanup(func() { SetAssistantToolExecutor(prev) })

			toolCalls := []ai.ToolCall{{CallID: "request-maintenance", ToolName: assistantMetaToolCall,
				Args: `{"name":"node_maintenance_enter","arguments":{"id":5}}`}}
			anchor := ex.persistAssistantMessage("", toolCalls)
			_, status, _ := ex.executeToolCalls(t.Context(), toolCalls, anchor)
			require.Equal(t, model.AssistantRunStatusWaitingConfirmation, status)
			require.NotNil(t, ex.pendingConfirmation)
			id := ex.pendingConfirmation.ID
			_, err := h.svc.DecideConfirmation(t.Context(), 2, id, "approve")
			require.ErrorIs(t, err, ErrAssistantForbidden)
			require.Zero(t, calls)
			confirmed, err := h.svc.DecideConfirmation(t.Context(), 1, id, "approve")
			require.NoError(t, err)
			require.Equal(t, model.AssistantConfirmStatusConsumed, confirmed.Status)
			require.Equal(t, model.AssistantRunStatusCompleted, h.waitTerminal(t, run.ID).Status)
			_, err = h.svc.DecideConfirmation(t.Context(), 1, id, "approve")
			require.ErrorIs(t, err, ErrAssistantConfirmConsumed)
			require.Equal(t, 1, calls)

			// 确认后的真实续跑请求必须携带且只携带一条配对的、受控的工具结果。
			reqs := h.streamer.requests()
			require.Len(t, reqs, 1)
			require.Len(t, reqs[0].Messages, 2)
			msg := reqs[0].Messages[1]
			require.Equal(t, "tool", msg.Role)
			require.Equal(t, toolCalls[0].CallID, msg.ToolCallID)
			assert.Equal(t, tc.wantText, msg.Content)
			assert.Equal(t, tc.wantText, h.svc.confirmationToolResultText(confirmed), "持久化回执读回后应与当次回灌一致")
			for _, event := range h.events(t, run.ID) {
				assert.NotContains(t, event.Data, "RAW_PRIVATE")
			}
			var receipts []model.AssistantReceipt
			require.NoError(t, h.db.Where("confirmation_id = ?", id).Find(&receipts).Error)
			require.Len(t, receipts, 1)
			rec := receipts[0]
			require.NotNil(t, rec.FinishedAt)
			require.Empty(t, rec.ErrorMessage)
			var log model.AuditLog
			require.NoError(t, h.db.Where("call_id = ?", msg.ToolCallID).First(&log).Error)
			require.Empty(t, log.Error)
			fields := auditcheck.Detail(t, log.Detail, "argsHash", "confirmationId", "policy", "tool")
			require.Equal(t, float64(id), fields["confirmationId"])
			require.Equal(t, "node_maintenance_enter", fields["tool"])
			require.Len(t, fields["argsHash"], 64)
			if tc.wantSummary == "" {
				require.Equal(t, model.AssistantReceiptOK, rec.Outcome)
				require.Empty(t, rec.ResultSummary)
				require.Equal(t, "assistant.tool.node_maintenance_enter", log.Action)
				return
			}
			assert.Equal(t, "pending_approval", rec.Outcome)
			assert.JSONEq(t, tc.wantSummary, rec.ResultSummary)
			assert.Equal(t, "assistant.tool.awaiting_approval", log.Action, "受理不能记成工具执行成功")
			history, err := h.svc.ListMessageToolCalls(1, conv.ID)
			require.NoError(t, err)
			require.Len(t, history[anchor], 1)
			assert.Equal(t, "awaiting_approval", history[anchor][0].Status)
			assert.Equal(t, tc.wantText, history[anchor][0].Preview)
		})
	}
}

// TestRecordConfirmationToolMessage_NoCallIDSkips 没有 callId 的票据不写消息（不凭空造一条）。
func TestRecordConfirmationToolMessage_NoCallIDSkips(t *testing.T) {
	db := newConfirmTestDB(t)
	svc := NewAssistantChatService(db, nil)
	conv, run := seedWaitingRun(t, svc)

	svc.recordConfirmationToolMessage(&model.AssistantConfirmation{
		RunID: run.ID, ConversationID: conv.ID, CallID: "", ID: 1,
	}, "x")

	var n int64
	require.NoError(t, db.Model(&model.AssistantMessage{}).Where("conversation_id = ?", conv.ID).Count(&n).Error)
	require.Equal(t, int64(0), n)
}
