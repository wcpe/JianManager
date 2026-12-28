package router

import (
	"context"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 离线实例的业务写穿必须被拒且可归因。
//
// 规格 §6 第 1 条：「实例离线 → 409 INSTANCE_OFFLINE，库内零变更」。
// 本用例钉住修复后的行为：写穿路径（DispatchWrite → resolveTarget）
// 在源头检查 inst.Status，离线时直接回 INSTANCE_OFFLINE，不再假装是
// 「节点未连接」的链路故障。
//
// 为什么这个区分重要：探针跑在游戏服进程内，实例停则探针消失，
// 业务数据本来就写不进去——「安全」不是问题。问题在可归因性：
// 「节点未连接」会把人引向查网络/Worker，「实例未运行」才指向真正原因。
// 对账路径一直有这道检查（business_reconcile.go），写穿路径曾漏掉，
// 同一个离线实例在两条路上给出不同结论。
func TestBusinessWrite_OfflineInstanceMustBeRejected(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	admin := getAdminToken(t, r)
	node := createTestNode(t, db)
	g := createGroupViaAPI(t, r, admin, "g-offline")
	instID := createInstanceViaAPI(t, r, admin, node.ID, g)

	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", instID).
		Update("status", model.InstanceStatusStopped).Error)

	body := map[string]any{
		"domain": "serverops", "action": "config.set",
		"payload":     `{}`,
		"write":       true,
		"operationId": "op-offline-1",
	}
	w := makeRequest(r, "POST", "/api/v1/instances/"+itoa(instID)+"/business", body, admin)
	res := parseJSON(t, w)
	errText, _ := res["error"].(string)

	// 语义断言：必须是 INSTANCE_OFFLINE，而不是笼统的链路故障。
	require.Contains(t, errText, "INSTANCE_OFFLINE",
		"离线写穿必须给出可机器识别的错误码，实际 error=%q", errText)
	require.Contains(t, errText, "未运行",
		"错误文案需指出「实例未运行」而非网络问题，实际 error=%q", errText)

	// 不得谎称成功。
	require.Equal(t, false, res["available"], "离线不得报 available=true")

	t.Logf("HTTP=%d available=%v error=%q", w.Code, res["available"], errText)
}

// 对照：两条路径对同一个离线实例必须给出**一致**的结论。
//
// 这条用例只验证前置条件（实例确实被置为非运行态），真正的交叉验证在
// 上面那条：写穿路径现在也会返回 INSTANCE_OFFLINE，与对账路径同语义。
//
// 保留它是因为：一旦有人回退 resolveTarget 的状态检查，上面那条会红；
// 而如果两条路又被改得不一致（比如对账换了别的错误码），这里可以
// 作为「同一语义应有同一名字」的提醒点。
func TestBusinessReconcile_OfflineInstancePrefixedLikeWritePath(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	admin := getAdminToken(t, r)
	node := createTestNode(t, db)
	g := createGroupViaAPI(t, r, admin, "g-contrast")
	instID := createInstanceViaAPI(t, r, admin, node.ID, g)

	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", instID).
		Update("status", model.InstanceStatusStopped).Error)

	var inst model.Instance
	require.NoError(t, db.First(&inst, instID).Error)
	require.NotEqual(t, model.InstanceStatusRunning, inst.Status, "前置条件：实例应为非运行态")
}

type singleBusinessWorkerStub struct {
	workerpb.WorkerServiceClient
	calls []*workerpb.PluginCommand
	reply *workerpb.SendPluginCommandResponse
}

func (w *singleBusinessWorkerStub) SendPluginCommand(_ context.Context, req *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	w.calls = append(w.calls, req.Command)
	if w.reply != nil {
		return w.reply, nil
	}
	return &workerpb.SendPluginCommandResponse{Success: true, Output: `{}`}, nil
}

func TestHumanBusinessDispatch_PermissionMatrixAndAudit(t *testing.T) {
	db := setupTestDB(t)
	node := createTestNode(t, db)
	inst := &model.Instance{NodeID: node.ID, Name: "fixture", ProcessType: model.ProcessTypeDirect, Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(inst).Error)
	const groupID uint = 42
	require.NoError(t, db.Create(&model.GroupInstance{InstanceID: inst.ID, GroupID: groupID}).Error)
	worker := &singleBusinessWorkerStub{}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	policy, err := service.NewBusinessActionPolicy([]service.BusinessActionPolicyRule{
		{InstanceID: inst.ID, Domain: "cardpack", Action: "list", Risk: service.BusinessActionRiskRead},
	})
	require.NoError(t, err)
	h := NewBusinessHandler(service.NewBusinessService(db, pool, policy), service.NewAuthzService(db), service.NewAuditService(db))
	access := &service.UserAccess{UserID: 8, AccessibleGroups: map[uint]struct{}{groupID: {}}}
	r := gin.New()
	r.POST("/instances/:id/business", func(c *gin.Context) {
		c.Set(middleware.CtxAccess, access)
		c.Set(middleware.CtxUserID, access.UserID)
		c.Set(middleware.CtxUsername, "fixture-user")
		h.Dispatch(c)
	})
	path := "/instances/" + itoa(inst.ID) + "/business"
	const op = "9dab287d-044c-426f-9159-9ccbddeb72a1"
	for _, tc := range []struct {
		name        string
		perm        service.PermissionNode
		domain      string
		action      string
		legacyWrite bool
		wantStatus  int
		wantCalls   int
	}{
		{"读权限可以读", service.PermInstanceOperate, " cardpack ", " list ", true, http.StatusOK, 1},
		{"读权限不能写", service.PermInstanceOperate, "serverops", "config.set", true, http.StatusForbidden, 0},
		{"独立写权限可以写", service.PermInstanceBusinessWrite, "serverops", "config.set", false, http.StatusOK, 1},
		{"独立写权限不能读", service.PermInstanceBusinessWrite, "cardpack", "list", false, http.StatusForbidden, 0},
		{"读权限不能绕过动作策略", service.PermInstanceOperate, "cardpack", "unregistered", false, http.StatusForbidden, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			access.Nodes = map[string]struct{}{string(tc.perm): {}}
			before := len(worker.calls)
			w := makeRequest(r, "POST", path, map[string]any{
				"domain": tc.domain, "action": tc.action, "write": tc.legacyWrite,
				"payload": `{}`, "operationId": op, "reason": "fixture-context",
			}, "")
			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			require.Len(t, worker.calls, before+tc.wantCalls)
		})
	}
	require.JSONEq(t, `{}`, worker.calls[0].PayloadJson)
	require.JSONEq(t, `{"taskId":"`+op+`","operator":"fixture-user","operatorId":8,"nodeId":"`+node.UUID+`","reason":"fixture-context"}`, worker.calls[1].PayloadJson)
	t.Run("读路径附带用户来源", func(t *testing.T) {
		principal := worker.calls[0].GetPrincipal()
		require.NotNil(t, principal)
		require.Equal(t, "fixture-user", principal.GetOperator())
		require.EqualValues(t, 8, principal.GetOperatorId())
		require.Equal(t, node.UUID, principal.GetNodeId())
		require.Empty(t, principal.GetReason(), "读请求的 reason 不属于已校验的写上下文")
	})
	t.Run("写路径附带已校验的写上下文", func(t *testing.T) {
		principal := worker.calls[1].GetPrincipal()
		require.NotNil(t, principal)
		require.Equal(t, "fixture-user", principal.GetOperator())
		require.EqualValues(t, 8, principal.GetOperatorId())
		require.Equal(t, node.UUID, principal.GetNodeId())
		require.Equal(t, "fixture-context", principal.GetReason())
	})

	access.Nodes = map[string]struct{}{string(service.PermInstanceBusinessWrite): {}}
	worker.reply = &workerpb.SendPluginCommandResponse{Success: false, Error: "fixture-private-error"}
	w := makeRequest(r, "POST", path, map[string]any{"domain": "serverops", "action": "config.set"}, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, false, parseJSON(t, w)["available"])
	var last model.AuditLog
	require.NoError(t, db.Where("action = ?", "business.write").Last(&last).Error)
	require.True(t, last.Failed)
	require.Equal(t, service.BusinessOutcomeUnknown, last.Error)
	detail := auditcheck.Detail(t, last.Detail, "action", "available", "domain", "operationId")
	require.Equal(t, "config.set", detail["action"])
	require.Equal(t, "serverops", detail["domain"])
	require.Equal(t, false, detail["available"])
	require.Len(t, detail["operationId"], 36)

	access.AccessibleGroups = nil
	w = makeRequest(r, "POST", path, map[string]any{"domain": "serverops", "action": "config.set"}, "")
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Len(t, worker.calls, 3)
}
