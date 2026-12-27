package mcp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// TestToolApprovalDisclosureMatchesRegistry 以执行入口使用的工具名判定，避免共享动作或别名让披露偏离真实审批策略。
func TestToolApprovalDisclosureMatchesRegistry(t *testing.T) {
	for _, tool := range RegisteredTools() {
		op := service.ActionOperationOf(tool.Name)
		need, err := service.ClassifyApprovalRequirement(tool.Name, isWriteOperation(op))
		require.NoError(t, err)
		assert.Equal(t, op, tool.Annotations["operation"], tool.Name)
		assert.Equal(t, need.Required, tool.Annotations["productionApprovalRequired"], tool.Name)
	}
}

// TestToolApprovalDisclosure 同时检查两种客户端的序列化结果，避免免审被省略或确认覆盖审批状态。
func TestToolApprovalDisclosure(t *testing.T) {
	catalog := make(map[string]service.AssistantToolDescriptor)
	for _, d := range assistantToolCatalogForService() {
		catalog[d.Name] = d
	}
	for _, tc := range []struct {
		name, operation, mode, field string
	}{
		{"agent_whoami", "read", "none", ""},
		{"instance_start", "write", "direct", ""},
		{"instance_stop", "write", "approval", ""},
		{"instance_delete", "destructive", "confirm", "confirmInstanceName"},
		{"instance_kill", "destructive", "confirm", "confirmInstanceName"},
		{"node_purge_archived", "destructive", "confirm", "confirmNodeName"},
		{"file_delete", "destructive", "confirm", "confirmPath"},
		{"instance_snapshot_rollback", "write", "confirm", "confirmSnapshotId"},
		{"plugin_delete", "destructive", "confirm", "confirmName"},
		{"instance_group_delete", "destructive", "confirm", "confirmGroupName"},
		{"network_delete", "destructive", "confirm", "confirmName"},
		{"bot_delete", "destructive", "confirm", "confirmBotName"},
		{"loadtest_template_delete", "destructive", "confirm", "confirmTemplateName"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, ok := findToolSpec(tc.name)
			require.True(t, ok)
			req, err := service.ClassifyApprovalRequirement(tc.name, isWriteOperation(tc.operation))
			require.NoError(t, err)
			detail, ok := assistantToolDetailForService(tc.name)
			require.True(t, ok)
			require.Equal(t, catalog[tc.name], detail.AssistantToolDescriptor)
			assert.Equal(t, tc.operation != "read", detail.RequiresConfirm)
			assert.Equal(t, spec.Def.InputSchema, detail.Parameters)
			meta, ok := assistantToolMetaForService(tc.name)
			require.True(t, ok)
			assert.Equal(t, detail.Operation, meta.Operation)
			assert.Equal(t, detail.RequiresConfirm, meta.RequiresConfirm)
			assert.Equal(t, detail.ApprovalMode, meta.ApprovalMode)
			assert.Equal(t, detail.ProductionApprovalRequired, meta.ProductionApprovalRequired)
			assert.Equal(t, detail.ConfirmField, meta.ConfirmField)
			assert.Equal(t, detail.ConfirmFields, meta.ConfirmFields)
			for channel, view := range map[string]any{"MCP": withAnnotations(spec).Annotations, "助手": detail} {
				raw, err := json.Marshal(view)
				require.NoError(t, err)
				var got map[string]any
				require.NoError(t, json.Unmarshal(raw, &got))
				assert.Equal(t, tc.operation, got["operation"], channel)
				assert.Equal(t, tc.mode, got["approvalMode"], channel)
				assert.Equal(t, req.Required, got["productionApprovalRequired"], channel)
				if tc.field != "" {
					assert.Equal(t, tc.field, got["confirmField"], channel)
					assert.Contains(t, detail.Parameters["properties"], tc.field)
				} else {
					assert.NotContains(t, got, "confirmField", channel)
				}
				if tc.name == "instance_snapshot_rollback" {
					assert.Equal(t, []any{"confirmSnapshotId", "confirmName"}, got["confirmFields"], channel)
					assert.Contains(t, detail.Parameters["properties"], "confirmName")
				} else {
					assert.NotContains(t, got, "confirmFields", channel)
				}
			}
		})
	}
}
