package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// fakeWorkerClient 假 WorkerServiceClient（CP 预检测试）：仅覆盖预检/注册/启动三方法，
// 其余走嵌入接口（本测试不触达）。
// CreateInstance 默认 Success:true——与真实 Worker 的幂等语义一致（已注册也返回成功）；
// 注册失败场景用 createResp/createErr 显式注入。
type fakeWorkerClient struct {
	workerpb.WorkerServiceClient
	preflightResp *workerpb.InstanceActionResponse
	preflightErr  error
	createResp    *workerpb.CreateInstanceResponse
	createErr     error
}

func (f *fakeWorkerClient) PreflightStartInstance(ctx context.Context, in *workerpb.InstanceActionRequest, opts ...grpc.CallOption) (*workerpb.InstanceActionResponse, error) {
	return f.preflightResp, f.preflightErr
}

func (f *fakeWorkerClient) CreateInstance(ctx context.Context, in *workerpb.CreateInstanceRequest, opts ...grpc.CallOption) (*workerpb.CreateInstanceResponse, error) {
	if f.createErr != nil {
		return &workerpb.CreateInstanceResponse{Success: false, Error: f.createErr.Error()}, f.createErr
	}
	if f.createResp != nil {
		return f.createResp, nil
	}
	return &workerpb.CreateInstanceResponse{Success: true}, nil
}

func (f *fakeWorkerClient) StartInstance(ctx context.Context, in *workerpb.InstanceActionRequest, opts ...grpc.CallOption) (*workerpb.InstanceActionResponse, error) {
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

// newPreflightFixture 建 db + 节点 + 服务（走委托旁路，无异步副作用）+ 一个可启动实例。
func newPreflightFixture(t *testing.T) (*InstanceService, *cpgrpc.ClientPool, *model.Node, *model.Instance) {
	t.Helper()
	db := newNodeTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	node := newTestNode(t, db, "n1")
	pool := cpgrpc.NewClientPool()
	svc := NewInstanceService(db, NewGroupService(db), pool)
	svc.SetDelegateBypassForTest(true)

	inst := &model.Instance{
		NodeID:       node.ID,
		Name:         "preflight-inst",
		Type:         model.InstanceTypeMinecraftJava,
		ProcessType:  model.ProcessTypeDaemon,
		StartCommand: "java -jar server.jar",
		Status:       model.InstanceStatusStopped,
	}
	require.NoError(t, db.Create(inst).Error)
	return svc, pool, node, inst
}

// 节点未连接（空连接池）→ 预检同步返回 ErrNodeOffline，状态不进 STARTING。
func TestStartPreflight_NodeOffline(t *testing.T) {
	svc, _, _, inst := newPreflightFixture(t)

	err := svc.Start(inst.ID)
	require.ErrorIs(t, err, ErrNodeOffline)

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstanceStatusStopped, got.Status)
}

// 预检未过 → 返回 *PreflightError，状态保持 STOPPED（不进 STARTING），statusReason 已写。
func TestStartPreflight_Failed(t *testing.T) {
	svc, pool, node, inst := newPreflightFixture(t)
	pool.SetWorkerClientForTest(node.UUID, &fakeWorkerClient{
		preflightResp: &workerpb.InstanceActionResponse{Success: false, Error: "实例未绑定 JDK 且 PATH 上无可用 java"},
	})

	err := svc.Start(inst.ID)
	var pfErr *PreflightError
	require.ErrorAs(t, err, &pfErr)
	assert.Contains(t, pfErr.Reason, "未绑定 JDK")

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstanceStatusStopped, got.Status, "预检失败状态不得进 STARTING")
	assert.Contains(t, got.StatusReason, "未绑定 JDK", "预检失败原因应写入 statusReason")
}

// 老 Worker 无该 RPC（Unimplemented）→ 跳过预检，正常进入 STARTING（向后兼容）。
func TestStartPreflight_UnimplementedSkips(t *testing.T) {
	svc, pool, node, inst := newPreflightFixture(t)
	pool.SetWorkerClientForTest(node.UUID, &fakeWorkerClient{
		preflightErr: status.Error(codes.Unimplemented, "unknown method PreflightStartInstance"),
	})

	err := svc.Start(inst.ID)
	require.NoError(t, err)

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstanceStatusStarting, got.Status)
}

// 预检通过 → 进入 STARTING，走既有异步启动路径。
func TestStartPreflight_OK(t *testing.T) {
	svc, pool, node, inst := newPreflightFixture(t)
	pool.SetWorkerClientForTest(node.UUID, &fakeWorkerClient{
		preflightResp: &workerpb.InstanceActionResponse{Success: true},
	})

	err := svc.Start(inst.ID)
	require.NoError(t, err)

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstanceStatusStarting, got.Status)
}

// 预检前的幂等重注册失败（如 Worker 侧工作目录不可创建）→ 预检以「重注册失败」根因终止：
// 状态保持 STOPPED、根因写入 statusReason。不得再吞成 Debug 后让预检报下游症状「实例未注册」，
// 那会把「mkdir /app: permission denied」这类一句话根因埋进两台机器的日志时序里。
func TestStartPreflight_RegisterFailedSurfacesRootCause(t *testing.T) {
	svc, pool, node, inst := newPreflightFixture(t)
	pool.SetWorkerClientForTest(node.UUID, &fakeWorkerClient{
		createResp: &workerpb.CreateInstanceResponse{
			Success: false,
			Error:   "创建工作目录失败: mkdir /app: permission denied",
		},
		preflightResp: &workerpb.InstanceActionResponse{
			Success: false,
			Error:   "实例未注册: " + inst.UUID,
		},
	})

	err := svc.Start(inst.ID)
	var pfErr *PreflightError
	require.ErrorAs(t, err, &pfErr)
	assert.Contains(t, pfErr.Reason, "启动前实例重注册失败", "应报重注册根因")
	assert.Contains(t, pfErr.Reason, "permission denied", "根因需包含 Worker 返回的原始错误")
	assert.NotContains(t, pfErr.Reason, "实例未注册", "不得报下游症状误导排障")

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstanceStatusStopped, got.Status, "重注册失败状态不得进 STARTING")
	assert.Contains(t, got.StatusReason, "启动前实例重注册失败", "根因应写入 statusReason")
}

// 代理无启用后端注册 → 启动前拦截返回 *PreflightError（杜绝 BungeeCord「No servers defined」崩溃），
// 状态保持 STOPPED、原因写入 statusReason；该校验先于节点连通/Worker RPC（空连接池也应命中）。
func TestStartPreflight_ProxyNoBackends(t *testing.T) {
	svc, _, _, inst := newPreflightFixture(t)
	require.NoError(t, svc.db.Model(inst).Update("role", model.InstanceRoleProxy).Error)

	err := svc.Start(inst.ID)
	var pfErr *PreflightError
	require.ErrorAs(t, err, &pfErr)
	assert.Contains(t, pfErr.Reason, "No servers defined")

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstanceStatusStopped, got.Status, "代理无后端预检失败状态不得进 STARTING")
	assert.Contains(t, got.StatusReason, "后端", "无后端原因应写入 statusReason")
}

// 代理有启用后端注册 → 放行到 Worker 预检 RPC（fake 放行 → STARTING）。
func TestStartPreflight_ProxyWithBackendPasses(t *testing.T) {
	svc, pool, node, inst := newPreflightFixture(t)
	require.NoError(t, svc.db.Model(inst).Update("role", model.InstanceRoleProxy).Error)

	backend := &model.Instance{
		NodeID: node.ID, Name: "backend-1", Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar server.jar",
		Status: model.InstanceStatusStopped, Role: model.InstanceRoleBackend,
	}
	require.NoError(t, svc.db.Create(backend).Error)
	require.NoError(t, svc.db.Create(&model.ServerRegistration{
		ProxyID: inst.ID, BackendID: backend.ID, Alias: "b1", Enabled: true,
	}).Error)

	pool.SetWorkerClientForTest(node.UUID, &fakeWorkerClient{
		preflightResp: &workerpb.InstanceActionResponse{Success: true},
	})

	err := svc.Start(inst.ID)
	require.NoError(t, err)

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstanceStatusStarting, got.Status)
}

// 重启路径与启动同栈守卫（真机回归：代理后端注册被清空后点「重启」绕过启动预检，
// BungeeCord 读到空 servers 立崩、JVM 非 daemon 线程残留假活成僵尸）。
func TestRestartPreflight_ProxyNoBackends(t *testing.T) {
	svc, _, _, inst := newPreflightFixture(t)
	require.NoError(t, svc.db.Model(inst).Updates(map[string]any{
		"role": model.InstanceRoleProxy, "status": model.InstanceStatusRunning,
	}).Error)

	err := svc.Restart(inst.ID)
	var pfErr *PreflightError
	require.ErrorAs(t, err, &pfErr, "重启无后端代理必须被预检拦截")
	assert.Contains(t, pfErr.Reason, "No servers defined")

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	assert.Equal(t, model.InstanceStatusRunning, got.Status, "拦截后状态保持原样，不得进 STOPPING")
}

// 重启损毁实例同样被拦（与 Start 的 DAMAGED 守卫一致）。
func TestRestartPreflight_DamagedRejected(t *testing.T) {
	svc, _, _, inst := newPreflightFixture(t)
	require.NoError(t, svc.db.Model(inst).Update("status", model.InstanceStatusDamaged).Error)

	err := svc.Restart(inst.ID)
	var pfErr *PreflightError
	require.ErrorAs(t, err, &pfErr)
	assert.Contains(t, pfErr.Reason, "损毁")
}

// Worker 的内存准入失败要在状态迁移前返回，面板保留在服状态并能解释拒绝原因。
func TestRestartPreflight_DaemonMemoryRefusalPreservesRunning(t *testing.T) {
	svc, pool, node, inst := newPreflightFixture(t)
	defer svc.Shutdown()
	require.NoError(t, svc.db.Model(inst).Update("status", model.InstanceStatusRunning).Error)
	for _, reason := range []string{
		"无法确认 cgroup 硬限，拒绝启动或重启",
		"用户组内存不足（memory.high）",
		"用户组内存压力过高（PSI full avg10=16.79%）",
	} {
		pool.SetWorkerClientForTest(node.UUID, &fakeWorkerClient{
			preflightResp: &workerpb.InstanceActionResponse{Success: false, Error: reason},
		})
		var rejected *PreflightError
		require.ErrorAs(t, svc.Restart(inst.ID), &rejected)
		require.Equal(t, reason, rejected.Reason)
		got, err := svc.GetByID(inst.ID)
		require.NoError(t, err)
		require.Equal(t, model.InstanceStatusRunning, got.Status)
		require.Equal(t, reason, got.StatusReason)
	}
}
