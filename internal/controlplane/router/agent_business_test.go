package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
)

// Agent 侧业务桥（JBIS）端点的 HTTP 合约测试。
//
// 覆盖四类必须成立的语义：
//  1. 细粒度能力门：同一通道上「看一眼」与「踢一个人」落到不同档位；
//  2. 未知动作默认拒绝（不是默认放行）；
//  3. V1 Token 一律拒绝业务通道；
//  4. 审计带 domain/verb/channel=agent，调用流水记实际生效的能力。
//
// 测试环境里节点仅入库、无 gRPC 连接，所以合法下发一律**降级**为
// `200 + available=false + error`——那正是契约规定的形态（业务不可用不冒充 5xx）。

// TestAgentBusinessManifest_ReadCapabilityDegrades 持 instance.read 可查清单；节点未连时降级 200。
func TestAgentBusinessManifest_ReadCapabilityDegrades(t *testing.T) {
	db, r, adminJWT, _, inst := setupAgentGate(t)
	_ = db
	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":              "biz-manifest",
		"policyVersion":     2,
		"capabilities":      []string{service.AgentCapabilityInstanceRead},
		"scopedInstanceIds": []uint{inst.ID},
	})

	w := makeRequest(r, "GET", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business/manifest", nil, plain)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	res := parseJSON(t, w)
	// 实例是 Stopped ⇒ INSTANCE_OFFLINE 降级，不应是 5xx，也不应谎报 available。
	assert.Equal(t, false, res["available"], "实例未运行应降级 available=false")
	assert.NotEmpty(t, res["error"], "降级须给出可机器识别的 error")
}

// TestAgentBusinessManifest_NoReadCapability403 无 instance.read 的能力面被拒。
func TestAgentBusinessManifest_NoReadCapability403(t *testing.T) {
	db, r, adminJWT, _, inst := setupAgentGate(t)
	_ = db
	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":              "biz-manifest-nocap",
		"policyVersion":     2,
		"capabilities":      []string{service.AgentCapabilityBotRead},
		"scopedInstanceIds": []uint{inst.ID},
	})

	w := makeRequest(r, "GET", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business/manifest", nil, plain)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "FORBIDDEN", parseJSON(t, w)["error"])
}

// TestAgentBusinessCall_ReadActionAllowed 只读动作持 instance.read 即可下发（降级 200）。
func TestAgentBusinessCall_ReadActionAllowed(t *testing.T) {
	db, r, adminJWT, _, inst := setupAgentGate(t)
	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":              "biz-read",
		"policyVersion":     2,
		"capabilities":      []string{service.AgentCapabilityInstanceRead},
		"scopedInstanceIds": []uint{inst.ID},
	})

	w := makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business", map[string]any{
		"domain": "serverops", "action": "players", "payload": "{}",
	}, plain)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, false, parseJSON(t, w)["available"])

	// 审计带通道维度：domain/verb/channel=agent。这是「谁从哪条路往哪个域下了什么动作」
	// 的唯一证据链，也是审计页按业务域筛选的前提。
	var logs []model.AuditLog
	require.NoError(t, db.Where("action = ?", service.AgentActionInstanceBusinessCall).Find(&logs).Error)
	require.Len(t, logs, 1, "一次成功下发放应恰好留一条审计")
	require.NotNil(t, logs[0].Domain)
	require.NotNil(t, logs[0].Verb)
	require.NotNil(t, logs[0].Channel)
	assert.Equal(t, "serverops", *logs[0].Domain)
	assert.Equal(t, "players", *logs[0].Verb)
	assert.Equal(t, service.AuditChannelAgent, *logs[0].Channel,
		"Agent Token 下发必须与人手动操作分得开")

	// 调用流水记实际生效的能力（不是基础门的 instance.read 之外的那个猜测值）。
	var calls []model.AgentCallLog
	require.NoError(t, db.Where("action = ?", service.AgentActionInstanceBusinessCall).Find(&calls).Error)
	require.NotEmpty(t, calls)
	assert.Equal(t, service.AgentCapabilityInstanceRead, calls[len(calls)-1].Capability)
}

// TestAgentBusinessCall_DestructiveActionNeedsHigherCapability 高危动作在运维档下 403 并点名缺什么。
func TestAgentBusinessCall_DestructiveActionNeedsHigherCapability(t *testing.T) {
	db, r, adminJWT, _, inst := setupAgentGate(t)
	_ = db
	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":          "biz-danger-denied",
		"policyVersion": 2,
		"capabilities": []string{
			service.AgentCapabilityInstanceRead,
			service.AgentCapabilityInstanceConfigure,
			service.AgentCapabilityInstanceCommand,
		},
		"scopedInstanceIds": []uint{inst.ID},
	})

	w := makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business", map[string]any{
		"domain": "serverops", "action": "player.action", "payload": `{"player":"a"}`,
	}, plain)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	body := parseJSON(t, w)
	assert.Equal(t, "BUSINESS_ACTION_FORBIDDEN", body["error"])
	assert.Equal(t, service.AgentCapabilityInstanceDestructive, body["requiredCapability"],
		"403 必须点名缺哪个能力，否则调用方只能去猜")

	// 同一条通道上，运维档动作是通的（证明拒绝来自动作档位而非路由或 scope）。
	w = makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business", map[string]any{
		"domain": "serverops", "action": "config.set", "payload": `{"file":"a","key":"b","value":"c"}`,
	}, plain)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// TestAgentBusinessCall_UnknownActionFailsClosed 未登记动作按高危档处理。
func TestAgentBusinessCall_UnknownActionFailsClosed(t *testing.T) {
	_, r, adminJWT, _, inst := setupAgentGate(t)
	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":              "biz-unknown",
		"policyVersion":     2,
		"capabilities":      []string{service.AgentCapabilityInstanceRead},
		"scopedInstanceIds": []uint{inst.ID},
	})

	w := makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business", map[string]any{
		"domain": "serverops", "action": "not.registered", "payload": "{}",
	}, plain)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, service.AgentCapabilityInstanceDestructive, parseJSON(t, w)["requiredCapability"],
		"未知动作必须是「要最高档」，不能是「不要紧」")
}

// TestAgentBusinessCall_NonBuiltinDomainRequiresDestructive 非内置域不归 JM 维护，按最严处理。
func TestAgentBusinessCall_NonBuiltinDomainRequiresDestructive(t *testing.T) {
	_, r, adminJWT, _, inst := setupAgentGate(t)
	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":              "biz-foreign-domain",
		"policyVersion":     2,
		"capabilities":      []string{service.AgentCapabilityInstanceRead},
		"scopedInstanceIds": []uint{inst.ID},
	})

	w := makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business", map[string]any{
		"domain": "economy", "action": "balance", "payload": `{"player":"a"}`,
	}, plain)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, service.AgentCapabilityInstanceDestructive, parseJSON(t, w)["requiredCapability"])
}

// TestAgentBusinessCall_V1TokenRejected V1 白名单表达不了业务动作粒度，恒拒。
func TestAgentBusinessCall_V1TokenRejected(t *testing.T) {
	_, r, adminJWT, node, inst := setupAgentGate(t)
	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":              "biz-v1",
		"scopedInstanceIds": []uint{inst.ID},
		"scopedNodeIds":     []uint{node.ID},
	})

	w := makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business", map[string]any{
		"domain": "serverops", "action": "status", "payload": "{}",
	}, plain)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "FORBIDDEN", parseJSON(t, w)["error"])
}

// TestAgentBusinessCall_OutOfScopeForbidden 实例不在 token scope 内：403 且不泄露存在性。
func TestAgentBusinessCall_OutOfScopeForbidden(t *testing.T) {
	db, r, adminJWT, node, _ := setupAgentGate(t)
	otherNode := createTestNodeWithSuffix(t, db, "biz-other")
	other := &model.Instance{
		NodeID: otherNode.ID, Name: "biz-other-inst", Type: model.InstanceTypeGeneric,
		ProcessType: model.ProcessTypeDirect, StartCommand: "x", Status: model.InstanceStatusStopped,
	}
	require.NoError(t, db.Create(other).Error)

	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":          "biz-scoped-elsewhere",
		"policyVersion": 2,
		"capabilities":  []string{service.AgentCapabilityInstanceRead},
		"scopedNodeIds": []uint{node.ID},
	})

	w := makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(other.ID)+"/business", map[string]any{
		"domain": "serverops", "action": "status", "payload": "{}",
	}, plain)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "FORBIDDEN", parseJSON(t, w)["error"])
}

// TestAgentBusinessCall_MissingDomainOrAction400 信封不完整是 400，不该走到授权。
func TestAgentBusinessCall_MissingDomainOrAction400(t *testing.T) {
	_, r, adminJWT, _, inst := setupAgentGate(t)
	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":              "biz-bad-envelope",
		"policyVersion":     2,
		"capabilities":      []string{service.AgentCapabilityInstanceRead},
		"scopedInstanceIds": []uint{inst.ID},
	})

	for _, body := range []map[string]any{
		{"action": "status", "payload": "{}"},
		{"domain": "serverops", "payload": "{}"},
		{},
	} {
		w := makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business", body, plain)
		require.Equal(t, http.StatusBadRequest, w.Code, "body=%v resp=%s", body, w.Body.String())
	}
}

// TestAgentBusinessCall_RequiresAgentToken 人类 JWT 不得进 Agent 运维组。
//
// 这条守的是「同一个用户换个 transport 就绕过能力模型」。
func TestAgentBusinessCall_RequiresAgentToken(t *testing.T) {
	_, r, adminJWT, _, inst := setupAgentGate(t)
	w := makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business", map[string]any{
		"domain": "serverops", "action": "status",
	}, adminJWT)
	require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
}

// TestAgentBusinessCall_DestructiveSingleCallDenied 验证最高能力不等于已确认，且拒绝留痕。
func TestAgentBusinessCall_DestructiveSingleCallDenied(t *testing.T) {
	db, r, adminJWT, _, inst := setupAgentGate(t)
	_, plain := issueAgentPlaintext(t, r, adminJWT, map[string]any{
		"name":          "biz-write-flag",
		"policyVersion": 2,
		"capabilities": []string{
			service.AgentCapabilityInstanceRead, service.AgentCapabilityInstanceDestructive,
		},
		"scopedInstanceIds": []uint{inst.ID},
	})

	// 仅检查离线测试夹具的门禁，不携带执行参数。
	w := makeRequest(r, "POST", "/api/v1/agent/instances/"+itoa(inst.ID)+"/business", map[string]any{
		"domain": "serverops", "action": "player.action",
	}, plain)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.Equal(t, "BUSINESS_ACTION_FORBIDDEN", parseJSON(t, w)["error"])

	var logs []model.AuditLog
	require.NoError(t, db.Where("action = ?", service.AgentActionInstanceBusinessCall).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, "player.action", *logs[0].Verb)
	assert.Equal(t, service.AuditChannelAgent, *logs[0].Channel)
	assert.True(t, logs[0].Failed)
	assert.Equal(t, "business_action_forbidden", logs[0].Error)
}

func TestAgentBusinessAudit_UsesTokenIssuerAsUser(t *testing.T) {
	db := setupTestDB(t)
	const tokenID, issuerID uint = 23, 71
	require.NoError(t, db.Create(&model.AgentToken{ID: tokenID, Name: "fixture", CreatedBy: issuerID}).Error)
	h := &AgentOpsHandler{agentSvc: service.NewAgentTokenService(db), audit: service.NewAuditService(db)}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	for _, id := range []uint{tokenID, tokenID + 1} {
		h.auditAgentBusiness(c, &service.AgentPrincipal{TokenID: id}, "7", true, "", "serverops", "status", nil)
	}
	var logs []model.AuditLog
	require.NoError(t, db.Where("action = ?", service.AgentActionInstanceBusinessCall).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	require.Equal(t, issuerID, logs[0].UserID)
	require.Equal(t, float64(23), auditcheck.Detail(t, logs[0].Detail)["tokenId"])
	require.Equal(t, "agent", auditcheck.Detail(t, logs[0].Detail)["actorKind"])
	require.Equal(t, uint(0), logs[1].UserID)
	require.Equal(t, float64(24), auditcheck.Detail(t, logs[1].Detail)["tokenId"])
}

func TestAgentBusinessCall_RegisteredActionKeepsCapabilityGate(t *testing.T) {
	db := setupTestDB(t)
	node := createTestNode(t, db)
	inst := &model.Instance{NodeID: node.ID, Name: "fixture", ProcessType: model.ProcessTypeDirect, Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(inst).Error)
	policy, err := service.NewBusinessActionPolicy([]service.BusinessActionPolicyRule{
		{InstanceID: inst.ID, Domain: "fixture", Action: "list", Risk: service.BusinessActionRiskRead},
	})
	require.NoError(t, err)
	pool := cpgrpc.NewClientPool()
	worker := &singleBusinessWorkerStub{}
	pool.SetWorkerClientForTest(node.UUID, worker)
	p := &service.AgentPrincipal{
		TokenID: 3, Name: "fixture", PolicyVersion: service.AgentPolicyVersionV2,
		ScopedNodeIDs: []uint{node.ID}, Capabilities: []string{service.AgentCapabilityInstanceRead},
	}
	h := &AgentOpsHandler{agentSvc: service.NewAgentTokenService(db), bizSvc: service.NewBusinessService(db, pool, policy)}
	r := gin.New()
	r.POST("/instances/:id/business", func(c *gin.Context) {
		c.Set(middleware.CtxAgentPrincipal, p)
		h.BusinessCall(c)
	})
	path := "/instances/" + itoa(inst.ID) + "/business"
	body := map[string]any{"domain": " fixture ", "action": " list ", "write": true, "payload": `{}`}
	w := makeRequest(r, "POST", path, body, "")
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Equal(t, service.AgentCapabilityInstanceDestructive, parseJSON(t, w)["requiredCapability"])
	require.Empty(t, worker.calls)

	p.Capabilities = append(p.Capabilities, service.AgentCapabilityInstanceDestructive)
	w = makeRequest(r, "POST", path, body, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, worker.calls, 1)
	require.Equal(t, "fixture", worker.calls[0].Domain)
	require.Equal(t, "list", worker.calls[0].Action)
	require.Equal(t, `{}`, worker.calls[0].PayloadJson)
}
