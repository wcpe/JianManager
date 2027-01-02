package router

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type fakeProxyRouteWorker struct {
	workerpb.WorkerServiceClient
	mu       sync.Mutex
	download *workerpb.DownloadCoreRequest
	configs  map[string]map[string]string
}

func (f *fakeProxyRouteWorker) CreateInstance(context.Context, *workerpb.CreateInstanceRequest, ...grpc.CallOption) (*workerpb.CreateInstanceResponse, error) {
	return &workerpb.CreateInstanceResponse{Success: true}, nil
}

// 搭建前的规格对账使用既有 RPC，夹具必须显式实现，不能落入嵌入的空客户端。
func (f *fakeProxyRouteWorker) ResyncInstances(_ context.Context, req *workerpb.ResyncInstancesRequest, _ ...grpc.CallOption) (*workerpb.ResyncInstancesResponse, error) {
	return &workerpb.ResyncInstancesResponse{Registered: int32(len(req.Instances))}, nil
}

func (f *fakeProxyRouteWorker) DownloadCore(_ context.Context, req *workerpb.DownloadCoreRequest, _ ...grpc.CallOption) (*workerpb.DownloadCoreResponse, error) {
	f.mu.Lock()
	f.download = req
	f.mu.Unlock()
	return &workerpb.DownloadCoreResponse{Success: true, Size: 42}, nil
}

func (f *fakeProxyRouteWorker) ListConfigFiles(_ context.Context, req *workerpb.ListConfigFilesRequest, _ ...grpc.CallOption) (*workerpb.ListConfigFilesResponse, error) {
	_, files := f.snapshot(req.InstanceUuid)
	out := &workerpb.ListConfigFilesResponse{}
	for path, content := range files {
		out.Files = append(out.Files, &workerpb.ConfigFileInfo{Path: path, Size: int64(len(content))})
	}
	return out, nil
}

func (f *fakeProxyRouteWorker) ReadConfig(_ context.Context, req *workerpb.ReadConfigRequest, _ ...grpc.CallOption) (*workerpb.ReadConfigResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.configs == nil || f.configs[req.InstanceUuid] == nil {
		return &workerpb.ReadConfigResponse{Path: req.Path, Content: ""}, nil
	}
	return &workerpb.ReadConfigResponse{Path: req.Path, Content: f.configs[req.InstanceUuid][req.Path]}, nil
}

func (f *fakeProxyRouteWorker) WriteConfig(_ context.Context, req *workerpb.WriteConfigRequest, _ ...grpc.CallOption) (*workerpb.WriteConfigResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.configs == nil {
		f.configs = make(map[string]map[string]string)
	}
	if f.configs[req.InstanceUuid] == nil {
		f.configs[req.InstanceUuid] = make(map[string]string)
	}
	f.configs[req.InstanceUuid][req.Path] = req.Content
	return &workerpb.WriteConfigResponse{Success: true}, nil
}

func (f *fakeProxyRouteWorker) snapshot(instanceUUID string) (*workerpb.DownloadCoreRequest, map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	configs := make(map[string]string)
	for path, content := range f.configs[instanceUUID] {
		configs[path] = content
	}
	return f.download, configs
}

type fakeProxyRouteCoreTransport struct{}

func (fakeProxyRouteCoreTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body := ""
	switch req.URL.Path {
	case "/v3/projects/velocity":
		// fill v3：versions 为分组对象（组与组内均新→旧），扁平化后为 3.3.0-SNAPSHOT/3.2.0-SNAPSHOT。
		body = `{"versions":{"3.3.0":["3.3.0-SNAPSHOT"],"3.2.0":["3.2.0-SNAPSHOT"]}}`
	case "/v3/projects/velocity/versions/3.3.0-SNAPSHOT/builds":
		// fill v3：builds 为数组，Velocity 下载同样在 downloads["server:default"]（真实 API 已核验）。
		body = `[{"id":500,"downloads":{"server:default":{"name":"velocity-3.3.0-SNAPSHOT-500.jar","checksums":{"sha256":"` + strings.Repeat("b", 64) + `"},"url":"https://cdn.example/velocity-3.3.0-SNAPSHOT-500.jar"}}}]`
	default:
		return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("not found")), Request: req}, nil
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func setupProxyRouter(t *testing.T, db *gorm.DB, pool *cpgrpc.ClientPool, core *service.CoreService) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	jwtCfg := config.JWTConfig{Secret: "test-secret-key-for-proxy", AccessTTL: 15 * time.Minute, RefreshTTL: 7 * 24 * time.Hour}
	groupSvc := service.NewGroupService(db)
	authzSvc := service.NewAuthzService(db)
	instanceSvc := service.NewInstanceService(db, groupSvc, pool)
	instanceSvc.SetDelegateBypassForTest(true)
	nodeSvc := service.NewNodeService(db)
	nodeSvc.SetInstanceService(instanceSvc)
	regSvc := service.NewRegistrationService(db)
	proxySvc := service.NewProxyService(db, pool, instanceSvc, core, regSvc)
	regSvc.SetSyncer(proxySvc)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.TaskLog{}, &model.Notification{}))
	taskSvc := service.NewTaskService(db)
	proxySvc.SetTaskService(taskSvc)

	svcs := &Services{
		Auth:          service.NewAuthService(db, jwtCfg),
		User:          service.NewUserService(db),
		Group:         groupSvc,
		Node:          nodeSvc,
		JDK:           service.NewJDKService(db, pool),
		Instance:      instanceSvc,
		InstanceBatch: service.NewInstanceBatchService(db, pool),
		Audit:         service.NewAuditService(db),
		Authz:         authzSvc,
		Core:          core,
		Proxy:         proxySvc,
		Registration:  regSvc,
		Task:          taskSvc,
	}
	return Setup(svcs, jwtCfg.Secret)
}

func TestProvisionProxyRoutes(t *testing.T) {
	db := setupTestDB(t)
	pool := cpgrpc.NewClientPool()
	core := service.NewCoreService()
	core.SetHTTPClient(&http.Client{Transport: fakeProxyRouteCoreTransport{}})
	r := setupProxyRouter(t, db, pool, core)
	adminToken := getAdminToken(t, r)
	memberToken := getMemberToken(t, r, "member-proxy", "password123")
	node := createTestNode(t, db)
	worker := &fakeProxyRouteWorker{}
	pool.SetWorkerClientForTest(node.UUID, worker)
	jdk := &model.NodeJDK{NodeID: node.ID, Vendor: "Temurin", MajorVersion: 21, Version: "21.0.4+9", Arch: "x64", Path: "/opt/jdks/temurin-21"}
	require.NoError(t, db.Create(jdk).Error)
	backend := &model.Instance{NodeID: node.ID, Name: "lobby", Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDaemon, Status: model.InstanceStatusStopped, ServerPort: 25566, QueryPort: 25566}
	require.NoError(t, db.Create(backend).Error)

	forbidden := makeRequest(r, http.MethodPost, "/api/v1/instances/provision/proxy", map[string]any{}, memberToken)
	require.Equal(t, http.StatusForbidden, forbidden.Code)

	versionsResp := makeRequest(r, http.MethodGet, "/api/v1/cores?type=velocity", nil, adminToken)
	require.Equal(t, http.StatusOK, versionsResp.Code, versionsResp.Body.String())
	require.Equal(t, []any{"3.3.0-SNAPSHOT", "3.2.0-SNAPSHOT"}, parseJSON(t, versionsResp)["versions"])

	createResp := makeRequest(r, http.MethodPost, "/api/v1/instances/provision/proxy", map[string]any{
		"nodeId": node.ID, "name": "proxy-route-velocity", "proxyType": "velocity", "version": "3.3.0-SNAPSHOT", "jdkId": jdk.ID, "memoryMb": 1024, "onlineMode": false,
		"backendRegistrations": []map[string]any{{"backendId": backend.ID, "alias": "lobby", "priority": 0, "forcedHost": "play.example.com"}},
	}, adminToken)
	require.Equal(t, http.StatusCreated, createResp.Code, createResp.Body.String())
	var result service.ProvisionProxyResult
	require.NoError(t, json.Unmarshal(createResp.Body.Bytes(), &result))
	require.NotEmpty(t, result.ForwardingSecret)
	require.NotNil(t, result.Instance)
	require.NotEmpty(t, result.TaskID, "异步代理供给必须返回 taskId")
	require.Equal(t, model.InstanceRoleProxy, result.Instance.Role)
	require.Equal(t, 25565, result.Instance.ServerPort)

	require.Eventually(t, func() bool {
		var task model.Task
		if err := db.Where("task_id = ?", result.TaskID).First(&task).Error; err != nil || !task.State.IsTerminal() {
			return false
		}
		return task.State == model.TaskStateSucceeded
	}, 3*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool {
		var count int64
		return db.Model(&model.ServerRegistration{}).Where("proxy_id = ?", result.Instance.ID).Count(&count).Error == nil && count == 1
	}, 3*time.Second, 20*time.Millisecond)
	_, proxyConfigs := worker.snapshot(result.Instance.UUID)
	download, _ := worker.snapshot(result.Instance.UUID)
	_, backendConfigs := worker.snapshot(backend.UUID)
	require.NotNil(t, download)
	require.Equal(t, "server.jar", download.DestFilename)
	require.Equal(t, strings.Repeat("b", 64), download.Sha256)
	require.Equal(t, result.ForwardingSecret, proxyConfigs["forwarding.secret"])
	var velocity struct {
		Mode    string `toml:"player-info-forwarding-mode"`
		Servers struct {
			Lobby string `toml:"lobby"`
		} `toml:"servers"`
	}
	require.NoError(t, toml.Unmarshal([]byte(proxyConfigs["velocity.toml"]), &velocity))
	require.Equal(t, "modern", velocity.Mode)
	require.Equal(t, "127.0.0.1:25566", velocity.Servers.Lobby)
	var paper struct {
		Proxies struct {
			Velocity struct {
				Enabled bool
				Secret  string
			}
		}
	}
	require.NoError(t, yaml.Unmarshal([]byte(backendConfigs["config/paper-global.yml"]), &paper))
	require.True(t, paper.Proxies.Velocity.Enabled)
	require.Equal(t, result.ForwardingSecret, paper.Proxies.Velocity.Secret)

	// 搭建后管理员可收紧监听。通过正式重推入口确认 modern 转发及本地选择都能保留。
	const local = "127.0.0.1:25565"
	initial := proxyConfigs["velocity.toml"]
	require.Contains(t, initial, "0.0.0.0:25565")
	worker.mu.Lock()
	worker.configs[result.Instance.UUID]["velocity.toml"] = strings.Replace(initial, "0.0.0.0:25565", local, 1)
	worker.mu.Unlock()

	resyncResp := makeRequest(r, http.MethodPost, "/api/v1/proxies/"+itoa(result.Instance.ID)+"/resync", nil, adminToken)
	require.Equal(t, http.StatusOK, resyncResp.Code, resyncResp.Body.String())
	resync := parseJSON(t, resyncResp)
	require.Equal(t, true, resync["synced"])
	require.Equal(t, true, resync["secretConsistent"])
	_, updated := worker.snapshot(result.Instance.UUID)
	require.Contains(t, updated["velocity.toml"], local)
	require.Equal(t, result.ForwardingSecret, updated["forwarding.secret"])
	require.Contains(t, updated["velocity.toml"], "player-info-forwarding-mode = \"modern\"")
}
