package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// failingDownloadWorker 下载核心必失败的 worker 替身（失败路径）。
type failingDownloadWorker struct {
	fakeProvisionWorker
}

func (f *failingDownloadWorker) DownloadCore(_ context.Context, in *workerpb.DownloadCoreRequest, _ ...grpc.CallOption) (*workerpb.DownloadCoreResponse, error) {
	return &workerpb.DownloadCoreResponse{Success: false, Error: "下载超时：源站 200KB/s 挂了"}, nil
}

// newProvisionServerHarness 建 provision 异步测试基座：spongevilla 假源（免 paper API）+ 任务表。
//
// 默认带一份已缓存并设为全局默认的 ServerProbe 版本：建服默认安装探针，
// 没有可解析版本会直接失败（这正是「静默降级」被消除后的预期行为）。
// 测「没有探针版本」的失败路径时用 newProvisionServerHarnessWithoutProbe。
func newProvisionServerHarness(t *testing.T, worker workerpb.WorkerServiceClient) (*ProvisionService, *TaskService, *model.Node, func()) {
	t.Helper()
	return newProvisionServerHarnessWithProbe(t, worker, true)
}

func newProvisionServerHarnessWithoutProbe(t *testing.T, worker workerpb.WorkerServiceClient) (*ProvisionService, *TaskService, *model.Node, func()) {
	t.Helper()
	return newProvisionServerHarnessWithProbe(t, worker, false)
}

func newProvisionServerHarnessWithProbe(t *testing.T, worker workerpb.WorkerServiceClient, withProbe bool) (*ProvisionService, *TaskService, *model.Node, func()) {
	t.Helper()
	db := newInstanceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.TaskLog{}, &model.Notification{}))
	// 子测试名含 "/"（t.Name() 形如 Parent/case），而节点 UUID 会进探针下载 token 的 scope，
	// 那里明确拒绝含路径分隔符的 UUID（防路径穿越）——故此处先归一成合法标识。
	nodeUUID := "node-provision-server-" + strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
	node := &model.Node{UUID: nodeUUID, Status: model.NodeStatusOnline, OS: "linux"}
	require.NoError(t, db.Create(node).Error)

	coreRepo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/spongevanilla/maven-metadata.xml" {
			_, _ = w.Write([]byte(`<metadata><versioning><versions><version>1.21.1-12.0.4-RC2665</version></versions></versioning></metadata>`))
			return
		}
		http.NotFound(w, r)
	}))

	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	instSvc := NewInstanceService(db, NewGroupService(db), pool)
	coreSvc := &CoreService{client: coreRepo.Client(), base: coreRepo.URL, spongeBase: coreRepo.URL}
	var artifacts *ArtifactVersionService
	if withProbe {
		artifacts = seedCachedServerProbe(t, db)
	}
	svc := NewProvisionService(db, pool, instSvc, coreSvc, nil, artifacts)
	taskSvc := NewTaskService(db)
	svc.SetTaskService(taskSvc)
	return svc, taskSvc, node, coreRepo.Close
}

// seedCachedServerProbe 在给定库上准备一个已缓存、且为全局默认的 ServerProbe 版本。
func seedCachedServerProbe(t *testing.T, db *gorm.DB) *ArtifactVersionService {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.ArtifactPackage{}, &model.ArtifactSource{}, &model.ArtifactVersion{}, &model.Asset{}, &model.PlatformSetting{}))
	// 探针下载地址必须是 Worker 可回拉的绝对地址：测试里给一个固定的公共基址，
	// 与真机「平台设置里填了 platform.public_base_url」同口径。
	require.NoError(t, db.Create(&model.PlatformSetting{Key: SettingKeyPlatformPublicBaseURL, Value: "https://cp.example.test"}).Error)
	root, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	assets := NewAssetService(db, root)
	artifacts := NewArtifactVersionService(db, assets)
	pkg, source, err := artifacts.EnsureDefaultServerProbe()
	require.NoError(t, err)
	asset, err := assets.Ingest(strings.NewReader("serverprobe-cached"), IngestParams{
		Type: model.AssetTypeServerProbe, Name: "ServerProbe", Version: "0.9.0", Filename: "ServerProbe-0.9.0.jar",
	})
	require.NoError(t, err)
	now := time.Now()
	version := &model.ArtifactVersion{
		PackageID: pkg.ID, SourceID: source.ID, Version: "0.9.0", ReleaseRef: "v0.9.0",
		AssetName: "ServerProbe-0.9.0.jar", ExpectedSHA256: asset.SHA256,
		SourceURL: "https://github.example/ServerProbe-0.9.0.jar", AssetID: asset.ID, CachedAt: &now,
	}
	require.NoError(t, db.Create(version).Error)
	require.NoError(t, artifacts.SetPackageDefaultVersion(pkg.ID, version.ID))
	return artifacts
}

// TestProvisionServerAsync_InstallProbePolicy 覆盖探针安装策略的三种结果：
// ① 默认安装：任务成功并把版本下发到 Worker；
// ② 显式关闭：任务成功但绝不调用探针下发；
// ③ 没有可用版本：任务失败并给出可操作原因，而不是「建服成功但没探针」。
func TestProvisionServerAsync_InstallProbePolicy(t *testing.T) {
	t.Run("默认安装并下发", func(t *testing.T) {
		worker := &fakeProvisionWorker{}
		svc, taskSvc, node, done := newProvisionServerHarness(t, worker)
		defer done()

		_, taskID, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
			NodeID: node.ID, Name: "probe-default", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 1024,
		}, 1)
		require.NoError(t, err)
		require.Equal(t, model.TaskStateSucceeded, waitTaskTerminal(t, taskSvc, taskID).State)
		require.NotNil(t, worker.probe, "默认必须安装探针")
		require.Equal(t, "0.9.0", worker.probe.Version)
		require.NotEmpty(t, worker.probe.DownloadUrl)
	})

	t.Run("显式关闭不安装", func(t *testing.T) {
		worker := &fakeProvisionWorker{}
		svc, taskSvc, node, done := newProvisionServerHarness(t, worker)
		defer done()

		disabled := false
		_, taskID, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
			NodeID: node.ID, Name: "probe-off", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 1024,
			InstallProbe: &disabled,
		}, 1)
		require.NoError(t, err)
		require.Equal(t, model.TaskStateSucceeded, waitTaskTerminal(t, taskSvc, taskID).State)
		require.Nil(t, worker.probe, "installProbe=false 时不得下发探针")
	})

	t.Run("没有可用版本时失败", func(t *testing.T) {
		worker := &fakeProvisionWorker{}
		// 基座仍带制品库（只是没有版本），再把来源换成不可达，制造「同步失败且无版本可退」。
		svc, taskSvc, node, done := newProvisionServerHarness(t, worker)
		defer done()
		svc.artifacts.SetProvider(model.ArtifactProviderGitHubRelease, failingReleaseProvider{})
		require.NoError(t, svc.db.Model(&model.ArtifactPackage{}).Where("key = ?", model.ServerProbePackageKey).
			Update("default_version_id", 0).Error)
		require.NoError(t, svc.db.Where("package_id = ?", 1).Delete(&model.ArtifactVersion{}).Error)

		inst, taskID, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
			NodeID: node.ID, Name: "probe-missing", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 1024,
		}, 1)
		require.NoError(t, err)
		task := waitTaskTerminal(t, taskSvc, taskID)
		require.Equal(t, model.TaskStateFailed, task.State)
		require.Contains(t, task.Error, "ServerProbe")
		require.Nil(t, worker.probe)

		var got model.Instance
		require.NoError(t, svc.db.First(&got, inst.ID).Error)
		require.True(t, strings.HasPrefix(got.StatusReason, "搭建未完成："))
	})
}

// failingReleaseProvider 模拟来源不可达（同步失败）。
type failingReleaseProvider struct{}

func (failingReleaseProvider) ListVersions(_ context.Context, _ model.ArtifactSource) ([]ArtifactRelease, error) {
	return nil, errors.New("来源不可达")
}

func waitTaskTerminal(t *testing.T, taskSvc *TaskService, taskID string) model.Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		task, _, err := taskSvc.Get(nil, taskID)
		require.NoError(t, err)
		if task.State.IsTerminal() {
			return *task
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("任务未在期限内进入终态")
	return model.Task{}
}

// TestProvisionServerAsync_SucceedsViaTask 异步搭建：立即返回实例+任务，后台完成任务终态 succeeded。
func TestProvisionServerAsync_SucceedsViaTask(t *testing.T) {
	svc, taskSvc, node, done := newProvisionServerHarness(t, &fakeProvisionWorker{})
	defer done()

	inst, taskID, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
		NodeID: node.ID, Name: "async-ok", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 1024,
	}, 1)
	require.NoError(t, err)
	require.NotNil(t, inst)
	require.NotEmpty(t, taskID, "异步模式必须返回 taskId")

	task := waitTaskTerminal(t, taskSvc, taskID)
	require.Equal(t, model.TaskStateSucceeded, task.State)
	require.Equal(t, model.TaskKindProvision, task.Kind)
}

// TestProvisionServerAsync_FailureVisible 下载失败：任务 failed 带错误链 + 实例 statusReason
// 标注「搭建未完成」——空壳实例为什么不可用一目了然（核心验收）。
func TestProvisionServerAsync_FailureVisible(t *testing.T) {
	svc, taskSvc, node, done := newProvisionServerHarness(t, &failingDownloadWorker{})
	defer done()

	inst, taskID, err := svc.ProvisionServerAsync(context.Background(), ProvisionServerRequest{
		NodeID: node.ID, Name: "async-fail", CoreType: "spongevanilla", MCVersion: "1.21.1", MemoryMb: 1024,
	}, 1)
	require.NoError(t, err, "同步段应成功（失败在后台任务）")

	task := waitTaskTerminal(t, taskSvc, taskID)
	require.Equal(t, model.TaskStateFailed, task.State)
	require.Contains(t, task.Error, "下载超时", "任务错误应含底层原因")

	var got model.Instance
	require.NoError(t, svc.db.First(&got, inst.ID).Error)
	require.True(t, strings.HasPrefix(got.StatusReason, "搭建未完成："), "statusReason 应标注空壳原因，实际 %q", got.StatusReason)
}

// TestStart_BlockedWhileProvisionInFlight 核心还在下载（provision 任务未终态）时启动被拒。
// 真机复现：异步化后实例秒回 STOPPED 可点启动，点了得 Invalid or corrupt jarfile。
func TestStart_BlockedWhileProvisionInFlight(t *testing.T) {
	db := newInstanceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.TaskLog{}, &model.Notification{}))
	node := &model.Node{UUID: "node-gate", Status: model.NodeStatusOnline, OS: "linux"}
	require.NoError(t, db.Create(node).Error)
	pool := cpgrpc.NewClientPool()
	instSvc := NewInstanceService(db, NewGroupService(db), pool)

	inst := &model.Instance{Name: "prov-gate", NodeID: node.ID, Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar server.jar", Status: model.InstanceStatusStopped}
	require.NoError(t, db.Create(inst).Error)

	// 关联本实例的 running provision 任务 → 启动应被拒。
	require.NoError(t, db.Create(&model.Task{TaskID: "t-prov", NodeID: node.ID, InstanceID: inst.ID,
		Kind: model.TaskKindProvision, State: model.TaskStateRunning}).Error)

	err := instSvc.Start(inst.ID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "搭建中")

	// 任务终态后放行（改 succeeded，闸不再拦；后续因节点未连接在委托层失败，但不再是搭建中错误）。
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", "t-prov").
		Update("state", model.TaskStateSucceeded).Error)
	if err := instSvc.Start(inst.ID); err != nil {
		require.NotContains(t, err.Error(), "搭建中", "任务终态后不应再被搭建中闸拦")
	}
}
