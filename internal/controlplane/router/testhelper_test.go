package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/mcp"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/platform/httpclient"
	"github.com/wcpe/JianManager/internal/testutil/testdb"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// testArtifactReconcile 最近一次 setupTestRouterWithPool 构造的对账服务——
// 对账执行需注入假 BlobStore（SetStoreFactory），路由测试串行执行下按引用注入安全。
var testArtifactReconcile *service.ArtifactReconcileService

// testQQBind 最近一次 setupTestRouter 构造的 QQ 扫码绑定服务——绑定端点测试
// 需把上游域名指向假服务端（SetBaseURL），路由测试串行执行下按引用注入安全。
var testQQBind *service.QQBindService

// setupTestDB 复用初始结构，仍为每个请求场景分配独立的 WAL 文件库。
func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testdb.New(t)
}

// newTestSnapshotService 建测试用快照服务（复用测试路由的备份与实例服务）。
func newTestSnapshotService(db *gorm.DB, pool *cpgrpc.ClientPool, instanceSvc *service.InstanceService) *service.SnapshotService {
	svc := service.NewSnapshotService(db, service.NewBackupService(db, pool), instanceSvc)
	// 测试里同步执行快照创建：否则后台 goroutine 会跨过 t.Cleanup 继续写数据根/回写状态，
	// 表现为 `TempDir cleanup: directory not empty` 或 `sql: database is closed`。
	// 生产不置位（HTTP 仍立即返回 202 + 任务中心看进度）。
	svc.SetForceSyncCreateForTest(true)
	return svc
}

// newTestBinaryVersionService 建测试用二进制版本服务（ProvisionService 供制品解析与绑定读写）。
func newTestBinaryVersionService(db *gorm.DB, pool *cpgrpc.ClientPool, instanceSvc *service.InstanceService) *service.BinaryVersionService {
	return service.NewBinaryVersionService(db, service.NewProvisionService(db, pool, instanceSvc, nil, nil))
}

// setupTestRouter 创建配置好所有服务的测试路由引擎（真实服务装配；无 Worker 连接）。
func setupTestRouter(db *gorm.DB) *gin.Engine {
	return setupTestRouterWithPool(db, cpgrpc.NewClientPool())
}

// assistantOrDefault 返回调用方指定的 AI 服务，未指定时用默认（宽松出站）装配。
func assistantOrDefault(provided *service.AssistantService, db *gorm.DB) *service.AssistantService {
	if provided != nil {
		return provided
	}
	return newTestAssistantService(db)
}

// newTestAssistantService 装配可用的 AI 配置服务。
//
// 用 dev 加密器（测试不碰生产密钥）与放行私网的受保护出站——测试服务跑在
// 127.0.0.1 上的 httptest，不放行回环则探测类用例永远被准入拦住，
// 那样测到的只是「准入生效」，测不到被测逻辑本身。
func newTestAssistantService(db *gorm.DB) *service.AssistantService {
	enc, _, err := service.ResolveKeyEncryptor("", true, "")
	if err != nil {
		enc = nil
	}
	svc := service.NewAssistantService(db, enc)
	svc.SetEgress(httpclient.NewGuard(httpclient.GuardOptions{
		AllowInsecure: true,
		AllowPrivate:  []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	}))
	_ = svc.EnsureSetting()
	return svc
}

// setupTestRouterWithBeacon 同 setupTestRouter，但装配 Beacon 拉取服务：
// pullEnabled=false 时模拟「配了端点未开能力」，endpoint 指向不可达地址以覆盖失败路径。
func setupTestRouterWithBeacon(db *gorm.DB, endpoint string, pullEnabled bool) *gin.Engine {
	client := service.NewBeaconClient(service.BeaconClientConfig{
		Endpoint: endpoint, PullEnabled: pullEnabled,
	})
	beaconSync := service.NewBeaconSyncService(db, client, service.BeaconSyncConfig{})
	beaconSync.SetAuditService(service.NewAuditService(db))
	return setupTestRouterWithOptions(db, cpgrpc.NewClientPool(), beaconSync)
}

type testImmediateBotLoadRunner struct{}

func (testImmediateBotLoadRunner) Submit(task func()) error {
	task()
	return nil
}

type removeSuccessWorkerClient struct {
	workerpb.WorkerServiceClient
}

func (removeSuccessWorkerClient) RemoveInstance(context.Context, *workerpb.RemoveInstanceRequest, ...grpc.CallOption) (*workerpb.RemoveInstanceResponse, error) {
	return &workerpb.RemoveInstanceResponse{Success: true}, nil
}

func setupDeleteTestRouter(db *gorm.DB) (*gin.Engine, *cpgrpc.ClientPool) {
	pool := cpgrpc.NewClientPool()
	return setupTestRouterWithPool(db, pool), pool
}

func connectDeleteTestWorker(pool *cpgrpc.ClientPool, nodeUUID string) {
	pool.SetWorkerClientForTest(nodeUUID, removeSuccessWorkerClient{})
}

// setupTestRouterWithPool 同 setupTestRouter，但使用调用方提供的连接池，
// 便于用 SetWorkerClientForTest 注入 fake Worker 测试经 gRPC 委托的路径。
func setupTestRouterWithPool(db *gorm.DB, pool *cpgrpc.ClientPool) *gin.Engine {
	return setupTestRouterWithOptions(db, pool, nil)
}

// setupTestRouterWithOptions 是测试路由装配的真身：beaconSync 为 nil 时 /beacon/topology
// 端点不注册（等价「未部署 Beacon」，用于验证未配置协同时平台其余功能不受影响）。
func setupTestRouterWithOptions(db *gorm.DB, pool *cpgrpc.ClientPool, beaconSync *service.BeaconSyncService) *gin.Engine {
	return setupTestRouterFull(db, pool, beaconSync, nil)
}

// setupTestRouterWithAssistantOverride 与 setupTestRouterWithOptions 等价，
// 但可覆盖 AI 配置服务。
//
// 默认装配用宽松出站（放行 http 与回环），让探测类用例能打 httptest；
// 需要验证「严格准入拒绝明文 http」的用例则传入自己的严格实例。
// assistant 为 nil 时用默认装配。
func setupTestRouterWithAssistantOverride(db *gorm.DB, assistant *service.AssistantService) *gin.Engine {
	return setupTestRouterFull(db, cpgrpc.NewClientPool(), nil, assistant)
}

func setupTestRouterFull(db *gorm.DB, pool *cpgrpc.ClientPool, beaconSync *service.BeaconSyncService, assistant *service.AssistantService) *gin.Engine {
	return setupTestRouterWithAccess(db, pool, beaconSync, assistant, gin.LoggerConfig{Output: io.Discard})
}

// 路由实例各自记录 Gin 交给格式化器的请求路径，不替换进程级输出。
type accessRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *accessRecorder) config() gin.LoggerConfig {
	return gin.LoggerConfig{Output: io.Discard, Formatter: func(p gin.LogFormatterParams) string {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.paths = append(r.paths, p.Path)
		return ""
	}}
}
func (r *accessRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.paths...)
}

func setupTestRouterWithAccess(db *gorm.DB, pool *cpgrpc.ClientPool, beaconSync *service.BeaconSyncService, assistant *service.AssistantService, access gin.LoggerConfig) *gin.Engine {
	gin.SetMode(gin.TestMode)
	jwtCfg := config.JWTConfig{
		Secret:     "test-secret-key-for-testing",
		AccessTTL:  15 * time.Minute,
		RefreshTTL: 7 * 24 * time.Hour,
	}
	groupSvc := service.NewGroupService(db)
	authzSvc := service.NewAuthzService(db)
	fileSvc := service.NewFileService(db, pool)
	fileVersionSvc := service.NewFileVersionService(db, pool, service.DefaultFileVersionConfig())
	configSvc := service.NewConfigService(db, pool)
	nodeSvc := service.NewNodeService(db)
	instanceSvc := service.NewInstanceService(db, groupSvc, pool)
	// 测试环境无 Worker 连接：走委托旁路。否则 Stop/Start 等同步转换后，delegateToWorker 会因
	// 节点不可达把状态异步覆盖为 CRASHED，且可能在用例结束关闭 DB 后仍写库——这正是
	// TestNode_Drain_StopsRunning 整包跑偶发失败的根因。
	// 用委托旁路而非 Shutdown：后者会把服务置为「正在关闭」，使随后的生命周期请求明确报错。
	instanceSvc.SetDelegateBypassForTest(true)
	// 回填实例服务，供节点排空（drain）测试复用实例停止逻辑。
	nodeSvc.SetInstanceService(instanceSvc)
	// 制品库需要数据根；测试用临时根，落在本包的进程级 TMPDIR（见 main_test.go
	// 的 TestMain）之下，随整棵根在包退出时统一回收。
	root, _ := dataroot.Init(filepath.Join(os.TempDir(), "jm-test-"+strconv.FormatInt(time.Now().UnixNano(), 10)))
	assetSvc := service.NewAssetService(db, root)
	backupStorageSvc := service.NewBackupStorageService(db, pool)
	backupStorageSvc.SetDataRoot(root)
	// QQ 扫码绑定：密钥落盘目录同样用临时数据根，避免测试写到真实 data/etc。
	qqBindSvc := service.NewQQBindService(nil)
	qqBindSvc.SetDataRoot(root)
	testQQBind = qqBindSvc
	// 制品存储渠道：dev 加密器 + 内置本机存储 seed，令渠道端点可测。
	artifactStorageSvc := service.NewArtifactStorageChannelService(db, root)
	if enc, _, err := service.ResolveKeyEncryptor("", true, ""); err == nil {
		artifactStorageSvc.SetKeyEncryptor(enc)
	}
	_ = artifactStorageSvc.EnsureBuiltin()
	// 制品对账：不 Start（测试不跑定期调度循环）；执行走假 store——
	// 测试经包级 testArtifactReconcile.SetStoreFactory 注入（串行测试安全）。
	assetSvc.SetStorageChannels(artifactStorageSvc)
	artifactReconcileSvc := service.NewArtifactReconcileService(db, artifactStorageSvc)
	testArtifactReconcile = artifactReconcileSvc
	botSvc := service.NewBotService(db, pool)
	botLoadReservations := service.NewBotLoadReservationStore(nil, 0)
	botLoadCapacity := service.NewGRPCBotLoadCapacityDirectory(db, pool, botLoadReservations, nil)
	planSecret := service.DeriveBotLoadPlanTokenSecret([]byte(jwtCfg.Secret))
	botLoadSigner, _ := service.NewBotLoadPlanTokenSigner(planSecret, nil)
	botLoadPreflight := service.NewBotLoadPreflightService(db, botLoadCapacity, botLoadReservations, botLoadSigner, nil)
	botLoadExecution := service.NewGRPCBotLoadExecutionService(db, botLoadCapacity, botLoadReservations, botLoadSigner, pool, testImmediateBotLoadRunner{}, nil)
	botLoadIntents := service.NewBotLoadRunIntentService(db)
	botLoadExecution.SetRunIntentService(botLoadIntents)
	botLoadPreflight.SetRunIntentService(botLoadIntents)
	// 运行时资产聚合 + 强制刷新：注入 JDK 同步器，令 refresh 端点可测
	// （配合 SetWorkerClientForTest 注入 fake Worker）。
	runtimeAssetsSvc := service.NewRuntimeAssetsService(db)
	runtimeAssetsSvc.SetJDKSync(service.NewJDKService(db, pool))
	instanceBatchSvc := service.NewInstanceBatchService(db, pool)
	instanceBatchSvc.SetInstanceService(instanceSvc)
	// 457/458：配置源明面化 / 滚动编排 / 配置基线，供对应端点测试装配。
	configSourceSvc := service.NewConfigSourceService(db, instanceSvc, configSvc)
	configSvc.SetInlinePortProvider(func(instanceID uint) map[string]string {
		return configSourceSvc.InlinePropValues(instanceID, []string{"server-port", "query.port"})
	})
	instanceRollingSvc := service.NewInstanceRollingService(db, instanceBatchSvc)
	configBaselineSvc := service.NewConfigBaselineService(db, configSvc)
	authSvc := service.NewAuthService(db, jwtCfg)
	authSvc.SetPasswordCostForTest(bcrypt.MinCost)
	userSvc := service.NewUserService(db)
	userSvc.SetPasswordCostForTest(bcrypt.MinCost)
	// AI 助手两层服务共用同一个 AssistantService 实例（Phase D）：
	// 对话运行时靠它解析凭据与构造出站适配器，测试里两者共用才能让
	// 「配置页建供应商/模型 → 提交一轮对话」真正走通。
	testAssistantSvc := assistantOrDefault(assistant, db)
	managedConfig := service.NewManagedConfigService(db)
	managedState := service.NewManagedInstanceStateService(db)
	managedPush := service.NewManagedPushService(db, pool, managedConfig, managedState)
	svcs := &Services{
		DockerImage:       service.NewDockerImageService(db, pool),
		ManagedConfig:     managedConfig,
		ManagedPush:       managedPush,
		ManagedMatrix:     service.NewManagedMatrixService(db, managedState, managedPush),
		Auth:              authSvc,
		User:              userSvc,
		Group:             groupSvc,
		Node:              nodeSvc,
		Instance:          instanceSvc,
		InstanceBatch:     instanceBatchSvc,
		InstanceGroup:     service.NewInstanceGroupService(db),
		SidebarFreeLayout: service.NewSidebarFreeLayoutService(db),
		BeaconSync:        beaconSync,
		NodeRuntime:       service.NewNodeRuntimeService(db, pool),
		NodeProxy:         service.NewNodeProxyService(db, nil),
		ProbeUpdate:       service.NewProbeUpdateService(db, pool, service.NewPluginBridgeService(jwtCfg.Secret)),
		Terminal:          service.NewTerminalService(db, jwtCfg.Secret, "ws://localhost:8080"),
		File:              fileSvc,
		FileVersion:       fileVersionSvc,
		Plugin:            service.NewPluginService(db, pool, assetSvc),
		Config:            configSvc,
		ConfigSource:      configSourceSvc,
		InstanceRolling:   instanceRollingSvc,
		ConfigBaseline:    configBaselineSvc,
		ConfigFile:        service.NewConfigFileService(db),
		ConfigAdopt:       service.NewConfigAdoptService(db, service.NewConfigFileService(db), configSvc),
		// 配置分批灰度与交付编排：生产 main.go 必装；测试此前漏装，导致
		// /config-deliveries 全部端点 404——“越权被拒”类断言会因为 404≠201
		// 而**假绿**（根本没走到 handler）。这里按生产同构装配。
		ConfigDelivery: service.NewConfigDeliveryService(db, pool, service.NewConfigFileService(db),
			service.NewConfigActivationService(db, nil), service.NewAuditService(db)),
		// 玩家治理：生产 main.go 必装这两个服务；测试此前漏装，导致 /players、/bans、
		// /instances/:id/whitelist、/players/matrix 一律 500，相关权限与作用域用例根本跑不起来。
		Player:            service.NewPlayerService(db, pool),
		PlayerEvent:       service.NewPlayerEventService(pool, db),
		Bot:               botSvc,
		BotStressSession:  service.NewBotStressSessionService(db, botSvc),
		BotLoadCapacity:   botLoadCapacity,
		BotLoadPreflight:  botLoadPreflight,
		BotLoadExecution:  botLoadExecution,
		BotLoadReport:     service.NewBotLoadReportService(db),
		BotLoadMetrics:    service.NewBotLoadMetricSampler(db, nil),
		BotLoadProjection: service.NewBotLoadProjectionService(db),
		BotLoadActions:    service.NewActionResultService(db, nil),
		Alert:             service.NewAlertService(db),
		AlertChannel:      service.NewAlertChannelService(db),
		QQDiscovery:       service.NewQQDiscoveryService(db, nil),
		QQBind:            qqBindSvc,
		Schedule:          service.NewScheduleService(db),
		Backup:            service.NewBackupService(db, pool),
		WorldBackup:       service.NewWorldBackupService(db, pool, service.NewTaskService(db)),
		WorldRestore:      service.NewWorldRestoreService(db, service.NewTaskService(db)),
		BackupStorage:     backupStorageSvc,
		ArtifactStorage:   artifactStorageSvc,
		ArtifactMigration: service.NewArtifactMigrationService(db, root, artifactStorageSvc, service.NewTaskService(db)),
		ArtifactReconcile: artifactReconcileSvc,
		Template:          service.NewTemplateService(db),
		Audit:             service.NewAuditService(db),
		Authz:             authzSvc,
		Settings:          service.NewSettingsService(db, &config.Config{}),
		Assistant:         testAssistantSvc,
		// 对话运行时（Phase D）：不 Start（测试不跑启动回收循环），
		// 用例只经 HTTP 端点驱动，回收逻辑由 service 包自己的用例覆盖。
		AssistantChat:      service.NewAssistantChatService(db, testAssistantSvc),
		ClientChannel:      service.NewClientChannelService(db),
		ClientVersion:      service.NewClientVersionService(db, assetSvc, service.NewClientChannelService(db)),
		ClientDistSecurity: service.NewClientDistSecurityService(db, service.NewClientChannelService(db), service.NewClientVersionService(db, assetSvc, service.NewClientChannelService(db))),
		ClientIPGuard:      service.NewClientIPGuardService(db),
		Business:           service.NewBusinessService(db, pool),
		// 桥能力接入：桥状态 / 主题订阅 / 业务域状态。
		Bridge:            service.NewBridgeService(db, pool),
		BusinessBatch:     newTestBusinessBatchService(db, pool),
		BusinessReconcile: service.NewBusinessReconcileService(db, service.NewBusinessService(db, pool)),
		BusinessStream:    service.NewBusinessStreamService(db, nil),
		// 位点账本查询：只读位点，与 BusinessStream 同组鉴权。
		BusinessCursor:        service.NewBusinessCursorService(db, service.BusinessCursorRetentionDays),
		Asset:                 assetSvc,
		ArtifactCatalog:       service.NewArtifactCatalogService(assetSvc),
		ArtifactVersion:       service.NewArtifactVersionService(db, assetSvc),
		RuntimeAssets:         runtimeAssetsSvc,
		Storage:               service.NewStorageService(db, root),
		Metric:                service.NewMetricService(db),
		PlatformObservability: service.NewPlatformObservabilityService(db),
		DBBrowse:              service.NewDBBrowseService(db),
		SelfUpdate:            service.NewSelfUpdateService(db, pool, service.SelfUpdateConfig{}, root),
		ServerState:           service.NewServerStateService(db, pool),
		CrashSnapshot:         service.NewCrashSnapshotService(db),
		// 实例整机快照与二进制版本管理：B-2 权限门禁测试需要真实路由。
		Snapshot:      newTestSnapshotService(db, pool, instanceSvc),
		BinaryVersion: newTestBinaryVersionService(db, pool, instanceSvc),
		ImportServer:  service.NewImportServerService(db, pool, instanceSvc),
		// Agent Token 策略真源（388）：测试路由需挂 agent 管理/运维面。
		AgentToken: service.NewAgentTokenService(db),
		// 用户自助令牌（jmut_）：与生产同构接线，混合鉴权端点（/stats、业务流）才可测。
		UserToken: service.NewUserTokenService(db, authzSvc),
		// Agent 调用流水：Ops 读+写记流水；Token 列表 callCount24h。
		AgentCallLog: service.NewAgentCallLogService(db),
		// 对外只读统计契约：六组 /stats/* 端点。
		Stats: service.NewStatsService(db),
	}
	// Agent 流式传输票据：密钥与生产同样从主密钥域分离派生。
	transferSecret := service.DeriveAgentTransferTicketSecret([]byte(jwtCfg.Secret))
	if tickets, err := service.NewAgentTransferTicketService(transferSecret, svcs.AgentToken, nil); err == nil {
		svcs.AgentTransfer = tickets
	}
	// CP 内嵌 MCP（无状态化）：只需 SSE 传输连接登记。
	agentTok := svcs.AgentToken
	svcs.MCP = mcp.NewHandler(mcp.NewSSEConnRegistry(), mcp.ToolDeps{
		Instance: svcs.Instance,
		Node:     svcs.Node,
		// 实例日志走联邦查询（真源在 Worker 的 VL）。测试未注入协调器时
		// agent_get_instance_logs 返回「日志服务不可用」——与未配置时的行为一致。
		LogCoord:          svcs.LogCoord,
		Agent:             agentTok,
		AssistantOverview: service.NewAssistantOverviewService(db, authzSvc),
	}, svcs.AgentCallLog)
	return setupWithAccessLog(svcs, jwtCfg.Secret, access)
}

// getAdminToken 通过 setup 流程创建管理员并返回 access token。
func getAdminToken(t *testing.T, r *gin.Engine) string {
	t.Helper()

	body := `{"username":"admin","password":"password123"}`
	req := httptest.NewRequest("POST", "/api/v1/setup", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("创建管理员失败: status=%d, body=%s", w.Code, w.Body.String())
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	token, ok := resp["accessToken"].(string)
	if !ok || token == "" {
		t.Fatalf("响应中缺少 accessToken: %v", resp)
	}
	return token
}

// getMemberToken 通过受保护的管理员创建接口创建普通成员并返回 access token。
func getMemberToken(t *testing.T, r *gin.Engine, username, password string) string {
	t.Helper()

	adminToken := loginTestAdmin(t, r)
	w := makeRequest(r, http.MethodPost, "/api/v1/users", map[string]interface{}{
		"username": username,
		"password": password,
		"role":     model.RoleMember,
		"status":   model.UserStatusActive,
	}, adminToken)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建测试成员失败: status=%d, body=%s", w.Code, w.Body.String())
	}

	regBody, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBuffer(regBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("登录失败: status=%d, body=%s", w.Code, w.Body.String())
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析登录响应失败: %v", err)
	}

	token, ok := resp["accessToken"].(string)
	if !ok || token == "" {
		t.Fatalf("登录响应中缺少 accessToken: %v", resp)
	}
	return token
}

func loginTestAdmin(t *testing.T, r *gin.Engine) string {
	t.Helper()
	body := map[string]string{"username": "admin", "password": "password123"}
	w := makeRequest(r, http.MethodPost, "/api/v1/auth/login", body, "")
	if w.Code == http.StatusUnauthorized {
		return getAdminToken(t, r)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("登录测试管理员失败: status=%d, body=%s", w.Code, w.Body.String())
	}
	resp := parseJSON(t, w)
	token, ok := resp["accessToken"].(string)
	if !ok || token == "" {
		t.Fatal("测试管理员登录响应缺少 accessToken")
	}
	return token
}

// makeRequest 发送 HTTP 请求并返回响应。
func makeRequest(r *gin.Engine, method, path string, body interface{}, token string) *httptest.ResponseRecorder {
	var reqBody *bytes.Buffer
	if body != nil {
		b, _ := json.Marshal(body)
		reqBody = bytes.NewBuffer(b)
	} else {
		reqBody = bytes.NewBuffer(nil)
	}
	req := httptest.NewRequest(method, path, reqBody)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// createTestNode 直接向数据库插入测试节点（节点注册走 gRPC，测试中直接写库）。
func createTestNode(t *testing.T, db *gorm.DB) *model.Node {
	t.Helper()
	node := &model.Node{
		Name:     "test-node",
		Host:     "127.0.0.1",
		GRPCPort: 9100,
		WSPort:   9101,
		Secret:   "test-node-secret",
		Status:   model.NodeStatusOnline,
	}
	if err := db.Create(node).Error; err != nil {
		t.Fatalf("创建测试节点失败: %v", err)
	}
	return node
}

// createTestNodeWithSuffix 创建带名称后缀的测试节点。
func createTestNodeWithSuffix(t *testing.T, db *gorm.DB, name string) *model.Node {
	t.Helper()
	node := &model.Node{
		Name:     name,
		Host:     "127.0.0.1",
		GRPCPort: 9100,
		WSPort:   9101,
		Secret:   "test-node-secret-" + name,
		Status:   model.NodeStatusOnline,
	}
	if err := db.Create(node).Error; err != nil {
		t.Fatalf("创建测试节点失败: %v", err)
	}
	return node
}

// parseJSON 解析响应 body 为 map。
func parseJSON(t *testing.T, w *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析 JSON 失败: %v\nbody: %s", err, w.Body.String())
	}
	return resp
}

// parseJSONArray 解析响应 body 为 slice。
func parseJSONArray(t *testing.T, w *httptest.ResponseRecorder) []interface{} {
	t.Helper()
	var resp []interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析 JSON 数组失败: %v\nbody: %s", err, w.Body.String())
	}
	return resp
}

// itoa uint 转字符串。
func itoa(n uint) string {
	return fmt.Sprintf("%d", n)
}
