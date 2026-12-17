package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func newBusinessTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	// 关闭底层连接：共享内存库在最后一个连接关闭后才释放。不关就长期占着句柄，
	// 整包跑时累积数百个未释放的库，后续用例的 AutoMigrate（要写锁）会长时间等锁
	// ——表现为「单个用例秒过、整包随机卡住」，且每次卡住的用例都不一样。
	if sqlDB, derr := db.DB(); derr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	require.NoError(t, db.AutoMigrate(&model.Instance{}, &model.Node{}))
	return db
}

func mkBizInstance(t *testing.T, db *gorm.DB, name string, nodeID uint) *model.Instance {
	t.Helper()
	inst := &model.Instance{
		Name: name, NodeID: nodeID, Type: model.InstanceTypeMinecraftJava,
		Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDaemon,
		StartCommand: "x", Status: model.InstanceStatusRunning,
	}
	require.NoError(t, db.Create(inst).Error)
	return inst
}

// TestBusiness_Dispatch_InvalidCommand 缺 domain/action 返回 ErrInvalidBusinessCommand。
func TestBusiness_Dispatch_InvalidCommand(t *testing.T) {
	db := newBusinessTestDB(t)
	svc := NewBusinessService(db, cpgrpc.NewClientPool())
	_, err := svc.Dispatch(1, "", "balance", "")
	require.ErrorIs(t, err, ErrInvalidBusinessCommand)
	_, err = svc.Dispatch(1, "economy", "  ", "")
	require.ErrorIs(t, err, ErrInvalidBusinessCommand)
}

// TestBusiness_Dispatch_NotFound 实例不存在返回 ErrInstanceNotFound。
func TestBusiness_Dispatch_NotFound(t *testing.T) {
	db := newBusinessTestDB(t)
	svc := NewBusinessService(db, cpgrpc.NewClientPool())
	_, err := svc.Dispatch(999, "serverops", "status", `{"player":"alice"}`)
	require.ErrorIs(t, err, ErrInstanceNotFound)
}

// TestBusiness_Dispatch_NodeMissing 实例的节点记录不存在时降级为「节点不存在」（不报错）。
func TestBusiness_Dispatch_NodeMissing(t *testing.T) {
	db := newBusinessTestDB(t)
	svc := NewBusinessService(db, cpgrpc.NewClientPool())
	inst := mkBizInstance(t, db, "biz", 42) // 节点 42 不存在

	res, err := svc.Dispatch(inst.ID, "serverops", "status", "")
	require.NoError(t, err)
	assert.Equal(t, inst.ID, res.InstanceID)
	assert.Equal(t, "serverops", res.Domain)
	assert.Equal(t, "status", res.Action)
	assert.False(t, res.Available)
	assert.Nil(t, res.Output)
	assert.Equal(t, "节点不存在", res.Error)
}

// TestBusiness_Dispatch_NodeNotConnected 节点不在连接池时降级（available=false + 友好提示）。
func TestBusiness_Dispatch_NodeNotConnected(t *testing.T) {
	db := newBusinessTestDB(t)
	svc := NewBusinessService(db, cpgrpc.NewClientPool())
	require.NoError(t, db.Create(&model.Node{Name: "n1", UUID: "node-uuid-1", GRPCPort: 9100, WSPort: 9102}).Error)
	inst := mkBizInstance(t, db, "biz", 1)

	res, err := svc.Dispatch(inst.ID, "serverops", "status", "")
	require.NoError(t, err)
	assert.False(t, res.Available)
	assert.Nil(t, res.Output)
	assert.Equal(t, "节点未连接", res.Error)
}

// TestBusiness_Manifest_MetaQuery Manifest 复用 Dispatch 下发 jbis/manifest 元查询；节点未连时降级。
func TestBusiness_Manifest_MetaQuery(t *testing.T) {
	db := newBusinessTestDB(t)
	svc := NewBusinessService(db, cpgrpc.NewClientPool())
	require.NoError(t, db.Create(&model.Node{Name: "n1", UUID: "node-uuid-1", GRPCPort: 9100, WSPort: 9102}).Error)
	inst := mkBizInstance(t, db, "biz", 1)

	res, err := svc.Manifest(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, "jbis", res.Domain, "manifest 应走保留元域")
	assert.Equal(t, "manifest", res.Action)
	assert.False(t, res.Available, "节点未连接应降级")
	assert.Equal(t, "节点未连接", res.Error)
}

// TestInjectWriteContext 覆盖业务写注入 payload 的全规则（纯函数）。
func TestInjectWriteContext(t *testing.T) {
	parse := func(t *testing.T, s string) map[string]any {
		t.Helper()
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(s), &m))
		return m
	}

	t.Run("空 payload 起步 {} 并注入全字段", func(t *testing.T) {
		out, err := injectWriteContext("", WriteContext{
			TaskID: "op-1", Operator: "alice", OperatorID: 7, NodeID: "node-uuid", Reason: "活动补偿",
		})
		require.NoError(t, err)
		m := parse(t, out)
		assert.Equal(t, "op-1", m[payloadKeyTaskID])
		assert.Equal(t, "alice", m[payloadKeyOperator])
		assert.EqualValues(t, 7, m[payloadKeyOperatorID])
		assert.Equal(t, "node-uuid", m[payloadKeyNodeID])
		assert.Equal(t, "活动补偿", m[payloadKeyReason])
	})

	t.Run("保留业务方入参并补注入", func(t *testing.T) {
		out, err := injectWriteContext(`{"player":"bob","amount":"100"}`, WriteContext{
			TaskID: "op-2", Operator: "carol", OperatorID: 9, NodeID: "n2",
		})
		require.NoError(t, err)
		m := parse(t, out)
		assert.Equal(t, "bob", m["player"], "业务入参保留")
		assert.Equal(t, "100", m["amount"])
		assert.Equal(t, "op-2", m[payloadKeyTaskID])
		assert.Equal(t, "carol", m[payloadKeyOperator])
	})

	t.Run("接受同名且一致的上下文并保持重试幂等", func(t *testing.T) {
		wc := WriteContext{TaskID: "op-1", Operator: "alice", OperatorID: 7, NodeID: "node-uuid", Reason: "测试"}
		out, err := injectWriteContext(`{"taskId":"op-1","operator":"alice","operatorId":7,"nodeId":"node-uuid","reason":"测试","business":true}`, wc)
		require.NoError(t, err)
		assert.Equal(t, true, parse(t, out)["business"])
		again, err := injectWriteContext(out, wc)
		require.NoError(t, err)
		assert.JSONEq(t, out, again)
	})

	t.Run("拒绝与受信值冲突的同名字段", func(t *testing.T) {
		wc := WriteContext{TaskID: "op-1", Operator: "alice", OperatorID: 7, NodeID: "node-uuid"}
		for key, payload := range map[string]string{
			"taskId": `{"taskId":"op-2"}`, "operator": `{"operator":"bob"}`, "operatorId": `{"operatorId":"7"}`,
			"nodeId": `{"nodeId":"other"}`, "reason": `{"reason":"不同原因"}`,
		} {
			t.Run(key, func(t *testing.T) {
				_, err := injectWriteContext(payload, wc)
				require.Error(t, err)
			})
		}
	})

	t.Run("TaskID 为空兜底生成非空 UUID", func(t *testing.T) {
		out, err := injectWriteContext(`{"player":"dora"}`, WriteContext{Operator: "eve"})
		require.NoError(t, err)
		m := parse(t, out)
		tid, _ := m[payloadKeyTaskID].(string)
		assert.NotEmpty(t, tid, "缺 operationId 也应兜底注入非空 taskId")
	})

	t.Run("空 Operator/Reason/OperatorID=0 不写该键", func(t *testing.T) {
		out, err := injectWriteContext(`{"player":"f"}`, WriteContext{TaskID: "op-x"})
		require.NoError(t, err)
		m := parse(t, out)
		assert.NotContains(t, m, payloadKeyOperator)
		assert.NotContains(t, m, payloadKeyOperatorID)
		assert.NotContains(t, m, payloadKeyReason)
	})

	t.Run("非法 JSON payload 返回 error", func(t *testing.T) {
		_, err := injectWriteContext("{not-json", WriteContext{TaskID: "op"})
		require.Error(t, err)
	})

	t.Run("JSON 数组（非对象）payload 返回 error", func(t *testing.T) {
		_, err := injectWriteContext(`["a","b"]`, WriteContext{TaskID: "op"})
		require.Error(t, err)
	})
}

// TestBusiness_DispatchWrite_NodeMissing 写动作在节点缺失时同样降级（不报错），且注入鲁棒。
func TestBusiness_DispatchWrite_NodeMissing(t *testing.T) {
	db := newBusinessTestDB(t)
	svc := NewBusinessService(db, cpgrpc.NewClientPool())
	inst := mkBizInstance(t, db, "biz", 77) // 节点 77 不存在

	res, err := svc.DispatchWrite(inst.ID, "serverops", "config.set", `{"player":"a","amount":"10"}`, WriteContext{
		TaskID: "op-1", Operator: "alice", OperatorID: 1,
	})
	require.NoError(t, err)
	assert.False(t, res.Available)
	assert.Equal(t, "节点不存在", res.Error)
}

// TestBusiness_DispatchWrite_InvalidPayload 写动作 payload 非法 JSON 返回 ErrInvalidBusinessCommand。
func TestBusiness_DispatchWrite_InvalidPayload(t *testing.T) {
	db := newBusinessTestDB(t)
	svc := NewBusinessService(db, cpgrpc.NewClientPool())
	require.NoError(t, db.Create(&model.Node{Name: "n1", UUID: "node-uuid-1", GRPCPort: 9100, WSPort: 9102}).Error)
	inst := mkBizInstance(t, db, "biz", 1)

	_, err := svc.DispatchWrite(inst.ID, "serverops", "config.set", "{bad", WriteContext{TaskID: "op-1"})
	require.ErrorIs(t, err, ErrInvalidBusinessCommand)
}

// TestBusiness_DispatchWrite_InvalidCommand 缺 domain/action 返回 ErrInvalidBusinessCommand。
func TestBusiness_DispatchWrite_InvalidCommand(t *testing.T) {
	db := newBusinessTestDB(t)
	svc := NewBusinessService(db, cpgrpc.NewClientPool())
	_, err := svc.DispatchWrite(1, "", "deposit", "", WriteContext{})
	require.ErrorIs(t, err, ErrInvalidBusinessCommand)
}

type businessWorkerStub struct {
	workerpb.WorkerServiceClient
	commands []*workerpb.PluginCommand
}

func (w *businessWorkerStub) SendPluginCommand(_ context.Context, req *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	w.commands = append(w.commands, req.Command)
	return &workerpb.SendPluginCommandResponse{Success: true, Output: `{}`, RequestId: req.Command.RequestId}, nil
}

func TestBusinessDispatch_PolicyAndDedicatedCalls(t *testing.T) {
	db := newBusinessTestDB(t)
	node := &model.Node{Name: "n1", UUID: "node-uuid-1"}
	require.NoError(t, db.Create(node).Error)
	inst := mkBizInstance(t, db, "biz", node.ID)
	pool := cpgrpc.NewClientPool()
	worker := &businessWorkerStub{}
	pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewBusinessService(db, pool)
	wc := WriteContext{TaskID: "op", Operator: "alice", OperatorID: 7}

	_, err := svc.DispatchWithTimeout(inst.ID, "serverops", "config.set", "", time.Second)
	require.ErrorIs(t, err, ErrBusinessActionForbidden)
	_, err = svc.DispatchWrite(inst.ID, "serverops", "status", "", wc)
	require.ErrorIs(t, err, ErrBusinessActionForbidden)
	_, err = svc.dispatchBatchWrite(inst.ID, "serverops", "status", "", wc)
	require.ErrorIs(t, err, ErrBusinessActionForbidden)
	require.Empty(t, worker.commands)

	read, err := svc.Dispatch(inst.ID, " serverops ", " status ", `{"filter":"summary"}`)
	require.NoError(t, err)
	require.True(t, read.Available)
	for range 2 {
		write, err := svc.DispatchWrite(inst.ID, "serverops", "config.set", `{}`, wc)
		require.NoError(t, err)
		require.True(t, write.Available)
		require.Equal(t, "op", write.OperationID())
	}
	_, err = svc.Manifest(inst.ID)
	require.NoError(t, err)
	_, err = svc.ProbeTools(inst.ID)
	require.NoError(t, err)
	_, err = svc.ProbeDiagnose(inst.ID, "server_status", map[string]any{})
	require.NoError(t, err)
	_, err = svc.ProbeDiagnose(inst.ID, "fixture_unregistered", nil)
	require.ErrorIs(t, err, ErrBusinessActionForbidden)

	require.Len(t, worker.commands, 6)
	for _, command := range worker.commands {
		assert.Nil(t, command.GetPrincipal(), "既有通用调用和专用查询不能声明用户入口来源")
	}
	assert.Equal(t, "serverops", worker.commands[0].Domain)
	assert.Equal(t, "status", worker.commands[0].Action)
	assert.JSONEq(t, `{"filter":"summary"}`, worker.commands[0].PayloadJson)
	assert.JSONEq(t, `{"taskId":"op","operator":"alice","operatorId":7,"nodeId":"node-uuid-1"}`, worker.commands[1].PayloadJson)
	assert.Equal(t, worker.commands[1].PayloadJson, worker.commands[2].PayloadJson)
	assert.NotEqual(t, worker.commands[1].RequestId, worker.commands[2].RequestId)
	assert.Equal(t, "jbis", worker.commands[3].Domain)
	assert.Equal(t, "manifest", worker.commands[3].Action)
	assert.Empty(t, worker.commands[3].PayloadJson)
	assert.Equal(t, "core", worker.commands[4].Domain)
	assert.Equal(t, "mcp", worker.commands[4].Action)
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, worker.commands[4].PayloadJson)
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"server_status","arguments":{}}}`, worker.commands[5].PayloadJson)
}

// TestBusinessProbe_DevModeBypassesReadOnlyGate 开发模式下 Service 层探针只读门禁同样让路。
//
// MCP 执行器已按 server.dev_mode 放开 arthas 全族与 server_command；Service 层若仍按
// IsReadOnlyProbeInvocation 拒绝，两个入口的口径就不一致（页眉宣称「全部放开」也不成立）。
func TestBusinessProbe_DevModeBypassesReadOnlyGate(t *testing.T) {
	db := newBusinessTestDB(t)
	node := &model.Node{Name: "n-dev", UUID: "node-uuid-dev"}
	require.NoError(t, db.Create(node).Error)
	inst := mkBizInstance(t, db, "biz-dev", node.ID)
	pool := cpgrpc.NewClientPool()
	worker := &businessWorkerStub{}
	pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewBusinessService(db, pool)

	// 非开发模式：门禁仍在，非只读工具被拒且不下发。
	_, err := svc.ProbeDiagnose(inst.ID, "server_command", map[string]any{"command": "say hi"})
	require.ErrorIs(t, err, ErrBusinessActionForbidden)
	require.Empty(t, worker.commands)

	svc.SetDevMode(true)
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"arthas_redefine", map[string]any{"class": "a.B"}},
		{"server_command", map[string]any{"command": "say hi"}},
		{"arthas_execute", map[string]any{"command": "redefine /tmp/x.class; ognl 1+1"}},
	} {
		_, err := svc.ProbeDiagnose(inst.ID, tc.name, tc.args)
		require.NoError(t, err, tc.name)
	}
	require.Len(t, worker.commands, 3, "三条非只读探针调用都该经桥下发")
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"arthas_redefine","arguments":{"class":"a.B"}}}`, worker.commands[0].PayloadJson)
}

// TestBusinessAuditOutcome 只用固定分类表达结果，不把无明确回执的下游错误当成业务失败。
func TestBusinessAuditOutcome(t *testing.T) {
	for _, tc := range []struct{ detail, want string }{
		{"本节点未启用插件桥", BusinessOutcomeUnavailable},
		{"探针未连接", BusinessOutcomeUnavailable},
		{"探针指令执行超时", BusinessOutcomeUnknown},
		{"业务执行异常或超时:TimeoutException", BusinessOutcomeUnknown},
		{"业务执行被中断", BusinessOutcomeUnknown},
		{"下游未分类错误", BusinessOutcomeUnknown},
	} {
		t.Run(tc.detail, func(t *testing.T) {
			result := &BusinessResult{}
			mapBusinessResponse(result, &workerpb.SendPluginCommandResponse{Error: tc.detail})
			ok, outcome := result.AuditOutcome()
			require.False(t, ok)
			require.Equal(t, tc.want, outcome)
		})
	}
}

// TestMapBusinessResponse 覆盖 Worker 响应到透传结果的全降级矩阵（纯函数，免 mock gRPC）。
func TestMapBusinessResponse(t *testing.T) {
	const validJSON = `{"balance":"100.50","currency":"coin"}`

	tests := []struct {
		name          string
		resp          *workerpb.SendPluginCommandResponse
		wantAvailable bool
		wantOutput    bool   // 期望 Output 非 nil
		wantErrSubstr string // 期望 Error 含子串（空=不校验）
	}{
		{name: "nil 响应", resp: nil, wantErrSubstr: "无业务响应"},
		{name: "success=false（域不可用/探针未连）", resp: &workerpb.SendPluginCommandResponse{Success: false, Error: "economy 域不可用"}, wantErrSubstr: "economy 域不可用"},
		{name: "success=false 无 error 文案兜底", resp: &workerpb.SendPluginCommandResponse{Success: false}, wantErrSubstr: "业务动作执行失败"},
		{name: "success + 空 output（即发即忘）", resp: &workerpb.SendPluginCommandResponse{Success: true, Output: ""}, wantAvailable: true},
		{name: "success + 合法 JSON", resp: &workerpb.SendPluginCommandResponse{Success: true, Output: validJSON}, wantAvailable: true, wantOutput: true},
		{name: "success + 非法 JSON 被拦", resp: &workerpb.SendPluginCommandResponse{Success: true, Output: "{not-json"}, wantErrSubstr: "无法解析"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := &BusinessResult{InstanceID: 7, Domain: "economy", Action: "balance"}
			mapBusinessResponse(result, tt.resp)
			assert.Equal(t, tt.wantAvailable, result.Available)
			if tt.wantOutput {
				require.NotNil(t, result.Output)
				var parsed map[string]any
				require.NoError(t, json.Unmarshal(result.Output, &parsed))
				assert.Contains(t, parsed, "balance")
			} else {
				assert.Nil(t, result.Output)
			}
			if tt.wantErrSubstr != "" {
				assert.Contains(t, result.Error, tt.wantErrSubstr)
			}
		})
	}
}

// TestBusinessAuditOutcome_ConfirmedReceiptFailure 确认探针否定回执与传输未知分离：
// 新 Worker 用 outcome=receipt 表明错误来自已收到的业务回执，可安全记为失败。
func TestBusinessAuditOutcome_ConfirmedReceiptFailure(t *testing.T) {
	result := &BusinessResult{}
	mapBusinessResponse(result, &workerpb.SendPluginCommandResponse{Success: false, Error: "参数无效", Outcome: "receipt"})
	ok, outcome := result.AuditOutcome()
	require.False(t, ok)
	require.Equal(t, BusinessOutcomeFailed, outcome)
}
