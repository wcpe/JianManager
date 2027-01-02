package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/wcpe/JianManager/internal/controlplane/privateaccess"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	// M4：内嵌 IANA 时区库。`/metrics/players/trend` 的 `tz` 参数依赖
	// `time.LoadLocation`，而官方容器镜像（alpine）不带 tzdata，systemd/裸机也可能缺
	// /usr/share/zoneinfo —— 缺库时任何合法时区名都会解析失败。内嵌后跨部署形态一致。
	_ "time/tzdata"

	"github.com/gin-gonic/gin"
	"github.com/jhump/grpctunnel/tunnelpb"
	"golang.org/x/term"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/database"
	cpembed "github.com/wcpe/JianManager/internal/controlplane/embed"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/logcoord"
	"github.com/wcpe/JianManager/internal/controlplane/mcp"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/router"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
	"github.com/wcpe/JianManager/internal/localipc"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/internal/platform/httpclient"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	"github.com/wcpe/JianManager/internal/version"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type botLoadServiceBundle struct {
	capacity       *service.BotLoadCapacityDirectory
	reservations   *service.BotLoadReservationStore
	signer         *service.BotLoadPlanTokenSigner
	preflight      *service.BotLoadPreflightService
	execution      *service.BotLoadExecutionService
	runCoordinator *service.BotLoadRunCoordinator
	actionResults  *service.ActionResultService
	barriers       *service.BarrierCoordinator
	signalRouter   *service.ActionSignalRouter
	scenarioEvents *service.ScenarioActionEventService
	coordinator    *service.BotFleetRuntimeCoordinator
	subscriptions  *service.BotFleetSubscriptionManager
	freshness      *service.BotFreshnessSweeper
}

// hasExistingClientKeyCiphertexts 只读探测需要可逆主密钥的存量字段。
// 密文存在而主密钥缺失时，生产启动必须阻止自动生成新钥匙，避免静默丢失凭据。
func hasExistingClientKeyCiphertexts(db *gorm.DB) (bool, error) {
	var artifactCount int64
	if err := db.Model(&model.ArtifactStorageChannel{}).
		Where("access_key_enc <> '' OR secret_key_enc <> ''").
		Count(&artifactCount).Error; err != nil {
		return false, fmt.Errorf("检查制品存储密文失败: %w", err)
	}
	if artifactCount > 0 {
		return true, nil
	}
	var channelCount int64
	if err := db.Model(&model.ClientPullKey{}).
		Where("key_enc <> ''").
		Count(&channelCount).Error; err != nil {
		return false, fmt.Errorf("检查客户端频道密文失败: %w", err)
	}
	return channelCount > 0, nil
}

func validateClientKeyCiphertexts(db *gorm.DB, enc *service.KeyEncryptor) error {
	if enc == nil {
		return errors.New("存量客户端密文存在但没有可用加密器")
	}
	var artifacts []model.ArtifactStorageChannel
	if err := db.Select("access_key_enc", "secret_key_enc").Find(&artifacts).Error; err != nil {
		return fmt.Errorf("读取制品存储密文失败: %w", err)
	}
	for _, artifact := range artifacts {
		for _, ciphertext := range []string{artifact.AccessKeyEnc, artifact.SecretKeyEnc} {
			if ciphertext == "" {
				continue
			}
			if _, err := enc.Decrypt(ciphertext); err != nil {
				return fmt.Errorf("存量制品存储凭据无法用当前加密密钥解密: %w", err)
			}
		}
	}
	var channels []model.ClientPullKey
	if err := db.Select("key_enc").Find(&channels).Error; err != nil {
		return fmt.Errorf("读取客户端频道密文失败: %w", err)
	}
	for _, channel := range channels {
		if channel.KeyEnc == "" {
			continue
		}
		if _, err := enc.Decrypt(channel.KeyEnc); err != nil {
			return fmt.Errorf("存量客户端频道密钥无法用当前加密密钥解密: %w", err)
		}
	}
	return nil
}

// assembleBotLoadServices 创建进程级共享的容量目录、软预留、签名器与执行服务。
func assembleBotLoadServices(db *gorm.DB, pool *cpgrpc.ClientPool, stableSecret string) (*botLoadServiceBundle, error) {
	reservations := service.NewBotLoadReservationStore(nil, 0)
	capacity := service.NewGRPCBotLoadCapacityDirectory(db, pool, reservations, nil)
	planSecret := service.DeriveBotLoadPlanTokenSecret([]byte(stableSecret))
	signer, err := service.NewBotLoadPlanTokenSigner(planSecret, nil)
	if err != nil {
		return nil, err
	}
	preflight := service.NewBotLoadPreflightService(db, capacity, reservations, signer, nil)
	execution := service.NewGRPCBotLoadExecutionService(db, capacity, reservations, signer, pool, nil, nil)
	intents := service.NewBotLoadRunIntentService(db)
	actionResults := service.NewActionResultService(db, nil)
	barriers := service.NewBarrierCoordinator(nil)
	signalRouter := service.NewGRPCActionSignalRouter(actionResults, pool, nil)
	scenarioEvents := service.NewGRPCScenarioActionEventService(db, actionResults, barriers, signalRouter)
	coordinator := service.NewGRPCBotFleetRuntimeCoordinator(db, pool, nil, nil)
	coordinator.SetActionEventHandler(scenarioEvents)
	coordinator.SetSnapshotReconciler(execution)
	coordinator.SetRuntimeObserver(execution)
	subscriptions := service.NewBotFleetSubscriptionManager(coordinator)
	execution.SetFleetSubscriptionManager(subscriptions)
	// stop 派发后主动 RefreshSnapshot，避免 Worker 无事件时面板 connected 不收敛。
	execution.SetFleetSnapshotRefresher(coordinator)
	execution.SetScenarioRunLifecycle(scenarioEvents)
	// V2 运行状态机：stop/complete 写 bot_load_run_events。
	preflight.SetRunIntentService(intents)
	execution.SetRunIntentService(intents)
	runCoordinator := service.NewBotLoadRunCoordinator(intents)
	runCoordinator.SetExecution(execution)
	// 状态新鲜度巡检，将幽灵 connected 收敛为 disconnected/error。
	freshnessSvc := service.NewBotFreshnessService(db, nil)
	freshness := service.NewBotFreshnessSweeper(freshnessSvc)
	freshness.Start()
	return &botLoadServiceBundle{
		capacity: capacity, reservations: reservations, signer: signer,
		preflight: preflight, execution: execution, actionResults: actionResults,
		runCoordinator: runCoordinator,
		barriers:       barriers, signalRouter: signalRouter, scenarioEvents: scenarioEvents,
		coordinator: coordinator, subscriptions: subscriptions, freshness: freshness,
	}, nil
}

func recoverConnectedBotFleetSubscriptions(ctx context.Context, execution *service.BotLoadExecutionService, pool *cpgrpc.ClientPool, nodeUUIDs ...string) error {
	connected := pool.ConnectedNodes()
	if len(nodeUUIDs) > 0 {
		connected = connected[:0]
		for _, nodeUUID := range nodeUUIDs {
			if _, ok := pool.Get(nodeUUID); ok {
				connected = append(connected, nodeUUID)
			}
		}
	}
	return execution.RecoverFleetSubscriptions(ctx, connected)
}

// runControlPlaneServer 启动 HTTP 服务并阻塞至收到退出信号或 run 返回。
//
// 与 Worker 对齐，取消进程时收尾并关闭日志。
// 此前 CP 没有任何 signal 处理，SIGTERM 走默认处理直接杀进程，于是：
//   - closePlatformLogger 全仓零调用——rollog.Writer.Close 里「等后台 gzip 收尾」
//     那段永不执行，退出时会留下未压缩的 .gz.tmp（下次启动 sweepOrphanTmp 补压，
//     数据不丢，但“退出时不留未压缩档”的承诺落空）；
//   - HTTP 服务没有优雅关闭，在途请求被直接切断。
func runControlPlaneServer(
	run func() error,
	shutdown func(context.Context) error,
	closeSubscriptions func(),
	closeLogger func(),
	ctx context.Context,
) error {
	errCh := make(chan error, 1)
	go func() { errCh <- run() }()

	// 日志文件在最后关：上面每条 Info/Warn 还要落到它里；
	// closeLogger 会等后台 gzip 收尾，避免刚 rename 的轮转档卡在未压缩状态。
	finish := func() {
		if closeSubscriptions != nil {
			closeSubscriptions()
		}
		if closeLogger != nil {
			closeLogger()
		}
	}

	select {
	case err := <-errCh:
		// run 自行返回（端口占用、ListenAndServe 失败）：无论成败都要收尾。
		// 旧实现只在 err != nil 时关 subscriptions，日志则从未关过。
		finish()
		return err
	case <-ctx.Done():
		slog.Info("收到退出请求，正在关闭")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if shutdown != nil {
			if err := shutdown(ctx); err != nil {
				slog.Warn("HTTP 服务关闭超时", "error", err)
			}
		}
		finish()
		return nil
	}
}

func main() {
	if version.Requested(os.Args[1:]) {
		fmt.Println(version.Version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "reset-password" {
		if err := runResetPassword(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	os.Exit(managedsvc.Run(runControlPlane, closePlatformLogger))
}

// 只在受管面板内注入密钥，配置解析后立即清除，避免后续子进程继承。
func loadControlPlaneConfig(cfgPath string) (*config.Config, error) {
	if managedsvc.Enabled() {
		if !filepath.IsAbs(cfgPath) {
			return nil, fmt.Errorf("受管面板缺少指定的配置文件")
		}
		keyPath := filepath.Join(os.Getenv(managedsvc.WorkDirEnv), "data", "etc", "jmctl-jwt.key")
		st, err := os.Lstat(keyPath)
		if err != nil {
			return nil, fmt.Errorf("读取面板密钥失败: %w", err)
		}
		if !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 4096 {
			return nil, fmt.Errorf("受管面板密钥文件无效")
		}
		key, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("读取面板密钥失败: %w", err)
		}
		secret := string(key)
		// 导入保留原密钥的每个字节，不能修剪空格或重新编码，否则会吊销既有会话。
		if len(secret) > 4096 || strings.ContainsAny(secret, "\x00\r\n") || config.ValidateJWTSecret(secret, false) != nil {
			return nil, fmt.Errorf("受管面板密钥格式无效")
		}
		if err := os.Setenv("JIANMANAGER_JWT_SECRET", secret); err != nil {
			return nil, fmt.Errorf("注入面板密钥失败: %w", err)
		}
		defer os.Unsetenv("JIANMANAGER_JWT_SECRET")
	}
	cfg, err := config.Load(cfgPath)
	if err != nil || !managedsvc.Enabled() {
		return cfg, err
	}
	if err := validateManagedPanelDatabase(cfgPath, cfg.Database); err != nil {
		return nil, err
	}
	return cfg, nil
}

var errManagedPanelDatabase = errors.New("面板数据库与受管数据根不匹配")

// 受管服务和本机账号命令必须落在快照使用的同一数据库。验证环境覆盖后的
// 生效值，且在 database.New 创建目录、打开库或执行迁移之前完成。
func validateManagedPanelDatabase(cfgPath string, db config.DatabaseConfig) error {
	work := os.Getenv(managedsvc.WorkDirEnv)
	data := os.Getenv(dataroot.EnvVar)
	path := filepath.Join(data, "jianmanager.db")
	if !filepath.IsAbs(work) || cfgPath != filepath.Join(work, "control-plane.yml") ||
		data != filepath.Join(work, "data") || db.Driver != "sqlite" || db.DSN != path ||
		strings.ContainsAny(path, "?#") {
		return errManagedPanelDatabase
	}
	if info, err := os.Lstat(data); err != nil || !info.IsDir() {
		return errManagedPanelDatabase
	}
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil // 仅服务首次启动可以创建新库，账号命令另行要求已有库。
	}
	if err != nil || !st.Mode().IsRegular() {
		return errManagedPanelDatabase
	}
	if st.Size() == 0 {
		return fmt.Errorf("%w: 现有数据库为空文件，请核实备份后恢复", errManagedPanelDatabase)
	}
	return nil
}

// 仅受管服务可限定 gRPC 的监听 IP。未配置时沿用全部接口，HTTP 地址独立配置。
func controlPlaneGRPCAddress(port int) (string, error) {
	host := ""
	if managedsvc.Enabled() {
		host = os.Getenv("JIANMANAGER_JMCTL_GRPC_BIND")
		if host != "" && net.ParseIP(host) == nil {
			return "", errors.New("受管 gRPC 监听地址必须为 IP")
		}
	}
	return net.JoinHostPort(host, fmt.Sprint(port)), nil
}

func runControlPlane(ctx context.Context, shutdown context.CancelFunc) error {
	cfgPath := ""
	if len(os.Args) > 1 {
		cfgPath = os.Args[1]
	}
	cfg, err := loadControlPlaneConfig(cfgPath)
	if err != nil {
		return fmt.Errorf("加载配置失败: %w", err)
	}
	planeRole, err := service.PlaneRole(cfg.Server.Deployment, cfg.Server.DevMode, cfg.GRPC.TLS.Enabled)
	if err != nil {
		return err
	}
	if err := config.ValidateJWTSecret(cfg.JWT.Secret, cfg.Server.DevMode); err != nil {
		return fmt.Errorf("JWT 配置无效: %w", err)
	}
	if err := config.ValidateBeaconConfig(cfg.Beacon); err != nil {
		return fmt.Errorf("Beacon 协同配置无效: %w", err)
	}
	if err := config.ValidateLogExportConfig(cfg.LogExport); err != nil {
		return fmt.Errorf("日志导出配置无效: %w", err)
	}
	grpcAddr, err := controlPlaneGRPCAddress(cfg.GRPC.Port)
	if err != nil {
		return err
	}
	if cfg.GRPC.BindHost != "" {
		ip := net.ParseIP(cfg.GRPC.BindHost)
		if ip == nil || !ip.IsLoopback() && !(ip.IsPrivate() && cfg.GRPC.TLS.Enabled) {
			return privateaccess.ErrUnsafe
		}
		desired := net.JoinHostPort(ip.String(), fmt.Sprint(cfg.GRPC.Port))
		if managedsvc.Enabled() && grpcAddr != desired {
			return privateaccess.ErrUnsafe
		}
		grpcAddr = desired
	}
	trustedNetworks, err := grpctransport.ParseTrustedCIDRs(cfg.GRPC.TrustedCIDRs)
	if err != nil {
		return fmt.Errorf("gRPC 可信网段配置无效: %w", err)
	}
	grpcServerOptions, err := cfg.GRPC.TLS.ServerOptions()
	if err != nil {
		return fmt.Errorf("gRPC TLS 配置无效: %w", err)
	}
	// 在数据和网络服务初始化前验证整份动作策略，不带着部分规则启动。
	actionRules := make([]service.BusinessActionPolicyRule, 0, len(cfg.BusinessActionPolicy))
	for _, rule := range cfg.BusinessActionPolicy {
		actionRules = append(actionRules, service.BusinessActionPolicyRule(rule))
	}
	businessActionPolicy, err := service.NewBusinessActionPolicy(actionRules)
	if err != nil {
		return fmt.Errorf("business_action_policy 配置无效: %w", err)
	}

	// 日志装配：stdout 之外再写一份自轮转文件（见 process_log.go）。
	// stdout 保留，journald/容器场景不受影响；文件供面板诊断与运维 grep。
	installPlatformLogger(cfg.Log)

	// 出站 HTTP 客户端持有者：CP 所有出站下载（自更新 feed/二进制、
	// 服务端 jar、客户端制品入库等）经此进程级代理 client。proxy.url 留空=直连（沿用环境变量代理）。
	// 非法代理 URL 启动即 fail-fast。持有者可运行时重建：设置面板改全局代理后即时生效。
	// 启动时按 yaml/env 基线构造；settings 服务就绪后再据 DB 覆盖重建（优先级 DB > yaml > env）。
	artifactPolicy, err := httpclient.NewArtifactPolicy(cfg.ArtifactDownloadHosts)
	if err != nil {
		return fmt.Errorf("制品下载白名单配置无效: %w", err)
	}
	outboundProvider, err := httpclient.NewProvider(cfg.Proxy)
	if err != nil {
		return fmt.Errorf("初始化出站代理客户端失败 (proxy=%s): %w", httpclient.Sanitize(cfg.Proxy.URL), err)
	}
	if cfg.Proxy.URL != "" {
		slog.Info("出站代理已启用", "proxy", httpclient.Sanitize(cfg.Proxy.URL), "noProxy", cfg.Proxy.NoProxy)
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	db, err := database.New(cfg.Database)
	if err != nil {
		return fmt.Errorf("连接数据库失败: %w", err)
	}

	// 解析并初始化项目自包含数据根（CP 拥有制品库 var/artifacts）。
	root, err := dataroot.Init(os.Getenv(dataroot.EnvVar))
	if err != nil {
		return fmt.Errorf("初始化数据根失败: %w", err)
	}
	if err := db.WithContext(ctx).AutoMigrate(&model.DeploymentPin{}); err != nil {
		return err
	}
	install, err := service.PinDeployment(db, planeRole, root.Abs("etc/installation.identity"), strings.TrimSpace(cfg.Server.TestVerifyKey), cfg.GRPC.TLS.Enabled, cfg.Server.SimulatedProdInstances...)
	if err != nil {
		return err
	}
	slog.Info("数据根就绪", "deployment", install.Role)

	if err := database.AutoMigrate(db.WithContext(ctx)); err != nil {
		return fmt.Errorf("数据库迁移失败: %w", err)
	}

	if err := service.RecoverInterruptedProvisions(db); err != nil {
		log.Fatalf("恢复未完成的搭建任务失败: %v", err)
	}
	if err := service.RecoverInterruptedImports(db); err != nil {
		log.Fatalf("恢复未完成的导入任务失败: %v", err)
	}

	// CP↔Worker 专用 WS 令牌密钥：只签终端/插件桥令牌，与签用户会话的
	// jwt.secret 隔离（Worker 永不持有 jwt.secret）。三轨：显式 jwt.ws_secret > 生产 autogen
	// 持久化 <dataRoot>/etc/ws-token-secret.key > dev 回退。经注册/心跳自动下发 Worker。
	// 解析失败 fail-fast：WS 密钥不可用则终端/监控必坏，且绝不回退 jwt.secret 掩盖问题。
	wsTokenSecret, wsSecretSource, err := service.ResolveWSTokenSecret(cfg.JWT.WSSecret, cfg.Server.DevMode, root.Abs("etc/ws-token-secret.key"))
	if err != nil {
		return fmt.Errorf("初始化 WS 令牌密钥失败: %w", err)
	}
	switch wsSecretSource {
	case service.WSTokenSecretSourceGenerated:
		slog.Info("WS 令牌密钥已就绪（生产自动生成并持久化，经注册自动下发 Worker，勿删密钥文件）", "file", "etc/ws-token-secret.key")
	case service.WSTokenSecretSourceDev:
		slog.Info("WS 令牌密钥使用 dev 回退值（dev_mode）")
	default:
		slog.Info("WS 令牌密钥使用显式配置（jwt.ws_secret）")
	}

	authSvc := service.NewAuthService(db, cfg.JWT)

	userSvc := service.NewUserService(db)
	groupSvc := service.NewGroupService(db)
	nodeSvc := service.NewNodeService(db)
	pool := cpgrpc.NewClientPool()
	botLoadSvcs, err := assembleBotLoadServices(db, pool, cfg.JWT.Secret)
	if err != nil {
		return fmt.Errorf("初始化 Bot 分布式负载服务失败: %w", err)
	}
	defer botLoadSvcs.subscriptions.Close()
	if botLoadSvcs.freshness != nil {
		defer botLoadSvcs.freshness.Stop()
	}
	instanceSvc := service.NewInstanceService(db, groupSvc, pool)
	instanceSvc.SetDeployment(install)
	// 优雅关闭：停止接受新的后台 Worker 委托并等待在途异步状态回写收尾，避免泄漏 goroutine。
	defer instanceSvc.Shutdown()
	instanceBatchSvc := service.NewInstanceBatchService(db, pool)
	instanceBatchSvc.SetInstanceService(instanceSvc)
	// 实例组织分组树：文件夹式多级嵌套归类 + 实例 M:N，仅 CP 读写。
	instanceGroupSvc := service.NewInstanceGroupService(db)
	// 侧边栏自由布局：用户个人偏好持久化（按 user_id 隔离）。
	sidebarFreeLayoutSvc := service.NewSidebarFreeLayoutService(db)
	// 回填实例服务与 Worker 连接池，供节点排空（drain）和实时指标拉取复用。
	nodeSvc.SetInstanceService(instanceSvc)
	nodeSvc.SetClientPool(pool)
	nodeSvc.SetBotReservations(botLoadSvcs.reservations)
	nodeSvc.SetMcbotImportDir(cfg.McbotImportDir)
	jdkSvc := service.NewJDKService(db, pool)
	// 节点运行时管理：制品缓存 + JDK 版本目录（foojay）+ 目录浏览，经 gRPC 委托 Worker。
	nodeRuntimeSvc := service.NewNodeRuntimeService(db, pool)
	// 节点运行时库：统一 Runtime 视图 + 扫描发现 + 泛化登记（JDK 写路径委托 jdkSvc）。
	runtimeLibrarySvc := service.NewRuntimeLibraryService(db, pool, jdkSvc)
	// 连通性测试：出站 HTTP 经当前出站代理客户端、节点存活经 gRPC GetVersion。
	diagnosticsSvc := service.NewDiagnosticsService(db, pool)
	diagnosticsSvc.SetHTTPClientProvider(outboundProvider.Client)
	dockerImageSvc := service.NewDockerImageService(db, pool)
	terminalSvc := service.NewTerminalService(db, wsTokenSecret, fmt.Sprintf("ws://localhost:%d", cfg.Server.Port))
	terminalSvc.SetDeployment(install)
	fileSvc := service.NewFileService(db, pool)
	fileVersionSvc := service.NewFileVersionService(db, pool, service.FileVersionConfig{
		MaxPerFile:   cfg.FileVersion.MaxPerFile,
		MaxSizeBytes: cfg.FileVersion.MaxSizeBytes,
	})
	configSvc := service.NewConfigService(db, pool)
	// 配置源明面化：复用 configSvc 的 Read/WriteFields 与 instanceSvc 的 Update 写回真源；
	// 反向把内联端口提供者注入 configSvc，令跨实例端口校验覆盖内联值。
	configSourceSvc := service.NewConfigSourceService(db, instanceSvc, configSvc)
	configSvc.SetInlinePortProvider(func(instanceID uint) map[string]string {
		return configSourceSvc.InlinePropValues(instanceID, []string{"server-port", "query.port"})
	})
	// 实例滚动/分批/灰度编排：复用 InstanceBatchService 的目标解析与单实例委托。
	instanceRollingSvc := service.NewInstanceRollingService(db, instanceBatchSvc)
	// CP 重启恢复：内存运行态随进程丢失，把未终态编排置 paused，由运维经 Resume 从游标续跑。
	if err := instanceRollingSvc.RecoverInterrupted(); err != nil {
		slog.Warn("CP 重启恢复滚动编排失败", "error", err)
	}
	// 配置基线下发/漂移/收敛：复用 configSvc.Write。
	configBaselineSvc := service.NewConfigBaselineService(db, configSvc)
	// 配置分层覆盖：配置文件 + 各作用域不可变版本链 + 有效值预览（含逐键溯源）。
	configFileSvc := service.NewConfigFileService(db)
	// 配置纳管：把磁盘现有配置文件读入为 config_file + 实例级 v1。
	// 复用 configSvc 的 Discover/Read 作为只读磁盘视图——它只暴露这两个只读方法，
	// 从类型上保证纳管路径拿不到任何写盘能力。
	configAdoptSvc := service.NewConfigAdoptService(db, configFileSvc, configSvc)
	// 配置分批灰度与生效编排（532）：交付单状态机 + 逐批放量 + 三种生效方式。
	// 生效编排复用 Worker 的 ReloadProbeConfig（已建好通道，独立 10s 超时）。
	configActivationSvc := service.NewConfigActivationService(db, pool)
	configDeliverySvc := service.NewConfigDeliveryService(db, pool, configFileSvc, configActivationSvc, nil)
	botSvc := service.NewBotService(db, pool)
	botStressSessionSvc := service.NewBotStressSessionService(db, botSvc)
	// 命令压测模板服务。
	botLoadTemplateSvc := service.NewBotLoadTemplateService(db)
	// 5s 指标采样器（后台循环；Stop 在进程退出前调用）。
	botLoadMetricSampler := service.NewBotLoadMetricSampler(db, nil)
	botLoadMetricSampler.SetCapacityProvider(botLoadSvcs.capacity)
	botLoadMetricSampler.SetTargetResourceProvider(service.NewGRPCBotLoadTargetResourceProvider(pool))
	botLoadMetricSampler.Start()
	defer botLoadMetricSampler.Stop()
	if botLoadSvcs.runCoordinator != nil {
		botLoadSvcs.runCoordinator.Start()
		defer botLoadSvcs.runCoordinator.Stop()
	}
	// failures/events 投影（读路径，无后台循环）。
	botLoadProjectionSvc := service.NewBotLoadProjectionService(db)
	// 终态报告导出起同时供 MCP 工具复用。
	botLoadReportSvc := service.NewBotLoadReportService(db)
	alertSvc := service.NewAlertService(db)
	alertChannelSvc := service.NewAlertChannelService(db)
	// QQ 群发现服务：分享链接 + 网关长连接 + 事件落库；Start 非阻塞，
	// 网关不可达时后台退避重试，不阻塞 CP 启动；断开不影响 ChannelNotifier.Send（纯 HTTP）。
	qqDiscoverySvc := service.NewQQDiscoveryService(db, nil)
	qqDiscoverySvc.Start()
	defer qqDiscoverySvc.Stop()
	// QQ 机器人扫码绑定：二维码建任务 + 轮询取凭据，取得的 appSecret 落盘到
	// <dataRoot>/etc/qq-<appId>.key（0600），配置里只引用 ${QQ-<appId>}。
	// 同时把 etc 目录注册为凭证密钥文件的回落查找位置（resolveEnvRef 用），
	// 让「扫码绑定 → 通道配置引用」无需任何环境变量手工介入。
	// 传数据根而非目录：兜底目录由服务派生为 <root>/etc/qq，调用方无法把它指到 etc/ 本身，
	// 否则 ${WS-TOKEN-SECRET} 这类引用会命中 CP 主密钥文件（详见 service.QQSecretSubdir）。
	service.SetCredentialDataRoot(root.Base())
	qqBindSvc := service.NewQQBindService(nil)
	qqBindSvc.SetDataRoot(root)
	scheduleSvc := service.NewScheduleService(db)
	backupSvc := service.NewBackupService(db, pool)
	// 备份远程存储后端：注入备份服务与 Worker 池，凭证经 ${ENV_VAR} 解析后下发 Worker。
	backupStorageSvc := service.NewBackupStorageService(db, pool)
	backupStorageSvc.SetDataRoot(root)
	backupSvc.SetStorageService(backupStorageSvc)
	templateSvc := service.NewTemplateService(db)
	auditSvc := service.NewAuditService(db)
	// 审计装配到配置交付（532）：熔断与回滚必须留痕（熔断记 actor=system + break_reason）。
	configDeliverySvc.SetAudit(auditSvc)
	// Beacon 可选协同：未配置 beacon.endpoint 时客户端为 nil、
	// 服务整体跳过——本平台全部功能不受影响；拉取恒为手动触发，此处不注册任何定时器。
	// 出站经进程级代理持有者（与其他出站调用同口径185）。
	beaconClient := service.NewBeaconClient(service.BeaconClientConfig{
		Endpoint:    cfg.Beacon.Endpoint,
		Token:       cfg.Beacon.Token,
		PullEnabled: cfg.Beacon.PullEnabled,
	})
	beaconClient.SetHTTPClientProvider(outboundProvider.Client)
	beaconSyncSvc := service.NewBeaconSyncService(db, beaconClient, service.BeaconSyncConfig{})
	beaconSyncSvc.SetAuditService(auditSvc)
	// 拓扑推送：端点为空的客户端为 nil、push-enabled=false 时
	// Enabled()=false，两类情形下 instance.go 的推送触发点直接返回（连 goroutine 都不起）。
	// 与拉取共用同一 endpoint/token/出站代理持有者，不另立一套配置。
	beaconPushSvc := service.NewBeaconPushService(db, service.NewBeaconPushClient(service.BeaconPushClientConfig{
		Endpoint:    cfg.Beacon.Endpoint,
		Token:       cfg.Beacon.Token,
		PushEnabled: cfg.Beacon.PushEnabled,
		Namespace:   cfg.Beacon.Namespace,
	}))
	beaconPushSvc.SetAuditService(auditSvc)
	instanceSvc.SetBeaconPush(beaconPushSvc)
	defer beaconPushSvc.Shutdown()
	if cfg.Beacon.Endpoint != "" {
		slog.Info("Beacon 协同端点已配置", "pullEnabled", cfg.Beacon.PullEnabled, "pushEnabled", cfg.Beacon.PushEnabled)
	}
	authzSvc := service.NewAuthzService(db)
	authzSvc.SetDeployment(install)
	authzSvc.SetReleaseDevMode(cfg.Server.DevMode)
	// 权限树 seed：系统角色模板幂等写入；失败不阻断启动，路由侧会再 seed。
	if err := authzSvc.Permissions().SeedSystemRoles(); err != nil {
		slog.Warn("seed permission role templates", "err", err)
	}
	eventSvc := service.NewEventService(pool)
	instanceSvc.SetEventService(eventSvc)
	// 日志中心：采集实例输出与平台日志入库、归档到数据根 var/log、按策略保留。
	// CP `logs` 表已废弃（2026-10-29）：日志不再入库。
	// 实例日志 → Worker 的 VL（经 /logs/federation 联邦查询）；
	// 平台日志 → rollog 文件（面板读尾部，见 /diagnostics/log）。
	// 日志联邦协调器（T11 装配）：实例/节点目标解析 + ClientPool 隧道 Dialer。
	// Readiness 以节点状态∩活跃隧道判定；onlineOnly 不扇出离线节点。
	logHolderSvc := service.NewLogTargetHolderService(db)
	instanceSvc.SetLogTargetHolderService(logHolderSvc)
	if instances, instanceErr := instanceSvc.List(service.InstanceFilter{}); instanceErr != nil {
		slog.Warn("日志 holder 实例对账读取失败", "error", instanceErr)
	} else if nodes, nodeErr := nodeSvc.List(); nodeErr != nil {
		slog.Warn("日志 holder 节点对账读取失败", "error", nodeErr)
	} else if holderErr := logHolderSvc.ReconcileInstances(instances, nodes, time.Now().UTC()); holderErr != nil {
		slog.Warn("日志 holder 启动对账失败", "error", holderErr)
	}
	// 导出物化预算：默认 10000 行 / 64MiB 与既有常量一致，行为不变；
	// 数据量超默认上限的部署经 log_export.max_rows / max_bytes 显式调大，
	// 否则用户只能看到「导出未通过完整性校验」且无任何调大途径（前端导出不传 limit）。
	logCoord := logcoord.AssembleWithExportBudget(pool, nodeSvc, instanceSvc, logHolderSvc, logcoord.ExportBudget{
		MaxRows:  cfg.LogExport.MaxRows,
		MaxBytes: cfg.LogExport.MaxBytes,
	})
	// 实例 stdout/stderr 不再落 CP `logs` 表（2026-10-29）：
	// 实例日志的权威副本在 Worker 的 VL 里，CP 只做授权与联邦归集。
	// 面板的停机历史、控制台尾行、MCP 日志工具均已改走 /logs/federation。
	// 平台自身日志也不再落库：它落 rollog 文件（见 process_log.go），
	// 面板平台视图读文件尾部。
	assetSvc := service.NewAssetService(db, root)
	artifactCatalogSvc := service.NewArtifactCatalogService(assetSvc)
	if err := artifactCatalogSvc.CheckLocalAssets(ctx); err != nil {
		slog.Warn("服务端制品本地可用性检查未完成，登记时仍会校验文件", "error", err)
	}
	// 制品入库下载（如服务端核心 IngestFromURL）经进程级出站代理。
	// 用持有者注入，使全局代理改动运行时即时生效。
	assetSvc.SetHTTPClientProvider(outboundProvider.Client)
	assetSvc.SetArtifactPolicy(artifactPolicy)
	// 通用制品版本库：版本元数据与既有 CAS 分层，首个接入 ServerProbe 官方 Releases。
	artifactVersionSvc := service.NewArtifactVersionService(db, assetSvc)
	// GitHub Releases provider 复用自更新同源的 update.github_token：匿名 API 限流 60 次/时/IP，
	// 共享出口 IP 的 CP 同步制品版本时极易被限流成 403，配令牌后额度提升到 5000 次/时。
	// settingsSvc 就绪后再注入设置面板的运行时令牌读取器（github.token，优先于该基线）。
	githubReleaseProvider := service.NewGitHubReleaseArtifactProvider(outboundProvider.Client, cfg.Update.GitHubToken)
	artifactVersionSvc.SetProvider(model.ArtifactProviderGitHubRelease, githubReleaseProvider)
	if _, _, err := artifactVersionSvc.EnsureDefaultServerProbe(); err != nil {
		return fmt.Errorf("初始化 ServerProbe 制品版本库失败: %w", err)
	}
	// 运行时与制品全局页聚合：跨节点 JDK 矩阵 + 引用实例 + 制品占用/去重/冷热。
	runtimeAssetsSvc := service.NewRuntimeAssetsService(db)
	// 手动刷新：强制全节点库存 syncFromWorker（失败容忍显旧数据）。
	runtimeAssetsSvc.SetJDKSync(jdkSvc)
	// 节点 enrollment token（用于一键安装 / 傻瓜部署）：
	// 一次性、限时的新节点准入凭据，落库只存哈希、明文签发时一次性返回。
	enrollTokenSvc := service.NewEnrollTokenService(db)
	// Agent 专用令牌 + 策略引擎：与人类 JWT 分离，默认只读 + 写白名单 + scope。
	agentTokenSvc := service.NewAgentTokenService(db)
	testLeases := service.NewTestLeaseService(db)
	// 用户自助令牌：人类凭证 jmut_，权限 = token scope ∩ 用户 RBAC。
	userTokenSvc := service.NewUserTokenService(db, authzSvc)
	// 设备授权流程（RFC 8628）：CLI 通过浏览器确认换取 user_token。
	deviceFlowSvc := service.NewDeviceFlowService(db, userTokenSvc)
	// OAuth 2.1 授权服务器：外部客户端只认 Authorization Code + PKCE，
	// 既不支持长期 Token 也不支持设备授权。签名密钥从主密钥单向派生，与用户 JWT 互不通用。
	grpcHost, _, _ := net.SplitHostPort(grpcAddr)
	grpcIP := net.ParseIP(grpcHost)
	privateManager := privateaccess.New(root.EtcDir(), cfg.Server.DevMode, net.ParseIP(cfg.Server.Host).IsLoopback() && (grpcIP.IsLoopback() || grpcIP.IsPrivate() && cfg.GRPC.TLS.Enabled))
	defer privateManager.Close()
	oauthIssuer := strings.TrimSpace(cfg.OAuth.IssuerURL)
	if oauthIssuer == "" {
		oauthIssuer = fmt.Sprintf("http://localhost:%d", cfg.Server.Port)
	}
	if u, err := url.Parse(oauthIssuer); err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("oauth.issuer_url 必须是带 scheme 与 host 的绝对地址: %q", oauthIssuer)
	}
	oauthSvc := service.NewOAuthService(db, cfg.JWT.Secret, oauthIssuer)
	oauthSvc.SetManagementOrigin(privateManager.Origin)
	// Agent 流式传输票据：MCP 不承载大文件字节，改签发短时单用途票据换取数据面。
	// 密钥从服务端主密钥域分离派生，与计划令牌互不通用。
	agentTransferSvc, err := service.NewAgentTransferTicketService(
		service.DeriveAgentTransferTicketSecret([]byte(cfg.JWT.Secret)), agentTokenSvc, nil)
	if err != nil {
		return fmt.Errorf("初始化 Agent 传输票据服务失败: %w", err)
	}
	// Agent 调用流水：读+写 Ops；默认保留 14 天；供 MCP 复用 Record。
	agentCallLogSvc := service.NewAgentCallLogService(db)
	if n, err := agentCallLogSvc.PurgeExpired(); err != nil {
		log.Printf("[WARN] 清理过期 agent 调用流水失败: %v", err)
	} else if n > 0 {
		log.Printf("[INFO] 已清理过期 agent 调用流水 %d 条", n)
	}
	// CP 内嵌 MCP 网关：Streamable HTTP 无状态，
	// SSE 兼容路径的连接态收敛为传输连接登记（仅回推需要，无超时/并发上限）。
	mcpConns := mcp.NewSSEConnRegistry()
	defer mcpConns.Stop()
	// mcpHandler 延后到397/398 依赖服务就绪后构造（ToolDeps 按值传递）。
	// 平台存储资源管理器：CP 侧数据根 FHS 只读浏览 + 占用统计 + cache 受控清理。
	storageSvc := service.NewStorageService(db, root)
	// 数据库资源管理器只读浏览：CP 独有数据源，仅平台管理员；只读 + 敏感列脱敏。
	dbBrowseSvc := service.NewDBBrowseService(db)
	// 面板自更新：默认读 GitHub Releases 源（feed 为可选回退）
	// + sha256 校验，CP 统一编排 CP 自升级与经 gRPC 全网 Worker 升级；CP 自身下载落数据根 cache/。
	selfUpdateSvc := service.NewSelfUpdateService(db, pool, service.SelfUpdateConfig{
		GitHubRepo:    cfg.Update.GitHubRepo,
		Channel:       cfg.Update.Channel,
		GitHubToken:   cfg.Update.GitHubToken,
		FeedURL:       cfg.Update.FeedURL,
		BinaryBaseURL: cfg.Update.BinaryBaseURL,
		AllowInsecure: cfg.Update.AllowInsecure,
	}, root)
	// 拉取 feed 与 CP 自身二进制下载经进程级出站代理。
	// 用持有者注入，使全局代理改动运行时即时生效（CP「检查更新」立即走新代理）。
	selfUpdateSvc.SetHTTPClientProvider(outboundProvider.Client)
	selfUpdateSvc.SetArtifactPolicy(artifactPolicy)
	selfUpdateSvc.SetManagedByJmctl(strings.TrimSpace(os.Getenv("JIANMANAGER_JMCTL_MANAGED")) == "1")
	// 内嵌 Worker 资产装配：安装/升级同版本 Worker 优先取内嵌、不出网。
	// service 不隐式读 go:embed（测试与构建环境解耦），真实现由此处装配；
	// 未注入（make embed-worker 未跑）时回退 缓存/远程 链路，打点便于排障。
	selfUpdateSvc.SetEmbeddedWorkerSource(cpembed.EmbeddedWorkerManifest, cpembed.EmbeddedWorkerBinary)
	if wm := cpembed.EmbeddedWorkerManifest(); wm != nil {
		platforms := make([]string, 0, len(wm.Assets))
		for _, a := range wm.Assets {
			platforms = append(platforms, a.OS+"/"+a.Arch)
		}
		slog.Info("CP 内嵌 Worker 资产在位", "version", wm.Version, "platforms", strings.Join(platforms, ","))
	} else {
		slog.Info("未内嵌 Worker 资产（make embed-worker 未注入），worker-assets 走缓存/远程链路")
	}
	// 客户端分发频道与拉取密钥：鉴权只用哈希比对。
	clientChannelSvc := service.NewClientChannelService(db)
	// 拉取密钥可逆加密 + 管理员可查看：另存 AES-256-GCM 加密副本供查看明文。
	// 加密密钥来源三轨（优先级 env 注入 > 生产自动生成 > dev 回退）：env 注入优先；
	// 生产未注入则自动生成并持久化到 <dataRoot>/etc/client-key-enc.key（0600，跨重启用同一密钥）；
	// dev_mode 回退内置开发密钥；自动生成失败优雅降级（密钥不可查看但不崩）。
	keyEncPath := root.Abs("etc/client-key-enc.key")
	existingClientKeyCiphertexts, err := hasExistingClientKeyCiphertexts(db)
	if err != nil {
		return err
	}
	keyEncryptor, encSource, err := service.ResolveKeyEncryptorWithExistingData(
		cfg.ClientDist.KeyEncSecret, cfg.Server.DevMode, keyEncPath, existingClientKeyCiphertexts,
	)
	if err != nil {
		if strings.TrimSpace(cfg.ClientDist.KeyEncSecret) != "" {
			// 注入了非法 env 密钥：配错快失败，让运维即时修正。
			return fmt.Errorf("初始化拉取密钥加密器失败: %w", err)
		}
		if errors.Is(err, service.ErrExistingEncryptedDataWithoutKey) {
			return fmt.Errorf("检测到存量客户端密文但缺少持久化加密密钥，请先恢复 %s 或显式配置 JIANMANAGER_CLIENT_KEY_ENC_SECRET，再迁移开发数据: %w", keyEncPath, err)
		}
		// 自动生成/持久化失败：密钥不可查看，其余功能正常；记录真实原因便于排障。
		slog.Warn("拉取密钥加密密钥自动生成/持久化失败，降级为不可查看；可检查数据根 etc/ 目录权限或经 JIANMANAGER_CLIENT_KEY_ENC_SECRET 注入密钥", "path", keyEncPath, "error", err)
	}
	if existingClientKeyCiphertexts {
		if err := validateClientKeyCiphertexts(db, keyEncryptor); err != nil {
			return fmt.Errorf("检测到存量客户端密文无法用当前密钥解密，请恢复原密钥或重新录入凭据: %w", err)
		}
	}
	switch encSource {
	case service.KeyEncSourceGenerated:
		slog.Info("已自动生成拉取密钥加密密钥并持久化（生产未注入环境变量），密钥可查看")
	case service.KeyEncSourceDev:
		slog.Warn("拉取密钥加密使用内置开发密钥（仅 dev_mode 生效），生产务必经 JIANMANAGER_CLIENT_KEY_ENC_SECRET 注入独立密钥")
	case "":
		// 降级日志已在 ResolveKeyEncryptor 返回错误时带真实原因输出。
	}
	clientChannelSvc.SetKeyEncryptor(keyEncryptor)
	secretRevealSvc := service.NewSecretRevealService(db, clientChannelSvc)
	// 制品存储渠道：client-file 制品外置对象存储的落点路由配置。
	// 凭证复用拉取密钥加密器（同一份主密钥，运维口径一致）；
	// EnsureBuiltin 幂等 seed 内置「本机存储」渠道并兜底活跃（local 恒可用）。
	artifactStorageSvc := service.NewArtifactStorageChannelService(db, root)
	artifactStorageSvc.SetKeyEncryptor(keyEncryptor)
	if err := artifactStorageSvc.EnsureBuiltin(); err != nil {
		slog.Warn("内置本机存储渠道初始化失败，制品上传按本地兜底", "error", err)
	}
	// 制品对账：索引 ↔ S3 对象清单一致性——手动/定期对账产差异报告，
	// 处置走显式按钮（标记失效/清理孤儿），不做全自动修复。Start 含启动清障 + 定期调度。
	artifactReconcileSvc := service.NewArtifactReconcileService(db, artifactStorageSvc)
	artifactReconcileSvc.SetAudit(auditSvc)
	artifactReconcileSvc.Start()
	defer artifactReconcileSvc.Stop()
	// 客户端分发版本与 manifest 组装（简化后：不再签名 manifest，信任靠 HTTPS + 拉取密钥鉴权）。
	clientVersionSvc := service.NewClientVersionService(db, assetSvc, clientChannelSvc)
	// 制品外置存储接线：写路径 client-file 按活跃渠道路由落点；
	// 读路径 s3 制品经渠道 BlobStore（玩家端点 302 预签名 / 管理面代理直流 / 预览 / 补丁物化）。
	assetSvc.SetStorageChannels(artifactStorageSvc)
	clientVersionSvc.SetStorageChannels(artifactStorageSvc)
	// updater-core 版本归档（见 updater-arch-simplification spec §D）：
	// 内嵌 core jar 入库为 client-updater-core 类型（内容寻址去重——不同版本 sha256 不同即天然归档多版本不覆盖）。
	// 频道选定版本经 coreEndpoint 端点返回给楔子（gradle-wrapper 模式）；运营可一键切换回滚。
	// manifest agent.core 段仍由内嵌 core 自动产出（信息性保留，见 applyEmbeddedCore）。
	if coreJar := cpembed.UpdaterCoreJar(); len(coreJar) > 0 {
		embeddedCore := service.NewEmbeddedCoreFromJar(coreJar, cpembed.ClientUpdaterEmbeddedCoreVersion)
		clientVersionSvc.SetEmbeddedCore(embeddedCore)
		// 归档入库为 client-updater-core：Version 字段存整数版本号，供 coreEndpoint 返回。
		if _, ierr := clientVersionSvc.ArchiveCoreJar(bytes.NewReader(coreJar), cpembed.ClientUpdaterEmbeddedCoreVersion); ierr != nil {
			slog.Warn("内嵌 updater-core 归档入库失败，coreEndpoint 将无可用版本", "error", ierr)
		}
	} else {
		slog.Warn("未内嵌 updater-core jar（make embed-client-updater 未注入），manifest 将省略 agent.core、coreEndpoint 无可用版本")
	}
	// 客户端分发大文件分块上传（增强）：init→chunk→complete，临时分片进
	// cache/client-uploads/<id>/，complete 拼装喂 clientVersionSvc.PublishFile 落同一 CAS。
	// Start 启动 TTL 清理并清残留分片（会话内存态，CP 重启即弃单）。
	clientChunkUploadSvc := service.NewChunkedUploadService(root, clientVersionSvc)
	clientChunkUploadSvc.Start()
	defer clientChunkUploadSvc.Stop()
	// 客户端分发上传增效（增强251）：秒传预查（批量 sha256 查 CAS 命中免传）
	// + 小文件聚合上传（一请求多小文件），复用 clientVersionSvc.PublishFile 落同一 CAS。
	clientUploadEffSvc := service.NewClientUploadEfficiencyService(db, clientVersionSvc)
	// 客户端机器码登记：manifest 拉取时 best-effort upsert，弱一致、不阻断。
	clientMachineSvc := service.NewClientMachineService(db)
	// 客户端分发拉取/下载追踪：明细短保留 + 写时增量聚合 + 后台滚动清理。
	clientDistTrackingSvc := service.NewClientDistTrackingService(db)
	clientDistTrackingSvc.Start()
	defer clientDistTrackingSvc.Stop()
	// 客户端分发端点 L7 防护：IP 黑白名单 + per-IP 限流 + 并发限制，规则运行时可改入审计。
	clientIPGuardSvc := service.NewClientIPGuardService(db)
	// 客户端遥测：明细短保留 + 按 result 日聚合 + 后台滚动清理；端点 best-effort 202。
	clientTelemetrySvc := service.NewClientTelemetryService(db)
	clientTelemetrySvc.Start()
	defer clientTelemetrySvc.Stop()
	// 分发统计后台：只读聚合094/092 数据，供管理台看板。
	clientDistStatsSvc := service.NewClientDistStatsService(db)
	// 客户端启动运行态：独立表记录心跳，不污染分发请求事件与遥测明细。
	clientRuntimeStateSvc := service.NewClientRuntimeStateService(db)
	// 客户端分发安全防护：画像、处置、key/channel 防护与制品授权。
	clientDistSecuritySvc := service.NewClientDistSecurityService(db, clientChannelSvc, clientVersionSvc)
	// 客户端分发观测数据底座：离线把 events/telemetry 卷积为按频道×小时桶的
	// 时序快照，供观测·分发监控页跨频道/平台时序。聚合落 CP、复用 scheduler 式后台 goroutine。
	clientDistObsSvc := service.NewClientDistObservabilityService(db)
	clientDistObsSvc.Start()
	defer clientDistObsSvc.Stop()
	// 分发统计、请求事件与安全日志 CSV 导出：复用观测语义，明细按批扫描。
	clientDistExportSvc := service.NewClientDistExportService(db, clientDistObsSvc)
	// 插件服务：上传先入制品库（type=plugin 去重）再经 file gRPC 部署到实例。
	pluginSvc := service.NewPluginService(db, pool, assetSvc)
	coreSvc := service.NewCoreService()
	// 解析核心版本/构建的 PaperMC API 请求经进程级出站代理。
	// 用持有者注入，使全局代理改动运行时即时生效。
	coreSvc.SetHTTPClientProvider(outboundProvider.Client)
	// 插件桥服务：建服时为实例签发插件桥 token 并写入探针 config 的 bridge 段。
	pluginBridgeSvc := service.NewPluginBridgeService(wsTokenSecret)
	provisionSvc := service.NewProvisionService(db, pool, instanceSvc, coreSvc, pluginBridgeSvc, artifactVersionSvc)
	// 通用二进制搭建：asset 来源复用制品库的签名分发通道；
	// node_file 放行根默认空集＝该来源关闭，由配置 binary.node_file_roots 显式打开。
	provisionSvc.SetBinaryAssets(assetSvc)
	provisionSvc.SetBinaryArtifactVersions(artifactVersionSvc)
	provisionSvc.SetBinaryNodeFileRoots(func() []string { return cfg.Binary.NodeFileRoots })
	registrationSvc := service.NewRegistrationService(db)
	networkSvc := service.NewNetworkService(db, instanceSvc)
	// 代理服务实现 RegistrationSyncer：注册变更后写代理配置 + 下发 Velocity secret。
	proxySvc := service.NewProxyService(db, pool, instanceSvc, coreSvc, registrationSvc)
	registrationSvc.SetSyncer(proxySvc)
	cloneSvc := service.NewCloneService(db, pool, instanceSvc, registrationSvc)
	// 导入现有服务器：就地接管 / 搬迁托管区。
	importServerSvc := service.NewImportServerService(db, pool, instanceSvc)
	// 导入也下发探针（jar + config + 托管身份）：
	//
	// 以前导入只建实例，探针靠人工事先放到 plugins/ 目录里。结果是导入进来的服
	// 要么没探针（监控全空），要么用着别人手工写的旧 config（不连本平台的桥）。
	// 接上后走的是与建服**完全相同**的下发链路（provision.deployServerProbe），
	// 因此两条路径的产物同形，不会出现“新建的能连、导入的连不上”。
	importServerSvc.SetProbeDeployer(provisionSvc)
	// 控制面按启动策略授权精确动作，业务正文和结果仍经探针桥原样透传。
	// 玩家与服务器状态服务复用同一个业务桥，避免继续调用已退役的 root list/query_state action。
	businessSvc := service.NewBusinessService(db, pool, businessActionPolicy)
	// 开发模式（server.dev_mode）：探针只读门禁整体让路，与 MCP 侧 probe_diagnose
	// 保持同一口径，否则 MCP 放开后仍会被 Service 层的只读检查拒掉。
	businessSvc.SetDevMode(cfg.Server.DevMode)
	playerSvc := service.NewPlayerService(db, pool, businessSvc)
	playerSvc.SetInstanceService(instanceSvc)
	// 服务器状态查询服务：按需经探针反向 WS 桥的 QueryServerState
	// 取回某实例全量 Bukkit 内部状态（前端「服务器状态」tab 开/刷新才查）。
	serverStateSvc := service.NewServerStateService(db, pool)

	// 崩溃快照只读查询+ 趋势/聚合/重分类：写入在 gRPC 层（Worker 上报，
	// 事务内同步分类 + 统计 upsert），REST 提供列表 / 趋势 / 总览与管理员重分类。
	crashSnapshotSvc := service.NewCrashSnapshotService(db)
	// 崩溃与资源关联（§2.3）：查崩前 5min 的进程 RSS / 堆指标，为 OOM 提供证据链。
	crashCorrelationSvc := service.NewCrashCorrelationService(db)
	crashSnapshotSvc.SetCorrelation(crashCorrelationSvc)
	// 业务批量命令：目标解析 + 跨区风险分级 + confirmToken + 流式进度。
	// 令牌密钥从主密钥域分离派生（与 Agent 传输票据、压测计划令牌同一套手法），
	// 明文 JWT 密钥绝不复用为签名密钥。
	var businessConfirmSigner *service.BusinessConfirmTokenSigner
	if signer, signerErr := service.NewBusinessConfirmTokenSigner(
		service.DeriveBusinessConfirmTokenSecret([]byte(cfg.JWT.Secret))); signerErr != nil {
		slog.Warn("业务批量确认令牌签名器初始化失败，高风险批量预览将不可用", "error", signerErr)
	} else {
		businessConfirmSigner = signer
	}
	businessBatchSvc := service.NewBusinessBatchService(db, businessSvc, businessConfirmSigner)
	// 业务对账协调接口：逐目标按启动策略校验只读，只透传插件快照，不计算差异或缓存快照。
	businessReconcileSvc := service.NewBusinessReconcileService(db, businessSvc)
	// 桥能力接入：桥状态 / 主题订阅 / 业务域状态，全部经既有插件桥的
	// `core.*` 治理命令到达探针。域状态带 30s 内存缓存（不落库）。
	bridgeSvc := service.NewBridgeService(db, pool)
	// 玩家事件服务：订阅各 Worker 的插件事件流（StreamPluginEvents），
	// 维护实时在线名册并经 SSE 推送给前端（join/quit/chat/cross_server）。
	playerEventSvc := service.NewPlayerEventService(pool, db)
	defer playerEventSvc.Stop()
	// 业务事件纯透传通道：与玩家事件服务共用同一条 StreamPluginEvents 消费
	// （不重复订阅 Worker），domain 非空的事件在这里进内存环形缓冲并经 /business/stream 扇出。
	// **不落库**：缓冲 30s 或 20 万条双阈值，进程重启即失（真源在插件，镜像在业务台）。
	businessStreamSvc := service.NewBusinessStreamService(db, nil)
	playerEventSvc.SetBusinessStream(businessStreamSvc)

	// 业务事件位点账本：只存投递元数据（streamSeq/seq/dedupKey），**不存 payload**。
	// 写入完全异步（有界队列，满则丢最旧），扇出热路径只多一次非阻塞入队，投递语义与性能不变。
	// 关闭后投递路径完全不变，只是缺口不可检测（业务台退化为保守全量对账）。
	var businessCursorSvc *service.BusinessCursorService
	var businessCursorWriter *service.BusinessCursorWriter
	if cfg.BusinessCursor.Enabled {
		businessCursorWriter = service.NewBusinessCursorWriter(db, service.BusinessCursorWriterOptions{
			QueueSize: cfg.BusinessCursor.QueueSize,
			BatchSize: cfg.BusinessCursor.BatchSize,
		})
		businessCursorWriter.Start()
		// 停机时先 flush 剩余位点再退出：位点丢一条就少一条可检测的缺口，
		// 而队列里通常只有最近 1 秒的数据，代价可忽略。
		defer businessCursorWriter.Close()
		businessStreamSvc.SetCursorWriter(businessCursorWriter)

		businessCursorSvc = service.NewBusinessCursorService(db, cfg.BusinessCursor.RetentionDays)
		businessCursorSvc.Start()
		defer businessCursorSvc.Stop()
		slog.Info("业务事件位点账本已启用",
			"retentionDays", businessCursorSvc.RetentionDays(),
			"queueSize", businessCursorWriter.Capacity())
	} else {
		slog.Info("业务事件位点账本已禁用（business_cursor.enabled=false），缺口不可检测")
	}

	// 时序指标服务句柄：探针连入钩子需要引用它清理差分基准，故提前声明、稍后再构造。
	var metricSvc *service.MetricService

	// 配置交付的离线补推（§8.2）：探针（重）连入时把该实例上 deferred 的目标补推一次。
	// 挂在玩家事件服务的 connected 钩子上——那里是全平台唯一消费探针 connected 事件的地方。
	// 钩子必须非阻塞，故这里起独立 goroutine：补推涉及合并配置 + 落盘 + 生效，可能耗时数秒，
	// 绝不能在事件流读循环里同步执行，否则会拖住该节点所有实例的实时事件。
	playerEventSvc.SetProbeConnectedHook(func(instanceUUID string) {
		go configDeliverySvc.HandleProbeConnected(instanceUUID)
		// 探针连入时清掉域状态缓存：否则 bridge/status（实时）已说 connected=true，
		// 而 business/status 的 30s 缓存还停在离线时的 probeConnected=false + stale=true，
		// 同一实例两块面板自相矛盾（真机验收发现）。清缓存只是删 map 键，同步做即可。
		bridgeSvc.InvalidateOnProbeConnected(instanceUUID)
		// 同理清掉该实例的差分基准（GC / 桥）。实例重启后累计 counter 从 0 重数，
		// 旧基准留着只会让首拍差出负值或错值；且这些 map 没有其它释放路径。
		// 删 map 键是极短操作，同步做即可。
		metricSvc.ForgetInstance(instanceUUID)
	})
	// 生效编排的两个生产依赖（setter 注入：二者构造顺序与配置服务无关）：
	//   - restart 方式复用 InstanceService.Restart：**必须用 Restart 而不是 Stop+Start**——
	//     停/起都是异步委托，Stop 返回时实例仍在 STOPPING，紧接着的 Start 会撞上启动预检
	//     （实例状态非法）而直接失败；Restart 在 Worker 侧一次完成停→起，语义才对得上。
	// 生效编排的探针连通判定取在线名册。
	configActivationSvc.SetRestarter(func(inst *model.Instance) error {
		return instanceSvc.Restart(inst.ID)
	})
	configActivationSvc.SetProbeConnectedChecker(playerEventSvc.IsProbeConnected)

	// 探针在线更新服务（409）：Worker 从 CP 本地 CAS 拉取已选 jar，
	// 不再经 gRPC 传输探针字节。复用 pluginBridgeSvc 重新生成探针 config 的 bridge 段（实例级 token）；
	// 探针更新状态直接查询 Worker 的活动桥会话。
	probeUpdateSvc := service.NewProbeUpdateService(db, pool, pluginBridgeSvc, artifactVersionSvc)
	// 补口：部署探针前为导入/历史实例补分配缺失的探针端口（probe_port=0 会写出坏配置）。
	probeUpdateSvc.SetInstanceService(instanceSvc)

	// 探针托管配置：三层配置存储、灰度下发编排、对账矩阵。
	// 三者共享 db；push 需要会话与目标表，matrix 需要读期望/观测两侧。
	managedConfigSvc := service.NewManagedConfigService(db)
	managedStateSvc := service.NewManagedInstanceStateService(db)
	managedPushSvc := service.NewManagedPushService(db, pool, managedConfigSvc, managedStateSvc)
	managedMatrixSvc := service.NewManagedMatrixService(db, managedStateSvc, managedPushSvc)

	// 启动收口上次进程遗留的推进中会话。
	//
	// 推进循环由内存 goroutine 驱动，进程重启后它已经不在了，而库里的会话仍是 running：
	// 没人推进、没人计时、人工也放行不了（Release 要求 awaiting_release），只能手动 Cancel。
	// 必须先于任何 HTTP/事件接线执行，否则面板会先在「正在推」这个假象上渲染一轮。
	if n, rerr := managedPushSvc.RecoverInterrupted(); rerr != nil {
		slog.Warn("托管配置下发：启动收口推进中会话失败", "error", rerr)
	} else if n > 0 {
		slog.Warn("托管配置下发：已把上次进程遗留的推进中会话置为暂停",
			"sessions", n, "note", "需人工核对当前批进度后决定是否续推")
	}

	// 托管桥事件路由：config_applied / config_state 与玩家事件走同一条 StreamPluginEvents，
	// 由 PlayerEventService 统一消费后路由到此处（另起订阅会重复消费同一条长驻流）。
	//
	// 两件事都必须做，缺一矩阵就会失真：
	//   - 回执/状态：交托管服务落库（目标终态 + 每实例最新状态）；
	//   - 桥连接态：connected/disconnected 是本服务唯一能拿到的「通道还活着」证据，
	//     而 config_state 走同一条桥、断连时根本发不出去，故矩阵的连接维度必须以它为准。
	playerEventSvc.SetManagedEventHook(func(instanceUUID, eventType string, raw map[string]any) {
		// 钩子在事件流读循环里同步调用，落库动作必须切到独立 goroutine，否则会卡住
		// 该节点所有实例的实时事件（与 SetProbeConnectedHook 同一约束）。
		go func() {
			defer func() {
				// 单条坏帧/单次落库失败不得影响事件流。
				if r := recover(); r != nil {
					slog.Error("托管桥事件处理 panic", "instanceUuid", instanceUUID, "type", eventType, "panic", r)
				}
			}()
			var inst model.Instance
			if err := db.Where("uuid = ?", instanceUUID).First(&inst).Error; err != nil {
				slog.Debug("托管桥事件找不到实例，已跳过", "instanceUuid", instanceUUID, "type", eventType)
				return
			}
			// 载荷已是 JSON 对象（PlayerEventService 解析后传入），这里再按帧结构反序列化。
			rawJSON, err := json.Marshal(raw)
			if err != nil {
				slog.Warn("托管桥事件重编码失败", "instanceUuid", instanceUUID, "err", err)
				return
			}
			switch eventType {
			case service.ManagedBridgeEventConfigApplied:
				var applied service.ManagedConfigApplied
				if err := json.Unmarshal(rawJSON, &applied); err != nil {
					slog.Warn("config_applied 载荷非法", "instanceUuid", instanceUUID, "err", err)
					return
				}
				managedPushSvc.ConsumeConfigApplied(inst, applied)
			case service.ManagedBridgeEventConfigState:
				var state service.ManagedConfigState
				if err := json.Unmarshal(rawJSON, &state); err != nil {
					slog.Warn("config_state 载荷非法", "instanceUuid", instanceUUID, "err", err)
					return
				}
				managedPushSvc.ConsumeConfigState(inst, state)
			}
		}()
	})

	// 桥连接/断开是矩阵连接维度的**主证据**：config_state 走同一条桥，断连时根本发不
	// 出去，只信自报会把「早就掉线、停在断连前补报值」的实例显示成在线。
	// 这里独立于上面的托管钩子挂接，因为 connected/disconnected 对所有实例都发生，
	// 不限于托管模式下的托管帧。
	playerEventSvc.SetProbeBridgeStateHook(func(instanceUUID string, connected bool) {
		// 断开即丢弃名单能力，重连时也不能复用旧探针的动作清单。
		playerSvc.InvalidateRosterCapabilities(instanceUUID)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					slog.Error("桥连接态同步 panic", "instanceUuid", instanceUUID, "panic", r)
				}
			}()
			var inst model.Instance
			if err := db.Where("uuid = ?", instanceUUID).First(&inst).Error; err != nil {
				return
			}
			if connected {
				_ = managedStateSvc.MarkBridgeConnected(inst)
				return
			}
			_ = managedStateSvc.MarkBridgeDisconnected(inst.ID)
		}()
	})

	// 告警分发器：所有触发源经此统一去抖聚合 / 静默 / 分级路由 / 落库 / 通知。
	alertDispatcher := service.NewAlertDispatcher(db)
	// 容量趋势告警器：容量预测命中「预计 N 天内耗尽」时经 metric 规则同构路径发趋势告警。
	capacityTrendAlerter := service.NewCapacityTrendAlerter(db, alertDispatcher)
	// 轮询型告警评估器：每 60s 评估指标阈值与节点离线。
	alertEvaluator := service.NewAlertEvaluator(db, alertDispatcher)
	// 事件驱动告警触发器：实例崩溃 / 日志关键字 / 玩家事件 / 备份失败。
	alertTriggers := service.NewAlertEventTriggers(db, alertDispatcher, eventSvc, playerEventSvc)
	alertTriggers.Start()
	defer alertTriggers.Stop()
	// 备份失败转入告警体系。
	backupSvc.SetBackupFailedHook(alertTriggers.OnBackupFailed)

	// 实例事件服务：订阅 Worker 状态变更流并推送给前端 SSE
	defer eventSvc.Stop()

	// 定时任务调度器：每分钟检查到期任务并执行
	scheduleExecutor := service.NewScheduleExecutorImpl(db, instanceSvc, backupSvc, pool)
	scheduler := service.NewScheduler(db, scheduleExecutor)
	scheduler.Start()
	defer scheduler.Stop()

	// 时序指标卷积器：周期卷积 raw→5m→1h 并按 TTL 清理。
	metricSvc = service.NewMetricService(db)
	metricSvc.Start()
	defer metricSvc.Stop()
	// 把时序数据源注入告警评估器，启用动态基线/饱和度与实例级 metric 规则评估。
	alertEvaluator.SetMetrics(metricSvc)
	alertEvaluator.Start()
	defer alertEvaluator.Stop()
	// 把时序数据源注入崩溃关联服务，为崩溃提供堆指标证据链。
	crashCorrelationSvc.SetMetrics(metricSvc)
	platformObservabilitySvc := service.NewPlatformObservabilityService(db)
	agentDiagnosticsSvc := service.NewAgentDiagnosticsService(db, authzSvc, platformObservabilitySvc, crashSnapshotSvc)
	// 仅将已认证 Heartbeat 的当前快照按固定周期沉淀为节点级历史指标。
	botRuntimeMetricSampler := service.NewBotRuntimeMetricSampler(db, metricSvc)
	botRuntimeMetricSampler.Start()
	defer botRuntimeMetricSampler.Stop()

	// 全局任务中心 + 站内信：长任务进度汇聚 + 终态发站内信。
	// TaskService 在心跳路径处理任务快照、终态落 NodeJDK 并经 NotificationService 发信；
	// JDKService 据此把 JDK 安装改为异步（建任务→Worker 启动即返回 taskId）。
	notificationSvc := service.NewNotificationService(db)
	taskSvc := service.NewTaskService(db)
	taskSvc.SetEventService(eventSvc)
	// 493 平台审批中心：票据 + 执行器。
	// 执行器注入 taskSvc：长操作经 RunAsync 承载，避免出现第二条互不相识的异步链路。
	approvalSvc := service.NewApprovalService(db)
	// 执行器：批准后由路由层触发。注入 taskSvc 使长操作经 RunAsync 承载，
	// 避免出现两条互不相识的异步链路。
	approvalExec := service.NewApprovalExecutor(db, approvalSvc, taskSvc)
	approvalExec.AgentWriteAllowed = func(t *model.ApprovalTicket) bool {
		var token uint
		if t.TokenID != "" {
			_, _ = fmt.Sscan(t.TokenID, &token)
		}
		return mcp.DeferredAllowed(privateManager, t.ApplicantUserID, token, "", t.Action)
	}
	approvalExec.SetTestLeases(testLeases)
	// P6 GitOps 交付看板：登记批次/目标/步骤并复用统一审批与任务中心。
	deliverySvc := service.NewDeliveryService(db, taskSvc, approvalSvc)
	deliverySvc.SetDeployment(install)
	deliverySvc.SetDevMode(cfg.Server.DevMode)
	deliverySvc.SetAudit(auditSvc)
	deliveryAdapter := service.NewFileServiceDeliveryAdapter(fileSvc)
	// GitOps delivery uses the same activation policy as the regular config
	// delivery service. The first integration mode is push_only, so test/dev
	// files are written and read back without restarting a game process.
	deliveryAdapter.SetActivationReceipt("disk_written_pending_restart")
	deliveryAdapter.SetActivator(func(ctx context.Context, instanceID uint, path string) error {
		var inst model.Instance
		if err := db.WithContext(ctx).First(&inst, instanceID).Error; err != nil {
			return err
		}
		out := configActivationSvc.Activate(&inst, &model.ConfigDeliveryOrder{ActivationMethod: model.ActivationPushOnly}, path)
		if !out.Succeeded() {
			return fmt.Errorf("配置已落盘但未完成生效: %s", out.Message)
		}
		return nil
	})
	deliverySvc.SetFileAdapter(deliveryAdapter)
	// 清单只保存摘要，正文必须由来源服务显式提供；未接入来源时执行会诚实失败，不伪造落盘。
	// 执行前目标漂移校验：批准的是「那一刻的那件事」，
	// 从批准到执行之间目标被改过（改名 / 换节点 / 换二进制等都会推进 updated_at），
	// 就不能把批准人的授权挪用去执行另一件事。此前 SetTargetVerifier 只有定义、
	// 从未被调用，漂移校验实际不生效——这里把它接上。
	approvalExec.SetTargetVerifier(service.VerifyTargetDrift(instanceSvc, nodeSvc))
	// 到期巡检：读取路径有惰性判定，但没人看的过期票会一直留在待审列表里，
	// 巡检负责把它们收口（两条互补，缺一条就有残留）。
	// 启动回收必须先于巡检：上次进程若在“已认领、未收尾”之间挂掉，
	// 票据会停在 executing——而过期巡检只扫 pending，永远碰不到它。
	// 不先收口，那些票就永久卡死（既不可终态也不可重试），
	// 且运维无法回答“到底执行了没有”。
	if n, r, rerr := approvalSvc.RecoverInterruptedExecutions(); rerr != nil {
		slog.Warn("审批：启动回收执行中状态失败", "error", rerr)
	} else if n > 0 || r > 0 {
		slog.Warn("审批：已把上次进程遗留的执行中状态标为未知",
			"tickets", n, "receipts", r, "note", "动作可能已生效，需人工核对目标状态")
	}
	taskSvc.SetNotificationService(notificationSvc)
	jdkSvc.SetTaskService(taskSvc)
	// 一键搭建异步化：后端服与代理的下载/配置在后台任务推进，不再受 HTTP 请求取消影响。
	provisionSvc.SetTaskService(taskSvc)
	proxySvc.SetTaskService(taskSvc)
	// 长操作任务化：导入 migrate 搬迁 / 克隆拷贝 / 备份创建恢复 纳入任务中心。
	importServerSvc.SetTaskService(taskSvc)
	cloneSvc.SetTaskService(taskSvc)
	backupSvc.SetTaskService(taskSvc)
	worldBackupSvc := service.NewWorldBackupService(db, pool, taskSvc)
	worldRestoreSvc := service.NewWorldRestoreService(db, taskSvc, pool)
	if err := worldRestoreSvc.Recover(); err != nil {
		slog.Warn("世界恢复未能回收中断任务", "error", err)
	}
	defer worldRestoreSvc.Stop()
	worldBackupSvc.SetFailureHook(alertTriggers.OnWorldBackupFailed)
	if err := worldBackupSvc.Start(); err != nil {
		slog.Error("世界备份未能回收中断任务，停用该能力", "error", err)
		worldBackupSvc.Stop()
		worldBackupSvc = nil
	} else {
		defer worldBackupSvc.Stop()
	}
	// 二进制/Beacon 版本管理：实例当前版本查询 + 受控升级 + 一级回滚。
	// 取件复用 ProvisionService 的 Worker FetchBinary 通道与制品签名分发，不另起链路。
	binaryVersionSvc := service.NewBinaryVersionService(db, provisionSvc)
	binaryVersionSvc.SetAudit(auditSvc)

	// 运行期配额强制：配额解析 + 巡检处置（alert/throttle/stop 三档）。
	// 裁决在 CP（配额真源在 DB），Worker 只执行停服动作；非 docker 的 CPU 不做内核节流（诚实边界）。
	quotaSvc := service.NewQuotaService(db)
	quotaEnforcerSvc := service.NewQuotaEnforcer(db, quotaSvc)
	quotaEnforcerSvc.SetMetrics(service.NewMetricQuotaSource(db, metricSvc, pool))
	quotaEnforcerSvc.SetInstanceService(instanceSvc)
	quotaEnforcerSvc.SetDispatcher(alertDispatcher)
	quotaEnforcerSvc.SetAudit(auditSvc)
	quotaEnforcerSvc.SetNotificationService(notificationSvc)

	// 实例整机快照与一键回滚：全量归档复用 BackupService 的归档/回放实现，
	// 不重建归档管线；回滚前强制建 pre_rollback 快照，回滚后停在 STOPPED 不自动拉起。
	snapshotSvc := service.NewSnapshotService(db, backupSvc, instanceSvc)
	snapshotSvc.SetTaskService(taskSvc)
	snapshotSvc.SetAudit(auditSvc)
	// MCP 工具依赖在此装配：ToolDeps 按值传递，须等397/398 依赖服务全部就绪。
	// Handler 不再持有 AgentTokenService（授权由 middleware.AgentAuth 前置完成），
	// Agent 依赖只经 ToolDeps 供工具解析可信目标。
	mcpToolDeps := mcp.ToolDeps{
		ProbeUpdate:   probeUpdateSvc,
		PrivateAccess: privateManager,
		TestLeases:    testLeases,
		Instance:      instanceSvc,
		Node:          nodeSvc,
		// 实例日志走联邦（真源在 Worker 的 VL）；不再注入 CP logs 表服务。
		LogCoord:  logCoord,
		Agent:     agentTokenSvc,
		Provision: provisionSvc,
		Import:    importServerSvc,
		Clone:     cloneSvc,
		Batch:     instanceBatchSvc,
		Docker:    dockerImageSvc,
		Crash:     crashSnapshotSvc,
		// 二进制/Beacon 版本管理（读 + 受控升级 + 一级回滚）。
		BinaryVersion: binaryVersionSvc,
		// 运行期配额与实时用量读取。
		Quota: quotaEnforcerSvc,
		// 整机快照列表 / 创建 / 一键回滚。
		Snapshot: snapshotSvc,
		Task:     taskSvc,
		// 内容运维：文件/配置/插件工具与大文件传输票据签发。
		File:        fileSvc,
		FileVersion: fileVersionSvc,
		Config:      configSvc,
		Plugin:      pluginSvc,
		Transfer:    agentTransferSvc,
		Secret:      secretRevealSvc,
		// 实例分组：按结构树批量运维。
		InstanceGroup: instanceGroupSvc,
		// Beacon 拓扑拉取：手动触发映射集群→大区→小区分组树。
		BeaconSync: beaconSyncSvc,
		// 群组服 Network 软标签与代理注册：群组管理与拓扑图数据。
		Network:      networkSvc,
		Registration: registrationSvc,
		// 高危操作的审批拦截点。
		//
		// 这一行漏了不会编译报错，只会让**所有**高危 MCP 工具在调用时被判「审批服务未装配」
		// 并无条件失败关闭——表现像审批功能整体不可用，实际只是装配漏了一个字段。
		// 真机验证「批准后副作用是否发生」时必须先确认这里接上了。
		Approval: approvalSvc,
		// Bot 舰队与压测编排复用管理面同一批 service 实例，不另建策略副本。
		// 助手概览类只读（补回）：按调用者 RBAC 收敛的聚合摘要。
		AssistantOverview: service.NewAssistantOverviewService(db, authzSvc),
		Diagnostics:       agentDiagnosticsSvc,
		Bot:               botSvc,
		LoadTemplate:      botLoadTemplateSvc,
		StressSession:     botStressSessionSvc,
		Preflight:         botLoadSvcs.preflight,
		Execution:         botLoadSvcs.execution,
		Projection:        botLoadProjectionSvc,
		Report:            botLoadReportSvc,
		Capacity:          botLoadSvcs.capacity,
		Metrics:           botLoadMetricSampler,
		// ServerProbe 诊断代理：复用管理面同一个 businessSvc，不另建桥客户端。
		// 漏了这行不会编译失败，只会让 probe_tools / probe_diagnose 恒回
		// 「业务下发服务不可用」——看起来像探针没连上，实际是装配漏了。
		Business: businessSvc,
		// 开发模式（server.dev_mode）：探针门禁整体放开（probe_tools 不过滤、probe_diagnose 免名单）。
		DevMode: cfg.Server.DevMode,
	}
	// 助手调用平台工具的执行入口：按用户权限派生身份后走 MCP 的 CallTool。
	//
	// 关键点：助手**不另建执行路径**，审批拦截/能力判定/scope 校验/精确确认
	// 全部复用 MCP 那一套；这里只负责把「人类用户」翻译成合法的调用身份。
	mcp.SetAssistantExecutorResolver(func() func(ctx context.Context, owner uint, name string, args map[string]any) (string, error) {
		return func(ctx context.Context, owner uint, name string, args map[string]any) (string, error) {
			return mcp.CallToolAsOwner(authzSvc, mcpToolDeps, ctx, owner, name, args)
		}
	})
	// 制品存量迁移：渠道间搬运后台任务（先改记录再删源，幂等续跑）。
	// RecoverOrphans 清扫 CP 重启滞留的非终态迁移任务，保证在途判定即真相。
	artifactMigrationSvc := service.NewArtifactMigrationService(db, root, artifactStorageSvc, taskSvc)
	if err := artifactMigrationSvc.RecoverOrphans(); err != nil {
		slog.Warn("清扫制品迁移孤儿任务失败", "error", err)
	}

	// 统一通知中心：只读聚合站内信（定向消息）+ 告警事件（系统警报）
	// 为一条通知流，页眉单铃铛 + 通知中心页消费。不新建表，标记已读下推到各源既有服务。
	notificationFeedSvc := service.NewNotificationFeedService(db, notificationSvc, alertSvc)

	// 对外只读统计契约：六组 /stats/* 端点，只出通道与基础设施维度。
	// 探针连接判定复用 PlayerEventService 的在线名册，避免为 overview 的 probes 计数
	// 另建一份「探针是否在线」的状态（两份状态必然漂移）。
	statsSvc := service.NewStatsService(db)
	if playerEventSvc != nil {
		statsSvc.SetProbeConnected(playerEventSvc.IsProbeConnected)
	}

	// 平台配置：在 YAML+env 基线上叠加 DB 覆盖层，白名单项可运行时调整。
	// 构造时重放已落库的可即时生效覆盖（如日志级别），保证重启后覆盖仍生效。
	settingsSvc := service.NewSettingsService(db, cfg)
	// 凭证与审批有效期设置（oauth.* / approval.ticket_ttl / jwt.access_ttl / jwt.refresh_ttl）：
	// 读取点在新签发/出票时。
	oauthSvc.SetSettingsReader(settingsSvc)
	approvalSvc.SetSettingsReader(settingsSvc)
	authSvc.SetSettingsReader(settingsSvc)
	// AI 助手配置：供应商/模型与默认模型。
	// 凭据复用既有主密钥（clientChannelSvc 已装配的同一把 KeyEncryptor），
	// 不为 AI 新增第二套密钥——否则运维要同时备份两份，任一份丢失都不可解密。
	// 出站走受保护工厂：默认只允许 https 公网、拒绝云元数据、默认禁重定向。
	assistantSvc := service.NewAssistantService(db, keyEncryptor)
	// 出站工厂的构造收敛到一处：放行段来自 DB（管理员可改），其余参数固化。
	// 这样「改了放行段要重建工厂」这件事只有一个实现，不会出现装配与运行期两套策略。
	assistantEgress := func(allowPrivate []netip.Prefix) *httpclient.Guard {
		return httpclient.NewGuard(httpclient.GuardOptions{
			Denied:    privateManager.BlockEgress,
			LocalOnly: privateManager.LocalOnly,
			Timeout:   60 * time.Second,
			// 代理配置只用于判定「是否必须拒绝」：一旦目标会被代理接管，
			// 无法固定已校验 IP，受保护出站会明确报错而不是静默直连。
			Proxy:        cfg.Proxy,
			AllowPrivate: allowPrivate,
			// 明文 http 仅 dev 放开：模型请求带供应商凭据、响应含业务数据，
			// 生产上容忍明文等于把这些暴露在同网段。
			AllowInsecure: cfg.Server.DevMode,
		})
	}
	assistantSvc.SetEgressFactory(assistantEgress)
	assistantSvc.SetEgress(assistantEgress(nil))
	assistantSvc.SetAllowInsecure(cfg.Server.DevMode)
	if err := assistantSvc.EnsureSetting(); err != nil {
		// 设置行初始化失败不应阻断 CP 启动：AI 配置页会显示不可用，
		// 其余功能（含经典首页）不受影响。
		slog.Warn("AI 助手设置初始化失败，配置页可能不可用", "error", err)
	}
	// 把库里已保存的放行段装进出站工厂。失败只告警不阻断启动——
	// 但要如实告警：静默用空放行段会让「昨天还能连的内网网关今天全断了」且无线索。
	if err := assistantSvc.ApplyStoredEgress(); err != nil {
		slog.Warn("AI 出站放行段装配失败，将按「不放行任何私网」运行", "error", err)
	}
	// AI 助手对话运行时（Phase D）：会话/消息/run/事件 + SSE 观察流。
	// 复用同一个 AssistantService：凭据解析与出站准入必须与配置面同源，
	// 否则「配置页测试通过、实际对话连不上」这类故障无法自查。
	assistantChatSvc := service.NewAssistantChatService(db, assistantSvc)
	// 技能装载：扫描数据根 var/skills，把结果缓存在服务上。
	// 装载失败的技能会记 WARN 日志——否则「我放了技能却没有」无从解释。
	assistantChatSvc.SetSkillsRoot(root.SkillsDir())
	// 外部 MCP 连接管理：出站复用同一套受保护 Guard（含 dev 明文放行），
	// 凭据复用同一把主密钥；自环检测登记本平台监听地址。
	assistantMCPSvc := service.NewAssistantMCPService(db, keyEncryptor)
	assistantMCPSvc.SetAllowInsecure(cfg.Server.DevMode)
	assistantMCPSvc.SetGuardFactory(func(origins []httpclient.AllowedOrigin) *httpclient.Guard {
		return httpclient.NewGuard(httpclient.GuardOptions{
			Denied:                privateManager.BlockEgress,
			LocalOnly:             privateManager.LocalOnly,
			AllowPrivate:          nil,
			AllowInsecure:         cfg.Server.DevMode,
			Timeout:               30 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
			Proxy:                 cfg.Proxy,
			AllowedOrigins:        origins,
		})
	})
	assistantMCPSvc.SetSelfAddrs([]string{
		fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port),
		fmt.Sprintf("127.0.0.1:%d", cfg.Server.Port),
		fmt.Sprintf("localhost:%d", cfg.Server.Port),
	})
	// Start 做启动回收：把上一进程遗留的非终态 run 一律置 interrupted 并补 run_end，
	// 否则会话的活跃槽会被永久占住（§8）。V1 只支持单 CP 实例，正是这条回收的前提（§8.1）。
	// 闭环：把外部 MCP 连接服务接进运行时，外部工具才会进工具目录。
	// 顺序在 Start 之前：Start 会立即回收遗留 run，那些 run 若带工具调用，
	// 执行器需要已经能看到外部工具。
	assistantChatSvc.SetMCPService(assistantMCPSvc)
	// 工具覆盖度：把领域服务接进助手执行层。
	// 必须在装配阶段注入而非服务内构造——InstanceService 的启停要经 spawnDelegate
	// 下发到 Worker，依赖构造期注入的 ClientPool；就地 new 会拿到 pool=nil 的空壳，
	// 表现为「助手说已启动、实例实际没动」。
	assistantChatSvc.SetDomainServices(instanceSvc, nodeSvc)
	assistantChatSvc.Start()
	// §6.2 崩溃恢复：把上一进程遗留的 in_flight 回执标为 unverified。
	// 语义是「已可能产生副作用，不得重放、也不得当成功」——必须如实标未知，
	// 让用户人工核实；静默当失败重试会造成重复写入。
	if n, err := assistantChatSvc.RecoverInFlightReceipts(); err != nil {
		slog.Warn("助手运行时：回收 in_flight 回执失败", "error", err)
	} else if n > 0 {
		slog.Info("助手运行时：已把遗留的 in_flight 回执标为 unverified", "count", n)
	}
	// Stop 取消在途 run 并等待执行体退出，让收尾（run_end + 清 active_run_id）跑完，
	// 而不是被随后的 SIGKILL 打断在半途。
	defer assistantChatSvc.Stop()
	// GitHub API 令牌改从设置面板读生效值（github.token，DB > update.github_token 基线）：
	// 自更新与 ServerProbe 制品版本库同步共用同一读取器，保存即生效、无需重启。
	githubTokenReader := func() string { return settingsSvc.EffectiveValue(service.SettingKeyGitHubToken) }
	githubReleaseProvider.SetTokenProvider(githubTokenReader)
	selfUpdateSvc.SetGitHubTokenProvider(githubTokenReader)
	// 把设置读取器注入消费方，使覆盖项真生效：
	//   JDK 安装读 jdk.mirror.<vendor>；实例启动读 graceful_stop.timeout 随启动下发；
	//   备份裁剪读 backup.retention_days 定期回收旧备份。
	jdkSvc.SetSettingsReader(settingsSvc)
	instanceSvc.SetSettingsReader(settingsSvc)
	instanceSvc.StartLifecycleReconciler()
	backupSvc.SetSettingsReader(settingsSvc)
	backupSvc.Start()
	defer backupSvc.Stop()

	// 运行期配额强制与会话/设置读取器接线（构造在 mcpHandler 之前，见上）。
	quotaSvc.SetDefaultModeReader(func() service.EnforceMode {
		return service.EnforceMode(settingsSvc.EffectiveValue(service.SettingKeyQuotaEnforceMode))
	})
	quotaEnforcerSvc.SetSettingsReader(settingsSvc)
	quotaEnforcerSvc.Start()
	defer quotaEnforcerSvc.Stop()

	snapshotSvc.SetSettingsReader(settingsSvc)
	snapshotSvc.Start()
	defer snapshotSvc.Stop()

	// 崩溃统计保留窗口：日粒度汇总表需有界，否则随时间无限增长。
	crashSnapshotSvc.SetSettingsReader(settingsSvc)
	crashSnapshotSvc.Start()
	defer crashSnapshotSvc.Stop()

	// 实例反向对账：Worker 心跳在管清单 vs CP instances，无主运行时宽限/列表/手动或自动处置。
	// 默认 auto_dispose=false；配置经 platform_settings 白名单键即时生效。
	orphanRuntimeSvc := service.NewOrphanRuntimeTracker(db, settingsSvc, pool)
	orphanRuntimeSvc.SetAudit(auditSvc)

	// 失效 Bot 自动回收与容量补足：按 workerEpoch 换代识别僵死 Fleet Bot，宽限后自动回收
	// 并复用执行核心把在线数补回 planned_count 目标。默认 auto_reclaim=true 但仅对 Fleet 归属 Bot
	// 生效；V1 手动 Bot 永不自动回收。宽限/开关经 platform_settings 白名单键即时生效。
	botReclaimSvc := service.NewGRPCBotReclaimService(db, settingsSvc, botLoadSvcs.capacity, pool, botLoadSvcs.execution)
	botReclaimSvc.SetAudit(auditSvc)
	botReclaimSweeper := service.NewBotReclaimSweeper(botReclaimSvc)
	botReclaimSweeper.Start()
	defer botReclaimSweeper.Stop()

	// 失联任务自动回收：重型任务（JDK/运行时/全局包安装）靠互斥组保证「同节点同类只有一个在跑」，
	// 而这个闸门的反面是——只要在跑的那个任务永不结束，该节点就永远装不了东西。
	// 任务进度靠 Worker 心跳上报，Worker 重启/节点掉线会让上报永久中断、记录永远停在 running。
	// 本回收器按「多久没收到进展」判定失联并置 failed，释放互斥占用，避免需要人工改库。
	taskReaper := service.NewTaskReaper(db)
	taskReaper.SetTaskService(taskSvc)
	taskReaper.Start()
	defer taskReaper.Stop()

	// 出站代理可视化配置：
	//   - settings 保存 proxy.* 后重建 CP 出站持有者（优先级 settings DB > yaml > env）；
	//   - 启动时若 DB 已有代理覆盖，按当前生效代理重建一次（保证重启后覆盖仍生效）；
	//   - 节点代理服务以 settings.EffectiveProxy 作全局默认，供心跳按节点算期望代理下发。
	settingsSvc.SetProxyRebuilder(func(c httpclient.Config) {
		if err := outboundProvider.Rebuild(c); err != nil {
			// 已在保存前校验过，理论不达；保险起见记录而不中断（保留旧 client）。
			slog.Warn("重建 CP 出站代理客户端失败", "proxy", httpclient.Sanitize(c.URL), "error", err)
			return
		}
		slog.Info("CP 出站代理已运行时更新", "proxy", httpclient.Sanitize(c.URL), "noProxy", c.NoProxy)
	})
	if eff := settingsSvc.EffectiveProxy(); eff.URL != cfg.Proxy.URL || eff.NoProxy != cfg.Proxy.NoProxy {
		if err := outboundProvider.Rebuild(eff); err != nil {
			slog.Warn("启动时按 DB 覆盖重建出站代理失败，沿用 yaml/env", "proxy", httpclient.Sanitize(eff.URL), "error", err)
		} else {
			slog.Info("启动时按 settings DB 覆盖应用出站代理", "proxy", httpclient.Sanitize(eff.URL))
		}
	}
	// 节点级出站代理：全局默认取自 settings（inherit 节点用之），custom 节点用自身值。
	nodeProxySvc := service.NewNodeProxyService(db, settingsSvc.EffectiveProxy)

	// 调试模式（增强）：默认 Gin release 静默（杀启动 [GIN-debug] 路由噪音）；
	// debug.mode 开关运行时切 Gin 模式 + 日志级别（gin 依赖留在入口层、不渗入 service）。
	// 必须在 router.Setup（注册路由触发 [GIN-debug] 输出）之前设好 Gin 模式。
	settingsSvc.SetGinModeApplier(func(debug bool) {
		if debug {
			gin.SetMode(gin.DebugMode)
		} else {
			gin.SetMode(gin.ReleaseMode)
		}
	})
	settingsSvc.ApplyDebugBaseline()

	// 代理覆盖生效后再恢复轮询，避免首轮检查绕过管理员配置的出站代理。
	first := cfg.FirstRun
	managedGuide := first.Worker != ""
	if !managedGuide {
		first.Worker, first.Networks = os.Getenv("JM_FIRST_RUN_WORKER"), os.Getenv("JM_FIRST_RUN_NETWORKS")
		first.Alias, first.Device = os.Getenv("JM_FIRST_RUN_ALIAS"), os.Getenv("JM_FIRST_RUN_DEVICE")
		first.MirrorDir, first.MirrorRepo = os.Getenv("JM_GITOPS_MIRROR_DIR"), os.Getenv("JM_GITOPS_MIRROR_REPOSITORY")
	}
	gitOpsSvc, err := gitops.NewConfigured(db, outboundProvider.Client, first.MirrorDir, first.MirrorRepo)
	if err != nil {
		return fmt.Errorf("invalid read-only Git mirror: %w", err)
	}
	defer gitOpsSvc.Close()
	gitOpsWorkspaceSvc := gitops.NewWorkspaceService(db).WithRemote(gitOpsSvc)
	gitOpsImportDriftSvc := gitops.NewImportDriftService(db, gitOpsWorkspaceSvc, pool).WithGitReader(gitOpsSvc)
	gitOpsManifestSvc := gitops.NewManifestService(db, gitOpsSvc, gitOpsWorkspaceSvc)
	deliverySvc.SetDriftSampler(gitOpsImportDriftSvc.SampleDrift)
	// GitOps 交付只从已验证清单绑定的不可变提交解析正文，禁止回读运行目录或接受客户端正文。
	deliverySvc.SetPluginExecutor(func(ctx context.Context, actor uint, manifestID, digest string, target uint) (gitops.PluginReceipt, error) {
		return gitOpsManifestSvc.DeliverPlugins(ctx, pool, actor, manifestID, digest, target)
	})
	deliverySvc.SetContentResolver(func(ctx context.Context, manifestID string, targetID uint, path string) ([]byte, error) {
		return gitOpsManifestSvc.ResolveContent(ctx, manifestID, targetID, path)
	})
	var topologyRelease *service.TopologyReleaseService
	var safeRelease *service.SafeReleaseService
	if len(cfg.Beacon.TopologyNamespaces) > 0 {
		client, err := topology.NewClient(cfg.Beacon.Endpoint, cfg.Beacon.TopologyToken, outboundProvider.Client)
		if err != nil {
			return fmt.Errorf("拓扑发布配置无效: %w", err)
		}
		topologyRelease = service.NewTopologyReleaseService(db, gitOpsManifestSvc, approvalSvc, authzSvc, client, cfg.Beacon.TopologyNamespaces)
		topologyRelease.SetTestLeases(testLeases)
		topologyRelease.ConfigureAdminReviews(cfg.Beacon.TopologyAdminReviews)
		topologyRelease.Register(approvalExec)
		safeRelease = service.NewSafeReleaseService(topologyRelease, instanceSvc, deliverySvc)
		if err := safeRelease.RecoverInterrupted(); err != nil {
			log.Fatalf("安全发布中断对账失败: %v", err)
		}
		safeRelease.Register(approvalExec)
	}
	// GitOps 发布只挂载到使用真实 Agent 令牌的 MCP 传输，助手不继承。
	transportDeps := mcpToolDeps
	transportDeps.DevTopology = service.NewDevTopologyPublisher(topologyRelease, cfg.Server.DevMode)

	gitOpsManifestSvc.SetArtifactReader(artifactCatalogSvc.VerifyArtifactBlob)
	releaseDesk := service.NewReleaseDesk(db, gitOpsWorkspaceSvc, gitOpsSvc, instanceSvc, fileSvc, assetSvc, artifactCatalogSvc, businessSvc, func(actor, target uint, review bool) bool {
		return router.DeskAuthorized(authzSvc, actor, target, review)
	})
	releaseDesk.WithDeployment(install)
	releaseDesk.SetAdminReview(authzSvc.CanReviewOwnRelease)
	releaseDesk.WithSnapshots(snapshotSvc)
	releaseDesk.AgentWriteAllowed = func(user, token uint, env, tool string) bool {
		return mcp.DeferredAllowed(privateManager, user, token, env, tool)
	}
	releaseDesk.ArchiveAccess = func(user, group uint, review bool) bool {
		a, e := authzSvc.LoadUserAccess(user)
		if e != nil || a == nil {
			return false
		}
		if a.IsPlatformAdmin {
			return true
		}
		_, ok := a.AccessibleGroups[group]
		return review && ok && a.Can("approval.decide") && a.Can("release.write") && a.Can("release.read")
	}
	transportDeps.ReleaseDesk = releaseDesk
	mcpHandler := mcp.NewHandler(mcpConns, transportDeps, agentCallLogSvc)
	if err := releaseDesk.Recover(); err != nil {
		return fmt.Errorf("发布工作台中断对账失败: %w", err)
	}
	go releaseDesk.RunSchedule(ctx)
	gitOpsRollbackSvc := gitops.NewRollbackService(db).WithReplay(gitOpsManifestSvc, deliverySvc)
	deliverySvc.SetJarDriver(gitOpsManifestSvc, service.NewWorkerJarDriver(instanceSvc, pluginSvc, artifactCatalogSvc, nodeRuntimeSvc, businessSvc, fileSvc))
	deliverySvc.SetJarAuthorizer(func(applicant, target uint) bool {
		return router.JarApplicantAuthorized(authzSvc, applicant, target)
	})
	deliverySvc.SetRollbackObserver(gitOpsRollbackSvc.SyncDelivery)
	deliverySvc.RegisterApproval(approvalExec, func(applicant, reviewer uint, ids []uint) bool {
		return router.DeliveryActorsAuthorized(authzSvc, applicant, reviewer, ids)
	})
	deliverySvc.SetRollbackAuthorizer(func(creator, approver uint, ids []uint) bool {
		return router.RollbackActorsAuthorized(authzSvc, creator, approver, ids)
	})
	if err := deliverySvc.RecoverInterruptedPairs(ctx); err != nil {
		return fmt.Errorf("核对中断的联合交付失败: %w", err)
	}
	if err := deliverySvc.ReconcileDeliveryTickets(0); err != nil {
		log.Fatalf("交付审批终态对账失败: %v", err)
	}
	if err := deliverySvc.ReconcileDeliveryHistory(ctx); err != nil {
		slog.Warn("历史交付核对未完成，保留待核验状态")
	}
	go notificationSvc.ReconcileTasks(ctx)
	go deliverySvc.ObserveDeliveryRuntime(ctx, instanceSvc)
	approvalSvc.StartExpiryLoop()
	defer approvalSvc.Stop()
	if err := gitOpsRollbackSvc.RecoverInterrupted(context.Background()); err != nil {
		log.Fatalf("GitOps 回退中断对账失败: %v", err)
	}
	capacitySvc := service.NewCapacityService(db, taskSvc)
	gitOpsImportDriftSvc.StartSampling()
	defer gitOpsImportDriftSvc.StopSampling()
	lan, err := router.NewLANSetup(first.Worker, fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port), first.Networks)
	if err != nil {
		return err
	}
	if lan != nil && (cfg.Server.DevMode || install.Role != service.ProductionPlane || !managedGuide && !gitOpsSvc.Mirror()) {
		return fmt.Errorf("guided installation requires a production mirror")
	}
	if lan != nil {
		lan.Managed = managedGuide
		addrPort, e := netip.ParseAddrPort(lan.Host)
		if e != nil {
			return e
		}
		if err = privateManager.ConfigureLAN(addrPort, lan.Networks); err != nil {
			return err
		}
		if alias := first.Alias; alias != "" {
			if err := privateManager.ConfigureAlias(alias, first.Device); err != nil {
				return err
			}
		}
		lan.Access = privateManager
		lan.EtcDir = root.EtcDir()
		if gitOpsSvc.Mirror() {
			_, stErr := os.Stat(root.Abs("etc/mirror-pull.json"))
			key, _, keyErr := service.ResolveKeyEncryptorWithExistingData("", false, root.Abs("etc/mirror-pull.key"), stErr == nil)
			if keyErr == nil && key != nil {
				lan.Pull, keyErr = gitOpsSvc.NewMirrorPull(ctx, root.EtcDir(), key, func() bool { return privateManager.BlockEgress() || privateManager.LocalOnly() })
			}
			if keyErr != nil || lan.Pull == nil {
				slog.Warn("GitHub 持续拉取不可用，请检查镜像凭据存储")
			}
		}
	}
	r := router.Setup(&router.Services{
		SetupLAN:      lan,
		PrivateAccess: privateManager,
		TestLeases:    testLeases,
		DevMode:       cfg.Server.DevMode,
		Deployment:    install,
		// 插件桥就绪度：探针的 MCP 工具面在托管模式下只经桥暴露，
		// 没有它就谈不上「已接入」，故由准备接口如实回报。
		PluginBridgeReady: func() bool { return pluginBridgeSvc != nil },
		Auth:              authSvc,
		User:              userSvc,
		Group:             groupSvc,
		GitOps:            gitOpsSvc,
		GitOpsWorkspace:   gitOpsWorkspaceSvc,
		ReleaseDesk:       releaseDesk,
		GitOpsImportDrift: gitOpsImportDriftSvc,
		GitOpsManifest:    gitOpsManifestSvc,
		TopologyRelease:   topologyRelease,
		SafeRelease:       safeRelease,
		GitOpsRollback:    gitOpsRollbackSvc,
		Capacity:          capacitySvc,
		Permission:        authzSvc.Permissions(),
		Node:              nodeSvc,
		NodeProxy:         nodeProxySvc,
		Instance:          instanceSvc,
		InstanceBatch:     instanceBatchSvc,
		InstanceGroup:     instanceGroupSvc,
		SidebarFreeLayout: sidebarFreeLayoutSvc,
		BeaconSync:        beaconSyncSvc,
		JDK:               jdkSvc,
		NodeRuntime:       nodeRuntimeSvc,
		RuntimeLibrary:    runtimeLibrarySvc,
		Diagnostics:       diagnosticsSvc,
		// 工作区保留独立的远端授权与操作员边界。
		// 进程自身日志诊断的路径提供者（见 /diagnostics/log）。
		ProcessLogPath: platformLogPath,
		DockerImage:    dockerImageSvc,
		Terminal:       terminalSvc,
		File:           fileSvc,
		FileVersion:    fileVersionSvc,
		Plugin:         pluginSvc,
		Player:         playerSvc,
		PlayerEvent:    playerEventSvc,
		BusinessStream: businessStreamSvc,
		BusinessCursor: businessCursorSvc,
		ServerState:    serverStateSvc,
		CrashSnapshot:  crashSnapshotSvc,
		BinaryVersion:  binaryVersionSvc,
		// 配额巡检视图与整机快照端点。
		Quota:                   quotaEnforcerSvc,
		Snapshot:                snapshotSvc,
		Business:                businessSvc,
		BusinessBatch:           businessBatchSvc,
		BusinessReconcile:       businessReconcileSvc,
		Bridge:                  bridgeSvc,
		Config:                  configSvc,
		ConfigSource:            configSourceSvc,
		InstanceRolling:         instanceRollingSvc,
		ConfigBaseline:          configBaselineSvc,
		ConfigFile:              configFileSvc,
		ConfigAdopt:             configAdoptSvc,
		ConfigDelivery:          configDeliverySvc,
		Delivery:                deliverySvc,
		Bot:                     botSvc,
		BotStressSession:        botStressSessionSvc,
		BotLoadCapacity:         botLoadSvcs.capacity,
		BotLoadPreflight:        botLoadSvcs.preflight,
		BotLoadExecution:        botLoadSvcs.execution,
		BotLoadTemplate:         botLoadTemplateSvc,
		BotLoadReport:           botLoadReportSvc,
		BotLoadMetrics:          botLoadMetricSampler,
		BotLoadProjection:       botLoadProjectionSvc,
		BotLoadActions:          botLoadSvcs.actionResults,
		BotScenarioEvents:       botLoadSvcs.scenarioEvents,
		Alert:                   alertSvc,
		AlertChannel:            alertChannelSvc,
		QQDiscovery:             qqDiscoverySvc,
		QQBind:                  qqBindSvc,
		Schedule:                scheduleSvc,
		Backup:                  backupSvc,
		WorldBackup:             worldBackupSvc,
		WorldRestore:            worldRestoreSvc,
		BackupStorage:           backupStorageSvc,
		ArtifactStorage:         artifactStorageSvc,
		ArtifactMigration:       artifactMigrationSvc,
		ArtifactReconcile:       artifactReconcileSvc,
		Template:                templateSvc,
		Audit:                   auditSvc,
		Approval:                approvalSvc,
		ApprovalExec:            approvalExec,
		Authz:                   authzSvc,
		Event:                   eventSvc,
		Asset:                   assetSvc,
		ArtifactCatalog:         artifactCatalogSvc,
		ArtifactVersion:         artifactVersionSvc,
		Core:                    coreSvc,
		Provision:               provisionSvc,
		Proxy:                   proxySvc,
		Clone:                   cloneSvc,
		ImportServer:            importServerSvc,
		Registration:            registrationSvc,
		Network:                 networkSvc,
		LogCoord:                logCoord,
		LogRuntimePool:          pool,
		LogRuntimeHolders:       logHolderSvc,
		LogVLAssets:             service.NewApprovedVLAssetStore(root),
		Metric:                  metricSvc,
		CapacityTrend:           capacityTrendAlerter,
		PlatformObservability:   platformObservabilitySvc,
		Settings:                settingsSvc,
		Assistant:               assistantSvc,
		AssistantChat:           assistantChatSvc,
		AssistantMCP:            assistantMCPSvc,
		OrphanRuntime:           orphanRuntimeSvc,
		BotReclaim:              botReclaimSvc,
		ProbeUpdate:             probeUpdateSvc,
		ManagedConfig:           managedConfigSvc,
		ManagedPush:             managedPushSvc,
		ManagedMatrix:           managedMatrixSvc,
		ClientChannel:           clientChannelSvc,
		ClientVersion:           clientVersionSvc,
		ClientChunkUpload:       clientChunkUploadSvc,
		ClientUploadEfficiency:  clientUploadEffSvc,
		ClientMachine:           clientMachineSvc,
		ClientDistTracking:      clientDistTrackingSvc,
		ClientIPGuard:           clientIPGuardSvc,
		ClientTelemetry:         clientTelemetrySvc,
		ClientDistStats:         clientDistStatsSvc,
		ClientRuntimeState:      clientRuntimeStateSvc,
		ClientDistSecurity:      clientDistSecuritySvc,
		ClientDistObservability: clientDistObsSvc,
		ClientDistExport:        clientDistExportSvc,
		RuntimeAssets:           runtimeAssetsSvc,
		EnrollToken:             enrollTokenSvc,
		AgentToken:              agentTokenSvc,
		UserToken:               userTokenSvc,
		DeviceFlow:              deviceFlowSvc,
		OAuth:                   oauthSvc,
		AgentCallLog:            agentCallLogSvc,
		AgentTransfer:           agentTransferSvc,
		SecretReveal:            secretRevealSvc,
		MCP:                     mcpHandler,
		EnrollInstall: router.EnrollInstallConfig{
			WorkerTLS:     cfg.GRPC.TLS.Enabled,
			AdvertiseGRPC: cfg.Enroll.AdvertiseGRPC,
			GRPCPort:      cfg.GRPC.Port,
			ScriptBaseURL: cfg.Enroll.ScriptBaseURL,
			BinaryURL:     cfg.Enroll.BinaryURL,
		},
		Storage:          storageSvc,
		DBBrowse:         dbBrowseSvc,
		SelfUpdate:       selfUpdateSvc,
		Task:             taskSvc,
		Notification:     notificationSvc,
		NotificationFeed: notificationFeedSvc,
		Stats:            statsSvc,
	}, cfg.JWT.Secret)

	// 注册 WebSocket 终端代理（浏览器 → CP → Worker）
	terminalProxy := service.NewTerminalProxy(wsTokenSecret, terminalSvc)
	// 终端仅经 gRPC TerminalSession 反向隧道桥接（M2）。
	terminalProxy.SetWorkerClients(func(nodeUUID string) (workerpb.WorkerServiceClient, bool) {
		client, ok := pool.Get(nodeUUID)
		if !ok {
			return nil, false
		}
		return client.Worker, true
	})
	r.GET("/ws/terminal", gin.WrapF(terminalProxy.Handler()))

	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	slog.Info("Control Plane 启动", "addr", addr)

	// 启动 gRPC 服务器（用于 Worker Node 注册和心跳）
	grpcHandler := cpgrpc.NewControlPlaneHandler(db, pool)
	// 开发模式（server.dev_mode）：未注入 enrollment 校验器时仅 dev 允许新节点自助注册；
	// 生产未注入即拒（fail-closed）。
	grpcHandler.SetDevMode(cfg.Server.DevMode)
	// WS 令牌密钥经注册/心跳下发 Worker。
	grpcHandler.SetWSTokenSecret(wsTokenSecret)
	// ③：进程侧证据拉取（心跳清单缺失时二次确认实例是否真已停机）。
	grpcHandler.SetEvidenceProbe(cpgrpc.NewEvidenceProbeFromPool(pool))
	// F10：证据对账异步 + 按节点单飞，移出心跳应答关键路径（最长 8s 的证据拉取不得阻塞心跳）。
	grpcHandler.SetReconcileDispatcher(cpgrpc.NewEvidenceReconcileDispatcher().Dispatch)
	// 456：Worker 孤儿处置/误杀拦截审计落 CP 审计库（不静默）。
	grpcHandler.SetOrphanAuditRecorder(auditSvc)
	// 心跳在一分钟内只兜底一次；注册或隧道建立必须让新进程及时收到实例清单。
	resyncDeduper := cpgrpc.NewResyncDeduper(time.Minute)
	grpcHandler.SetResyncTrigger(func(nodeUUID string) {
		resyncDeduper.Trigger(nodeUUID, instanceSvc.ResyncNode)
	})
	// F4：长驻订阅类副作用（事件流 / 插件事件流 / Bot Fleet 恢复）只在节点「从无到有」
	//（active 0→1）时建立一次——瞬时 active=2（旧隧道 onClose 晚于新 onOpen）时重复触发会建立
	// 重复长驻订阅流，导致 stdout/stderr 双写、事件重复扇出。
	onWorkerFirstConnected := func(nodeUUID string) {
		eventSvc.StartWorkerStream(nodeUUID)
		// 玩家事件流（探针经反向 WS 上报）同步订阅。
		playerEventSvc.StartWorkerStream(nodeUUID)
		if err := recoverConnectedBotFleetSubscriptions(ctx, botLoadSvcs.execution, pool, nodeUUID); err != nil {
			slog.Warn("恢复 Worker 的 Bot Fleet 订阅失败", "nodeUUID", nodeUUID, "error", err)
		}
		if err := botSvc.ReconcileOrphanedBots(ctx, nodeUUID); err != nil {
			slog.Warn("核对目标实例已删除的手动 Bot 失败", "nodeUUID", nodeUUID, "error", err)
		}
	}
	// 注册可能早于隧道就绪。此时若重推仍在进行，新隧道会登记一次补推，
	// 既不漏掉重连，也不会重复建立只应在首次连接时启动的订阅。
	onWorkerTunnelConnected := func(nodeUUID string) {
		resyncDeduper.TriggerNow(nodeUUID, instanceSvc.ResyncNode)
	}
	grpcHandler.SetResyncTriggerNow(onWorkerTunnelConnected)
	// 心跳负载落库为时序样本（节点指标 + 每实例 ServerProbe 快照）。
	grpcHandler.SetMetricIngester(metricSvc)
	// 心跳负载里的运行中任务快照汇聚落库 + 终态副作用（落 NodeJDK / 发站内信）。
	grpcHandler.SetTaskIngester(taskSvc)
	// 心跳反向对账：Worker 有、CP 无记录的无主运行时。
	grpcHandler.SetOrphanRuntimeIngester(orphanRuntimeSvc)
	// 注入 enrollment token 校验器：新节点首次注册必须凭有效一次性 token，
	// 已登记节点必须用 UUID 与密钥重注册；新节点首次注册必须凭有效一次性 token。
	grpcHandler.SetEnrollmentValidator(enrollTokenSvc)
	// 注入节点期望代理解析器：每次心跳响应携带该节点期望出站代理
	// （custom→节点值，inherit→全局默认）+ generation，Worker 据变化运行时重建出站 client。
	grpcHandler.SetNodeProxyResolver(nodeProxySvc)
	// 注入 MC 直探（SLP / Query）超时解析器：每次心跳响应携带 direct_probe.* 的
	// 生效超时（毫秒），Worker 存内存填入采集编排链，使超时真可配且无需重启 Worker。
	grpcHandler.SetDirectProbeTimeoutResolver(settingsSvc)
	// 注入实例健康巡检策略解析器：每次心跳响应携带 health.* 生效策略（enabled/周期/
	// 探针类型/阈值/动作/熔断阈值），Worker 写入巡检器生效值，无需重启 Worker。
	grpcHandler.SetHealthPolicyResolver(settingsSvc)
	// 注入日志采集配置解析器：每次心跳响应携带该 Worker 生效的采集配置
	// （规则/gz/实时采集/路径覆盖）。解析按 nodeUUID 做两层合并（Worker 覆盖 > 平台默认），
	// 使单个 Worker 可单独配置而无需重启；不注入则心跳不带该字段，Worker 回退 worker.yml。
	grpcHandler.SetLogAcqPolicyResolver(settingsSvc)
	// 注入健康熔断站内信告警投递器：Worker 经心跳上报熔断时给平台管理员发站内信。
	grpcHandler.SetHealthAlertNotifier(service.NewHealthAlertNotifier(db, notificationSvc))
	// 反向隧道注册表：Worker 主动在本 gRPC 端口开常驻反向隧道，
	// CP 指令仅经反向隧道下发，Worker 不开放任何 CP 直拨入口。
	// 鉴权拦截器仅拦 OpenReverseTunnel，其余流式方法（心跳等）原样放行。
	tunnelReg := cpgrpc.NewTunnelRegistry(db)
	tunnelReg.SetTrustedNetworks(trustedNetworks)
	tunnelReg.SetOnFirstConnected(onWorkerFirstConnected)
	tunnelReg.SetOnConnected(onWorkerTunnelConnected)
	pool.SetTunnelProvider(tunnelReg)
	// 节点与 Bot 容量观测面共用实时隧道状态，不读取 gorm:- 运行态字段。
	nodeSvc.SetTunnelStatus(tunnelReg)
	botLoadSvcs.capacity.SetTunnelStatus(tunnelReg)
	// 鉴权：两层拦截器——TunnelService 的隧道建立走 TunnelRegistry 专用校验；
	// WorkerService 其余 RPC 走统一节点身份拦截器（metadata node-uuid/node-secret，
	// 豁免表外的 WorkerService 方法一律要求有效身份，未注入校验的 RPC 默认被拒）。
	grpcServerOptions = append(grpcServerOptions,
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 20 * time.Second, PermitWithoutStream: false}),
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 40 * time.Second, Timeout: 12 * time.Second}),
		grpc.ChainUnaryInterceptor(cpgrpc.UnaryNodeAuthInterceptor(db)),
		grpc.ChainStreamInterceptor(
			tunnelReg.StreamAuthInterceptor(),
			cpgrpc.StreamNodeAuthInterceptor(db),
		),
	)
	grpcServer := grpc.NewServer(grpcServerOptions...)
	workerpb.RegisterWorkerServiceServer(grpcServer, grpcHandler)
	tunnelpb.RegisterTunnelServiceServer(grpcServer, tunnelReg.Service())

	if err := privateManager.Start(ctx, r); err != nil {
		return err
	}
	if alias := privateManager.AliasHost(); alias != "" {
		listen, err := privateManager.ListenAlias(ctx)
		if err != nil {
			return fmt.Errorf("additional private listener: %w", err)
		}
		defer listen.Close()
		aliasServer := &http.Server{Handler: lan.WrapHost(alias, privateManager.Bootstrap(r)), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
		defer aliasServer.Close()
		go func() {
			if err := aliasServer.Serve(listen); err != nil && err != http.ErrServerClosed && ctx.Err() == nil {
				shutdown()
			}
		}()
	}
	httpSrv := &http.Server{Addr: addr, Handler: lan.Wrap(privateManager.Bootstrap(r)), ReadHeaderTimeout: 10 * time.Second}
	return serveControlPlane(ctx, shutdown, httpSrv, grpcServer, grpcAddr, root.Base(), authSvc.SetupRequired, func() {
		if err := recoverConnectedBotFleetSubscriptions(ctx, botLoadSvcs.execution, pool); err != nil {
			slog.Warn("恢复已连接 Worker 的 Bot Fleet 订阅失败", "error", err)
		}
		cpgrpc.StartOfflineDetector(db)
	})
}

// 两个监听都成功后才开放本机就绪查询。任一服务意外退出时也要撤销就绪并关闭另一端。
func serveControlPlane(ctx context.Context, shutdown context.CancelFunc, httpSrv *http.Server, grpcServer *grpc.Server, grpcAddr, dataRoot string, setupRequired func() (bool, error), onStart func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	grpcListener, err := net.Listen("tcp", grpcAddr)
	if err != nil {
		return fmt.Errorf("监听 gRPC 端口失败: %w", err)
	}
	defer grpcListener.Close()
	httpListener, err := net.Listen("tcp", httpSrv.Addr)
	if err != nil {
		return fmt.Errorf("监听 HTTP 端口失败: %w", err)
	}
	defer httpListener.Close()

	grpcFailure := make(chan error, 1)
	defer grpcServer.Stop()
	go func() {
		if err := grpcServer.Serve(grpcListener); err != nil {
			grpcFailure <- fmt.Errorf("%w: gRPC 服务退出: %w", managedsvc.ErrRuntime, err)
			shutdown()
		}
	}()
	slog.Info("gRPC 服务器就绪", "addr", grpcListener.Addr())
	onStart()
	if managedsvc.Enabled() && ctx.Err() == nil {
		generation := uint64(time.Now().UnixNano())
		ipcServer, ipcAddress, err := localipc.Start(ctx, dataRoot, dataRoot, localipc.RoleControlPlane, "", generation, func(_ context.Context, req localipc.Request) (any, error) {
			if req.Action != "status" && req.Action != "health" {
				return nil, &localipc.ProtocolError{Code: localipc.ErrorInvalidRequest, Message: "Control Plane 本机通道只支持 status 和 health"}
			}
			required, err := setupRequired()
			if err != nil || ctx.Err() != nil {
				return nil, &localipc.ProtocolError{Code: localipc.ErrorUnavailable, Message: "面板或管理员初始化状态不可用"}
			}
			return map[string]any{"role": "control-plane", "ready": true, "setupRequired": required, "version": version.Version, "generation": generation}, nil
		})
		if err != nil {
			return fmt.Errorf("启动 Control Plane 本机管理通道失败: %w", err)
		}
		defer ipcServer.Close()
		slog.Info("Control Plane 本机管理通道就绪", "address", ipcAddress)
	}
	err = runControlPlaneServer(func() error { return httpSrv.Serve(httpListener) }, httpSrv.Shutdown, nil, nil, ctx)
	if err != nil {
		return fmt.Errorf("%w: HTTP 服务退出: %w", managedsvc.ErrRuntime, err)
	}
	select {
	case err := <-grpcFailure:
		return err
	default:
		return nil
	}
}

// runResetPassword 本机应急重置用户密码子命令。
// jmctl 仅通过管道交付新密码，数据库查询、修改和旧会话吊销均由 CP 完成。
// 保留直接调用的 -p 和自动生成模式，只有自动生成时才展示一次新密码。
func runResetPassword(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgPath := fs.String("c", "", "配置文件路径（默认与主程序相同解析规则）")
	username := fs.String("u", "", "要重置的用户名")
	password := fs.String("p", "", "旧版参数，推荐使用 --password-stdin，未指定则生成随机密码")
	fromStdin := fs.Bool("password-stdin", false, "从管道读取单行密码")
	list := fs.Bool("list", false, "仅列出全部用户名后退出")
	asJSON := fs.Bool("json", false, "机器可读结果，仅支持 -list 或 --password-stdin")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(stdout)
			fs.PrintDefaults()
			return nil
		}
		return errors.New("密码重置参数无效，请查看 reset-password --help")
	}
	var explicit bool
	fs.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "p" })
	if fs.NArg() != 0 || *fromStdin && (explicit || *list) || *asJSON && !*list && !*fromStdin {
		return errors.New("密码重置参数冲突，请查看 reset-password --help")
	}
	if !*list && *username == "" {
		return errors.New("缺少 -u <用户名>（可先用 -list 查看现有用户）")
	}
	plain := *password
	generated := !*list && !*fromStdin && plain == ""
	if *fromStdin {
		if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			return errors.New("--password-stdin 仅接受管道或重定向输入")
		}
		// bcrypt 上限为 72 字节，额外允许 CRLF，并多读一字节检测超限。
		raw, err := io.ReadAll(io.LimitReader(stdin, 75))
		defer clear(raw)
		value := raw
		if bytes.HasSuffix(raw, []byte("\n")) {
			value = bytes.TrimSuffix(raw[:len(raw)-1], []byte("\r"))
		}
		if err != nil || !utf8.Valid(value) || utf8.RuneCount(value) < 8 || len(value) > 72 ||
			len(bytes.TrimSpace(value)) == 0 || bytes.ContainsAny(value, "\x00\r\n") {
			return errors.New("新密码须为单行、至少 8 个字符且不超过 72 字节")
		}
		plain = string(value)
	}
	cfg, err := loadControlPlaneConfig(*cfgPath)
	if errors.Is(err, errManagedPanelDatabase) {
		return err
	}
	if err != nil {
		return errors.New("无法加载面板配置，请核对配置文件与密钥")
	}
	if managedsvc.Enabled() {
		// 受管安装只能操作自己的现有库，避免相对路径或配置漂移创建空库或改错账号。
		if st, err := os.Lstat(cfg.Database.DSN); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return errors.New("未找到受管面板数据库，请先完成面板初始化")
		}
	}
	db, err := database.New(cfg.Database)
	if err != nil {
		return errors.New("连接面板数据库失败")
	}
	if conn, err := db.DB(); err == nil {
		defer conn.Close()
	}
	// 调试日志不得暴露更新语句中的密码摘要或混入 JSON。
	db = db.Session(&gorm.Session{Logger: logger.Discard})

	if *list {
		names := []string{}
		if err := db.Model(&model.User{}).Order("id").Pluck("username", &names).Error; err != nil {
			return errors.New("查询用户失败")
		}
		if *asJSON {
			return json.NewEncoder(stdout).Encode(map[string][]string{"users": names})
		}
		_, err := fmt.Fprintf(stdout, "共 %d 个用户: %s\n", len(names), strings.Join(names, ", "))
		return err
	}
	if generated {
		if plain, err = service.GenerateResetPassword(); err != nil {
			return errors.New("生成随机密码失败")
		}
	}
	user, err := service.ResetUserPassword(db, *username, plain)
	if errors.Is(err, service.ErrUserNotFound) {
		return service.ErrUserNotFound
	}
	if err != nil {
		return errors.New("重置用户密码失败")
	}
	if *asJSON {
		return json.NewEncoder(stdout).Encode(map[string]bool{"reset": true})
	}
	if _, err := fmt.Fprintf(stdout, "密码已重置并解锁账号\n用户: %s\n", user.Username); err != nil {
		return err
	}
	if generated {
		_, err = fmt.Fprintf(stdout, "新密码: %s\n", plain)
	}
	return err
}
