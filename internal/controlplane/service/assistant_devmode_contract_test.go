package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/ai"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestAssistant_DevModeDoesNotBypassUserConfirmation 助手在开发模式下仍保留自己的
// 逐次确认闸；MCP 侧的 DevMode 只影响后续平台审批出票，不得让助手写操作直接下发。
func TestAssistant_DevModeDoesNotBypassUserConfirmation(t *testing.T) {
	db := newPermTestDB(t)
	perm := NewPermissionService(db)
	require.NoError(t, perm.SeedSystemRoles())
	require.NoError(t, db.AutoMigrate(&model.AssistantConfirmation{}, &model.AssistantReceipt{}))

	user := &model.User{
		Username: "assistant-devmode-admin", Role: model.RolePlatformAdmin,
		Status: model.UserStatusActive,
	}
	require.NoError(t, db.Create(user).Error)

	injectTestMCPCatalog(t)
	svc := NewAssistantChatService(db, nil)
	execCalls := 0
	previous := assistantToolExecutor()
	SetAssistantToolExecutor(func(context.Context, uint, string, map[string]any) (string, error) {
		execCalls++
		return "已由开发模式 MCP 执行", nil
	})
	t.Cleanup(func() { SetAssistantToolExecutor(previous) })

	ex := &assistantDelegatedExecutor{
		svc: svc, runID: 901, conversationID: 902, owner: user.ID,
	}
	out := ex.metaCallTool(t.Context(), user.ID, ai.ToolCall{
		CallID:   "devmode-call",
		ToolName: assistantMetaToolCall,
		Args:     `{"name":"instance_start","arguments":{"instanceId":1}}`,
	})
	require.Nil(t, out.Err)
	require.NotNil(t, out.PendingConfirmation, "开发模式不得跳过助手确认票")
	require.Zero(t, execCalls, "用户确认前不得调用 MCP 执行器")

	var ticket model.AssistantConfirmation
	require.NoError(t, db.Where("run_id = ? AND call_id = ?", ex.runID, "devmode-call").First(&ticket).Error)
	_, err := svc.approveAndRun(context.Background(), user.ID, &ticket)
	require.NoError(t, err)
	require.Equal(t, 1, execCalls, "确认后才允许调用一次 MCP 执行器")
}
