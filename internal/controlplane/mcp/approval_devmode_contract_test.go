package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// TestDevMode_RetainsMCPAuthorizationParametersAndConfirmation 开发模式只跳过出票，
// MCP 仍必须保留 scope、参数校验与危险操作的精确确认。
func TestDevMode_RetainsMCPAuthorizationParametersAndConfirmation(t *testing.T) {
	db := capabilityTestDB(t)
	agent, principal, node, instance := capabilitySeed(t, db)
	// 只保留实例 scope，避免同节点的节点 scope 继承把越界实例重新放行。
	principal.ScopedNodeIDs = nil
	principal.ScopedInstanceIDs = []uint{instance.ID}

	other := &model.Instance{
		UUID: "i-devmode-out", NodeID: node.ID, Name: "devmode-out",
		Type: model.InstanceTypeGeneric, Role: model.InstanceRoleUniversal,
		ProcessType: model.ProcessTypeDirect, StartCommand: "noop",
		Status: model.InstanceStatusStopped,
	}
	require.NoError(t, db.Create(other).Error)

	deps := capabilityToolDeps(db, func(d *ToolDeps) {
		d.DevMode = true
		d.Agent = agent
		d.Instance = service.NewInstanceService(db, nil, nil)
		d.Node = service.NewNodeService(db)
	})

	t.Run("scope仍生效", func(t *testing.T) {
		res := CallTool(context.Background(), deps, principal, "instance_stop", map[string]any{"id": float64(other.ID)})
		require.True(t, res.IsError, "开发模式不得放行 scope 外实例")
		assert.Contains(t, firstText(res), "能力/scope")
	})

	t.Run("参数校验仍生效", func(t *testing.T) {
		res := CallTool(context.Background(), deps, principal, "instance_stop", map[string]any{})
		require.True(t, res.IsError, "开发模式不得跳过 id 参数校验")
		assert.Contains(t, firstText(res), "id")
	})

	t.Run("精确确认仍生效", func(t *testing.T) {
		res := CallTool(context.Background(), deps, principal, "instance_delete", map[string]any{
			"id": float64(instance.ID), "confirmInstanceName": "wrong-name",
		})
		require.True(t, res.IsError, "开发模式不得跳过危险操作精确确认")
		assert.Contains(t, firstText(res), "确认名称与目标不符")

		var stillThere model.Instance
		require.NoError(t, db.First(&stillThere, instance.ID).Error, "确认失败不得删除实例")
	})
}

// TestApprovalNil_FailsClosedForDangerousMCPAction 审批服务未装配时，非开发模式的需审动作必须拒绝。
func TestApprovalNil_FailsClosedForDangerousMCPAction(t *testing.T) {
	principal := &service.AgentPrincipal{
		TokenID:           1,
		PolicyVersion:     service.AgentPolicyVersionV2,
		Capabilities:      []string{service.AgentCapabilityInstanceLife},
		ScopedInstanceIDs: []uint{1},
	}

	res := CallTool(context.Background(), ToolDeps{}, principal, "instance_stop", map[string]any{"id": float64(1)})
	require.True(t, res.IsError, "Approval=nil 时需审动作必须失败关闭")
	assert.Contains(t, firstText(res), "审批服务未装配")
	assert.NotContains(t, firstText(res), "awaiting_approval")
}

// TestApprovalNil_DevModeStillRunsPostApprovalChecks 开发模式下即便没有审批服务，
// 也只能跳过出票；缺少工具依赖时应落到工具自身错误，而不是审批未装配错误。
func TestApprovalNil_DevModeStillRunsPostApprovalChecks(t *testing.T) {
	principal := &service.AgentPrincipal{
		TokenID:           1,
		PolicyVersion:     service.AgentPolicyVersionV2,
		Capabilities:      []string{service.AgentCapabilityInstanceLife},
		ScopedInstanceIDs: []uint{1},
	}

	res := CallTool(context.Background(), ToolDeps{DevMode: true}, principal, "instance_stop", map[string]any{"id": float64(1)})
	require.True(t, res.IsError, "后续工具依赖未装配时应报工具错误")
	assert.NotContains(t, firstText(res), "审批服务未装配", "开发模式不应因 Approval=nil 重新启用出票闸")
}

// TestApprovalCatalog_ProjectsSameDecisionAcrossMCPAndHTTP 同一个 action 在 MCP 工具名、
// Agent HTTP action 和 catalog 元数据中必须得到同一审批结论。
func TestApprovalCatalog_ProjectsSameDecisionAcrossMCPAndHTTP(t *testing.T) {
	for _, descriptor := range service.AgentActionCatalog() {
		_, httpNeeds := service.AgentActionNeedsApproval(descriptor.Action)
		if !descriptor.HTTPInContract || descriptor.Operation == service.AgentOperationRead {
			continue
		}
		// HTTP action 去掉 agent. 前缀后就是 MCP 工具名；免审 action
		// 也必须参与映射断言，不能只测试已登记审批的子集。
		toolName := strings.TrimPrefix(descriptor.Action, "agent.")

		action, ok := toolActionByName(toolName)
		require.True(t, ok, "HTTP action %s 映射的 MCP 工具 %s 不存在", descriptor.Action, toolName)
		require.Equal(t, descriptor.Action, action, "HTTP/MCP action 映射漂移: %s", descriptor.Action)

		require.Equal(t, httpNeeds, service.ApprovalDecisionFor(toolName) != "",
			"HTTP 与审批登记表对 %s 的结论不一致", descriptor.Action)
		req, err := service.ClassifyApprovalRequirement(toolName, true)
		require.NoError(t, err)
		require.Equal(t, httpNeeds, req.Required, "MCP 分类与 HTTP 结论不一致: %s", descriptor.Action)
	}
}

// TestApprovalCatalog_MetadataDistinguishesApprovalAndConfirmation 危险 action 的
// 审批元数据必须区分“平台审批”和“精确确认”，避免客户端把双闸误投影成单闸。
func TestApprovalCatalog_MetadataDistinguishesApprovalAndConfirmation(t *testing.T) {
	checked := 0
	for _, spec := range allToolSpecs {
		d, ok := service.DescribeAgentAction(spec.Action)
		require.True(t, ok, "工具 %s 的 action %s 未登记", spec.Def.Name, spec.Action)
		if d.Operation == service.AgentOperationRead {
			continue
		}
		checked++

		req, err := service.ClassifyApprovalRequirement(spec.Def.Name, true)
		require.NoError(t, err)
		want := "direct"
		if d.RequiresConfirm {
			want = "confirm"
		} else if req.Required {
			want = "approval"
		}
		assert.Equal(t, want, d.ApprovalMode, "工具 %s 的审批模式未从 catalog 一致派生", spec.Def.Name)
	}
	require.NotZero(t, checked, "没有检查任何写工具，断言失去意义")
}
