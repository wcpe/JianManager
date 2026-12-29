package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func newProbeUpdateTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	// 关闭底层连接：共享内存库在最后一个连接关闭后才释放。不关就长期占着句柄，
	// 整包跑时累积数百个未释放的库，后续用例的 AutoMigrate（要写锁）会长时间等锁
	// ——表现为「单个用例秒过、整包随机卡住」，且每次卡住的用例都不一样。
	if sqlDB, derr := db.DB(); derr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	require.NoError(t, db.AutoMigrate(
		&model.Instance{}, &model.Node{}, &model.Network{}, &model.NetworkMember{}, &model.GroupInstance{},
	))
	return db
}

func mkProbeInstance(t *testing.T, db *gorm.DB, name string, nodeID uint) *model.Instance {
	t.Helper()
	inst := &model.Instance{
		Name: name, NodeID: nodeID, Type: model.InstanceTypeMinecraftJava,
		Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDaemon,
		StartCommand: "x", Status: model.InstanceStatusStopped, ProbePort: 29940,
	}
	require.NoError(t, db.Create(inst).Error)
	return inst
}

// TestProbeUpdate_Status_NotFound 实例不存在返回 gorm.ErrRecordNotFound。
func TestProbeUpdate_Status_NotFound(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)

	_, err := svc.Status(999)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// TestProbeUpdate_Status_ConnAndVersion 未关联节点时无法确认在线，
// 未配置制品库时明确报告不可下发，lastPushedAt 推送前为 nil。
func TestProbeUpdate_Status_ConnAndVersion(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	inst := mkProbeInstance(t, db, "smp", 1)

	st, err := svc.Status(inst.ID)
	require.NoError(t, err)
	require.False(t, st.ProbeConnected)
	require.Nil(t, st.LastPushedAt, "未推送过 lastPushedAt 应为 nil")
	require.False(t, st.EmbeddedAvailable)
	require.Equal(t, "制品版本库未配置", st.VersionError)
	require.Equal(t, inst.UUID, st.InstanceUUID)
}

// 面板重启时探针与 Worker 的桥仍在线，玩家事件名册尚未建立。
// 连接取自当前会话，运行版本只认插件自报，不回填桥协议版本或下发目标。
func TestProbeUpdate_StatusAfterPanelRestart(t *testing.T) {
	worker := &bridgeFakeWorker{statusResp: &workerpb.QueryBridgeStatusResponse{}}
	bridge, inst, _ := newBridgeFixture(t, worker)
	svc := NewProbeUpdateService(bridge.db, bridge.pool, nil, seedCachedServerProbe(t, bridge.db))
	for i, tc := range []struct {
		connected   bool
		success     bool
		payload     string
		wantVersion string
	}{
		{true, true, `{"version":"2","pluginVersion":"1.2.3"}`, "1.2.3"},
		{true, true, `{"version":"2"}`, ""},
		{true, false, "", ""},
		{false, true, `{"pluginVersion":"1.2.3"}`, ""},
	} {
		worker.statusResp.Connected = tc.connected
		worker.statusResp.Success = tc.success
		worker.statusResp.StatusJson = tc.payload
		st, err := svc.Status(inst.ID)
		require.NoError(t, err)
		require.Equal(t, tc.connected, st.ProbeConnected)
		require.Equal(t, i+1, worker.statusCalls)
		require.Equal(t, "0.9.0", st.Version)
		require.Empty(t, st.VersionError)
		body, err := json.Marshal(st)
		require.NoError(t, err)
		var response map[string]any
		require.NoError(t, json.Unmarshal(body, &response))
		if tc.wantVersion == "" {
			require.NotContains(t, response, "runningVersion")
		} else {
			require.Equal(t, tc.wantVersion, response["runningVersion"])
		}
	}
}

// TestProbeUpdate_LastPushed 标记推送后 Status 的 lastPushedAt 非空且接近当前时间。
func TestProbeUpdate_LastPushed(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	inst := mkProbeInstance(t, db, "smp", 1)

	before := time.Now().Add(-time.Second)
	svc.markPushed(inst.UUID)

	st, err := svc.Status(inst.ID)
	require.NoError(t, err)
	require.NotNil(t, st.LastPushedAt)
	require.True(t, st.LastPushedAt.After(before))
}

// TestProbeUpdate_NotEmbedded 未配置制品库时 Update/Batch 返回 ErrProbeNotEmbedded。
func TestProbeUpdate_NotEmbedded(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	inst := mkProbeInstance(t, db, "smp", 1)

	_, err := svc.Update(inst.ID)
	require.ErrorIs(t, err, ErrProbeNotEmbedded)

	_, err = svc.Batch(ProbeUpdateBatchRequest{IDs: []uint{inst.ID}}, nil, false, nil)
	require.ErrorIs(t, err, ErrProbeNotEmbedded)
}

// TestProbeUpdate_ResolveTargets_Skipped 请求 IDs 中不存在的实例计入 skipped（存在性隐藏）；
// 不适用的实例走 excluded 而非 skipped。
func TestProbeUpdate_ResolveTargets_Skipped(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	a := mkProbeInstance(t, db, "a", 1)
	b := mkProbeInstance(t, db, "b", 1)

	// 请求 3 个 id，其中一个不存在 → skipped=1。
	insts, skipped, excluded, err := svc.resolveTargets(ProbeUpdateBatchRequest{IDs: []uint{a.ID, b.ID, 9999}}, nil, false)
	require.NoError(t, err)
	require.Len(t, insts, 2)
	require.Equal(t, 1, skipped)
	require.Empty(t, excluded, "全部适用，无排除项")
}

// TestProbeUpdate_ResolveTargets_ScopeIsolation 越权实例被资源隔离剔除并计入 skipped。
func TestProbeUpdate_ResolveTargets_ScopeIsolation(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	a := mkProbeInstance(t, db, "a", 1)
	b := mkProbeInstance(t, db, "b", 1)

	// scope=true 且仅 a 可见：请求 a+b → 命中 a，b 越权计入 skipped。
	insts, skipped, _, err := svc.resolveTargets(
		ProbeUpdateBatchRequest{IDs: []uint{a.ID, b.ID}}, []uint{a.ID}, true)
	require.NoError(t, err)
	require.Len(t, insts, 1)
	require.Equal(t, a.ID, insts[0].ID)
	require.Equal(t, 1, skipped)

	// 空可见集合（scope=true, scopeIDs 空）→ 强制空结果。
	insts, _, _, err = svc.resolveTargets(
		ProbeUpdateBatchRequest{IDs: []uint{a.ID}}, nil, true)
	require.NoError(t, err)
	require.Len(t, insts, 0)
}

// TestProbeUpdate_ResolveTargets_Filter filter 模式按节点/状态/角色筛选。
func TestProbeUpdate_ResolveTargets_Filter(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	mkProbeInstance(t, db, "n1-a", 1)
	mkProbeInstance(t, db, "n1-b", 1)
	mkProbeInstance(t, db, "n2-a", 2)

	nodeID := uint(1)
	f := ProbeUpdateBatchFilter{NodeID: &nodeID}
	insts, skipped, _, err := svc.resolveTargets(ProbeUpdateBatchRequest{Filter: &f}, nil, false)
	require.NoError(t, err)
	require.Len(t, insts, 2, "仅节点 1 的两个实例命中")
	require.Equal(t, 0, skipped, "filter 模式 skipped 恒为 0")
}

// TestProbeUpdate_Update_RejectsProxy 真机回归（对 BungeeCord 代理点「更新探针」失败且原因被吞）：
// ServerProbe 是 Bukkit 插件，代理端无法加载——代理实例单发推送直接拒绝并带明确原因，
// 不再走完整推送链路后在依赖预置阶段才失败。守卫置于内嵌检查之前（不依赖内嵌产物可测）。
func TestProbeUpdate_Update_RejectsProxy(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	proxy := &model.Instance{
		Name: "lobby", NodeID: 1, Type: model.InstanceTypeMinecraftJava,
		Role: model.InstanceRoleProxy, ProcessType: model.ProcessTypeDaemon,
		StartCommand: "x", Status: model.InstanceStatusRunning,
	}
	require.NoError(t, db.Create(proxy).Error)

	_, err := svc.Update(proxy.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "代理实例不适用", "拒绝原因必须明确指向代理不适用")
}

// TestProbeUpdate_DeployVersionTo_RejectsMissingProbePortWithoutSvc守卫：
// probe_port=0 的实例（导入/历史）在未注入 instanceSvc 时，部署必须明确拒绝，
// 绝不写出 `port: 0` 的探针配置（探针绑 OS 随机端口 → 监控永无数据的静默断链）。
func TestProbeUpdate_DeployVersionTo_RejectsMissingProbePortWithoutSvc(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	inst := mkProbeInstance(t, db, "imported", 1)
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", inst.ID).Update("probe_port", 0).Error)
	inst.ProbePort = 0

	err := svc.deployVersionTo(inst, &model.ArtifactVersion{}, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "未分配探针端口", "拒绝原因必须明确指向缺失端口")
}

// TestProbeUpdate_DeployVersionTo_AutoAllocatesProbePort补口主路径：
// 注入 instanceSvc 后，probe_port=0 的实例在部署前自动补分配端口、落库并刷新传入实例，
// 随后链路继续推进到 Worker 下发阶段（此处 pool 无 Worker，停在「未连接」而非端口错误）。
func TestProbeUpdate_DeployVersionTo_AutoAllocatesProbePort(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	pool := cpgrpc.NewClientPool()
	svc := NewProbeUpdateService(db, pool, nil)
	svc.SetInstanceService(NewInstanceService(db, nil, pool))
	inst := mkProbeInstance(t, db, "imported", 1)
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", inst.ID).Update("probe_port", 0).Error)
	inst.ProbePort = 0

	err := svc.deployVersionTo(inst, &model.ArtifactVersion{}, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "缺少关联节点", "应越过端口守卫推进到 Worker 下发阶段（测试未建 Node 行）")

	require.Positive(t, inst.ProbePort, "传入实例应已被补分配探针端口")
	var fresh model.Instance
	require.NoError(t, db.First(&fresh, inst.ID).Error)
	require.Equal(t, inst.ProbePort, fresh.ProbePort, "端口应已持久化到实例记录")

	// 再次部署：端口已就位，幂等（不再重复分配——仍停在 Worker 下发阶段）。
	err = svc.deployVersionTo(inst, &model.ArtifactVersion{}, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "缺少关联节点")
}

// TestEnsureProbePort_Idempotent 已有端口实例直返 changed=false，不改任何状态。
func TestEnsureProbePort_Idempotent(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	pool := cpgrpc.NewClientPool()
	isvc := NewInstanceService(db, nil, pool)
	inst := mkProbeInstance(t, db, "smp", 1)

	changed, err := isvc.EnsureProbePort(inst)
	require.NoError(t, err)
	require.False(t, changed, "已有端口应幂等直返")
	require.Equal(t, 29940, inst.ProbePort)
}

// TestProbeUpdate_ResolveTargets_SkipsProxy 批量目标解析排除代理实例：IDs 模式回传明确原因
// （excluded），filter 模式在 SQL 侧排除。
func TestProbeUpdate_ResolveTargets_SkipsProxy(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	backend := mkProbeInstance(t, db, "smp", 1)
	proxy := &model.Instance{
		Name: "gate", NodeID: 1, Type: model.InstanceTypeMinecraftJava,
		Role: model.InstanceRoleProxy, ProcessType: model.ProcessTypeDaemon,
		StartCommand: "x", Status: model.InstanceStatusRunning,
	}
	require.NoError(t, db.Create(proxy).Error)

	insts, skipped, excluded, err := svc.resolveTargets(ProbeUpdateBatchRequest{IDs: []uint{backend.ID, proxy.ID}}, nil, false)
	require.NoError(t, err)
	require.Len(t, insts, 1, "代理被排除，仅后端命中")
	require.Equal(t, backend.ID, insts[0].ID)
	require.Equal(t, 0, skipped, "命中的代理不计 skipped（skipped 仅表示未命中）")
	require.Len(t, excluded, 1, "被排除的代理带明确原因回传")
	require.Equal(t, proxy.ID, excluded[0].InstanceID)
	require.Contains(t, excluded[0].Reason, "代理实例不适用")

	insts, _, _, err = svc.resolveTargets(ProbeUpdateBatchRequest{}, nil, false)
	require.NoError(t, err)
	for _, in := range insts {
		require.NotEqual(t, model.InstanceRoleProxy, in.Role, "filter 模式亦不得纳入代理")
	}
}

// TestProbeUpdate_Update_RejectsNonApplicable：不适用探针的实例（Beacon/通用二进制，及历史
// 误记 type=minecraft_java 的 Beacon）单发推送直接拒绝并带明确原因，不再推入无效 Bukkit jar。
func TestProbeUpdate_Update_RejectsNonApplicable(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)

	cases := []struct {
		name     string
		inst     *model.Instance
		wantWord string
	}{
		{
			name: "Beacon",
			inst: &model.Instance{
				Name: "beacon", NodeID: 1, Type: model.InstanceTypeGeneric,
				Role: model.InstanceRoleBeacon, ProcessType: model.ProcessTypeDaemon,
				StartCommand: "x", Status: model.InstanceStatusStopped,
			},
			wantWord: "Beacon 实例不适用",
		},
		{
			name: "通用二进制",
			inst: &model.Instance{
				Name: "bin", NodeID: 1, Type: model.InstanceTypeGeneric,
				Role: model.InstanceRoleUniversal, ProcessType: model.ProcessTypeDaemon,
				StartCommand: "x", Status: model.InstanceStatusStopped,
			},
			wantWord: "通用二进制实例不适用",
		},
		{
			name: "历史误配 Beacon（type=minecraft_java）",
			inst: &model.Instance{
				Name: "legacy-beacon", NodeID: 1, Type: model.InstanceTypeMinecraftJava,
				Role: model.InstanceRoleBeacon, ProcessType: model.ProcessTypeDaemon,
				StartCommand: "x", Status: model.InstanceStatusStopped,
			},
			wantWord: "Beacon 实例不适用",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Create(tc.inst).Error)
			_, err := svc.Update(tc.inst.ID)
			require.Error(t, err, "不适用实例必须拒绝而非推入无效 jar")
			require.Contains(t, err.Error(), tc.wantWord)
		})
	}
}

// TestProbeUpdate_ResolveTargets_SkipsNonApplicable：IDs 模式批量目标解析排除代理/Beacon/通用
// 二进制，被排除者回传类型+原因（excluded），不再静默 skipped；filter 模式 SQL 侧排除。
func TestProbeUpdate_ResolveTargets_SkipsNonApplicable(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	svc := NewProbeUpdateService(db, cpgrpc.NewClientPool(), nil)
	backend := mkProbeInstance(t, db, "smp", 1)
	beacon := &model.Instance{
		Name: "beacon", NodeID: 1, Type: model.InstanceTypeGeneric,
		Role: model.InstanceRoleBeacon, ProcessType: model.ProcessTypeDaemon,
		StartCommand: "x", Status: model.InstanceStatusStopped,
	}
	bin := &model.Instance{
		Name: "bin", NodeID: 1, Type: model.InstanceTypeGeneric,
		Role: model.InstanceRoleUniversal, ProcessType: model.ProcessTypeDaemon,
		StartCommand: "x", Status: model.InstanceStatusStopped,
	}
	require.NoError(t, db.Create(beacon).Error)
	require.NoError(t, db.Create(bin).Error)

	insts, skipped, excluded, err := svc.resolveTargets(
		ProbeUpdateBatchRequest{IDs: []uint{backend.ID, beacon.ID, bin.ID}}, nil, false)
	require.NoError(t, err)
	require.Len(t, insts, 1, "仅适用探针的实例命中")
	require.Equal(t, backend.ID, insts[0].ID)
	require.Equal(t, 0, skipped, "命中但不适用属于 excluded，不是 skipped")
	require.Len(t, excluded, 2, "被排除的 beacon/binary 各有一条带原因的记录")
	byID := map[uint]string{}
	for _, ex := range excluded {
		byID[ex.InstanceID] = ex.Reason
	}
	require.Contains(t, byID[beacon.ID], "Beacon 实例不适用")
	require.Contains(t, byID[bin.ID], "通用二进制实例不适用")
	for _, ex := range excluded {
		require.NotContains(t, ex.Reason, "不存在", "原因必须具体，不能是笼统的跳过")
	}

	// filter 模式不得纳入不适用实例。
	insts, _, _, err = svc.resolveTargets(ProbeUpdateBatchRequest{}, nil, false)
	require.NoError(t, err)
	for _, in := range insts {
		require.True(t, model.IsProbeApplicable(in.Type, in.Role), "filter 模式亦不得纳入不适用实例")
	}
}

// TestApplyProbeApplicableScope_NullRoleIncludednit：role 为 NULL 的历史行不应被
// `role NOT IN (…)` 的三值逻辑误排除，须与 model.IsProbeApplicable 同口径（视为适用）。
func TestApplyProbeApplicableScope_NullRoleIncluded(t *testing.T) {
	db := newProbeUpdateTestDB(t)
	node := &model.Node{Name: "n", Host: "127.0.0.1", Secret: "s"}
	require.NoError(t, db.Create(node).Error)
	// 直接写 NULL role（绕过模型的 default:universal），复刻历史/异常行。
	require.NoError(t, db.Exec(
		`INSERT INTO instances (uuid, node_id, name, type, role, process_type, status, start_command, probe_port, created_at, updated_at)
		 VALUES ('null-role', ?, 'legacy', 'minecraft_java', NULL, 'direct', 'STOPPED', 'x', 29940, datetime('now'), datetime('now'))`,
		node.ID,
	).Error)

	var got []model.Instance
	require.NoError(t, applyProbeApplicableScope(db.Model(&model.Instance{})).Find(&got).Error)
	require.Len(t, got, 1, "role IS NULL 的历史行应被视为适用探针，不被 SQL 误排除")
	require.True(t, model.IsProbeApplicable(got[0].Type, got[0].Role), "SQL 判定与 Go 判定同口径")
}

type probeDeployWorker struct {
	bridgeFakeWorker
	deployments int
	deployErr   error
	reject      bool
}

func (w *probeDeployWorker) DeployServerProbe(_ context.Context, _ *workerpb.DeployServerProbeRequest, _ ...grpc.CallOption) (*workerpb.DeployServerProbeResponse, error) {
	w.deployments++
	if w.deployErr != nil {
		return nil, w.deployErr
	}
	if w.reject {
		return &workerpb.DeployServerProbeResponse{Success: false, Error: "rejected"}, nil
	}
	return &workerpb.DeployServerProbeResponse{Success: true}, nil
}

func TestProbeUpdateDoesNotWaitForBridge(t *testing.T) {
	b, inst, node := newBridgeFixture(t, nil)
	require.NoError(t, b.db.Model(inst).Update("probe_port", 29585).Error)
	svc := NewProbeUpdateService(b.db, b.pool, nil, seedCachedServerProbe(t, b.db))
	worker := &probeDeployWorker{}
	worker.statusErr = context.DeadlineExceeded
	b.pool.SetWorkerClientForTest(node.UUID, worker)
	res, err := svc.UpdateWithBaseURL(inst.ID, "https://cp.example.test")
	require.NoError(t, err)
	require.True(t, res.Deployed)
	require.Equal(t, 1, worker.deployments)
	require.Zero(t, worker.statusCalls, "写入回执不能被桥查询阻塞")
	data, err := json.Marshal(res)
	require.NoError(t, err)
	require.NotContains(t, string(data), "probeConnected")
	status, err := svc.Status(inst.ID)
	require.NoError(t, err)
	require.True(t, status.ConnectionUnknown)
	require.NotNil(t, status.LastPushedAt)
	require.Equal(t, 1, worker.statusCalls)
}

func TestProbeUpdateUnknownVersusDisconnected(t *testing.T) {
	b, inst, node := newBridgeFixture(t, nil)
	svc := NewProbeUpdateService(b.db, b.pool, nil, seedCachedServerProbe(t, b.db))
	check := func(connected, unknown bool) {
		t.Helper()
		st, err := svc.Status(inst.ID)
		require.NoError(t, err)
		require.Equal(t, connected, st.ProbeConnected)
		require.Equal(t, unknown, st.ConnectionUnknown)
		require.Equal(t, "0.9.0", st.Version)
	}
	check(false, true)
	worker := &bridgeFakeWorker{statusErr: context.DeadlineExceeded}
	b.pool.SetWorkerClientForTest(node.UUID, worker)
	check(false, true)
	worker.statusErr = nil
	worker.statusResp = &workerpb.QueryBridgeStatusResponse{Success: false, Connected: false}
	check(false, true)
	worker.statusResp = &workerpb.QueryBridgeStatusResponse{Success: true, Connected: false}
	check(false, false)
	worker.statusResp = &workerpb.QueryBridgeStatusResponse{Success: false, Connected: true, Error: "timeout"}
	check(true, false)
}

func TestProbeUpdateRequiresExplicitReceipt(t *testing.T) {
	b, inst, node := newBridgeFixture(t, nil)
	require.NoError(t, b.db.Model(inst).Update("probe_port", 29585).Error)
	svc := NewProbeUpdateService(b.db, b.pool, nil, seedCachedServerProbe(t, b.db))
	worker := &probeDeployWorker{deployErr: context.DeadlineExceeded}
	b.pool.SetWorkerClientForTest(node.UUID, worker)
	result, err := svc.UpdateWithBaseURL(inst.ID, "https://cp.example.test")
	require.Nil(t, result)
	require.ErrorIs(t, err, ErrProbeDeploymentUnconfirmed)
	require.Nil(t, svc.lastPushedAt(inst.UUID))
	worker.deployErr = nil
	worker.reject = true
	_, err = svc.UpdateWithBaseURL(inst.ID, "https://cp.example.test")
	require.ErrorContains(t, err, "rejected")
	require.NotErrorIs(t, err, ErrProbeDeploymentUnconfirmed)
	require.Zero(t, worker.statusCalls)
}
