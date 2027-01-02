package router

import (
	"encoding/json"
	"github.com/wcpe/JianManager/internal/controlplane/privateaccess"
	"log/slog"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/embed"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/logcoord"
	"github.com/wcpe/JianManager/internal/controlplane/mcp"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/platform/trafficlimit"
	"github.com/wcpe/JianManager/internal/version"
)

// Services 聚合所有服务依赖。
type Services struct {
	SetupLAN      *LANSetup
	PrivateAccess *privateaccess.Manager
	Auth          *service.AuthService
	User          *service.UserService
	Group         *service.GroupService
	Node          *service.NodeService
	// DevMode 启动配置 server.dev_mode 的只读快照：true 时 MCP 审批豁免、
	// 探针只读门禁放开。/auth/me 透传给页眉展示，运行时不可经 API 翻转。
	DevMode    bool
	Deployment *service.Deployment
	// PluginBridgeReady 报告插件桥是否可用（探针接入的能力前提）；nil 视为不可用。
	PluginBridgeReady func() bool
	// GitOps 只在控制面装配，管理请求和签名通知共用同一同步器。
	GitOps *gitops.Service
	// GitOpsWorkspace 提供操作员隔离的编辑空间、基线与密钥引用预检。
	GitOpsWorkspace *gitops.WorkspaceService
	ReleaseDesk     *service.ReleaseDesk
	// GitOpsImportDrift 提供 P4 导入、采集、冲突裁决与漂移采样。
	GitOpsImportDrift *gitops.ImportDriftService
	// GitOpsManifest 提供 P5 不可变发布清单及验证。
	GitOpsManifest  *gitops.ManifestService
	TopologyRelease *service.TopologyReleaseService
	SafeRelease     *service.SafeReleaseService
	// GitOpsRollback 提供 P7 回退候选、回退意图和目标级状态。
	GitOpsRollback *gitops.RollbackService
	// NodeProxy 节点级出站代理管控；nil 时节点代理端点关闭。
	NodeProxy     *service.NodeProxyService
	Instance      *service.InstanceService
	InstanceBatch *service.InstanceBatchService
	InstanceGroup *service.InstanceGroupService
	// SidebarFreeLayout 侧边栏自由布局（用户个人偏好）；nil 时对应端点关闭。
	SidebarFreeLayout *service.SidebarFreeLayoutService
	// BeaconSync Beacon 拓扑拉取映射；nil 时 /beacon/topology 端点关闭。
	BeaconSync  *service.BeaconSyncService
	JDK         *service.JDKService
	NodeRuntime *service.NodeRuntimeService
	// RuntimeLibrary 节点运行时库：统一 Runtime 视图 + 扫描发现 + 泛化登记；
	// nil 时 /nodes/:id/runtimes 端点关闭。
	RuntimeLibrary *service.RuntimeLibraryService
	Diagnostics    *service.DiagnosticsService
	// ProcessLogPath 返回 CP 进程自身日志文件的绝对路径（空串 = 未启用文件日志）。
	//
	// 仅供 /diagnostics/log 读取尾部用：它是“进程自身诊断”，与日志中心（实例/平台
	// 日志检索）是两件不同的事。为 nil 或返回空串时该端点返回 503。
	ProcessLogPath func() string
	DockerImage    *service.DockerImageService
	Terminal       *service.TerminalService
	File           *service.FileService
	FileVersion    *service.FileVersionService
	Plugin         *service.PluginService
	Player         *service.PlayerService
	PlayerEvent    *service.PlayerEventService
	ServerState    *service.ServerStateService
	// BusinessStream 业务事件纯透传通道+ SSE 连接治理；
	// nil 时 /business/stream 端点关闭。
	BusinessStream *service.BusinessStreamService
	// BusinessCursor 业务事件位点账本查询：只读位点，不含 payload；
	// nil 时 /business/cursor 端点关闭。
	BusinessCursor *service.BusinessCursorService
	// CrashSnapshot 实例崩溃快照只读查询；nil 时端点关闭。
	CrashSnapshot *service.CrashSnapshotService
	// BinaryVersion 实例二进制/Beacon 版本管理；nil 时相关信息端点关闭。
	BinaryVersion *service.BinaryVersionService
	// Quota 运行期配额强制；nil 时 /instances/:id/quota 关闭。
	Quota *service.QuotaEnforcer
	// Snapshot 实例整机快照与一键回滚；nil 时快照端点关闭。
	Snapshot *service.SnapshotService
	// Business 纯透传通道编排：只下发 domain.verb 信封，不理解任何业务语义。
	Business *service.BusinessService
	// BusinessBatch 业务批量命令 + 跨区二次确认 + 流式进度；
	// nil 时 /business/batch 与 /business/batch/preview 端点关闭。
	BusinessBatch *service.BusinessBatchService
	// BusinessReconcile 业务对账协调接口：复用批量引擎的目标解析与并发模型，
	// 只读透传插件快照；nil 时 /business/reconcile 端点关闭。
	BusinessReconcile *service.BusinessReconcileService
	// Bridge 桥能力接入：桥状态 / 主题订阅 / 业务域状态；
	// nil 时 /instances/:id/bridge/* 与 /instances/:id/business/status 端点关闭。
	Bridge *service.BridgeService
	Config *service.ConfigService
	// ConfigSource 配置源明面化；nil 时 /instances/:id/configs/surface 端点关闭。
	ConfigSource *service.ConfigSourceService
	// InstanceRolling 实例滚动/分批/灰度编排；nil 时 /instances/rolling 端点关闭。
	InstanceRolling *service.InstanceRollingService
	// ConfigBaseline 配置基线下发/漂移/收敛；nil 时 /config-baselines 端点关闭。
	ConfigBaseline *service.ConfigBaselineService
	// ConfigFile 配置分层覆盖：配置文件 + 各作用域版本链 + 有效值预览；
	// nil 时 /config-files 端点关闭。
	ConfigFile *service.ConfigFileService
	// ConfigAdopt 配置纳管：把磁盘现有配置文件读入为 config_file + 实例级 v1；
	// nil 时 /config-files/adopt 与 /config-files/health 端点关闭。
	ConfigAdopt *service.ConfigAdoptService
	// ConfigDelivery 配置分批灰度与生效编排（532）；
	// nil 时 /config-deliveries 端点关闭。
	ConfigDelivery *service.ConfigDeliveryService
	// Delivery P6 GitOps 交付看板最小垂直切片；仅登记批次/目标/步骤，不写实例文件。
	Delivery         *service.DeliveryService
	Bot              *service.BotService
	BotStressSession *service.BotStressSessionService
	// BotLoadCapacity/Preflight/Execution 是进程级共享单例；nil 时仅保留旧会话入口。
	BotLoadCapacity  *service.BotLoadCapacityDirectory
	BotLoadPreflight *service.BotLoadPreflightService
	BotLoadExecution *service.BotLoadExecutionService
	// BotLoadTemplate 命令压测模板；nil 时 /bots/load-templates 关闭。
	BotLoadTemplate *service.BotLoadTemplateService
	// BotLoadReport 压测终态报告；nil 时 report/stream 关闭。
	BotLoadReport *service.BotLoadReportService
	// BotLoadMetrics 5s 指标采样与查询；nil 时 metrics 关闭。
	BotLoadMetrics *service.BotLoadMetricSampler
	// BotLoadProjection failures/events 投影；nil 时对应端点关闭。
	BotLoadProjection *service.BotLoadProjectionService
	// BotLoadActions 动作账本（每 Bot 每步尝试与回执）；nil 时 /stress-sessions/:id/actions 关闭。
	BotLoadActions *service.ActionResultService
	// BotScenarioEvents 场景动作事件处理链；nil 时探针信号注入端点关闭。
	BotScenarioEvents *service.ScenarioActionEventService
	// Capacity GitOps 逻辑容量基线运行；nil 时端点不注册。
	Capacity     *service.CapacityService
	Alert        *service.AlertService
	AlertChannel *service.AlertChannelService
	// QQDiscovery QQ 群发现服务；nil 时三端点返回 503（等价「未部署该能力」）。
	QQDiscovery *service.QQDiscoveryService
	// QQBind QQ 机器人扫码绑定服务；nil 时两个绑定端点返回 503。
	QQBind        *service.QQBindService
	Schedule      *service.ScheduleService
	Backup        *service.BackupService
	WorldBackup   *service.WorldBackupService
	WorldRestore  *service.WorldRestoreService
	BackupStorage *service.BackupStorageService
	// ArtifactStorage 制品存储渠道：client-file 外置对象存储配置；
	// nil 时渠道端点关闭（上传恒本地）。
	ArtifactStorage *service.ArtifactStorageChannelService
	// ArtifactMigration 制品存量迁移：渠道间搬运后台任务；nil 时迁移端点关闭。
	ArtifactMigration *service.ArtifactMigrationService
	// ArtifactReconcile 制品索引 ↔ S3 一致性对账：对账运行/差异报告/显式处置；
	// nil 时对账端点关闭。
	ArtifactReconcile *service.ArtifactReconcileService
	Template          *service.TemplateService
	Audit             *service.AuditService
	// 493 平台审批中心；nil 时相关端点不注册（剪裁部署）。
	Approval *service.ApprovalService
	// 审批执行器：批准后立即执行。nil 时批准只落状态不执行。
	ApprovalExec *service.ApprovalExecutor
	Authz        *service.AuthzService
	// Permission 可选显式权限服务；nil 时从 Authz.Permissions() 取。
	Permission      *service.PermissionService
	Event           *service.EventService
	Asset           *service.AssetService
	ArtifactCatalog *service.ArtifactCatalogService
	// ArtifactVersion 通用制品版本库；首期为 ServerProbe 提供来源、缓存和版本选择。
	ArtifactVersion *service.ArtifactVersionService
	Core            *service.CoreService
	Provision       *service.ProvisionService
	Proxy           *service.ProxyService
	Clone           *service.CloneService
	// ImportServer 导入现有服务器；nil 时导入端点关闭。
	ImportServer *service.ImportServerService
	Registration *service.RegistrationService
	Network      *service.NetworkService
	Metric       *service.MetricService
	// CapacityTrend 容量趋势告警器；nil 时容量预测仍可用，仅不发趋势告警。
	CapacityTrend *service.CapacityTrendAlerter
	// LogCoordCP 跨 Worker 日志联邦协调器；nil（且无测试注入）时 federation 端点关闭。
	LogCoord *logcoord.Coordinator
	// LogRuntimePool 经反向隧道控制 Worker 受管 VictoriaLogs。
	LogRuntimePool *cpgrpc.ClientPool
	// LogRuntimeHolders 用可信持有者记录校验历史源归属，不从请求键推断授权。
	LogRuntimeHolders *service.LogTargetHolderService
	LogVLAssets       *service.ApprovedVLAssetStore
	// PlatformObservability 是平台管理员首页的有界总览读模型。
	PlatformObservability *service.PlatformObservabilityService
	Settings              *service.SettingsService
	// Assistant AI 助手供应商/模型配置；nil 时 /assistant 端点关闭。
	Assistant *service.AssistantService
	// AssistantChat 助手对话运行时：会话/消息/run/事件（Phase D）；nil 时
	// /assistant/conversations 与 /assistant/runs 端点关闭（配置面不受影响）。
	AssistantChat *service.AssistantChatService
	// AssistantMCP 外部 MCP 连接管理；nil 时整组端点不注册。
	AssistantMCP *service.AssistantMCPService
	// OrphanRuntime 实例反向对账无主运行时列表/确认处置；nil 时端点关闭。
	OrphanRuntime *service.OrphanRuntimeTracker
	// BotReclaim 失效 Bot 回收列表/确认处置；nil 时端点关闭。
	BotReclaim  *service.BotReclaimService
	ProbeUpdate *service.ProbeUpdateService
	// 探针托管配置（三层配置 / 下发编排 / 对账矩阵）。三者任一缺失则整组端点不注册。
	ManagedConfig *service.ManagedConfigService
	ManagedPush   *service.ManagedPushService
	ManagedMatrix *service.ManagedMatrixService
	ClientChannel *service.ClientChannelService
	ClientVersion *service.ClientVersionService
	// ClientChunkUpload 大文件分块上传（增强）；nil 时分块端点关闭、前端回退单次上传。
	ClientChunkUpload *service.ChunkedUploadService
	// ClientUploadEfficiency 上传增效：秒传预查 + 小文件聚合（增强251）；
	// nil 时增效端点关闭、前端预查失败降级为全量上传（不阻断发布）。
	ClientUploadEfficiency *service.ClientUploadEfficiencyService
	ClientMachine          *service.ClientMachineService
	ClientDistTracking     *service.ClientDistTrackingService
	ClientIPGuard          *service.ClientIPGuardService
	ClientTelemetry        *service.ClientTelemetryService
	ClientDistStats        *service.ClientDistStatsService
	// ClientRuntimeState 客户端运行态心跳与聚合。
	ClientRuntimeState *service.ClientRuntimeStateService
	ClientDistSecurity *service.ClientDistSecurityService
	// ClientDistObservability 分发观测时序底座。
	ClientDistObservability *service.ClientDistObservabilityService
	// ClientDistExport 分发统计与安全日志 CSV 导出。
	ClientDistExport *service.ClientDistExportService
	RuntimeAssets    *service.RuntimeAssetsService
	EnrollToken      *service.EnrollTokenService
	// AgentToken Agent 专用令牌 + 策略引擎；nil 时 agent 端点关闭。
	AgentToken *service.AgentTokenService
	TestLeases *service.TestLeaseService
	// UserToken 用户自助令牌与设备授权；
	// nil 时 /user/tokens 与 /oauth/device 关闭。
	UserToken *service.UserTokenService
	// DeviceFlow 设备授权流程（RFC 8628）；nil 时 /oauth/device 关闭。
	DeviceFlow *service.DeviceFlowService
	// OAuth 外部客户端的授权服务器（Authorization Code + PKCE）。
	// 与 DeviceFlow 是两套流程：设备授权发给 CLI 长期令牌，这里发给外部
	// 客户端短时令牌。nil 时 /.well-known 与 /oauth/* 关闭。
	OAuth *service.OAuthService
	// AgentCallLog Agent 调用流水；nil 时不记流水、无 call-logs/count。
	AgentCallLog *service.AgentCallLogService
	// AgentTransfer 流式传输票据：MCP 不承载大文件字节，改由票据换取一次性数据面。
	// nil 时 /api/v1/agent-transfer 关闭（未配置服务端主密钥）。
	AgentTransfer *service.AgentTransferTicketService
	SecretReveal  *service.SecretRevealService
	// MCP 内嵌 MCP 网关（无状态化）；
	// nil 时 /api/v1/mcp 与 Token 活动视图关闭。
	MCP *mcp.Handler
	// EnrollInstall 拼装一键安装命令所需的对外地址。
	EnrollInstall EnrollInstallConfig
	Storage       *service.StorageService
	DBBrowse      *service.DBBrowseService
	SelfUpdate    *service.SelfUpdateService
	// 全局任务中心 + 站内信。
	Task         *service.TaskService
	Notification *service.NotificationService
	// 统一通知中心：聚合站内信 + 告警为一条只读通知流。
	NotificationFeed *service.NotificationFeedService

	// Stats 对外只读统计契约：六组 /stats/* 只读端点；
	// nil 时整组端点不注册（等价「未启用对外统计」）。
	Stats *service.StatsService
}

// initialRateLimits 返回装配期的限流预算：有设置服务时取其生效值（DB 覆盖 > 默认），
// 否则用出厂默认。抽成函数是为了让「路由装配」与「设置热更新」共用同一条读取路径。
func initialRateLimits(svcs *Services) trafficlimit.Settings {
	if svcs != nil && svcs.Settings != nil {
		return svcs.Settings.RateLimitSettings()
	}
	return trafficlimit.Defaults()
}

// Setup 创建并配置 Gin 路由引擎。
func Setup(svcs *Services, jwtSecret string) *gin.Engine {
	return setupWithAccessLog(svcs, jwtSecret, gin.LoggerConfig{})
}

func setupWithAccessLog(svcs *Services, jwtSecret string, access gin.LoggerConfig) *gin.Engine {
	if svcs.User == nil && svcs.Auth != nil {
		svcs.User = svcs.Auth.UserService()
	}
	r := gin.New()
	// Control Plane 不自行信任反向代理；未显式配置的 X-Forwarded-For 不能伪造限流与审计 IP。
	if err := r.SetTrustedProxies(nil); err != nil {
		panic("配置 Gin 受信任代理失败: " + err.Error())
	}
	// 即使诊断请求误把查询词放入查询串并被拒绝，也不将完整地址写入访问日志。
	access.Skip = func(c *gin.Context) bool {
		return skipSignedAssetAccessLog(c) || middleware.ProbeDiagnosticsCategory(c) != ""
	}
	r.Use(gin.LoggerWithConfig(access))
	r.Use(gin.Recovery())

	api := r.Group("/api/v1")
	// 限流：按「路由分类 × 客户端 IP」分桶，跨分类另设每 IP 总上限（2026-10-09 生产实证修复）。
	//
	// 原实现整个 /api/v1 共用一个 per-IP 桶（10 req/s、容量 20）。实测该桶被**页面自身的
	// 合法扇出**打满：加载一个实例列表页会在 2 秒内发出 30–60 次请求（/instances、
	// /instances/{id}、/instances/aggregate），于是同 IP 下去的日志页请求被连坐 429
	//（生产：单秒 320 次 /logs/federation 请求中 297 次 429，并稳定持续 18 秒压在桶上限）。
	// 分类分桶后，日志查询类与其它端点各自独立计费，互不挤占。
	//
	// 数值依据（cp.out 近 20MB 的 9199 条请求；剔除 429 风暴 ±10s 污染窗口后统计每 IP
	// 峰值滑动窗口）：全 API 1s≈20、5s≈45、10s≈90；日志类 1s≈24、5s≈45。
	// 当时的结论是「单桶容量 20 + 速率 10/s 足以承载实测合法负载，真正的缺陷是分类共桶」。
	// 该结论对**单标签页**成立，但对多标签页不成立（见下方 2026-11-12 第二次归真）。
	//   - 各分类预算一个数都没动，仍是原来的 10/s、容量 20；
	//   - 跨分类总上限取「各分类预算之和」（当时 20/s、容量 40）。这是**有意的设计取舍**，不是
	//     把数值调大：若总上限仍是 10/20，日志类会与别的分类争夺同一额度，隔离形同虚设。
	//   - 当时分类只有 2 个（有界常量），放大倍数恒为 2，不随请求内容增长。
	//
	// 语义必须如实读（2026-10-12 注释归真）：分类桶是**互相独立的配额**，每 IP 的实际
	// 总量上限 = min(全局桶, Σ各分类预算)。当前有 default（写）、log_query、read 三类。
	//
	// 2026-11-12 第二次归真（read 类拆分）：上面的「单桶足以承载合法负载」被实测推翻。
	// 浏览器实测（本机开发环境，同一 IP）：实例页单标签首屏首秒峰值 16 次请求；
	// 3 个标签页同开 81 次请求中 30 次 429、6 个标签页 191 次中 131 次 429。
	// 也就是说一页的扇出本身已贴着旧的每 IP 20/s 总上限，多标签页/多窗口正常使用即互相挤占。
	// 因此把只读请求（GET/HEAD/OPTIONS）单列一类给足预算，写操作仍保持 10/s、容量 20——
	// 预算不是无差别放宽，而是按「读多写少」的真实使用面重新分配：
	//   - 读（read）60/s、容量 80：覆盖单页峰值 × 常见并发标签数；
	//   - 写（default）10/s、容量 20：启停、改配置、快照等仍按原严格值；
	//   - 日志查询（log_query）10/s、容量 20：重后端负载，一个数没动；
	//   - 全局 90/s、容量 160 = 三类之和，仍是有界硬上限（桶表 maxBuckets=10000 有界）。
	// 判定顺序不变：全局 → 分类；被分类拒绝的请求同样已扣减全局令牌（方向更严）。
	// 注：中间件侧同一说明见 middleware/ratelimit.go 的 RateLimitClassRead 与
	// RateLimitClassByMethod 注释，两者需同步归真。
	// 预算来源与热更新：全部取值集中在 internal/platform/trafficlimit（默认值、边界、
	// 配对约束单一事实源），并可由平台设置 traffic.rate_limit.* 覆盖，保存即热更新
	// （见 SettingsService.SetRateLimitApplier）——不再把数字写死在路由装配里。
	//   - 只读（GET/HEAD/OPTIONS）默认 60/s、容量 80：覆盖单页峰值 × 常见并发标签数；
	//   - 写（启停、改配置、快照等）默认 10/s、容量 20：有副作用请求保持严格；
	//   - 日志查询默认 10/s、容量 20：重后端负载；
	//   - 全局默认 90/s、容量 160 = 三类之和，仍是有界硬上限（桶表有界）。
	// 判定顺序不变：全局 → 分类；被分类拒绝的请求同样已扣减全局令牌（方向更严）。
	rateLimiters := middleware.NewRateLimiters(
		middleware.RateLimitClassByMethod(middleware.RateLimitClassByPrefix(
			// 日志查询类：跨 Worker 扇出 + 缓存 + 目标解析，单页扇出多路（列表/stats/facets/取证）。
			middleware.RateLimitPrefixRule{Prefix: "/api/v1/logs/federation", Class: middleware.RateLimitClassLogQuery},
			middleware.RateLimitPrefixRule{Prefix: "/api/v1/logs", Class: middleware.RateLimitClassLogQuery},
		)),
		initialRateLimits(svcs),
	)
	if svcs.Settings != nil {
		// 保存设置后热更新；同时把当前生效值立刻推一次，保证重启后 DB 覆盖不回落到默认。
		svcs.Settings.SetRateLimitApplier(rateLimiters.Apply)
		rateLimiters.Apply(svcs.Settings.RateLimitSettings())
	}
	api.Use(middleware.RateLimitByRouteClass(rateLimiters))
	// API 错误统一落平台日志：4xx 业务拒绝 warn / 5xx error，经 log_slog 桥进日志中心，
	// /logs 页可追查「某操作为什么报错」（挂全局含未认证路径；401/404/429 噪音跳过）。
	api.Use(middleware.ErrorLog())

	// 公开路由（无需认证）
	var invitationSvc *service.UserInvitationService
	if svcs.User != nil {
		invitationSvc = svcs.User.InvitationService()
	}
	authHandler := NewAuthHandler(svcs.Auth, invitationSvc)
	authHandler.RegisterRoutes(api)

	setupHandler := NewSetupHandler(svcs.Auth)
	setupHandler.guided = svcs.SetupLAN != nil
	setupHandler.RegisterRoutes(api)

	// 服务器公开信息（/system/info）：开发模式徽标的数据源，登录前也可读。
	// 只放「藏不住」的事实，敏感信息永不进这个响应（见 system_info.go）。
	info := NewSystemInfoHandler(svcs.DevMode, version.Version)
	if svcs.Deployment != nil {
		info.deployment = svcs.Deployment.Role
	}
	info.RegisterRoutes(api)

	// Agent 流式传输数据面：票据自身即完整凭据（HMAC 签名 + 一次性 + 实时重验），
	// 故挂公开组而非 Agent 鉴权组；端点不接受任何路径/实例参数，无参数注入面。
	if svcs.AgentTransfer != nil && svcs.File != nil && svcs.FileVersion != nil {
		transferHandler := NewAgentTransferHandler(svcs.AgentTransfer, svcs.File, svcs.FileVersion)
		transferHandler.testLeases = svcs.TestLeases
		transferHandler.private = svcs.PrivateAccess
		transferHandler.RegisterRoutes(api)
	}

	// 面向玩家的客户端分发消费端点（contract §4）：
	// manifest/制品端点用拉取密钥（X-Client-Key）鉴权，与运营浏览器 JWT 入口物理隔离，
	// 故挂在 api（公网、仅限流）而非 protected（JWT）。内容可信靠 manifest 签名而非密钥。
	if svcs.ClientChannel != nil && (svcs.ClientVersion != nil || svcs.ClientTelemetry != nil || svcs.ClientRuntimeState != nil || svcs.ClientDistSecurity != nil) {
		// L7 防护：消费端点独立子组挂 IP 黑白名单 + per-IP 限流 + 并发信号量，
		// 不影响其它 api 路由。L3/L4 容量型 DDoS 靠 CDN/云清洗，不在此。
		consumerGroup := api.Group("")
		if svcs.ClientIPGuard != nil {
			consumerGroup.Use(middleware.ClientDistGuard(svcs.ClientIPGuard, 5, 20, 256))
		}
		if svcs.ClientVersion != nil {
			clientConsumerHandler := NewClientVersionHandler(svcs.ClientVersion, svcs.ClientChannel, svcs.Audit, svcs.ClientMachine, svcs.ClientDistTracking, svcs.ClientDistSecurity)
			clientConsumerHandler.RegisterConsumerRoutes(consumerGroup)
		}
		// 客户端遥测上报：同为面向玩家公网端点，挂守卫子组（拉取密钥鉴权 + L7 防护）。
		if svcs.ClientTelemetry != nil {
			NewClientTelemetryHandler(svcs.ClientTelemetry, svcs.ClientChannel, svcs.ClientDistSecurity).RegisterRoutes(consumerGroup)
		}
		if svcs.ClientRuntimeState != nil {
			NewClientDistRuntimeHandler(svcs.ClientRuntimeState, svcs.ClientDistTracking, svcs.ClientChannel, svcs.Audit, svcs.ClientDistSecurity).RegisterConsumerRoutes(consumerGroup)
		}
		if svcs.ClientDistSecurity != nil {
			NewClientSecurityHandler(svcs.ClientDistSecurity, svcs.Audit).RegisterConsumerRoutes(consumerGroup)
		}
	}

	// 需要认证的路由
	protected := api.Group("")
	if svcs.Business != nil {
		// 先于会话校验，认证失败同样禁止缓存并留下脱敏结果。
		protected.Use(probeDiagnosticsAudit(svcs.Audit))
	}
	// 用户令牌分流置于 JWT 之前：jmut_ 走 UserTokenAuth，其余前缀交给 JWTAuth。
	// 顺序不可调换，否则 jmut_ 会先被 JWTAuth 判为「Token 无效」。
	if svcs.UserToken != nil {
		protected.Use(middleware.UserTokenAuth(svcs.UserToken))
	}
	protected.Use(middleware.JWTAuth(jwtSecret))
	protected.Use(middleware.Audit(middleware.AuditConfig{
		RecordFunc: func(userID uint, action, targetType, targetID, detail, ip string, success bool, errMsg string) {
			svcs.Audit.RecordResultSafe(userID, action, targetType, targetID, detail, ip, success, errMsg)
		},
	}))
	// 加载授权上下文（用户角色 + 组成员关系 + 权限树节点），供后续权限判断使用
	protected.Use(middleware.LoadAccess(svcs.Authz))
	registerSetupGuide(protected, svcs)
	if svcs.TestLeases != nil {
		registerTestLeaseAdmin(protected, svcs.TestLeases)
	}
	if svcs.GitOps != nil {
		registerGitOps(api, protected, svcs.GitOps, svcs.Audit)
	}
	if svcs.ReleaseDesk != nil {
		registerReleaseDesk(protected, svcs.ReleaseDesk, svcs.Audit)
	}
	if svcs.GitOpsWorkspace != nil {
		registerGitOpsWorkspace(protected, svcs.GitOpsWorkspace, svcs.Audit, svcs.Authz)
	}
	if svcs.GitOpsImportDrift != nil {
		registerGitOpsImportDrift(protected, svcs.GitOpsImportDrift, svcs.Authz, svcs.InstanceGroup, svcs.Audit)
	}
	if svcs.SafeRelease != nil {
		registerSafeRelease(protected, svcs.SafeRelease, svcs.Audit)
	}
	if svcs.TopologyRelease != nil {
		registerTopologyRelease(protected, svcs.TopologyRelease, svcs.Audit)
		registerTopologyOverview(protected, svcs.TopologyRelease)
		if svcs.GitOpsManifest != nil {
			registerTopologyLock(protected, svcs.TopologyRelease, svcs.GitOpsManifest, svcs.Authz, svcs.Audit)
		}
	}
	if svcs.GitOpsManifest != nil {
		registerGitOpsManifest(protected, svcs.GitOpsManifest, svcs.Authz, svcs.Audit)
	}
	if svcs.PrivateAccess != nil {
		registerPrivateAccess(protected, svcs)
	}
	if svcs.GitOpsRollback != nil {
		registerGitOpsRollback(protected, svcs.GitOpsRollback, svcs.Authz, svcs.Audit, svcs.UserToken)
	}

	// 权限树：seed 系统角色模板 + /auth/me 扩展 + /rbac 管理面
	permSvc := svcs.Permission
	if permSvc == nil && svcs.Authz != nil {
		permSvc = svcs.Authz.Permissions()
	}
	if permSvc != nil {
		if err := permSvc.SeedSystemRoles(); err != nil {
			slog.Error("seed system role templates failed", "err", err)
		}
		NewAuthMeHandler(svcs.Authz, permSvc, svcs.DevMode).RegisterRoutes(protected)
		NewRBACHandler(permSvc, svcs.User).RegisterRoutes(protected)
	}

	// 用户自助令牌：登录用户管理自己的 jmut_ 令牌，无需额外权限节点。
	// 平台管理员可吊销他人令牌（handler 内判定）。
	if svcs.UserToken != nil {
		NewUserTokenHandler(svcs.UserToken, svcs.Audit).RegisterRoutes(protected)
	}

	// 设备授权（RFC 8628）：CLI 侧端点匿名（此时尚无凭证），确认端点需 JWT。
	if svcs.DeviceFlow != nil {
		deviceHandler := NewDeviceFlowHandler(svcs.DeviceFlow)
		publicGroup := api.Group("")
		deviceHandler.RegisterAnonymousRoutes(publicGroup)
		deviceHandler.RegisterAuthorizeRoutes(protected)
	}

	// OAuth 2.1 授权服务器：外部客户端无法使用长期 Token，
	// 只能走 Authorization Code + PKCE。
	//
	// 发现端点挂在**根路径**（/.well-known/...）：客户端按 issuer 域名直接拼该
	// 路径探测，不会带 /api/v1 前缀。注册/授权/令牌端点匿名（它们本身就是
	// 认证入口），仅授权确认需要登录态。
	if svcs.OAuth != nil {
		oauthHandler := NewOAuthHandler(svcs.OAuth)
		oauthHandler.RegisterWellKnownRoutes(r)
		publicGroup := api.Group("")
		oauthHandler.RegisterOAuthRoutes(publicGroup)
		oauthHandler.RegisterAuthorizeConfirmRoutes(protected)
		// 后台管理：用户查看并撤销自己已授权的连接器。
		oauthHandler.RegisterManagementRoutes(protected)
	}

	// 所有认证用户可访问的资源（路由组挂权限节点，清空模板后 API 403）
	{
		// 域级读权限子组：组内无节点即整组拒绝
		permRead := func(nodes ...string) *gin.RouterGroup {
			return protected.Group("", middleware.RequireAnyPerm(nodes...))
		}

		nodeHandler := NewNodeHandler(svcs.Node, svcs.Audit)
		nodeHandler.RegisterRoutes(permRead("node.read", "node.manage"))

		jdkHandler := NewJDKHandler(svcs.JDK)
		jdkHandler.RegisterRoutes(permRead("node.read", "node.manage"))

		// 节点运行时管理：制品缓存（列/清/逐项清/设上限）+ JDK 版本目录（foojay）+ 目录浏览。
		// Handler 内部按平台管理员收敛 + 破坏性操作写审计。
		if svcs.NodeRuntime != nil {
			nodeRuntimeHandler := NewNodeRuntimeHandler(svcs.NodeRuntime, svcs.Audit)
			nodeRuntimeHandler.RegisterRoutes(permRead("node.read", "node.manage"))
		}

		// 节点运行时库：统一 Runtime 视图（node_jdks + node_runtimes 读侧拼装）+
		// 扫描发现 + 泛化登记/删除。仅平台管理员；扫描/登记/删除写审计。
		if svcs.RuntimeLibrary != nil {
			runtimeLibraryHandler := NewRuntimeLibraryHandler(svcs.RuntimeLibrary, svcs.Audit)
			runtimeLibraryHandler.RegisterRoutes(permRead("node.read", "node.manage"))
		}

		// 节点级出站代理：查看/设置某节点继承全局或自定义代理。
		// Handler 内按平台管理员收敛 + 设置写审计；经心跳下发 Worker 运行时生效。
		if svcs.NodeProxy != nil {
			nodeProxyHandler := NewNodeProxyHandler(svcs.NodeProxy, svcs.Audit)
			nodeProxyHandler.RegisterRoutes(permRead("node.read", "node.manage"))
		}

		// Docker 镜像管理：节点级列出/拉取/删除本机镜像。仅平台管理员。
		if svcs.DockerImage != nil {
			dockerImageHandler := NewDockerImageHandler(svcs.DockerImage)
			dockerImageHandler.RegisterRoutes(permRead("node.manage"))
		}

		instanceHandler := NewInstanceHandler(svcs.Instance, svcs.Authz)
		instanceHandler.RegisterRoutes(permRead("instance.read"))

		// 平台审批中心（493）。
		//
		// 两组端点分开挂：`/approvals/own/*` 由 session 归属决定范围（任何登录用户都能看自己的），
		// `/approvals` 与决策端点则要求 approval.read / approval.decide 权限节点。
		// 决策端点即使被越权访问，服务层还有一道「Agent 身份不可决策」——不靠路由守卫兜底。
		if svcs.Approval != nil {
			// 把高危 action 接到领域动作（492）。
			//
			// 必须在注册路由之前接：执行器没有 adapter 时批准会「失败关闭」，
			// 而那种表现看起来像执行器坏了，实际是装配漏了。返回值是缺 adapter 的
			// action 名单，只记录不中断——缺哪个由覆盖度测试把关，不在启动期 panic。
			if svcs.ApprovalExec != nil {
				// 执行面审计（approval.executed / approval.execute_failed）。
				svcs.ApprovalExec.SetAudit(svcs.Audit)
				unwired := service.RegisterApprovalAdapters(svcs.ApprovalExec, service.ApprovalAdapterDeps{
					ProbeUpdate:   svcs.ProbeUpdate,
					Instance:      svcs.Instance,
					Node:          svcs.Node,
					File:          svcs.File,
					FileVersion:   svcs.FileVersion,
					Config:        svcs.Config,
					Bot:           svcs.Bot,
					InstanceGroup: svcs.InstanceGroup,
					Network:       svcs.Network,
					Registration:  svcs.Registration,
					Snapshot:      svcs.Snapshot,
					BinaryVersion: svcs.BinaryVersion,
					Provision:     svcs.Provision,
					Transfer:      svcs.AgentTransfer,
					Agent:         svcs.AgentToken,
					Plugin:        svcs.Plugin,
					Secret:        svcs.SecretReveal,
				})
				if len(unwired) > 0 {
					slog.Warn("部分高危 action 尚无 adapter，批准后将失败关闭", "actions", unwired)
				}
			}
			approvalHandler := NewApprovalHandler(svcs.Approval, svcs.ApprovalExec, svcs.Audit)
			approvalHandler.authz = svcs.Authz
			approvalHandler.RegisterRoutes(protected)
			approvalHandler.RegisterAdminRoutes(
				permRead("approval.read", "approval.decide"),
				permRead("approval.decide"),
			)
		}

		// 实例批量操作：独立 handler，挂 /instances/batch（与单实例路由共存）。
		instanceBatchHandler := NewInstanceBatchHandler(svcs.InstanceBatch, svcs.Authz)
		instanceBatchHandler.RegisterRoutes(permRead("instance.read", "instance.operate", "instance.write"))

		// 实例滚动/分批/灰度编排：独立 handler，挂 /instances/rolling。
		if svcs.InstanceRolling != nil {
			NewInstanceRollingHandler(svcs.InstanceRolling, svcs.Authz, svcs.Audit).
				RegisterRoutes(permRead("instance.read", "instance.operate"))
		}

		// 实例组织分组树：多级嵌套文件夹式归类 + 实例 M:N，
		// 正交于用户组 / 网络群组；读 instance:read、写 instance:write，挂 /instance-groups。
		if svcs.InstanceGroup != nil {
			instanceGroupHandler := NewInstanceGroupHandler(svcs.InstanceGroup, svcs.Authz)
			instanceGroupHandler.RegisterRoutes(permRead("instance.read"))
		}

		// 侧边栏自由布局：登录用户个人偏好，按 currentUserID 隔离；挂 instance.read 权限组。
		if svcs.SidebarFreeLayout != nil {
			NewSidebarFreeLayoutHandler(svcs.SidebarFreeLayout).RegisterRoutes(permRead("instance.read"))
		}

		// Beacon 拓扑拉取：手动触发从 Beacon 拉取区服结构树并映射为
		// 分组树 + 补 region:/zone:/role: 标签。可选协同——未配置 beacon.endpoint 时端点仍注册
		// 但返回 503 明确提示（不静默成功），未部署 Beacon 时本平台全部功能不受影响。
		if svcs.BeaconSync != nil {
			beaconHandler := NewBeaconHandler(svcs.BeaconSync, svcs.Authz)
			beaconHandler.RegisterRoutes(permRead("instance.write"))
		}

		// 探针在线更新：单实例 + 批量下发已选版本，下次重启生效。instance:operate。
		if svcs.ProbeUpdate != nil {
			probeUpdateHandler := NewProbeUpdateHandler(svcs.ProbeUpdate, svcs.Instance, svcs.Authz, svcs.ArtifactVersion)
			probeUpdateHandler.RegisterRoutes(permRead("instance.read", "instance.operate"))
		}
		// 探针托管配置：三层配置编辑、灰度下发编排（批次/熔断/回滚）、对账矩阵。
		// 写端点会改变所有被覆盖实例的运行行为，故与「改实例配置」同档，走 instance.write。
		if svcs.ManagedConfig != nil && svcs.ManagedPush != nil && svcs.ManagedMatrix != nil {
			managedConfigHandler := NewManagedConfigHandler(svcs.ManagedConfig, svcs.ManagedPush, svcs.ManagedMatrix, svcs.Authz, svcs.Instance)
			managedConfigHandler.RegisterRoutes(
				permRead("instance.read", "instance.write"),
				permRead("instance.write"))
		}
		if svcs.ArtifactVersion != nil {
			NewArtifactVersionHandler(svcs.ArtifactVersion).RegisterSelectionRoutes(permRead("instance.read", "node.read", "node.manage"))
		}

		terminalHandler := NewTerminalHandler(svcs.Terminal, svcs.Authz)
		terminalHandler.RegisterRoutes(permRead("terminal.access"))

		fileHandler := NewFileHandler(svcs.File, svcs.FileVersion, svcs.Authz)
		fileHandler.RegisterRoutes(permRead("file.read"))

		// 插件/模组单服管理：实例级隔离，复用 file gRPC 完成文件操作。
		pluginHandler := NewPluginHandler(svcs.Plugin, svcs.Authz, svcs.Audit)
		pluginHandler.RegisterRoutes(permRead("file.read", "file.write"))

		configHandler := NewConfigHandler(svcs.Config, svcs.Authz)
		configHandler.SetConfigSource(svcs.ConfigSource)
		configHandler.SetAudit(svcs.Audit)
		configHandler.RegisterRoutes(permRead("file.read", "instance.read", "file.write", "instance.write"))

		// 配置基线下发/漂移/收敛：独立 handler，挂 /config-baselines。
		if svcs.ConfigBaseline != nil {
			NewConfigBaselineHandler(svcs.ConfigBaseline, svcs.Authz, svcs.Audit).
				RegisterRoutes(permRead("file.read", "instance.read", "file.write", "instance.write"))
		}

		// 配置分层覆盖：独立前缀 /config-files，与实例级 /instances/:id/configs 分开。
		// 纳管的 adopt / adopt/preview / health 是静态段，必须先于 /:id 通配注册，
		// 否则 gin 会把它们当成「id=adopt」的详情请求。
		if svcs.ConfigAdopt != nil {
			NewConfigAdoptHandler(svcs.ConfigAdopt, svcs.Authz, svcs.Audit).
				RegisterRoutes(permRead("file.read", "instance.read", "file.write", "instance.write"))
		}
		if svcs.ConfigFile != nil {
			NewConfigFileHandler(svcs.ConfigFile, svcs.Authz, svcs.Audit).
				WithInstanceGroups(svcs.InstanceGroup).
				RegisterRoutes(permRead("file.read", "instance.read", "file.write", "instance.write"))
		}

		// 配置分批灰度与生效编排（532）：独立前缀 /config-deliveries。
		if svcs.ConfigDelivery != nil {
			NewConfigDeliveryHandler(svcs.ConfigDelivery, svcs.Authz, svcs.Audit).
				WithInstanceGroups(svcs.InstanceGroup).
				RegisterRoutes(permRead("file.read", "instance.read", "file.write", "instance.write"))
		}
		// P6 GitOps 交付看板：先完成批次/目标/步骤登记与状态控制，执行体后续接入。
		if svcs.Delivery != nil {
			NewDeliveryHandler(svcs.Delivery, svcs.Authz).RegisterRoutes(
				protected,
				middleware.RequireAnyPerm("release.read", "instance.read"),
				middleware.RequireAnyPerm("release.write", "instance.write"),
				middleware.RequireAnyPerm("release.reclaim", "instance.write"),
			)
		}

		// Bot 分布式容量静态路由必须先于 /bots/:id 注册，且复用进程级 CapacityDirectory。
		if svcs.BotLoadCapacity != nil {
			NewBotLoadHandler(svcs.BotLoadCapacity, svcs.Instance, svcs.Authz).RegisterRoutes(permRead("bot.read", "bot.manage"))
		}
		// 模板静态路由也须先于 /bots/:id。
		if svcs.BotLoadTemplate != nil {
			NewBotLoadTemplateHandler(svcs.BotLoadTemplate, svcs.Authz).RegisterRoutes(permRead("bot.read", "bot.manage"))
		}
		if svcs.BotStressSession != nil {
			botStressSessionHandler := NewBotStressSessionHandler(
				svcs.BotStressSession, svcs.Authz, svcs.BotLoadPreflight, svcs.BotLoadExecution, svcs.BotLoadReport, svcs.BotLoadMetrics, svcs.BotLoadProjection, svcs.BotLoadActions, svcs.Audit,
			)
			if svcs.File != nil {
				botStressSessionHandler.routeFiles = svcs.File
			}
			botStressSessionHandler.RegisterRoutes(permRead("bot.read", "bot.manage"))
		}
		if svcs.BotScenarioEvents != nil {
			NewBotActionSignalHandler(svcs.BotScenarioEvents).RegisterRoutes(permRead("bot.read", "bot.manage"))
		}
		if svcs.Capacity != nil {
			NewCapacityHandler(svcs.Capacity).RegisterRoutes(permRead("observability.read"), permRead("observability.write"))
		}

		if svcs.Bot != nil {
			game := service.NewBotGameService(svcs.Bot, svcs.BotStressSession, svcs.File, svcs.Player, svcs.Authz)
			(&BotGameHandler{game: game, auth: svcs.Authz, audit: svcs.Audit}).register(permRead("bot.manage"))
		}
		botHandler := NewBotHandler(svcs.Bot, svcs.Authz)
		botHandler.RegisterRoutes(permRead("bot.read"))

		playerHandler := NewPlayerHandler(svcs.Player, svcs.PlayerEvent, svcs.Authz, svcs.Audit)
		playerHandler.RegisterRoutes(permRead("player.read"))

		// 服务器状态：按需经探针桥取回某实例全量 Bukkit 状态（077），instance:read 且实例可访问。
		if svcs.ServerState != nil {
			serverStateHandler := NewServerStateHandler(svcs.ServerState, svcs.Authz)
			serverStateHandler.RegisterRoutes(permRead("instance.read"))
		}

		// 崩溃诊断：实例崩溃快照列表/趋势 + 平台总览（增强），instance:read 且实例可访问。
		if svcs.CrashSnapshot != nil {
			NewCrashSnapshotHandler(svcs.CrashSnapshot, svcs.Authz, svcs.Audit).RegisterRoutes(permRead("instance.read"))
		}

		// 二进制/Beacon 版本管理：读走 instance.read；升级/回滚在 handler 内叠加
		// instance.write 权限节点 + canManageInstance（B-2：只读角色不得替换实例可执行文件）。
		if svcs.BinaryVersion != nil {
			NewBinaryVersionHandler(svcs.BinaryVersion, svcs.Authz).RegisterRoutes(permRead("instance.read"))
		}

		// 运行期配额：配额视图 + 实时用量 + 强制状态，instance:read 且实例可访问。
		if svcs.Quota != nil {
			NewQuotaHandler(svcs.Quota, svcs.Authz).RegisterRoutes(permRead("instance.read"))
		}

		// 实例整机快照与一键回滚：读走 instance.read；创建/回滚在 handler 内叠加
		// instance.write 权限节点、删除用 instance.delete（B-2：只读角色不得覆盖实例目录）。
		if svcs.Snapshot != nil {
			NewSnapshotHandler(svcs.Snapshot, svcs.Authz, svcs.Audit).RegisterRoutes(permRead("instance.read"))
		}

		// JBIS 业务对接：经探针桥下发业务命令（domain.action+payload）并透传结果，instance:operate 且实例可访问。
		// 仅保留纯透传通道；业务事件读接口（events / economy.*）已退役。
		if svcs.Business != nil {
			// 诊断要求多个读权限同时成立，不能复用业务透传的任一权限放行规则。
			diagnostics := protected.Group(middleware.ProbeDiagnosticsPath)
			query := probeDiagnosticsHandler(svcs.Business, svcs.Authz)
			diagnostics.GET("", query)
			protected.GET(middleware.RuntimePluginsPath, query)
			for _, category := range middleware.ProbeDiagnosticsQueries() {
				diagnostics.POST("/"+category, query)
			}
			businessHandler := NewBusinessHandler(svcs.Business, svcs.Authz, svcs.Audit)
			businessHandler.RegisterRoutes(permRead("instance.read", "instance.business.write", "instance.operate"))
		}

		// 业务批量命令：目标解析 + 跨区风险分级 + confirmToken
		// + 流式进度。预览需 instance:operate（只解析不产生副作用），执行需
		// instance:business:write（与单实例写动作同级，Handler 内部叠加）。
		if svcs.BusinessBatch != nil {
			NewBusinessBatchHandler(svcs.BusinessBatch, svcs.Authz, svcs.Audit).
				RegisterRoutes(permRead("instance.read", "instance.business.write", "instance.operate"))
		}

		// 业务对账协调接口：`POST /business/reconcile`。
		//
		// 只读通道，故权限与单实例读动作同级（instance:operate），**不要求**
		// instance:business:write——对账不该逼只读账号去借写权限。
		// 「拒绝写动作」由服务层查 manifest 兜底（不靠权限节点表达，因为权限节点
		// 无法区分同一 domain 下的读写动作）。
		if svcs.BusinessReconcile != nil {
			NewBusinessReconcileHandler(svcs.BusinessReconcile, svcs.Authz, svcs.Audit).
				RegisterRoutes(permRead("instance.read", "instance.operate"))
		}

		// 桥能力接入：桥线路状态 / 事件主题订阅 / 业务域状态。
		//
		// 三条都是诊断与通道治理，权限统一 instance.read：订阅改的是「上报多少」，
		// 不是实例配置也不是业务数据，提到 instance.operate 只会逼运维去借写权限。
		if svcs.Bridge != nil {
			NewBridgeHandler(svcs.Bridge, svcs.Authz).RegisterRoutes(permRead("instance.read"))
		}

		eventHandler := NewEventHandler(svcs.Event, svcs.Authz)
		eventHandler.RegisterRoutes(permRead("instance.read", "node.read"))

		// 组相关：列表/创建由 group:read/group:manage 节点控制，
		// 组级资源（:id）由 GroupHandler 内部按授权上下文收敛
		groupHandler := NewGroupHandler(svcs.Group, svcs.Authz)
		groupHandler.RegisterRoutes(permRead("group.read"))

		alertHandler := NewAlertHandler(svcs.Alert, svcs.AlertChannel)
		alertHandler.SetQQDiscovery(svcs.QQDiscovery)
		alertHandler.SetQQBind(svcs.QQBind)
		alertHandler.RegisterRoutes(permRead("alert.read", "alert.manage"))

		scheduleHandler := NewScheduleHandler(svcs.Schedule)
		scheduleHandler.RegisterRoutes(permRead("schedule.read"))

		backupHandler := NewBackupHandler(svcs.Backup, svcs.Authz)
		backupHandler.RegisterRoutes(permRead("backup.read", "backup.write"))
		if svcs.WorldBackup != nil {
			worldBackupHandler{svc: svcs.WorldBackup, authz: svcs.Authz}.register(permRead("backup.read", "backup.write"))
		}
		if svcs.WorldRestore != nil {
			worldRestoreHandler{svc: svcs.WorldRestore, authz: svcs.Authz}.register(permRead("backup.read", "backup.write", "backup.restore"))
		}

		templateHandler := NewTemplateHandler(svcs.Template)
		templateHandler.RegisterRoutes(permRead("template.read", "template.manage"))

		// 制品库：平台级共享资源，Handler 内部按平台管理员收敛。
		assetHandler := NewAssetHandler(svcs.Asset)
		assetHandler.RegisterRoutes(permRead("node.manage", "node.read"))
		if svcs.ArtifactCatalog != nil {
			artifactCatalogHandler{catalog: svcs.ArtifactCatalog, nodes: svcs.NodeRuntime, audit: svcs.Audit}.registerRoutes(protected)
		}

		// 运行时与制品全局页聚合：JDK 矩阵 + 引用实例 + 制品占用/去重/冷热；
		// 另含多运行时矩阵与强制刷新（写审计）。平台级共享资源，Handler 内部按平台管理员收敛。
		if svcs.RuntimeAssets != nil {
			runtimeAssetsHandler := NewRuntimeAssetsHandler(svcs.RuntimeAssets, svcs.Audit)
			runtimeAssetsHandler.RegisterRoutes(permRead("node.read", "node.manage"))
		}

		// 日志中心：实例日志走 VL 联邦（/logs/federation）；平台日志走进程日志文件尾部
		// （/diagnostics/log）。CP `logs` 表已废弃，这里不再注册 /logs 与 /logs/export。
		// 跨 Worker 日志联邦查询：复用 log.read 权限；平台管理员或授权实例范围。
		logCoord := svcs.LogCoord
		if logCoord == nil {
			logCoord = testLogCoord
		}
		if logCoord != nil {
			NewLogFederationHandler(logCoord, svcs.Authz, svcs.Instance).RegisterRoutes(permRead("log.read"))
		}
		// Worker 受管 VictoriaLogs 状态/启停：仅平台节点管理权限，经反向隧道。
		// 归档端点另需目标级授权（M-4B）：自定义角色获得 node.manage 后不得越权指定任意 target。
		if svcs.LogRuntimePool != nil && svcs.Node != nil {
			logRuntimeHandler := NewLogRuntimeHandler(svcs.Node, svcs.LogRuntimePool, svcs.Authz, svcs.Instance, svcs.LogRuntimeHolders)
			// 人工归档导入必须留痕：注入审计服务（未注入时不落审计，但不阻断主流程）。
			logRuntimeHandler.SetAudit(svcs.Audit)
			logRuntimeHandler.RegisterRoutes(permRead("node.manage"))
		}
		if svcs.LogVLAssets != nil && svcs.SelfUpdate != nil && svcs.Node != nil {
			assets := NewLogVLAssetHandler(svcs.LogVLAssets, svcs.SelfUpdate, svcs.Node)
			assets.SetDelivery(svcs.LogRuntimePool, svcs.EnrollInstall.ScriptBaseURL)
			assets.RegisterAdminRoutes(permRead("system.update"))
			assets.RegisterNodeRoutes(permRead("node.manage"))
		}
		// 进程自身日志诊断（不存储、不检索）：仅平台管理员，handler 内部再判一次。
		// 与日志中心严格分开：它只回答“本进程最近发生了什么”，不做关键字/时间窗/分页。
		NewDiagnosticsLogHandler(svcs.ProcessLogPath).RegisterRoutes(permRead("system.update"))
		// 节点（Worker）进程日志尾部：经反向隧道拉取，同样仅平台管理员。
		NewNodeDiagnosticsHandler(svcs.Node, svcs.LogRuntimePool).RegisterRoutes(permRead("node.manage"))

		// 日志入库切换与 Legacy 只读管理面：随 logs 表废弃一并未注册。

		// 时序监控历史曲线：node 维度对认证用户开放，instance 维度按 CanAccessInstance 收敛。
		metricHandler := NewMetricHandler(svcs.Metric, svcs.Authz, svcs.CapacityTrend)
		// cluster-snapshot 的燃烧告警区需要告警服务（缺省时该区降级为空数组）。
		metricHandler.SetAlertService(svcs.Alert)
		metricHandler.RegisterRoutes(permRead("monitor.read", "stats.read"))
		if svcs.PlatformObservability != nil {
			observabilityHandler := NewObservabilityHandler(svcs.PlatformObservability)
			observabilityHandler.RegisterRoutes(permRead("monitor.read", "stats.read", "node.read"))
		}

		// 全局任务中心：认证用户可见，非管理员只见自己发起的任务（service 层收敛）。
		if svcs.Task != nil {
			taskHandler := NewTaskHandler(svcs.Task)
			taskHandler.RegisterRoutes(permRead("task.read"))
		}

		// 站内信：认证用户只读/操作自己的站内信。
		if svcs.Notification != nil {
			notificationHandler := NewNotificationHandler(svcs.Notification)
			notificationHandler.RegisterRoutes(permRead("notification.read"))
		}

		// 统一通知中心：聚合站内信 + 告警为一条只读通知流，
		// 页眉单铃铛 + 通知中心页消费。认证用户（消息按本人、告警按授权范围）。
		if svcs.NotificationFeed != nil {
			registerInbox(protected, svcs.NotificationFeed, svcs.Authz, svcs.ApprovalExec)
			notificationFeedHandler := NewNotificationFeedHandler(svcs.NotificationFeed)
			notificationFeedHandler.RegisterRoutes(permRead("notification.read", "alert.read", "alert.manage"))
		}
	}

	// 平台级资源：按权限树节点收敛（超级管理员节点全量恒通过；不再一刀切 RequireRole 10）
	{
		permRead := func(nodes ...string) *gin.RouterGroup {
			return protected.Group("", middleware.RequireAnyPerm(nodes...))
		}
		if svcs.User != nil {
			userHandler := NewUserHandler(svcs.User)
			userHandler.RegisterRoutes(permRead("user.read", "user.manage"))
		}

		auditHandler := NewAuditHandler(svcs.Audit)
		auditHandler.RegisterRoutes(permRead("audit.read"))

		// 一键搭建子服与核心查询、搭建代理：平台管理员
		provisionHandler := NewProvisionHandler(svcs.Core, svcs.Provision, svcs.Proxy, svcs.Clone)
		provisionHandler.RegisterRoutes(permRead("instance.create", "node.manage"))

		// 导入现有服务器：就地接管 / 搬迁托管区。平台管理员 + 审计。
		if svcs.ImportServer != nil {
			importServerHandler := NewImportServerHandler(svcs.ImportServer, svcs.Audit)
			importServerHandler.RegisterRoutes(permRead("instance.create", "node.manage"))
		}

		// 群组服关系模型：角色注册、Network 软标签。平台管理员。
		registrationHandler := NewRegistrationHandler(svcs.Registration)
		registrationHandler.RegisterRoutes(permRead("network.manage", "node.manage"))

		networkHandler := NewNetworkHandler(svcs.Network)
		networkHandler.RegisterRoutes(permRead("network.read", "network.manage"))

		// 群组拓扑聚合：一次返全量 proxy 注册 + network 成员归属，消 per-proxy N+1。
		// 权限面 network.read/network.manage（组管理员/运维/只读亦持 network.read），
		// 故 instances 投影在 handler 内按调用者可访问实例收敛（自审修复）。
		topologyHandler := NewTopologyHandler(svcs.Registration, svcs.Network, svcs.Instance, svcs.Authz)
		topologyHandler.RegisterRoutes(permRead("network.read", "network.manage"))

		// 备份远程存储后端：含凭证 env 引用，平台级配置。
		if svcs.BackupStorage != nil {
			backupStorageHandler := NewBackupStorageHandler(svcs.BackupStorage)
			backupStorageHandler.RegisterRoutes(permRead("backup.read", "backup.write", "node.manage"))
		}

		// 制品存储渠道。
		if svcs.ArtifactStorage != nil {
			NewArtifactStorageHandler(svcs.ArtifactStorage).RegisterRoutes(permRead("node.manage"))
		}

		if svcs.ArtifactMigration != nil {
			NewArtifactMigrationHandler(svcs.ArtifactMigration).RegisterRoutes(permRead("node.manage"))
		}

		if svcs.ArtifactReconcile != nil {
			NewArtifactReconcileHandler(svcs.ArtifactReconcile, svcs.Audit).RegisterRoutes(permRead("node.manage"))
		}

		// 平台配置。
		if svcs.Settings != nil {
			settingsHandler := NewSettingsHandler(svcs.Settings)
			settingsHandler.RegisterRoutes(permRead("settings.read", "settings.write", "license.read"))
		}

		// 日志采集配置：平台默认 + 节点级覆盖（两层），经心跳下发 Worker 生效。
		// 平台端点沿用平台配置口径；节点端点读沿用节点读、写仅平台管理员（同节点代理 ）。
		if svcs.Settings != nil && svcs.Node != nil {
			logAcqHandler := NewLogAcqSettingsHandler(svcs.Settings, svcs.Node, svcs.Audit)
			logAcqHandler.RegisterPlatformRoutes(permRead("settings.read", "settings.write", "license.read"))
			logAcqHandler.RegisterNodeRoutes(permRead("node.read", "node.manage"))
		}

		// AI 助手配置：可用模型摘要对所有登录用户开放，
		// 管理子域由 handler 内部按 IsPlatformAdmin 把守（不挂 permRead——
		// 供应商配置掌握出站地址与凭据引用，不能按业务权限节点放行）。
		if svcs.Assistant != nil {
			NewAssistantHandler(svcs.Assistant, svcs.Audit).RegisterRoutes(protected.Group("/assistant"))
		}

		// AI 助手对话运行时（Phase D）：与共用 `/assistant` 前缀，
		// 但注册的是不同子路径（conversations / runs），故各自 Group 一次即可——
		// 用两个 Group 而不是把两个 handler 塞进同一个 group 变量，是为了让
		// 「哪些端点由哪一层把关」在代码里保持可见（本层无额外权限节点，权限是会话归属）。
		if svcs.AssistantChat != nil {
			NewAssistantChatHandler(svcs.AssistantChat).RegisterRoutes(protected.Group("/assistant"))
		}
		if svcs.AssistantMCP != nil {
			// 全部仅平台管理员（§6）。复用 assistant 已有的管理员门禁，
			// 而不是 requirePlatformAdmin：后者语义是 node.manage，口径不同。
			admin := protected.Group("/assistant/admin")
			admin.Use(requireAssistantAdmin())
			NewAssistantMCPHandler(svcs.AssistantMCP).RegisterRoutes(admin)
		}

		if svcs.OrphanRuntime != nil {
			NewOrphanRuntimeHandler(svcs.OrphanRuntime).RegisterRoutes(permRead("node.manage", "instance.read"))
		}

		if svcs.BotReclaim != nil {
			// F5：读路由挂 bot.read|bot.manage；处置写路由仅挂 bot.manage（避免仅持 bot.read 即可停用）。
			NewBotReclaimHandler(svcs.BotReclaim).RegisterRoutes(
				permRead("bot.manage", "bot.read"),
				permRead("bot.manage"),
			)
		}

		if svcs.Diagnostics != nil {
			NewDiagnosticsHandler(svcs.Diagnostics).RegisterRoutes(permRead("node.manage", "node.read"))
		}

		if svcs.Storage != nil {
			storageHandler := NewStorageHandler(svcs.Storage)
			storageHandler.RegisterRoutes(permRead("node.manage"))
		}

		// 客户端分发频道与拉取密钥。
		if svcs.ClientChannel != nil {
			clientChannelHandler := NewClientChannelHandler(svcs.ClientChannel, svcs.Audit)
			clientChannelHandler.RegisterRoutes(permRead("channel.read", "channel.write"))
		}

		if svcs.ClientVersion != nil && svcs.ClientChannel != nil {
			clientVersionHandler := NewClientVersionHandler(svcs.ClientVersion, svcs.ClientChannel, svcs.Audit, svcs.ClientMachine, svcs.ClientDistTracking, svcs.ClientDistSecurity)
			clientVersionHandler.RegisterPublishRoutes(permRead("dist.publish", "channel.write"))
		}

		if svcs.ClientChannel != nil {
			NewClientUpdaterConfigHandler(svcs.ClientChannel).RegisterRoutes(permRead("channel.read", "channel.write"))
		}

		if svcs.ClientChunkUpload != nil && svcs.ClientChannel != nil {
			clientChunkUploadHandler := NewClientChunkUploadHandler(svcs.ClientChunkUpload, svcs.ClientChannel, svcs.Audit)
			clientChunkUploadHandler.RegisterRoutes(permRead("dist.publish", "channel.write"))
		}

		if svcs.ClientUploadEfficiency != nil && svcs.ClientChannel != nil {
			clientUploadEffHandler := NewClientUploadEfficiencyHandler(svcs.ClientUploadEfficiency, svcs.ClientChannel, svcs.Audit)
			clientUploadEffHandler.RegisterRoutes(permRead("dist.publish", "channel.write"))
		}

		if svcs.ClientDistSecurity != nil {
			NewClientSecurityHandler(svcs.ClientDistSecurity, svcs.Audit).RegisterAdminRoutes(permRead("dist.ops.read", "dist.ops.write"))
		}

		if svcs.ClientIPGuard != nil {
			clientIPRuleHandler := NewClientIPRuleHandler(svcs.ClientIPGuard, svcs.Audit)
			clientIPRuleHandler.RegisterRoutes(permRead("dist.ops.write", "dist.ops.read"))
		}

		if svcs.ClientDistStats != nil {
			clientStatsHandler := NewClientStatsHandler(svcs.ClientDistStats)
			clientStatsHandler.RegisterRoutes(permRead("dist.ops.read", "stats.read", "channel.read"))
		}

		if svcs.ClientDistObservability != nil {
			clientDistObsHandler := NewClientDistObservabilityHandler(svcs.ClientDistObservability, svcs.Audit)
			clientDistObsHandler.RegisterRoutes(permRead("dist.ops.read", "stats.read"))
		}

		if svcs.ClientRuntimeState != nil && svcs.ClientDistTracking != nil {
			NewClientDistRuntimeHandler(svcs.ClientRuntimeState, svcs.ClientDistTracking, svcs.ClientChannel, svcs.Audit, svcs.ClientDistSecurity).RegisterAdminRoutes(permRead("dist.ops.read"))
		}

		if svcs.ClientDistExport != nil {
			NewClientDistExportHandler(svcs.ClientDistExport, svcs.Audit).RegisterRoutes(permRead("dist.ops.read", "stats.read"))
		}

		// 客户端更新器接入引导。
		NewClientUpdaterJarsHandler().RegisterRoutes(permRead("channel.read", "channel.write"))

		// 节点 enrollment token。
		if svcs.EnrollToken != nil {
			enrollTokenHandler := NewEnrollTokenHandler(svcs.EnrollToken, svcs.Audit, svcs.EnrollInstall, svcs.SelfUpdate)
			enrollTokenHandler.RegisterRoutes(permRead("node.manage"))
		}
		// Agent Token。
		if svcs.AgentToken != nil {
			NewAgentTokenHandler(svcs.AgentToken, svcs.Audit, svcs.AgentCallLog).RegisterAdminRoutes(permRead("agent.token.read", "agent.token.manage"))
		}
		if svcs.MCP != nil {
			svcs.MCP.RegisterActivityRoutes(permRead("agent.mcp.read", "agent.token.manage"))
		}
		// 数据库资源管理器。
		if svcs.DBBrowse != nil {
			dbBrowseHandler := NewDBBrowseHandler(svcs.DBBrowse)
			dbBrowseHandler.RegisterRoutes(permRead("system.db.browse"))
		}

		// 面板自更新。
		if svcs.SelfUpdate != nil {
			selfUpdateHandler := NewSelfUpdateHandler(svcs.SelfUpdate, svcs.Audit)
			selfUpdateHandler.RegisterRoutes(permRead("system.update"))
		}
		// 版本化制品包。
		if svcs.ArtifactVersion != nil {
			artifactHandler := NewArtifactVersionHandler(svcs.ArtifactVersion)
			// 插件桥是否可用（探针接入的能力前提）：未接线时如实报 false。
			if svcs.PluginBridgeReady != nil {
				artifactHandler.SetBridgeReady(svcs.PluginBridgeReady)
			}
			artifactHandler.RegisterRoutes(permRead("system.update", "node.manage"))
		}
	}

	// Agent 运维面：Bearer Agent Token（jmat_*），不走人类 JWT；策略在 CP 唯一真源。
	if svcs.AgentToken != nil && svcs.Instance != nil && svcs.Node != nil {
		agentGroup := api.Group("")
		agentGroup.Use(privateAgentGate(svcs.PrivateAccess, false))
		agentGroup.Use(middleware.AgentAuth(svcs.AgentToken))
		// 要求已注入 agent principal，否则 401（拒绝纯 JWT 误入此组的写路径混用）
		agentGroup.Use(func(c *gin.Context) {
			if a := middleware.GetAgentPrincipal(c); a != nil && svcs.PrivateAccess.Paused(a.ActAsUserID, a.TokenID) {
				c.AbortWithStatus(403)
				return
			}
			if middleware.GetAgentPrincipal(c) == nil {
				c.AbortWithStatusJSON(401, gin.H{"error": "UNAUTHORIZED", "message": "需要有效的 Agent Token（jmat_ 前缀）"})
				return
			}
			c.Next()
		})
		opsHandler := NewAgentOpsHandler(svcs.AgentToken, svcs.Instance, svcs.Node, svcs.Audit, svcs.AgentCallLog)
		// 三入口同策略：HTTP/CLI 入口也必须过审批闸，
		// 否则同一个 Token 换个 transport 就能跳过人工批准。
		opsHandler.testLeases = svcs.TestLeases
		opsHandler.SetApproval(svcs.Approval)
		// 开发模式（server.dev_mode）：审批闸整体让路，与 MCP 侧同口径。
		opsHandler.SetDevMode(svcs.DevMode)
		// 业务桥（serverops 等）：让持有 Agent Token 的程序（CLI / MCP 客户端 /
		// AI 助手 / 脚本 CI，见 docs/specs/agent-token/spec.md）在 token 的 scope 与
		// 能力范围内访问实例业务能力，而不必持有平台管理员账密。
		//
		// 注意：下游业务面板（Loom）并不走这条路径——它消费的是人类侧 JWT 鉴权的
		// /business/stream、/business/cursor、/business/reconcile。本端点面向机器身份，
		// 且 Agent 侧业务通道仅对 V2 Token 开放（V1 白名单表达不了业务动作粒度）。
		opsHandler.SetBusiness(svcs.Business)
		opsHandler.RegisterOpsRoutes(agentGroup)
	}

	// 业务事件流：`GET /api/v1/business/stream`（SSE）。
	//
	// 鉴权：对外契约（docs/openapi/external.yaml）的 security 是 AgentToken，业务台用 Agent Token 订阅；
	// 但运维页面看这条流时手里是浏览器 JWT，故采用「Agent Token 优先、JWT 兜底」的组合——
	// 两者都失败才 401。单 Token 并发上限按拿到的主体分别计（agent:<tokenId> / user:<id>）。
	if svcs.BusinessStream != nil {
		streamGroup := api.Group("")
		streamGroup.Use(businessStreamAuth(svcs.AgentToken, svcs.UserToken, svcs.Authz, jwtSecret))
		streamGroup.Use(privateBusinessGate(svcs.PrivateAccess))
		NewBusinessStreamHandler(svcs.BusinessStream).RegisterRoutes(streamGroup)
	}

	// 业务事件位点缺口查询：`GET /api/v1/business/cursor`。
	//
	// 鉴权与 SSE 订阅同一套（Agent Token 优先、JWT 兜底）：这是同一条业务通道的位点视角，
	// 若两者鉴权不一致，会出现「能订阅事件却查不到位点」的分裂，业务台无法完成缺口恢复。
	if svcs.BusinessCursor != nil {
		cursorGroup := api.Group("")
		cursorGroup.Use(businessStreamAuth(svcs.AgentToken, svcs.UserToken, svcs.Authz, jwtSecret))
		cursorGroup.Use(privateBusinessGate(svcs.PrivateAccess))
		NewBusinessCursorHandler(svcs.BusinessCursor).RegisterRoutes(cursorGroup)
	}

	// 对外只读统计契约：`/api/v1/stats/*` 五个只读端点。
	//
	// 鉴权同业务事件流：契约面向业务台等机器调用方（Agent Token），但统计卡片
	// 也是运维页面要看的（浏览器 JWT），故两者并列、都失败才 401。
	// 限流挂在鉴权之后（spec §4.4 的口径是「每 token 每分钟 120 次」，主体需先确定）。
	//
	// 注意路由前缀：契约路径是 `/stats/*`，相对于 servers.url 的 `/api/v1`。
	if svcs.Stats != nil {
		statsGroup := api.Group("")
		statsGroup.Use(statsAuth(svcs.AgentToken, svcs.UserToken, jwtSecret, svcs.Authz))
		statsGroup.Use(privateBusinessGate(svcs.PrivateAccess))
		statsGroup.Use(statsScreen(svcs.Stats))
		NewStatsHandler(svcs.Stats, svcs.Authz).RegisterRoutes(statsGroup)
	}

	// CP 内嵌 MCP 网关：Streamable HTTP + SSE。
	// 认证接受两种 Bearer：jmat_ 长期 Agent Token（CLI/CI），与 OAuth access token
	// （外部连接器）。两者都归结为 AgentPrincipal，MCP 工具层的权限判定完全复用。
	if svcs.MCP != nil && svcs.AgentToken != nil {
		mcpGroup := api.Group("/mcp")
		mcpGroup.Use(privateAgentGate(svcs.PrivateAccess, true))
		mcpGroup.Use(middleware.AgentAuth(svcs.AgentToken))
		mcpGroup.Use(middleware.OAuthAuth(svcs.OAuth, svcs.AgentToken, svcs.Authz))
		mcpGroup.Use(func(c *gin.Context) {
			if a := middleware.GetAgentPrincipal(c); a != nil && svcs.PrivateAccess.Paused(a.ActAsUserID, a.TokenID) {
				c.AbortWithStatus(403)
				return
			}
			if middleware.GetAgentPrincipal(c) == nil {
				// 按 MCP 授权规范返回 WWW-Authenticate。元数据 URL 必须对应当前资源：
				// SSE 客户端会校验 metadata.resource 与 /api/v1/mcp/sse 精确一致。
				resourcePath := "/api/v1/mcp"
				if strings.HasSuffix(c.Request.URL.Path, "/api/v1/mcp/sse") || strings.HasSuffix(c.Request.URL.Path, "/api/v1/mcp/message") {
					resourcePath += "/sse"
				}
				c.Header("WWW-Authenticate",
					`Bearer resource_metadata="`+buildBaseURL(c)+`/.well-known/oauth-protected-resource`+resourcePath+`"`)
				c.AbortWithStatusJSON(401, gin.H{"error": "UNAUTHORIZED", "message": "需要有效的 Bearer 令牌"})
				return
			}
			c.Next()
		})
		svcs.MCP.RegisterMCPRoutes(mcpGroup)
	}

	// Worker 一键安装脚本匿名静态端点：一键命令 `curl <cp>/install-worker.sh | sh`
	// 依赖 CP 自托管这两个脚本。显式注册（根路径、非 /api/v1）以先于下方 SPA NoRoute 回退命中。
	registerInstallScriptRoutes(r)

	// Agent 运维知识静态端点：匿名可读，供纯内网 agent 取 SKILL.md。
	// 同样需先于 SPA NoRoute 注册，否则会被回退成 index.html。
	registerSkillRoutes(r)

	// jmctl 二进制 CP-local 下载端点：install-worker 注入与 Worker 升级同步用。
	// 匿名可读（二进制不含机密），先于 SPA NoRoute 注册。
	registerJmctlDownloadRoutes(r)

	// Worker 二进制 CP-local 下载端点：匿名路径由短 token 保护，先于 SPA NoRoute 注册。
	if svcs.SelfUpdate != nil {
		NewSelfUpdateHandler(svcs.SelfUpdate, svcs.Audit).RegisterDownloadRoutes(r)
	}
	if svcs.LogVLAssets != nil && svcs.SelfUpdate != nil && svcs.Node != nil {
		NewLogVLAssetHandler(svcs.LogVLAssets, svcs.SelfUpdate, svcs.Node).RegisterDownloadRoutes(r)
	}
	// ServerProbe 由 Worker 从 CP 本地 CAS 主动拉取；短 token 不经请求日志记录。
	if svcs.ArtifactVersion != nil {
		NewArtifactVersionHandler(svcs.ArtifactVersion).RegisterDownloadRoutes(r)
	}

	// 前端静态文件（go:embed 嵌入）
	embed.RegisterStaticRoutes(r)

	return r
}

func skipSignedAssetAccessLog(c *gin.Context) bool {
	path := c.Request.URL.Path
	return strings.HasPrefix(path, "/worker-assets/") || strings.HasPrefix(path, "/probe-artifacts/") ||
		strings.HasPrefix(path, "/log-vl-assets/") ||
		// 无效的环境变量名也可能含有误粘贴的凭据，访问日志不能保留原始查询串。
		(strings.HasPrefix(path, "/api/v1/gitops/") && c.Request.URL.RawQuery != "") ||
		// 未经验证的工作区文件名也不能进入访问日志，操作由专用审计记录。
		strings.HasPrefix(path, "/api/v1/gitops/workspaces/")
}

func marshalAuditDetail(detail any) string {
	raw, err := json.Marshal(detail)
	if err != nil {
		slog.Warn("序列化审计详情失败", "error", err)
		return ""
	}
	return string(raw)
}

func parseUintDefault(raw string, fallback uint64) uint64 {
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return fallback
	}
	return value
}
