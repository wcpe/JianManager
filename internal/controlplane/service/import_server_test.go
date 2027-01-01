package service

import (
	"context"
	"errors"
	"strings"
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

// fakeImportWorker 伪 Worker：记录导入相关 RPC 调用并按预置应答。
type fakeImportWorker struct {
	workerpb.WorkerServiceClient
	inspectResp  *workerpb.InspectServerDirResponse
	inspectPaths []string
	importReqs   []*workerpb.ImportServerDirRequest
	importResp   *workerpb.ImportServerDirResponse
	beforeMove   func()
	resynced     []*workerpb.CreateInstanceRequest
	created      []*workerpb.CreateInstanceRequest
	removed      []*workerpb.RemoveInstanceRequest
	// adoptedInPlace 记录“不重启收养”的调用（导入流程会自动收养目录里的活进程）。
	// adoptInPlaceResp 为 nil 时回“无活进程”——多数导入用例的目录本来就是停着的，
	// 那是正常结果（导入成 STOPPED），不是错误。
	adoptedInPlace   []string
	adoptInPlaceResp *workerpb.InstanceActionResponse
}

// AdoptInPlaceRuntime 不重启地收养外部进程（导入后自动调）。
func (f *fakeImportWorker) AdoptInPlaceRuntime(_ context.Context, req *workerpb.InstanceActionRequest, _ ...grpc.CallOption) (*workerpb.InstanceActionResponse, error) {
	f.adoptedInPlace = append(f.adoptedInPlace, req.InstanceUuid)
	if f.adoptInPlaceResp != nil {
		return f.adoptInPlaceResp, nil
	}
	return &workerpb.InstanceActionResponse{Success: false, Error: "工作目录下没有可收养的活进程"}, nil
}

func (f *fakeImportWorker) InspectServerDir(_ context.Context, req *workerpb.InspectServerDirRequest, _ ...grpc.CallOption) (*workerpb.InspectServerDirResponse, error) {
	f.inspectPaths = append(f.inspectPaths, req.Path)
	if f.inspectResp == nil {
		return nil, errors.New("inspect 未预置")
	}
	return f.inspectResp, nil
}

func (f *fakeImportWorker) ImportServerDir(_ context.Context, req *workerpb.ImportServerDirRequest, _ ...grpc.CallOption) (*workerpb.ImportServerDirResponse, error) {
	f.importReqs = append(f.importReqs, req)
	if f.beforeMove != nil {
		f.beforeMove()
	}
	if f.importResp == nil {
		return nil, errors.New("import 未预置")
	}
	return f.importResp, nil
}

func (f *fakeImportWorker) CreateInstance(_ context.Context, req *workerpb.CreateInstanceRequest, _ ...grpc.CallOption) (*workerpb.CreateInstanceResponse, error) {
	f.created = append(f.created, req)
	return &workerpb.CreateInstanceResponse{Success: true}, nil
}

func (f *fakeImportWorker) RemoveInstance(_ context.Context, req *workerpb.RemoveInstanceRequest, _ ...grpc.CallOption) (*workerpb.RemoveInstanceResponse, error) {
	f.removed = append(f.removed, req)
	return &workerpb.RemoveInstanceResponse{Success: true, WorkDirSkipped: req.SkipWorkDir}, nil
}

func (f *fakeImportWorker) ResyncInstances(_ context.Context, req *workerpb.ResyncInstancesRequest, _ ...grpc.CallOption) (*workerpb.ResyncInstancesResponse, error) {
	f.resynced = append(f.resynced, req.Instances...)
	return &workerpb.ResyncInstancesResponse{Registered: int32(len(req.Instances))}, nil
}

func paperInspectResp() *workerpb.InspectServerDirResponse {
	return &workerpb.InspectServerDirResponse{
		Success: true,
		Jars: []*workerpb.ImportJarCandidate{
			{Path: "paper-1.20.4-497.jar", Size: 4096, MainClassHint: "io.papermc.paperclip.Main"},
			{Path: "plugins/Essentials.jar", Size: 128},
		},
		Jdks: []*workerpb.ImportJdkCandidate{
			{Path: `D:\legacy\srv\jre-17`, Vendor: "temurin", Version: "17.0.10", MajorVersion: 17, Arch: "x64"},
		},
		ServerPort:   25577,
		EulaAccepted: true,
		PropsFound:   true,
	}
}

func newImportEnv(t *testing.T) (*ImportServerService, *fakeImportWorker, *gorm.DB, *model.Node) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	// 关闭底层连接：共享内存库在最后一个连接关闭后才释放。不关就长期占着句柄，
	// 整包跑时累积数百个未释放的库，后续用例的 AutoMigrate（要写锁）会长时间等锁
	// ——表现为「单个用例秒过、整包随机卡住」，且每次卡住的用例都不一样。
	if sqlDB, derr := db.DB(); derr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	require.NoError(t, db.AutoMigrate(&model.Instance{}, &model.Node{}, &model.NodeJDK{},
		&model.GroupInstance{}, &model.InstanceGroupMember{}, &model.ServerRegistration{}, &model.NetworkMember{},
		&model.Backup{}, &model.InstanceSnapshot{}))

	pool := cpgrpc.NewClientPool()
	instSvc := NewInstanceService(db, nil, pool)
	t.Cleanup(instSvc.Shutdown)
	svc := NewImportServerService(db, pool, instSvc)

	node := &model.Node{UUID: "import-node", Name: "import-node", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	worker := &fakeImportWorker{inspectResp: paperInspectResp()}
	pool.SetWorkerClientForTest(node.UUID, worker)
	return svc, worker, db, node
}

// Inspect 透传 Worker 探测结果。
func TestImportInspect_ProxiesWorker(t *testing.T) {
	svc, worker, _, node := newImportEnv(t)

	res, err := svc.Inspect(context.Background(), node.ID, `D:\legacy\srv`)
	require.NoError(t, err)
	require.Len(t, res.Jars, 2)
	assert.Equal(t, "paper-1.20.4-497.jar", res.Jars[0].Path)
	assert.Equal(t, 25577, res.ServerPort)
	assert.True(t, res.EulaAccepted)
	require.Len(t, worker.inspectPaths, 1)
}

// Inspect：Worker 守卫拒绝 → ErrImportRejected（供路由映射 4xx）。
func TestImportInspect_WorkerGuardRejection(t *testing.T) {
	svc, worker, _, node := newImportEnv(t)
	worker.inspectResp = &workerpb.InspectServerDirResponse{Success: false, Error: "无法访问: 不存在"}

	_, err := svc.Inspect(context.Background(), node.ID, `D:\nope`)
	require.ErrorIs(t, err, ErrImportRejected)
	assert.Contains(t, err.Error(), "无法访问")
}

// 就地导入：实例工作目录=原目录绝对路径 + 就地标记 + 端口沿用探测值 + 结构化启动派生命令 +
// 勾选的 JDK 登记为 managed=false。
func TestImportServer_InPlace(t *testing.T) {
	svc, worker, db, node := newImportEnv(t)

	inst, _, err := svc.Import(context.Background(), ImportServerRequest{
		NodeID:           node.ID,
		Path:             `D:\legacy\srv`,
		Mode:             "in_place",
		Name:             "老服",
		JarPath:          "paper-1.20.4-497.jar",
		MemoryMb:         2048,
		RegisterJdkPaths: []string{`D:\legacy\srv\jre-17`},
	})
	require.NoError(t, err)

	assert.Equal(t, `D:\legacy\srv`, inst.WorkDir, "就地模式工作目录必须是原目录绝对路径")
	assert.True(t, inst.WorkDirInPlace)
	assert.Equal(t, model.InstanceTypeMinecraftJava, inst.Type)
	assert.Equal(t, model.ProcessTypeDaemon, inst.ProcessType)
	assert.Equal(t, 25577, inst.ServerPort, "端口沿用探测值")
	assert.Contains(t, inst.StartCommand, "paper-1.20.4-497.jar", "结构化启动应派生 java 命令")
	assert.Contains(t, inst.StartCommand, "-Xmx2048M")
	assert.Empty(t, worker.importReqs, "就地模式不应调 ImportServerDir（no-op 在 CP 侧短路）")

	var jdks []model.NodeJDK
	require.NoError(t, db.Where("node_id = ?", node.ID).Find(&jdks).Error)
	require.Len(t, jdks, 1)
	assert.Equal(t, `D:\legacy\srv\jre-17`, jdks[0].Path)
	assert.False(t, jdks[0].Managed, "导入登记的 JDK 必须是外部登记语义（managed=false）")
	assert.Equal(t, 17, jdks[0].MajorVersion)
}

// 搬迁导入：调 ImportServerDir（slug 与实例名派生一致），工作目录=托管区相对路径、无就地标记。
func TestImportServer_Migrate(t *testing.T) {
	svc, worker, _, node := newImportEnv(t)
	worker.beforeMove = func() { require.Empty(t, worker.created, "同步搬迁也不能先注册") }
	worker.importResp = &workerpb.ImportServerDirResponse{Success: true, WorkDir: `D:\data\var\servers\old-web-x`, Moved: true}

	inst, _, err := svc.Import(context.Background(), ImportServerRequest{
		NodeID:  node.ID,
		Path:    `D:\legacy\srv`,
		Mode:    "migrate",
		Name:    "old-web",
		JarPath: "paper-1.20.4-497.jar",
	})
	require.NoError(t, err)

	require.Len(t, worker.importReqs, 1)
	require.Empty(t, inst.ImportState)
	require.Len(t, worker.created, 1)
	assert.Equal(t, "migrate", worker.importReqs[0].Mode)
	assert.True(t, strings.HasPrefix(worker.importReqs[0].TargetSlug, "old-web-"), "slug 应由实例名派生: %s", worker.importReqs[0].TargetSlug)

	assert.False(t, inst.WorkDirInPlace)
	assert.Equal(t, "var/servers/"+worker.importReqs[0].TargetSlug, inst.WorkDir, "搬迁模式落托管区相对路径（便携）")
}

// jarPath 必须在探测候选内（防任意路径注入结构化启动）。
// 生产装配启用任务中心。Worker 一旦收到注册就会 MkdirAll，先注册会让搬迁永远撞上已存在的目录。
func TestImportServer_AsyncMigrationOwnsDirectoryOnlyAfterMove(t *testing.T) {
	for _, moved := range []bool{true, false} {
		label := "success"
		if !moved {
			label = "occupied"
		}
		t.Run(label, func(t *testing.T) {
			svc, worker, db, node := newImportEnv(t)
			require.NoError(t, db.AutoMigrate(&model.Task{}, &model.TaskLog{}, &model.Notification{}))
			svc.SetTaskService(NewTaskService(db))
			entered, release := make(chan struct{}), make(chan struct{})
			worker.beforeMove = func() { close(entered); <-release }
			worker.importResp = &workerpb.ImportServerDirResponse{Success: moved, Moved: moved, Error: "目标目录已存在"}
			inst, taskID, err := svc.Import(context.Background(), ImportServerRequest{
				NodeID: node.ID, Path: "/legacy/server", Mode: "migrate", Name: "legacy", JarPath: "paper-1.20.4-497.jar",
			})
			require.NoError(t, err)
			require.NotEmpty(t, taskID)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("搬迁任务没有开始")
			}
			assert.Contains(t, inst.StatusReason, "导入中")
			assert.Empty(t, worker.created, "搬迁前不得预建目标目录")
			svc.instance.ResyncNode(node.UUID)
			assert.Empty(t, worker.resynced, "Worker 重连也不能预建目标目录")
			assert.Error(t, svc.instance.EnsureRegistered(inst))
			assert.Error(t, svc.instance.Start(inst.ID))
			assert.ErrorIs(t, svc.instance.Delete(inst.ID), ErrImportPending)
			assert.Empty(t, worker.removed)
			close(release)
			want := model.TaskStateSucceeded
			if !moved {
				want = model.TaskStateFailed
			}
			waitTaskState(t, svc.tasks, taskID, want)
			current, err := svc.instance.GetByID(inst.ID)
			require.NoError(t, err)
			if moved {
				assert.Empty(t, current.ImportState)
				assert.Empty(t, current.StatusReason)
				require.Len(t, worker.created, 1)
				assert.Equal(t, "var/servers/"+worker.importReqs[0].TargetSlug, worker.created[0].WorkDir)
			} else {
				assert.Equal(t, model.ImportStateFailed, current.ImportState)
				assert.Contains(t, current.StatusReason, "导入未完成")
				assert.Error(t, svc.instance.Start(inst.ID))
				assert.Error(t, svc.instance.Restart(inst.ID))
				svc.instance.ResyncNode(node.UUID)
				assert.Empty(t, worker.resynced)
				assert.Empty(t, worker.created)
			}
			require.NoError(t, svc.instance.Delete(inst.ID))
			require.Len(t, worker.removed, 1)
			assert.Equal(t, !moved, worker.removed[0].SkipWorkDir, "失败的导入不能取得目标目录的删除权")
		})
	}
}

func TestImportServer_RejectsUnknownJar(t *testing.T) {
	svc, _, _, node := newImportEnv(t)

	_, _, err := svc.Import(context.Background(), ImportServerRequest{
		NodeID: node.ID, Path: `D:\legacy\srv`, Mode: "in_place", Name: "x",
		JarPath: "../../evil.jar",
	})
	require.ErrorIs(t, err, ErrImportRejected)
	assert.Contains(t, err.Error(), "候选")
}

// registerJdkPaths 不在探测候选内的路径跳过（不落库）；重复导入同一 JDK 不重复登记。
func TestImportServer_JdkRegistrationGuards(t *testing.T) {
	svc, _, db, node := newImportEnv(t)
	require.NoError(t, db.Create(&model.NodeJDK{
		NodeID: node.ID, Vendor: "temurin", MajorVersion: 17, Version: "17.0.10", Arch: "x64",
		Path: `D:\legacy\srv\jre-17`, Managed: false,
	}).Error)

	_, _, err := svc.Import(context.Background(), ImportServerRequest{
		NodeID: node.ID, Path: `D:\legacy\srv`, Mode: "in_place", Name: "y",
		JarPath:          "paper-1.20.4-497.jar",
		RegisterJdkPaths: []string{`D:\legacy\srv\jre-17`, `D:\not\a\candidate`},
	})
	require.NoError(t, err)

	var count int64
	require.NoError(t, db.Model(&model.NodeJDK{}).Where("node_id = ?", node.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count, "已登记不重复、非候选跳过")
}

// 端到端锁死（关键守则）：删除就地实例时 CP 必须显式传 skip_work_dir=true；
// 非就地实例不传。
func TestDeleteInPlaceInstanceSendsSkipWorkDir(t *testing.T) {
	svc, worker, db, node := newImportEnv(t)

	inst, _, err := svc.Import(context.Background(), ImportServerRequest{
		NodeID: node.ID, Path: `D:\legacy\srv`, Mode: "in_place", Name: "老服",
		JarPath: "paper-1.20.4-497.jar",
	})
	require.NoError(t, err)

	require.NoError(t, svc.instance.Delete(inst.ID))
	require.Len(t, worker.removed, 1)
	assert.True(t, worker.removed[0].SkipWorkDir, "就地实例删除必须显式指示 Worker 跳过目录删除")

	// 对照：普通实例不带 skip 标记。
	normal := &model.Instance{NodeID: node.ID, Name: "normal", Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar server.jar",
		Status: model.InstanceStatusStopped, WorkDir: "var/servers/normal-12345678"}
	require.NoError(t, db.Create(normal).Error)
	require.NoError(t, svc.instance.Delete(normal.ID))
	require.Len(t, worker.removed, 2)
	assert.False(t, worker.removed[1].SkipWorkDir)
}

// 节点不存在 / 未连接的错误面。
func TestImportServer_NodeErrors(t *testing.T) {
	svc, _, db, _ := newImportEnv(t)

	_, err := svc.Inspect(context.Background(), 9999, `D:\x`)
	require.ErrorIs(t, err, ErrNodeNotFound)

	offline := &model.Node{UUID: "offline-node", Name: "offline", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s"}
	require.NoError(t, db.Create(offline).Error)
	_, err = svc.Inspect(context.Background(), offline.ID, `D:\x`)
	require.ErrorIs(t, err, ErrNodeOffline)
}

func TestRecoverInterruptedImportsProtectsReservedDirectories(t *testing.T) {
	svc, worker, db, node := newImportEnv(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	for _, item := range []struct{ name, state, reason string }{
		{"pending", model.ImportStatePending, ""},
		{"legacy", "", importPendingReason},
		{"occupied", "", "导入未完成：目标目录已存在"},
		{"normal", "", ""},
	} {
		inst := &model.Instance{Name: item.name, NodeID: node.ID, ImportState: item.state, StatusReason: item.reason, Type: model.InstanceTypeMinecraftJava,
			ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar server.jar", WorkDir: "var/servers/" + item.name}
		require.NoError(t, db.Create(inst).Error)
	}
	require.NoError(t, db.Create(&model.Task{TaskID: "move", NodeID: node.ID, InstanceID: 1, Kind: model.TaskKindImport, State: model.TaskStateRunning}).Error)
	require.NoError(t, RecoverInterruptedImports(db))
	require.NoError(t, RecoverInterruptedImports(db))
	var task model.Task
	require.NoError(t, db.First(&task).Error)
	require.Equal(t, model.TaskStateFailed, task.State)
	svc.instance.ResyncNode(node.UUID)
	require.Len(t, worker.resynced, 1)
	require.Equal(t, "normal", worker.resynced[0].Name)
	var failed []model.Instance
	require.NoError(t, db.Where("import_state = ?", model.ImportStateFailed).Find(&failed).Error)
	require.Len(t, failed, 3)
	for _, inst := range failed {
		require.NoError(t, svc.instance.Delete(inst.ID))
		require.True(t, worker.removed[len(worker.removed)-1].SkipWorkDir)
	}
}

func TestImportServer_TaskRegistrationFailureDoesNotMove(t *testing.T) {
	svc, worker, db, node := newImportEnv(t)
	// 模拟任务中心无法写入。导入记录没有目录所有权，仍可安全移除。
	svc.SetTaskService(NewTaskService(db))
	_, _, err := svc.Import(context.Background(), ImportServerRequest{
		NodeID: node.ID, Path: "/legacy/server", Mode: "migrate", Name: "queue-failure", JarPath: "paper-1.20.4-497.jar",
	})
	require.ErrorContains(t, err, "任务登记失败")
	require.Empty(t, worker.importReqs)
	require.Empty(t, worker.created)
	var inst model.Instance
	require.NoError(t, db.First(&inst).Error)
	require.Equal(t, model.ImportStateFailed, inst.ImportState)
	require.NoError(t, svc.instance.Delete(inst.ID))
	require.True(t, worker.removed[0].SkipWorkDir)
}

func sampleMigration(t *testing.T, nodeID uint) ImportServerRequest {
	t.Helper()
	return ImportServerRequest{NodeID: nodeID, Path: t.TempDir(), Name: "migrating", Mode: "migrate", JarPath: "paper-1.20.4-497.jar", MemoryMb: 1024}
}

func TestImportServer_PortConflictNeverMovesSource(t *testing.T) {
	s, worker, db, node := newImportEnv(t)
	require.NoError(t, db.Create(&model.Instance{NodeID: node.ID, Name: "existing", UUID: "existing-port", ServerPort: 25577}).Error)
	worker.importResp = &workerpb.ImportServerDirResponse{Success: true, Moved: true}
	_, _, err := s.Import(t.Context(), sampleMigration(t, node.ID))
	require.ErrorIs(t, err, ErrInstancePortConflict)
	require.Empty(t, worker.importReqs)
	require.Empty(t, worker.created)
}

func TestImportServer_ReservedDirectorySurvivesEarlyStart(t *testing.T) {
	s, worker, db, node := newImportEnv(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	// 在任务写入之前，预检、人工复核或重连都不能接管预留目录。
	inst, err := s.createImportedInstance(sampleMigration(t, node.ID), []byte(`{"memoryMb":1024,"coreJar":"server.jar"}`),
		&ImportInspectResult{ServerPort: 25577}, "var/servers/opening")
	require.NoError(t, err)
	require.Equal(t, model.ImportStatePending, inst.ImportState)
	require.Error(t, s.instance.Start(inst.ID))
	require.Error(t, s.instance.Restart(inst.ID))
	require.Error(t, s.instance.AdoptForeignRuntime(inst.ID))
	_, err = s.instance.Update(inst.ID, UpdateInstanceFields{})
	require.ErrorIs(t, err, ErrImportNotReady)
	_, err = NewCloneService(db, s.pool, s.instance, nil).Clone(t.Context(), inst.ID, CloneInstanceRequest{DryRun: true})
	require.Error(t, err)
	observed, err := s.instance.RecheckLifecycle(t.Context(), inst.ID)
	require.NoError(t, err)
	require.Equal(t, inst.StatusReason, observed.StatusReason)
	s.instance.updateStatusReasonOnly(inst.ID, "状态复核")
	s.instance.ResyncNode(node.UUID)
	require.Empty(t, worker.created)
	require.Empty(t, worker.resynced)
	require.ErrorIs(t, s.instance.Delete(inst.ID), ErrImportPending)
	require.Empty(t, worker.removed)
	require.NoError(t, RecoverInterruptedImports(db))
	s.instance.updateStatusReasonOnly(inst.ID, "复核已结束")
	require.NoError(t, s.instance.Delete(inst.ID))
	require.Len(t, worker.removed, 1)
	require.True(t, worker.removed[0].SkipWorkDir)
}

func TestImportedProxyRequiresMatchingPreviewAndPreservesFiles(t *testing.T) {
	svc, w, db, node := newImportEnv(t)
	w.inspectResp = &workerpb.InspectServerDirResponse{Success: true, ProxyKind: "velocity", DetectedPlatform: "velocity", ServerPort: 25577, Jars: []*workerpb.ImportJarCandidate{{Path: "server.jar", MinimumJava: 25}}}
	req := ImportServerRequest{NodeID: node.ID, Mode: "in_place", Name: "test-proxy", Path: t.TempDir(), JarPath: "server.jar", ExpectedPort: 25577, MemoryMb: 1024}
	_, _, e := svc.Import(t.Context(), req)
	require.ErrorIs(t, e, ErrImportRejected)
	req.ExpectedProxy = "velocity"
	jdk := model.NodeJDK{NodeID: node.ID, MajorVersion: 21}
	require.NoError(t, db.Create(&jdk).Error)
	req.JDKID = jdk.ID
	_, _, e = svc.Import(t.Context(), req)
	require.ErrorIs(t, e, ErrImportRejected)
	require.NoError(t, db.Model(&jdk).Update("major_version", 25).Error)
	i, _, e := svc.Import(t.Context(), req)
	require.NoError(t, e)
	require.Equal(t, model.InstanceRoleProxy, i.Role)
	require.Equal(t, model.InstanceKindProxy, i.Kind)
	require.Equal(t, "velocity", i.ImportedProxyKind)
	_, e = (&ProxyService{db: db}).syncProxyDetailed(i.ID)
	require.ErrorContains(t, e, "未自动写入")
}
