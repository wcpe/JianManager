package router

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// TestAgentOps_DevModeRetainsAuthorizationAndParameters 开发模式只跳过 HTTP 审批出票，
// 认证、capability、scope 和路径参数校验仍由原有运维路由执行。
func TestAgentOps_DevModeRetainsAuthorizationAndParameters(t *testing.T) {
	t.Run("scope仍生效", func(t *testing.T) {
		db, r, ops, instance, _ := newAgentApprovalTestEnv(t)
		ops.SetDevMode(true)

		other := &model.Instance{
			NodeID: instance.NodeID, Name: "devmode-http-out",
			Type: model.InstanceTypeGeneric, ProcessType: model.ProcessTypeDirect,
			StartCommand: "echo", Status: model.InstanceStatusStopped,
		}
		require.NoError(t, db.Create(other).Error)

		w := makeRequest(r, http.MethodPost, "/api/v1/agent/instances/"+itoa(other.ID)+"/stop", nil, "")
		require.Equal(t, http.StatusForbidden, w.Code, "开发模式不得放行 scope 外实例：%s", w.Body.String())

		var after model.Instance
		require.NoError(t, db.First(&after, other.ID).Error)
		assert.Equal(t, model.InstanceStatusStopped, after.Status, "scope 拒绝不得产生实例副作用")

		var tickets int64
		require.NoError(t, db.Model(&model.ApprovalTicket{}).Count(&tickets).Error)
		assert.Zero(t, tickets, "开发模式不应出票")
	})

	t.Run("capability仍生效", func(t *testing.T) {
		_, r, ops, instance, principal := newAgentApprovalTestEnv(t)
		ops.SetDevMode(true)
		// 改成 V2 且清空能力，确保拒绝来自 capability 而不是审批闸。
		principal.PolicyVersion = service.AgentPolicyVersionV2
		principal.Capabilities = nil
		principal.WriteAllowlist = nil

		w := makeRequest(r, http.MethodPost, "/api/v1/agent/instances/"+itoa(instance.ID)+"/stop", nil, "")
		assert.Equal(t, http.StatusForbidden, w.Code, "开发模式不得绕过 capability：%s", w.Body.String())
	})

	t.Run("路径参数仍校验", func(t *testing.T) {
		_, r, ops, _, _ := newAgentApprovalTestEnv(t)
		ops.SetDevMode(true)

		w := makeRequest(r, http.MethodPost, "/api/v1/agent/instances/not-a-number/stop", nil, "")
		assert.Equal(t, http.StatusBadRequest, w.Code, "开发模式不得绕过 id 解析：%s", w.Body.String())
	})
}
