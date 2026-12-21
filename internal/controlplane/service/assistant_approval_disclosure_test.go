package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAssistantApprovalDisclosure 验证模型实际收到的文本，不能靠工具用途或参数描述猜审批策略。
func TestAssistantApprovalDisclosure(t *testing.T) {
	var catalog []AssistantToolDescriptor
	require.NoError(t, json.Unmarshal([]byte(`[
		{"name":"rollback","operation":"write","requiresConfirm":true,"productionApprovalRequired":true,"confirmField":"confirmSnapshotId","confirmFields":["confirmSnapshotId","confirmName"]},
		{"name":"remove","operation":"destructive","requiresConfirm":true,"productionApprovalRequired":false,"confirmField":"confirmName"},
		{"name":"stop","operation":"write","requiresConfirm":true,"productionApprovalRequired":true},
		{"name":"list","operation":"read","requiresConfirm":false,"productionApprovalRequired":false}
	]`), &catalog))
	SetAssistantToolCatalog(func() []AssistantToolDescriptor { return catalog })
	SetAssistantToolDetail(func(name string) (AssistantToolDetail, bool) {
		for _, d := range catalog {
			if d.Name == name {
				return AssistantToolDetail{AssistantToolDescriptor: d, Parameters: map[string]any{"type": "object"}}, true
			}
		}
		return AssistantToolDetail{}, false
	})
	t.Cleanup(func() {
		SetAssistantToolCatalog(nil)
		SetAssistantToolDetail(nil)
	})
	exec := &assistantDelegatedExecutor{}
	for _, tc := range []struct {
		name, approval, field string
	}{
		{"rollback", "生产模式需平台审批", "confirmSnapshotId 或 confirmName"},
		{"remove", "生产模式无需平台审批", "confirmName"},
		{"stop", "生产模式需平台审批", ""},
		{"list", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			search := exec.metaSearchTools(`{"keyword":"` + tc.name + `"}`)
			describe := exec.metaDescribeTool(`{"name":"` + tc.name + `"}`)
			assert.NotContains(t, search, `"type"`)
			assert.True(t, strings.HasSuffix(describe, `{"type":"object"}`))
			for _, text := range []string{search, describe} {
				if tc.approval != "" {
					assert.Contains(t, text, "需用户确认")
					assert.Contains(t, text, tc.approval)
				} else {
					assert.NotContains(t, text, "需用户确认")
					assert.NotContains(t, text, "需平台审批")
				}
				if tc.field != "" {
					assert.Contains(t, text, "精确确认："+tc.field)
				} else {
					assert.NotContains(t, text, "精确确认")
				}
			}
		})
	}
}
