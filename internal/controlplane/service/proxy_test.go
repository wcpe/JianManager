package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gopkg.in/yaml.v3"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type fakeProxyWorkerCore struct {
	workerpb.WorkerServiceClient
	created  *workerpb.CreateInstanceRequest
	download *workerpb.DownloadCoreRequest
	configs  map[string]map[string]string
}

func (f *fakeProxyWorkerCore) CreateInstance(_ context.Context, req *workerpb.CreateInstanceRequest, _ ...grpc.CallOption) (*workerpb.CreateInstanceResponse, error) {
	f.created = req
	return &workerpb.CreateInstanceResponse{Success: true}, nil
}

func (f *fakeProxyWorkerCore) DownloadCore(_ context.Context, req *workerpb.DownloadCoreRequest, _ ...grpc.CallOption) (*workerpb.DownloadCoreResponse, error) {
	f.download = req
	return &workerpb.DownloadCoreResponse{Success: true, Size: 12345}, nil
}

func (f *fakeProxyWorkerCore) ReadConfig(_ context.Context, req *workerpb.ReadConfigRequest, _ ...grpc.CallOption) (*workerpb.ReadConfigResponse, error) {
	if f.configs == nil || f.configs[req.InstanceUuid] == nil {
		return &workerpb.ReadConfigResponse{Path: req.Path, Content: ""}, nil
	}
	return &workerpb.ReadConfigResponse{Path: req.Path, Content: f.configs[req.InstanceUuid][req.Path]}, nil
}

func (f *fakeProxyWorkerCore) WriteConfig(_ context.Context, req *workerpb.WriteConfigRequest, _ ...grpc.CallOption) (*workerpb.WriteConfigResponse, error) {
	if f.configs == nil {
		f.configs = make(map[string]map[string]string)
	}
	if f.configs[req.InstanceUuid] == nil {
		f.configs[req.InstanceUuid] = make(map[string]string)
	}
	f.configs[req.InstanceUuid][req.Path] = req.Content
	return &workerpb.WriteConfigResponse{Success: true}, nil
}

// ResyncInstances 支撑「创建后即时注册」钩子：幂等空实现并按条数回报 registered，
// 生产路径的语义（真 Worker 的 ResyncInstances）不受影响；缺此方法会让嵌入空接口的
// 测试替身在钩子调用处直接 nil 解引用 panic。
func (f *fakeProxyWorkerCore) ResyncInstances(_ context.Context, req *workerpb.ResyncInstancesRequest, _ ...grpc.CallOption) (*workerpb.ResyncInstancesResponse, error) {
	return &workerpb.ResyncInstancesResponse{Registered: int32(len(req.GetInstances()))}, nil
}

type blockingProxyWorker struct {
	fakeProxyWorkerCore
	started chan struct{}
	release chan struct{}
}

func (f *blockingProxyWorker) DownloadCore(ctx context.Context, req *workerpb.DownloadCoreRequest, _ ...grpc.CallOption) (*workerpb.DownloadCoreResponse, error) {
	f.download = req
	close(f.started)
	select {
	case <-f.release:
		return &workerpb.DownloadCoreResponse{Success: true, Size: 12345}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type failingProxyWorker struct {
	fakeProxyWorkerCore
	removed   chan *workerpb.RemoveInstanceRequest
	removeErr string
}

func (f *failingProxyWorker) DownloadCore(_ context.Context, req *workerpb.DownloadCoreRequest, _ ...grpc.CallOption) (*workerpb.DownloadCoreResponse, error) {
	f.download = req
	return &workerpb.DownloadCoreResponse{Success: false, Error: "代理核心下载中断"}, nil
}

func (f *failingProxyWorker) RemoveInstance(_ context.Context, req *workerpb.RemoveInstanceRequest, _ ...grpc.CallOption) (*workerpb.RemoveInstanceResponse, error) {
	f.removed <- req
	if f.removeErr != "" {
		return &workerpb.RemoveInstanceResponse{Success: false, Error: f.removeErr}, nil
	}
	return &workerpb.RemoveInstanceResponse{Success: true}, nil
}

func newAsyncProxyService(t *testing.T, worker workerpb.WorkerServiceClient) (*ProxyService, *TaskService, *model.Node, func()) {
	t.Helper()
	db := newJDKTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ServerRegistration{}, &model.Task{}, &model.TaskLog{}, &model.Notification{}))
	pool := cpgrpc.NewClientPool()
	core := NewCoreService()
	core.base = fakeProxyPaperCoreRepo(t)
	instanceSvc := NewInstanceService(db, NewGroupService(db), pool)
	regSvc := NewRegistrationService(db)
	proxySvc := NewProxyService(db, pool, instanceSvc, core, regSvc)
	regSvc.SetSyncer(proxySvc)
	taskSvc := NewTaskService(db)
	proxySvc.SetTaskService(taskSvc)
	node := &model.Node{UUID: "proxy-async-node-" + t.Name(), Name: "proxy-async-node", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	pool.SetWorkerClientForTest(node.UUID, worker)
	return proxySvc, taskSvc, node, instanceSvc.Shutdown
}

func TestProvisionProxyAsync_DetachesFromRequestContext(t *testing.T) {
	worker := &blockingProxyWorker{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	proxySvc, taskSvc, node, done := newAsyncProxyService(t, worker)
	defer done()

	requestCtx, cancelRequest := context.WithCancel(context.Background())
	startedAt := time.Now()
	result, err := proxySvc.ProvisionProxyAsync(requestCtx, ProvisionProxyRequest{
		NodeID: node.ID, Name: "async-velocity", ProxyType: "velocity", Version: "3.3.0-SNAPSHOT", MemoryMb: 1024,
	}, 7)
	require.NoError(t, err)
	require.Less(t, time.Since(startedAt), time.Second, "POST 同步段不应等待核心下载")
	require.NotNil(t, result.Instance)
	require.NotEmpty(t, result.TaskID)

	cancelRequest()
	select {
	case <-worker.started:
	case <-time.After(time.Second):
		t.Fatal("后台下载未启动")
	}
	responseReason := result.Instance.StatusReason
	require.NotEmpty(t, responseReason)
	marshalStop := make(chan struct{})
	marshalDone := make(chan struct{})
	go func() {
		defer close(marshalDone)
		for {
			select {
			case <-marshalStop:
				return
			default:
				_, _ = json.Marshal(result)
			}
		}
	}()
	close(worker.release)

	task := waitTaskTerminal(t, taskSvc, result.TaskID)
	close(marshalStop)
	<-marshalDone
	require.Equal(t, model.TaskStateSucceeded, task.State)
	require.Empty(t, task.Result, "任务结果不得持久化 forwarding secret 或完整 HTTP 响应")
	require.NotContains(t, task.Result, result.ForwardingSecret)
	require.Equal(t, responseReason, result.Instance.StatusReason, "后台不得修改正在序列化的 HTTP 响应快照")
	var stored model.Instance
	require.NoError(t, proxySvc.db.First(&stored, result.Instance.ID).Error)
	require.Empty(t, stored.StatusReason, "供给成功后应清空数据库中的搭建原因")
}

// 阶段二：代理搭建失败 → 损毁态（不再删实例/不再调 RemoveInstance），保留 ProvisionSpec 供重建。
func TestProvisionProxyAsync_FailureMarksDamaged(t *testing.T) {
	worker := &failingProxyWorker{removed: make(chan *workerpb.RemoveInstanceRequest, 1)}
	proxySvc, taskSvc, node, done := newAsyncProxyService(t, worker)
	defer done()

	result, err := proxySvc.ProvisionProxyAsync(context.Background(), ProvisionProxyRequest{
		NodeID: node.ID, Name: "failed-velocity", ProxyType: "velocity", Version: "3.3.0-SNAPSHOT", MemoryMb: 1024,
	}, 9)
	require.NoError(t, err, "下载失败应发生在后台任务")
	require.NotEmpty(t, result.TaskID)

	task := waitTaskTerminal(t, taskSvc, result.TaskID)
	require.Equal(t, model.TaskStateFailed, task.State)
	require.Contains(t, task.Error, "代理核心下载中断")
	require.NotContains(t, task.Error, result.ForwardingSecret)

	var stored model.Instance
	require.NoError(t, proxySvc.db.First(&stored, result.Instance.ID).Error)
	require.Equal(t, model.InstanceStatusDamaged, stored.Status, "代理搭建失败应进损毁态（不再删实例）")
	require.Contains(t, stored.StatusReason, "搭建未完成")
	require.NotEmpty(t, stored.ProvisionSpec, "搭建参数应存 ProvisionSpec 供重建复用")
	select {
	case <-worker.removed:
		t.Fatal("损毁态不应调用 RemoveInstance（改为可重建、不删实例）")
	default:
	}
}

// 阶段二：代理重建守卫——非损毁 / 损毁但无参数 分别拒绝。
func TestRebuildProxy_Guards(t *testing.T) {
	proxySvc, _, node, done := newAsyncProxyService(t, &fakeProxyWorkerCore{})
	defer done()

	stopped := &model.Instance{NodeID: node.ID, Name: "p-stopped", Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleProxy, ProcessType: model.ProcessTypeDaemon, StartCommand: "x", Status: model.InstanceStatusStopped}
	require.NoError(t, proxySvc.db.Create(stopped).Error)
	_, err := proxySvc.RebuildProxy(context.Background(), stopped.ID, 1)
	require.Error(t, err)
	require.Contains(t, err.Error(), "仅损毁", "非损毁代理不可重建")

	dmg := &model.Instance{NodeID: node.ID, Name: "p-dmg", Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleProxy, ProcessType: model.ProcessTypeDaemon, StartCommand: "x", Status: model.InstanceStatusDamaged}
	require.NoError(t, proxySvc.db.Create(dmg).Error)
	_, err = proxySvc.RebuildProxy(context.Background(), dmg.ID, 1)
	require.Error(t, err)
	require.Contains(t, err.Error(), "无可复用的搭建参数", "损毁但无参数不可重建")
}

// 阶段二：损毁代理换好 worker 后重建 → 复用参数 + forwarding_secret 重跑成功 → STOPPED。
func TestRebuildProxy_Succeeds(t *testing.T) {
	worker := &failingProxyWorker{removed: make(chan *workerpb.RemoveInstanceRequest, 1)}
	proxySvc, taskSvc, node, done := newAsyncProxyService(t, worker)
	defer done()

	// 先用下载失败 worker 造损毁。
	result, err := proxySvc.ProvisionProxyAsync(context.Background(), ProvisionProxyRequest{
		NodeID: node.ID, Name: "rebuild-velocity", ProxyType: "velocity", Version: "3.3.0-SNAPSHOT", MemoryMb: 1024,
	}, 1)
	require.NoError(t, err)
	waitTaskTerminal(t, taskSvc, result.TaskID)
	var dmg model.Instance
	require.NoError(t, proxySvc.db.First(&dmg, result.Instance.ID).Error)
	require.Equal(t, model.InstanceStatusDamaged, dmg.Status)

	// 换成功 worker → 重建复用已存参数 + forwarding_secret。
	success := &blockingProxyWorker{started: make(chan struct{}), release: make(chan struct{})}
	close(success.release)
	proxySvc.pool.SetWorkerClientForTest(node.UUID, success)
	rbTaskID, err := proxySvc.RebuildProxy(context.Background(), result.Instance.ID, 1)
	require.NoError(t, err)
	waitTaskTerminal(t, taskSvc, rbTaskID)

	var rebuilt model.Instance
	require.NoError(t, proxySvc.db.First(&rebuilt, result.Instance.ID).Error)
	require.Equal(t, model.InstanceStatusStopped, rebuilt.Status, "代理重建成功应回 STOPPED")
	require.Empty(t, rebuilt.StatusReason, "重建成功应清空原因")
}

func TestProvisionProxyCreatesVelocityAndSyncsBackend(t *testing.T) {
	db := newJDKTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ServerRegistration{}))
	pool := cpgrpc.NewClientPool()
	worker := &fakeProxyWorkerCore{}
	core := NewCoreService()
	core.base = fakeProxyPaperCoreRepo(t)
	groupSvc := NewGroupService(db)
	instanceSvc := NewInstanceService(db, groupSvc, pool)
	t.Cleanup(instanceSvc.Shutdown)
	regSvc := NewRegistrationService(db)
	proxySvc := NewProxyService(db, pool, instanceSvc, core, regSvc)
	regSvc.SetSyncer(proxySvc)

	node := &model.Node{UUID: "proxy-node", Name: "proxy-node", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	jdk := &model.NodeJDK{NodeID: node.ID, Vendor: "Temurin", MajorVersion: 21, Version: "21.0.4+9", Arch: "x64", Path: "/opt/jdks/temurin-21"}
	require.NoError(t, db.Create(jdk).Error)
	backend := &model.Instance{NodeID: node.ID, Name: "lobby", Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDaemon, Status: model.InstanceStatusStopped, ServerPort: 25566, QueryPort: 25566}
	require.NoError(t, db.Create(backend).Error)
	pool.SetWorkerClientForTest(node.UUID, worker)

	onlineMode := false
	priority := 0
	result, err := proxySvc.ProvisionProxy(context.Background(), ProvisionProxyRequest{
		NodeID:     node.ID,
		Name:       "proxy-velocity",
		ProxyType:  "velocity",
		Version:    "3.3.0-SNAPSHOT",
		JDKID:      jdk.ID,
		MemoryMb:   1024,
		JvmArgs:    []string{"-XX:+UseG1GC"},
		OnlineMode: &onlineMode,
		BackendRegistrations: []CreateRegistrationRequest{{
			BackendID: backend.ID,
			Alias:     "lobby", Priority: &priority, ForcedHost: "play.example.com",
		}},
	})

	require.NoError(t, err)
	require.NotNil(t, result)
	require.NotEmpty(t, result.ForwardingSecret)
	require.Len(t, result.ForwardingSecret, 32)
	require.Len(t, result.Registrations, 1)
	inst := result.Instance
	require.NotNil(t, inst)
	require.Equal(t, model.InstanceTypeMinecraftJava, inst.Type)
	require.Equal(t, model.InstanceRoleProxy, inst.Role)
	require.Equal(t, model.ProcessTypeDaemon, inst.ProcessType)
	require.Equal(t, model.InstanceStatusStopped, inst.Status)
	require.False(t, inst.ProxyOnlineMode)
	require.Equal(t, 25565, inst.ServerPort)
	require.True(t, strings.HasPrefix(inst.WorkDir, "var/servers/proxy-velocity-"), inst.WorkDir)
	require.Equal(t, "java -Xms1024M -Xmx1024M -XX:+UseG1GC -jar server.jar", inst.StartCommand)

	require.NotNil(t, worker.created)
	require.Equal(t, inst.UUID, worker.created.InstanceUuid)
	require.Equal(t, "java -Dsun.stdout.encoding=UTF-8 -Dsun.stderr.encoding=UTF-8 -Dstdout.encoding=UTF-8 -Dstderr.encoding=UTF-8 -Xms1024M -Xmx1024M -XX:+UseG1GC -jar server.jar", worker.created.StartCommand, "Worker 下发的 Java 启动命令应固定控制台编码")
	require.Equal(t, "/opt/jdks/temurin-21", worker.created.JdkPath)
	require.NotNil(t, worker.download)
	require.Equal(t, "server.jar", worker.download.DestFilename)
	require.Equal(t, "velocity-3.3.0-SNAPSHOT-500.jar", pathBase(worker.download.DownloadUrl))
	require.Equal(t, strings.Repeat("b", 64), worker.download.Sha256)

	proxyConfigs := worker.configs[inst.UUID]
	require.Equal(t, result.ForwardingSecret, proxyConfigs["forwarding.secret"])
	var velocity map[string]interface{}
	require.NoError(t, toml.Unmarshal([]byte(proxyConfigs["velocity.toml"]), &velocity))
	require.Equal(t, "0.0.0.0:25565", velocity["bind"])
	require.Equal(t, false, velocity["online-mode"])
	require.Equal(t, "modern", velocity["player-info-forwarding-mode"])
	require.Equal(t, "forwarding.secret", velocity["forwarding-secret-file"])
	servers := velocity["servers"].(map[string]interface{})
	require.Equal(t, "127.0.0.1:25566", servers["lobby"])
	forcedHosts := velocity["forced-hosts"].(map[string]interface{})
	require.Contains(t, forcedHosts, "play.example.com")

	backendConfigs := worker.configs[backend.UUID]
	var paperGlobal map[string]interface{}
	require.NoError(t, yaml.Unmarshal([]byte(backendConfigs["config/paper-global.yml"]), &paperGlobal))
	vel := paperGlobal["proxies"].(map[string]interface{})["velocity"].(map[string]interface{})
	require.Equal(t, true, vel["enabled"])
	require.Equal(t, true, vel["online-mode"])
	require.Equal(t, result.ForwardingSecret, vel["secret"])
}

func fakeProxyPaperCoreRepo(t *testing.T) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/velocity/versions/3.3.0-SNAPSHOT/builds" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// fill v3：builds 为数组，Velocity 下载同样在 downloads["server:default"]（真实 API 已核验）。
		_, _ = fmt.Fprint(w, `[{"id":500,"downloads":{"server:default":{"name":"velocity-3.3.0-SNAPSHOT-500.jar","checksums":{"sha256":"`+strings.Repeat("b", 64)+`"},"url":"https://cdn.example/velocity-3.3.0-SNAPSHOT-500.jar"}}}]`)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}
