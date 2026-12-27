package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestActionConfirmationDisclosure 确认字段可能由领域工具自行校验，不限于统一的破坏性操作入口。
func TestActionConfirmationDisclosure(t *testing.T) {
	for _, entry := range AgentActionCatalog() {
		t.Run(entry.Action, func(t *testing.T) {
			d, ok := DescribeAgentAction(entry.Action)
			require.True(t, ok)
			assert.Equal(t, entry, d)
			assert.Equal(t, d.RequiresConfirm, d.ConfirmField != "")
			assert.Equal(t, d.RequiresConfirm, d.ApprovalMode == "confirm")
			assert.Equal(t, d, d.WithDerivedMetadata())
		})
	}
}

// TestActionConfirmationFieldsIsolation 调用方修改已返回的确认选项，不能改变下一次目录披露。
func TestActionConfirmationFieldsIsolation(t *testing.T) {
	d, ok := DescribeAgentAction(AgentActionInstanceSnapshotRollback)
	require.True(t, ok)
	assert.True(t, d.RequiresConfirm)
	assert.True(t, d.ProductionApprovalRequired)
	require.Len(t, d.ConfirmFields, 2)
	d.ConfirmFields[0] = "changed"
	again, ok := DescribeAgentAction(AgentActionInstanceSnapshotRollback)
	require.True(t, ok)
	assert.Equal(t, []string{"confirmSnapshotId", "confirmName"}, again.ConfirmFields)
}
