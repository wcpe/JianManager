package service

import (
	"context"
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type captureInstanceUpdateWorker struct {
	workerpb.WorkerServiceClient
	requests  []*workerpb.CreateInstanceRequest
	events    []string
	createErr error
}

func (f *captureInstanceUpdateWorker) CreateInstance(_ context.Context, req *workerpb.CreateInstanceRequest, _ ...grpc.CallOption) (*workerpb.CreateInstanceResponse, error) {
	f.requests = append(f.requests, req)
	f.events = append(f.events, "create")
	if f.createErr != nil {
		return nil, f.createErr
	}
	return &workerpb.CreateInstanceResponse{Success: true}, nil
}

func (f *captureInstanceUpdateWorker) RestartInstance(_ context.Context, _ *workerpb.InstanceActionRequest, _ ...grpc.CallOption) (*workerpb.InstanceActionResponse, error) {
	f.events = append(f.events, "restart")
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

func newInstanceUpdateSyncDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	// 关闭底层连接：共享内存库在最后一个连接关闭后才释放。不关就长期占着句柄，
	// 整包跑时累积数百个未释放的库，后续用例的 AutoMigrate（要写锁）会长时间等锁
	// ——表现为「单个用例秒过、整包随机卡住」，且每次卡住的用例都不一样。
	if sqlDB, derr := db.DB(); derr == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.Instance{}, &model.NodeJDK{}))
	return db
}

// TestInstanceUpdate_SyncsLaunchSpecToOnlineWorker 验证：保存启动命令、JDK、环境变量、
// autoRestart 后，CP 必须把数据库中的最新完整规格幂等同步给当前在线 Worker。
func TestInstanceUpdate_SyncsLaunchSpecToOnlineWorker(t *testing.T) {
	db := newInstanceUpdateSyncDB(t)
	node := &model.Node{UUID: "node-instance-sync-update", Name: "instance-sync-node", Host: "127.0.0.1", Status: model.NodeStatusOnline, OS: "linux"}
	require.NoError(t, db.Create(node).Error)
	jdk := &model.NodeJDK{NodeID: node.ID, Vendor: "Temurin", MajorVersion: 21, Version: "21.0.4", Arch: "amd64", Path: "/opt/jdk-21"}
	require.NoError(t, db.Create(jdk).Error)
	inst := &model.Instance{
		NodeID: node.ID, Name: "instance-sync", Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDaemon, StartCommand: "old-command", WorkDir: "var/servers/instance-sync",
		Status: model.InstanceStatusRunning,
	}
	require.NoError(t, db.Create(inst).Error)

	worker := &captureInstanceUpdateWorker{}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewInstanceService(db, NewGroupService(db), pool)
	t.Cleanup(svc.Shutdown)

	command := "  java   -jar   new.jar  "
	autoRestart := true
	env := map[string]string{"JAVA_TOOL_OPTIONS": "-Xmx2G"}
	updated, err := svc.Update(inst.ID, UpdateInstanceFields{
		StartCommand: &command,
		JDKID:        &jdk.ID,
		EnvVars:      &env,
		AutoRestart:  &autoRestart,
	})
	require.NoError(t, err)
	require.Len(t, worker.requests, 1)

	req := worker.requests[0]
	require.Equal(t, "java -Dsun.stdout.encoding=UTF-8 -Dsun.stderr.encoding=UTF-8 -Dstdout.encoding=UTF-8 -Dstderr.encoding=UTF-8   -jar   new.jar", req.StartCommand, "同步给在线 Worker 的启动命令应固定控制台编码")
	require.Equal(t, "/opt/jdk-21", req.JdkPath)
	require.Equal(t, env, req.EnvVars)
	require.True(t, req.AutoRestart)

	worker.events = nil
	svc.delegateToWorker(updated, "restart")
	require.Equal(t, []string{"create", "restart"}, worker.events, "重启 RPC 前必须先重注册最新规格")
}

// TestDelegateRestart_StopsWhenLaunchSpecRegistrationFails 验证最新规格注册失败时必须取消重启，
// 避免 Worker 继续用缓存旧规格拉起实例，并把明确中文原因写入状态。
func TestDelegateRestart_StopsWhenLaunchSpecRegistrationFails(t *testing.T) {
	db := newInstanceUpdateSyncDB(t)
	node := &model.Node{UUID: "node-instance-sync-restart-fail", Name: "instance-sync-fail", Host: "127.0.0.1", Status: model.NodeStatusOnline, OS: "linux"}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{NodeID: node.ID, Name: "instance-sync-fail", Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDaemon, StartCommand: "new-command", WorkDir: "var/servers/instance-sync-fail",
		Status: model.InstanceStatusStopping}
	require.NoError(t, db.Create(inst).Error)

	worker := &captureInstanceUpdateWorker{createErr: errors.New("模拟规格同步失败")}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewInstanceService(db, NewGroupService(db), pool)
	t.Cleanup(svc.Shutdown)

	svc.delegateToWorker(inst, "restart")
	require.Equal(t, []string{"create"}, worker.events, "注册失败后不得调用 RestartInstance")

	got, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	require.Equal(t, model.InstanceStatusStopping, got.Status, "未派发重启不能冒称服务器已崩溃，等待心跳收敛")
	require.Contains(t, got.StatusReason, "重启前同步最新启动规格失败")
}

// TestInstanceUpdate_RejectsInvalidLaunchSpec 验证结构化启动规格必须先通过创建同款校验，
// 否则数据库会保存后续克隆/启动都无法解析或派生命令的坏 JSON。
func TestInstanceUpdate_RejectsInvalidLaunchSpec(t *testing.T) {
	db := newInstanceUpdateSyncDB(t)
	node := &model.Node{UUID: "node-invalid-launchspec", Name: "invalid-launchspec-node", Host: "127.0.0.1", Status: model.NodeStatusOnline, OS: "linux"}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{NodeID: node.ID, Name: "invalid-launchspec", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar server.jar", WorkDir: "var/servers/invalid-launchspec"}
	require.NoError(t, db.Create(inst).Error)
	svc := NewInstanceService(db, NewGroupService(db), cpgrpc.NewClientPool())
	t.Cleanup(svc.Shutdown)

	badJSON := `{"memoryMb":2048,"coreJar":"server.jar"`
	_, err := svc.Update(inst.ID, UpdateInstanceFields{LaunchSpec: &badJSON})
	require.ErrorIs(t, err, ErrInvalidLaunchSpec)

	missingJar := `{"memoryMb":2048}`
	_, err = svc.Update(inst.ID, UpdateInstanceFields{LaunchSpec: &missingJar})
	require.ErrorIs(t, err, ErrInvalidLaunchSpec)

	clear := ""
	_, err = svc.Update(inst.ID, UpdateInstanceFields{LaunchSpec: &clear})
	require.NoError(t, err, "显式清空 launchSpec 的既有语义必须保留")
}

// TestInstanceUpdate_LaunchSpecOnlyRederivesStartCommand 验证只改结构化启动规格时
// 派生命令必须写回 start_command——否则 Worker 下发沿用旧命令,重启后规格不生效。
func TestInstanceUpdate_LaunchSpecOnlyRederivesStartCommand(t *testing.T) {
	db := newInstanceUpdateSyncDB(t)
	node := &model.Node{UUID: "node-launchspec-rederive", Name: "launchspec-rederive-node", Host: "127.0.0.1", Status: model.NodeStatusOnline, OS: "linux"}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{NodeID: node.ID, Name: "launchspec-rederive", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar old.jar", WorkDir: "var/servers/launchspec-rederive"}
	require.NoError(t, db.Create(inst).Error)
	svc := NewInstanceService(db, NewGroupService(db), cpgrpc.NewClientPool())
	t.Cleanup(svc.Shutdown)

	spec := `{"memoryMb":2048,"coreJar":"new.jar"}`
	updated, err := svc.Update(inst.ID, UpdateInstanceFields{LaunchSpec: &spec})
	require.NoError(t, err)
	require.NotEqual(t, "java -jar old.jar", updated.StartCommand, "派生命令必须取代旧命令")
	require.Contains(t, updated.StartCommand, "new.jar")
	require.Contains(t, updated.StartCommand, "2048")

	var persisted model.Instance
	require.NoError(t, db.First(&persisted, inst.ID).Error)
	require.Equal(t, updated.StartCommand, persisted.StartCommand, "派生命令必须落库, Worker 下发读取的是持久化命令")
}
