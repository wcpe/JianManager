package grpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	psproc "github.com/shirou/gopsutil/v4/process"

	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/platform/httpclient"
	"github.com/wcpe/JianManager/internal/worker/artifactcache"
	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/internal/worker/daemon"
	"github.com/wcpe/JianManager/internal/worker/decompiler"
	"github.com/wcpe/JianManager/internal/worker/jdk"
	"github.com/wcpe/JianManager/internal/worker/metrics"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/internal/worker/runtimescan"
	"github.com/wcpe/JianManager/internal/worker/search"
	"github.com/wcpe/JianManager/internal/worker/taskreg"
	"github.com/wcpe/JianManager/internal/worker/ws"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// instanceEvent 内部事件，分发给所有 StreamInstanceEvents 订阅者。
// 既承载状态变更（由 Manager 状态回调产生），也承载进程输出（stdout/stderr，由 EmitOutput 产生），
// 统一走一套订阅者扇出。Kind 区分两类，StreamInstanceEvents 按 Kind 决定 gRPC 事件的 type 与 data。
type instanceEvent struct {
	// Kind 为 "state_change" 或 "stdout"/"stderr"（即原始流名）。
	Kind      string
	UUID      string
	OldState  string
	NewState  string
	Data      string // Kind 为输出时的日志正文
	Timestamp int64
}

// ProbeSnapshotReader 提供按实例读取最近推送探针快照的能力。
// 实现方负责保留既有快照的存在、作废和缺项语义；gRPC 层只消费命中结果。
type ProbeSnapshotReader interface {
	Load(instanceUUID string) (metrics.ProbeSnapshot, bool)
}

// Server Worker Node gRPC 服务器实现。
// 仅实现 Control Plane 反向调用 Worker 的 RPC（实例操作、文件操作、指标）。
// 生命周期 RPC（Register/Heartbeat）由 Worker 主动发起，不由 CP 调用 Worker，
// 因此走 UnimplementedWorkerServiceServer 的默认实现，返回 codes.Unimplemented，
// 避免因嵌入接口导致未实现方法被调用时 panic。
type Server struct {
	workerpb.UnimplementedWorkerServiceServer
	manager             *process.Manager
	nodeUUID            string
	collector           *metrics.Collector
	probeSnapshotReader ProbeSnapshotReader
	managementProbe     func(context.Context) daemon.ManagementStatus
	jdkMgr              *jdk.Manager
	// logQuery日志 RPC 装配点（T11）；nil 时 Log* 走 Unimplemented。
	logQuery     interface{}
	instanceLogs InstanceLogCollector
	// logSourceOverrides 提供实例日志路径的配置化覆盖；nil = 不覆盖。
	// 由 SetInstanceLogSourceOverrides 注入。
	logSourceOverrides InstanceLogSourceOverrides
	// root 是本节点数据根，用于把 CP 下发的相对工作目录解析为绝对路径。
	root              *dataroot.Root
	managedByJmctl    bool
	pluginConfigLocks [32]sync.Mutex
	// botMgr 管理本节点 Bot（Worker spawn Go mcbot 子进程，经本机 gRPC Unix socket 通信）。
	// 为 nil 表示本节点未启用 Bot 能力，相关 RPC 返回明确错误。由 SetBotManager 注入。
	//
	// 用接口而非 *bot.Manager：单进程部署注入 *Manager，多分片部署注入 *ShardedManager
	//分片部署形态差异由 Bot 管理器实现吸收，grpc 层无需感知差异。
	botMgr botManager
	// botFleet 允许 Fleet RPC 复用 Manager，并为协议测试注入最小替身。
	botFleet   botFleetManager
	botStartMu sync.Mutex
	botBatchMu sync.Mutex
	// managedRuntimeMu 保护 Worker/Bot Worker CPU 时间差的上一次采样基线。
	managedRuntimeMu  sync.Mutex
	managedRuntimeCPU map[int]managedRuntimeCPUBaseline
	botBatchResults   map[string]*botBatchCacheEntry
	// botOwnershipMu 同时保护 Fleet ownership 账本并串行化 Fleet Apply 与 legacy mutation，
	// 防止 legacy RPC 在 accepted 回执与 ownership 落账之间越过。
	botOwnershipMu sync.Mutex
	botOwnership   map[string]botFleetOwnership
	// botEventMu 保护 Bot 事件订阅；Fleet 订阅额外登记，以便 worker 退出时只关闭新流。
	botEventMu        sync.Mutex
	botEventSubs      []chan *bot.BotWorkerEvent
	botFleetEventSubs map[chan *bot.BotWorkerEvent]*botFleetEventSubscriber
	botEventCancel    func()
	// action journal 仅在当前 Worker 进程内保留，不落盘；由 botEventMu 保护。
	botActionJournal           map[string]botActionJournalEntry
	botActionJournalSequence   uint64
	botActionJournalGeneration int64

	// eventMu 保护 eventSubs，StreamInstanceEvents 订阅/取消订阅时加锁。
	eventMu   sync.Mutex
	eventSubs []chan instanceEvent

	// emitRecovered 记录 EmitOutput 兜底 recover 次数（P0 兜底 ✓）：**记日志 + 标降级，不静默** ✓。
	emitRecovered int64

	// 插件桥（ServerProbe 反向 WS）。
	// bridge 提供「实例 UUID→探针会话」表与下发能力；为 nil 表示本节点未启用插件桥。由 SetPluginBridge 注入。
	bridge           *ws.PluginBridgeServer
	proxyProbeWrites sync.Map // 每个正在变更身份的实例只允许一个写入者。
	// 同一连接的监控请求共享一次只读回退，避免慢探针阻塞写出时产生无界积压。
	observedRegionReads sync.Map // ws.ProbeCommandSession → *observedRegionRead

	// terminalWSAddr 本机终端 WS 服务回环地址（M2）：
	// TerminalSession 据此回环拨自身 WS 终端服务桥接会话。由 SetTerminalWSAddr 注入。
	terminalWSAddr string

	// decompiler 解析/缓存 CFR 反编译器 jar。
	// 为 nil 表示本节点未启用反编译能力，DecompileClass 返回降级错误。由 SetDecompiler 注入。
	decompiler *decompiler.Provider
	// pluginEventMu 保护 pluginEventSubs，StreamPluginEvents 订阅/取消订阅时加锁。
	// 插件事件与实例事件刻意分两套订阅者总线：二者消费方、过滤维度、生命周期均不同。
	pluginEventMu   sync.Mutex
	pluginEventSubs []*pluginEventSubscription

	// restartFn 是自更新替换二进制后执行的重启动作；nil 时用默认 selfupdate.Restart。
	// 由 SetRestartFunc 注入（测试用，避免真重启）。
	restartFn func()
	// execPath 覆盖自更新待替换的可执行文件路径；空时用 os.Executable()。
	// 由 SetExecutablePath 注入（测试用，避免替换真二进制）。
	execPath string
	// httpClient 出站 client（经进程级代理）：Worker 升级二进制下载经此 client。
	// 由 SetHTTPClient 注入；为 nil 时回退 http.DefaultClient（向后兼容）。
	httpClient *http.Client
	// httpProvider 运行时出站持有者：非 nil 时每次取当前 client，
	// 使 CP 经心跳下发的代理改动即时生效。优先于 httpClient。
	httpProvider   func() *http.Client
	artifactPolicy httpclient.ArtifactPolicy
	// 全文搜索索引。每实例一份 *search.Index，懒创建。
	// 索引落数据根 var/index/<instance-uuid>/，是 Worker 本地派生资产，不进 CP DB。
	// searchIgnore 为用户配置追加的忽略 glob（worker.yml search.ignore），叠加内置默认集。
	searchMu      sync.Mutex
	searchIndexes map[string]*search.Index
	searchIgnore  []string

	// tasks 运行中长任务内存登记表。
	// InstallJDK 异步执行时经此表更新进度/日志；心跳侧读 Snapshot 随心跳上报给 CP。
	// 非 nil（NewServer 初始化）。
	tasks *taskreg.Registry
	// stopGate 覆盖所有反向隧道连接和跨 RPC 执行的后台任务。
	stopGate managedStopGate

	// cache 节点本地内容寻址制品缓存。仅服务 DownloadCore 的核心 jar：
	// 命中即从缓存秒拷到工作目录（免重下），未命中下载校验后存入。为 nil 表示未启用缓存
	// （DownloadCore 退化为原有「每次都下载」行为，向后兼容）。由 SetArtifactCache 注入。
	cache *artifactcache.Cache
	// coreFlightMu/coreFlights 同核心并发下载单飞：同缓存键（sha256 或组合键）的
	// 并发 DownloadCore 只有领队真正走网络，其余等待领队完成后从缓存秒取，不重复下载也不互相踩。
	coreFlightMu sync.Mutex
	coreFlights  map[string]*coreFlight

	// runtimeScanner 运行时扫描器（节点运行时库）：ScanRuntimes 按常见安装路径发现 JDK 候选。
	runtimeScanner *runtimescan.Scanner
	// importJDKProbe 导入探测中「某目录是否为 JDK」的探测钩子，仅测试注入替身：
	// 真探测（jdk.detectAt 语义）要跑 bin/java，伪目录布局单测不可得。为 nil 时走 jdkMgr.Probe。
	importJDKProbe func(dir string) (*workerpb.ImportJdkCandidate, bool)
}

// NewServer 创建 Worker gRPC 服务器。
// 注册 Manager 状态变更回调，将事件扇出到所有 StreamInstanceEvents 订阅者。
// jdkMgr 可为 nil（未启用 JDK 托管时）。root 用于解析相对工作目录，可为 nil（按绝对路径处理）。
func NewServer(manager *process.Manager, nodeUUID string, collector *metrics.Collector, jdkMgr *jdk.Manager, root *dataroot.Root) *Server {
	s := &Server{
		manager:           manager,
		nodeUUID:          nodeUUID,
		collector:         collector,
		jdkMgr:            jdkMgr,
		root:              root,
		botBatchResults:   make(map[string]*botBatchCacheEntry),
		managedRuntimeCPU: make(map[int]managedRuntimeCPUBaseline),
		botOwnership:      make(map[string]botFleetOwnership),
		searchIndexes:     make(map[string]*search.Index),
		tasks:             taskreg.New(),
	}
	manager.SetStateChangeHandler(func(uuid string, oldState, newState process.InstanceState) {
		s.dispatch(instanceEvent{
			Kind:      "state_change",
			UUID:      uuid,
			OldState:  string(oldState),
			NewState:  string(newState),
			Timestamp: time.Now().Unix(),
		})
	})
	return s
}

// SetProbeSnapshotReader 注入托管模式推送快照读取器。
// 读取器返回 false 时，实时指标继续走既有 HTTP → SLP → Query 回退链。
func (s *Server) SetProbeSnapshotReader(r ProbeSnapshotReader) {
	s.probeSnapshotReader = r
}

// SetManagementProbe 注入 Worker 本机只读托管检查，仅节点诊断按需调用。
func (s *Server) SetManagementProbe(probe func(context.Context) daemon.ManagementStatus) {
	s.managementProbe = probe
}

// SetHTTPClient 注入出站 client（经进程级代理）：Worker 升级二进制下载经此 client。
// 由 main 装配；不调用则回退 http.DefaultClient（向后兼容，测试不受影响）。
func (s *Server) SetHTTPClient(c *http.Client) {
	s.httpClient = c
}

// SetHTTPClientProvider 注入运行时出站持有者：每次下载取当前 client，
// 使 CP 经心跳下发的代理改动即时生效。优先于 SetHTTPClient 注入的固定 client。
func (s *Server) SetHTTPClientProvider(p func() *http.Client) {
	s.httpProvider = p
}

// SetArtifactPolicy 在启动时设置外部制品下载范围。每次下载仍使用当前出站配置。
func (s *Server) SetArtifactPolicy(p httpclient.ArtifactPolicy) { s.artifactPolicy = p }

func (s *Server) artifactClient(kind string) *http.Client {
	return s.artifactPolicy.Client(s.outboundClient(), kind)
}

// outboundClient 返回出站 client：优先运行时持有者（取当前），其次固定注入，再回退 DefaultClient。
func (s *Server) outboundClient() *http.Client {
	if s.httpProvider != nil {
		if c := s.httpProvider(); c != nil {
			return c
		}
	}
	if s.httpClient != nil {
		return s.httpClient
	}
	return http.DefaultClient
}

// SetArtifactCache 注入节点本地制品缓存：DownloadCore 据此命中复用核心 jar。
// 由 main 装配；不调用则 DownloadCore 退化为原有「每次都下载」行为（向后兼容，测试不受影响）。
func (s *Server) SetArtifactCache(c *artifactcache.Cache) {
	s.cache = c
}

// dispatchHook 是**测试专用**钩子：在"取快照之后、发送之前"被调用（默认 nil ⇒ 生产零开销 ✓），
// 用于确定性复现"快照与取消订阅并发"这一竞争（CI 长期防回归 ✓）。
var dispatchHook func()

// dispatch 把一条内部事件非阻塞地扇出给所有 StreamInstanceEvents 订阅者。
// 订阅者消费太慢则丢弃，绝不阻塞产生方（状态回调或进程输出回调）。
func (s *Server) dispatch(evt instanceEvent) {
	s.eventMu.Lock()
	subs := make([]chan instanceEvent, len(s.eventSubs))
	copy(subs, s.eventSubs)
	s.eventMu.Unlock()
	if dispatchHook != nil {
		dispatchHook() // 测试专用（nil 时零开销 ✓）：快照与发送之间的确定性注入点 ✓
	}
	for _, ch := range subs {
		select {
		case ch <- evt:
		default:
		}
	}
}

// EmitOutput 把实例进程输出（stdout/stderr）作为事件扇出到 StreamInstanceEvents 订阅者，
// 供 CP 侧采集落库。stream 为原始流名（stdout/stderr）。
// 与 WS 终端广播相互独立：终端面向交互、本路径面向持久化，二者从同一份输出分流。
func (s *Server) EmitOutput(instanceUUID, stream, data string) {
	if data == "" {
		return
	}
	// 兜底（P0 ✓）：扇出绝不因单个订阅者生命周期问题让 **整个 Worker 退出** ✗；
	// 记日志 + 标降级（计数 ✓），**不静默吞错** ✓。
	defer func() {
		if r := recover(); r != nil {
			s.eventMu.Lock()
			s.emitRecovered++
			n := s.emitRecovered
			s.eventMu.Unlock()
			slog.Error("实例输出扇出兜底恢复（扇出失败已降级，不致命）", "instanceId", instanceUUID,
				"stream", stream, "recovered", n, "panic", r)
		}
	}()
	s.dispatch(instanceEvent{
		Kind:      stream,
		UUID:      instanceUUID,
		Data:      data,
		Timestamp: time.Now().Unix(),
	})
}

// CreateInstance 创建实例。
// CP 下发的 WorkDir 按数据根相对存储（系统分配的 var/servers/<slug>-<shortid>），
// 此处解析为本节点绝对路径并确保目录存在。
//
// 它是「登记不能被长周期锁拖死」这个事故面的**唯一可观测点**：
// 呼叫方（CP）关心的就是「从我发出到拿回响应花了多久」。
// 所以在入口处埋段计时，并把结果写进一条结构化日志。
//
// 为什么不在内部各处埋点：事故面在呼叫方的体感，不在内部分支。
// 内部再加十几个点只会把真正的端到端数字弄淡。
func (s *Server) CreateInstance(ctx context.Context, req *workerpb.CreateInstanceRequest) (*workerpb.CreateInstanceResponse, error) {
	started := time.Now()
	created, err := s.registerInstanceFromProto(req)
	elapsed := time.Since(started)

	// 超阈时用 Warn，正常用 Debug：这条日志每次建实例都会打，
	// 但只有慢的那些值得在默认日志等级下看见。
	//
	// 阈值 100ms 的由来：生产复验里登记 1.246ms 返回，
	// 整轮采集墙钟 11.95s 时也不受影响。100ms 是「已经慢了但还没到事故」的量级，
	// 用它做告警线可以把「开始不对」和「真出事」分开。
	const slowRegisterThreshold = 100 * time.Millisecond
	logFn := slog.Debug
	if elapsed >= slowRegisterThreshold {
		logFn = slog.Warn
	}
	logFn("实例登记完成（端到端耗时）",
		"instanceUUID", req.InstanceUuid,
		"created", created,
		"elapsedMs", float64(elapsed.Microseconds())/1000.0,
		"success", err == nil,
	)

	if err != nil {
		return &workerpb.CreateInstanceResponse{Success: false, Error: err.Error()}, nil
	}
	return &workerpb.CreateInstanceResponse{Success: true}, nil
}

// registerInstanceFromProto 把 CP 下发的实例规格填入进程管理器（不启动进程）。
// 解析相对 WorkDir 为本节点绝对路径并建目录，调 manager.Create 注册为 STOPPED，
// docker 实例补记镜像/端口/限额（启动时随 spec 定型）。
// 返回 created：true=本次新登记，false=实例已存在（已刷新随启动定型的超时与 docker 配置）。
// CreateInstance（CP 建实例/启动前幂等重注册）与 ResyncInstances（重连重推）共用此逻辑。
func (s *Server) registerInstanceFromProto(req *workerpb.CreateInstanceRequest) (created bool, err error) {
	done, err := s.manager.BeginRegistration(req.InstanceUuid)
	if err != nil {
		return false, err
	}
	defer done()
	workDir := req.WorkDir
	if s.root != nil && workDir != "" {
		workDir = s.root.Abs(workDir)
		if mkErr := os.MkdirAll(workDir, 0o755); mkErr != nil {
			return false, fmt.Errorf("创建工作目录失败: %v", mkErr)
		}
	}
	if err := s.registerInstanceLogs(req, workDir); err != nil {
		return false, fmt.Errorf("登记实例日志采集失败: %w", err)
	}
	cerr := s.manager.Create(
		req.InstanceUuid,
		req.Name,
		req.StartCommand,
		req.StopCommand,
		workDir,
		req.EnvVars,
		req.AutoRestart,
		process.ProcessType(req.ProcessType),
		req.JdkPath,
		req.JdkBinPath,
		int(req.ProbePort),
		int(req.GracefulStopTimeoutSeconds),
	)
	if cerr != nil {
		// 实例已存在（CP 在每次启动前幂等重注册，或重连重推命中已恢复的 RUNNING 实例）：
		// 刷新随启动定型的优雅停止超时与 docker 配置，使设置/镜像/端口变更对下一次启动生效
		// 该错误对幂等路径是良性的（按已注册处理）。
		if errors.Is(cerr, process.ErrInstanceExists) {
			s.manager.SetGracefulStopTimeout(req.InstanceUuid, int(req.GracefulStopTimeoutSeconds))
			// 补口：同步刷新探针端口。导入/历史实例起初 probe_port=0，CP 在部署探针前
			// 补分配端口并重注册本 RPC——不及时刷新的话，心跳采集器仍按旧值 0 过滤，
			// 形成「探针桥已连接但监控永无数据」的静默断链（下一拍心跳即采集，无需重启）。
			s.manager.SetProbePort(req.InstanceUuid, int(req.ProbePort))
			// 直探端口：同步刷新 server_port / query_port，使端口迁移/导入后直探打对新端口。
			s.manager.SetServerPort(req.InstanceUuid, int(req.ServerPort))
			s.manager.SetQueryPort(req.InstanceUuid, int(req.QueryPort))
			// 刷新启动配置（启动命令 / 绑定 JDK / 环境变量），使配置编辑（重绑 JDK 等）对下次启动生效——
			// 否则 worker 保留旧 spec，重绑的 JDK 不被采用、preflight 仍报「未绑定 JDK」。
			s.manager.SetLaunchConfig(req.InstanceUuid, req.StartCommand, req.JdkPath, req.JdkBinPath, req.EnvVars, req.AutoRestart, req.StopCommand)
			s.manager.SetConsoleEncoding(req.InstanceUuid, req.ConsoleEncoding, req.Type, req.ProcessType, req.StartCommand)
			if req.ProcessType == string(process.ProcessTypeDocker) {
				s.manager.SetDockerConfig(req.InstanceUuid, req.Image, portMappingsFromProto(req.PortMappings), req.CpuLimit, req.MemLimitMb, req.DiskLimitMb)
			}
			return false, nil
		}
		return false, cerr
	}
	// docker 模式：把镜像、端口映射与资源限额存到实例记账，启动时随 spec 定型。
	if req.ProcessType == string(process.ProcessTypeDocker) {
		s.manager.SetDockerConfig(req.InstanceUuid, req.Image, portMappingsFromProto(req.PortMappings), req.CpuLimit, req.MemLimitMb, req.DiskLimitMb)
	}
	// 直探端口：新登记实例同步记下 server_port / query_port（心跳据此直探）。
	s.manager.SetServerPort(req.InstanceUuid, int(req.ServerPort))
	s.manager.SetQueryPort(req.InstanceUuid, int(req.QueryPort))
	s.manager.SetConsoleEncoding(req.InstanceUuid, req.ConsoleEncoding, req.Type, req.ProcessType, req.StartCommand)
	return true, nil
}

// ResyncInstances Worker 重连/重注册后接收 CP 重推的整节点实例规格，填充内存注册表。
// 「只补不覆盖」运行态与目录：已在表者复用幂等注册补完整启动规格（当前控制通道不中断），
// 不在表者按 STOPPED 登记且不启动进程——只让停机实例可被文件/配置/归档 op 定位工作目录，
// 绝不擅自拉起。修 bug #2（重启后停机实例 op 报「实例不存在」）。
func (s *Server) ResyncInstances(ctx context.Context, req *workerpb.ResyncInstancesRequest) (*workerpb.ResyncInstancesResponse, error) {
	var registered, skipped int32
	for _, spec := range req.Instances {
		if spec == nil || spec.InstanceUuid == "" {
			continue
		}
		// 已在内存表 → 不覆盖启动/运行态（不覆盖 RUNNING 恢复实例；重复重推幂等），
		// 但以 CP 为准刷新探针端口与 MC 直探端口：Worker 重启经
		// RecoverDaemonInstances 从 PID 文件恢复的 RUNNING 实例不携带这些端口，重连重推时补齐。
		// CP 已按适用性收敛 probe_port（代理/Beacon/通用二进制为 0）；心跳采集按 ProbePort>0 过滤，
		// 补直探端口使直探对恢复实例也打对端口（不触碰运行态、不重启进程）。
		if _, exists := s.manager.GetInstance(spec.InstanceUuid); exists {
			// 复用幂等注册的完整规格同步；保留运行态与工作目录，仅使下一代策略可重建。
			if _, err := s.registerInstanceFromProto(spec); err != nil {
				return nil, status.Errorf(codes.FailedPrecondition, "同步实例规格失败: %v", err)
			}
			skipped++
			continue
		}
		created, err := s.registerInstanceFromProto(spec)
		if err != nil {
			slog.Warn("重连同步实例失败，跳过", "instanceId", spec.InstanceUuid, "error", err)
			continue
		}
		if created {
			registered++
		} else {
			// registerInstanceFromProto 在「已存在」时返回 created=false（GetInstance 与 Create 之间
			// 的竞态窗口；正常路径上文已跳过），按跳过计。
			skipped++
		}
	}
	if registered > 0 || skipped > 0 {
		slog.Info("已接收 CP 重连重推的实例规格", "registered", registered, "skipped", skipped, "total", len(req.Instances))
	}
	// 就地收养的恢复**必须在这里补一次**。
	//
	// Startup 阶段的恢复（PhaseProcessRecover）跑在**实例注册之前**：那时内存表还是空的，
	// 逐条检查"实例是否存在"会全部跳过，记录被原封不动留着。而实例要等 CP 重推
	// （即本 RPC）才注册进来。不在这里重试的话，重启后全量变回 STOPPED——
	// 真机上就是这个症状：记录文件还在、进程还在，面板却是停止。
	//
	// 恢复幂等：已恢复的不会被重复认领；已清理的记录不会再生。
	if adopted, cleaned := s.manager.RestoreAdoptedRuntimes(); adopted > 0 || cleaned > 0 {
		slog.Info("重推后补做就地收养恢复", "restored", adopted, "cleaned", cleaned)
	}
	return &workerpb.ResyncInstancesResponse{Registered: registered, Skipped: skipped}, nil
}

// StartInstance 启动实例。
//
// 人工启动成功才解除熔断。自动重启回调与配置编辑都不经过人工确认。
func (s *Server) StartInstance(ctx context.Context, req *workerpb.InstanceActionRequest) (*workerpb.InstanceActionResponse, error) {
	// N-3：先应用请求携带的生效限额，再启动。运行期配额登记的「待收紧限额」因此
	// 不再依赖「启动前的幂等重注册一定成功」——重注册失败时限额仍随本请求送达。
	s.applyActionLimits(req)
	if err := s.manager.ManualStartContext(ctx, req.InstanceUuid); err != nil {
		return lifecycleActionFailure(ctx, err)
	}
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

// applyActionLimits 把启动/重启请求携带的生效限额落到实例记账（N-3）。
//
// 语义边界：只在请求显式声明 with_limits 时才覆盖——0 是**有效值**（不限制），
// 不能用「非 0 才应用」的写法，否则收紧后想解除（改回 0）就永远生效不了。
// 未声明时保持既有 spec，兼容旧版 CP。
func (s *Server) applyActionLimits(req *workerpb.InstanceActionRequest) {
	if req == nil || !req.WithLimits {
		return
	}
	s.manager.SetResourceLimits(req.InstanceUuid, req.CpuLimit, req.MemLimitMb)
}

// PreflightStartInstance 启动前同步预检：返回逐项检查聚合结果。success=全部通过，
// message=拼接失败原因（供 CP 同步拦截配置错误、写 statusReason）。实例未注册按预检失败处理。
func (s *Server) PreflightStartInstance(ctx context.Context, req *workerpb.InstanceActionRequest) (*workerpb.InstanceActionResponse, error) {
	checks, err := s.manager.PreflightStartContext(ctx, req.InstanceUuid)
	if err != nil {
		slog.Warn("启动预检无法执行", "instanceId", req.InstanceUuid, "error", err)
		return &workerpb.InstanceActionResponse{Success: false, Error: "启动预检无法执行: " + err.Error()}, nil
	}
	var failed []string
	for _, c := range checks {
		if !c.OK && c.Message != "" {
			failed = append(failed, c.Message)
		}
	}
	if len(failed) == 0 {
		return &workerpb.InstanceActionResponse{Success: true}, nil
	}
	return &workerpb.InstanceActionResponse{Success: false, Error: strings.Join(failed, "；")}, nil
}

// AdoptForeignRuntime 接管实例工作目录下的外来活进程：委托进程管理器先优雅停止该进程树
// （Paper 走 shutdown hook 保存世界），再以受管方式启动实例，使平台记账与磁盘事实对齐。
// 失败时返回 Success=false + Error，由 CP 回写 statusReason；错误范式与 StopInstance 一致
// （鉴权由 gRPC 拦截器统一完成，不在本方法内重复）。
func (s *Server) AdoptForeignRuntime(ctx context.Context, req *workerpb.InstanceActionRequest) (*workerpb.InstanceActionResponse, error) {
	stoppedPID, err := s.manager.AdoptForeignRuntime(req.InstanceUuid)
	if err != nil {
		return &workerpb.InstanceActionResponse{Success: false, Error: err.Error()}, nil
	}
	if stoppedPID > 0 {
		slog.Info("已接管实例目录下的外来运行时并重新纳入受管", "instanceId", req.InstanceUuid, "stoppedPid", stoppedPID)
	}
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

// AdoptInPlaceRuntime 收养就地导入实例的外部运行进程：**不改进程、不重启**。
//
// 与 AdoptForeignRuntime（先停后启）的分工见 process.AdoptInPlaceRuntime 的注释：
// 就地导入的服往往由 tmux/systemd 在平台外跑着，业务不能断，
// 此时只能“承认它、看着它”，而不是吹掉重启（那样会因端口冲突反复崩溃）。
//
// 目录下无活进程时返回 success=false——调用方（CP 导入流程）据此判定为
// “导入成 STOPPED”的正常结果，而不是错误。
func (s *Server) AdoptInPlaceRuntime(ctx context.Context, req *workerpb.InstanceActionRequest) (*workerpb.InstanceActionResponse, error) {
	pid, err := s.manager.AdoptInPlaceRuntime(req.InstanceUuid)
	if err != nil {
		return &workerpb.InstanceActionResponse{Success: false, Error: err.Error()}, nil
	}
	if pid > 0 {
		slog.Info("已收养就地导入实例的外部运行进程（未重启）", "instanceId", req.InstanceUuid, "pid", pid)
	}
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

// StopInstance 停止实例。
func (s *Server) StopInstance(ctx context.Context, req *workerpb.InstanceActionRequest) (*workerpb.InstanceActionResponse, error) {
	if err := s.manager.StopContext(ctx, req.InstanceUuid); err != nil {
		return lifecycleActionFailure(ctx, err)
	}
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

// RestartInstance 重启实例。
func (s *Server) RestartInstance(ctx context.Context, req *workerpb.InstanceActionRequest) (*workerpb.InstanceActionResponse, error) {
	// N-3：重启同样应用请求携带的生效限额（CP 的重启路径也带限额）。
	s.applyActionLimits(req)
	if err := s.manager.RestartContext(ctx, req.InstanceUuid); err != nil {
		return lifecycleActionFailure(ctx, err)
	}
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

// KillInstance 强制终止实例。
func (s *Server) KillInstance(ctx context.Context, req *workerpb.InstanceActionRequest) (*workerpb.InstanceActionResponse, error) {
	if err := s.manager.KillContext(ctx, req.InstanceUuid); err != nil {
		return lifecycleActionFailure(ctx, err)
	}
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

// lifecycleActionFailure 保留取消的传输语义，CP 不得据此判断服务器崩溃。
func lifecycleActionFailure(ctx context.Context, err error) (*workerpb.InstanceActionResponse, error) {
	if ctx.Err() != nil {
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	return &workerpb.InstanceActionResponse{Success: false, Error: err.Error()}, nil
}

// SendCommand 向实例发送命令。
func (s *Server) SendCommand(ctx context.Context, req *workerpb.SendCommandRequest) (*workerpb.SendCommandResponse, error) {
	if err := s.manager.SendCommand(req.InstanceUuid, req.Command); err != nil {
		return &workerpb.SendCommandResponse{Success: false, Error: err.Error()}, nil
	}
	return &workerpb.SendCommandResponse{Success: true}, nil
}

func instanceNotFound(uuid string) error {
	return status.Errorf(codes.NotFound, "实例 %s 不存在", uuid)
}

// GetInstanceStatus 获取实例状态。
func (s *Server) GetInstanceStatus(ctx context.Context, req *workerpb.InstanceActionRequest) (*workerpb.GetInstanceStatusResponse, error) {
	state, obs, err := s.manager.InspectLifecycle(req.InstanceUuid)
	if err != nil {
		if errors.Is(err, process.ErrInstanceNotFound) {
			return nil, instanceNotFound(req.InstanceUuid)
		}
		// 复核期间实例被替换，需要重新获取当前一代的状态。
		return nil, status.Errorf(codes.Aborted, "获取实例状态失败: %v", err)
	}
	return &workerpb.GetInstanceStatusResponse{
		InstanceUuid: req.InstanceUuid,
		State:        string(state),
		Lifecycle:    obs,
	}, nil
}

// ListInstances 列出所有实例。
func (s *Server) ListInstances(ctx context.Context, req *workerpb.ListInstancesRequest) (*workerpb.ListInstancesResponse, error) {
	instances := s.manager.ListInstances()
	result := make([]*workerpb.InstanceInfo, 0, len(instances))
	for _, inst := range instances {
		state, err := s.manager.GetState(inst)
		if err != nil {
			continue
		}
		result = append(result, &workerpb.InstanceInfo{
			InstanceUuid: inst,
			State:        string(state),
		})
	}
	return &workerpb.ListInstancesResponse{Instances: result}, nil
}

// GetNodeMetrics 获取节点指标。
func (s *Server) GetNodeMetrics(ctx context.Context, req *workerpb.GetNodeMetricsRequest) (*workerpb.GetNodeMetricsResponse, error) {
	if s.collector == nil {
		return &workerpb.GetNodeMetricsResponse{}, nil
	}

	m := s.collector.Collect()
	return &workerpb.GetNodeMetricsResponse{
		CpuUsage:      m.CPUUsage,
		Iowait:        m.IOWait, // IO 等待占比，与 cpu_usage 同量纲（0..1）
		MemoryUsage:   m.MemoryUsage,
		DiskUsage:     m.DiskUsage,
		MemoryUsedMb:  m.MemoryUsedMB,
		MemoryTotalMb: m.MemoryTotalMB,
		DiskUsedMb:    m.DiskUsedMB,
		DiskTotalMb:   m.DiskTotalMB,
	}, nil
}

// gopsutil 的 100% 表示占满一个逻辑核。与 JVM 进程指标统一为占整机容量的比例。
func processLoadFromCorePercent(cpu float64, cores int) *float64 {
	if cores > 0 && cpu >= 0 && cpu <= 100*float64(cores) {
		return new(cpu / (100 * float64(cores)))
	}
	return nil
}

// GetInstanceMetrics 获取实例指标（采集优先级链 `探针 → SLP → Query → 不可用`447）。
// 与心跳链路共用 metrics.CollectInstanceTelemetry：抓 ServerProbe /metrics（富指标：
// TPS/MSPT/堆/线程/世界）；探针缺失时用 SLP/Query 直探回填 MOTD/版本/在线人数/最大人数/
// 玩家名单/插件/地图。不再以 TPS/在线人数 = -1 占位：改为显式可用性位（probe_available /
// players_available / *_available），三档皆无即「不可用」。
// OS 进程内存/CPU/运行时长近似仍作为回退（与探针无关）。
func (s *Server) GetInstanceMetrics(ctx context.Context, req *workerpb.GetInstanceMetricsRequest) (*workerpb.GetInstanceMetricsResponse, error) {
	resp := &workerpb.GetInstanceMetricsResponse{}

	// 获取实例状态，确认实例存在
	state, err := s.manager.GetState(req.InstanceUuid)
	if err != nil {
		return nil, instanceNotFound(req.InstanceUuid)
	}

	// 仅运行中的实例有指标
	if state != "RUNNING" {
		return resp, nil
	}

	if s.manager.NativeGame(req.InstanceUuid, int(req.ServerPort)) {
		return s.nativeMetrics(ctx, req.InstanceUuid, int(req.ServerPort)), nil
	}
	// 采集优先级链 `探针 → SLP → Query → 不可用`：与心跳链路共用同一编排函数，
	// 确保两条链路的来源与「不可用」语义一致。探针与实例同机，直探 localhost。
	// 直探超时取 CP 经心跳下发的生效值（：超时可配）；此链路是用户手动触发的实时查询，
	// **不做失败退避**，永远给最新结果（退避只用于 30s 时序采样，见 heartbeat）。
	slpTimeout, queryTimeout := metrics.DirectProbeTimeouts()
	collectCfg := metrics.CollectConfig{
		ProbePort:    int(req.ProbePort),
		ServerPort:   int(req.ServerPort),
		QueryPort:    int(req.QueryPort),
		Host:         "localhost",
		SLPTimeout:   slpTimeout,
		QueryTimeout: queryTimeout,
	}
	if s.probeSnapshotReader != nil {
		if snap, ok := s.probeSnapshotReader.Load(req.InstanceUuid); ok {
			collectCfg.ProbeSnapshot = &snap
		}
	}
	tel := metrics.CollectInstanceTelemetry(collectCfg)

	resp.ProcessCpuFraction = tel.ProcessCPUFraction()
	// docker 容器：宿主 PID 在 Docker Desktop/WSL2 下通常不是可见进程，OS 进程内存采不到，
	// 改用 Engine API 的 cgroup 统计取 CPU%/内存（#6）；非 docker 实例回退 OS 进程内存近似 MC JVM 内存。
	if cpu, mem, memLimit, ok := s.manager.GetInstanceDockerStats(ctx, req.InstanceUuid); ok {
		resp.MemoryMb = mem / (1024 * 1024)
		if resp.ProcessCpuFraction == nil && cpu >= 0 && cpu <= 100 {
			resp.ProcessCpuFraction = new(cpu / 100)
		}
		// 容器内存上限作内存条分母（未配置限额时为宿主总内存）。docker 无 JVM 探针，
		// 复用 HeapMaxMb 字段承载「内存上限」语义，仅卡片实时视图消费（不入时序）。
		resp.HeapMaxMb = memLimit / (1024 * 1024)
	} else if pid := s.manager.GetInstancePID(req.InstanceUuid); pid > 0 {
		// 受管根进程在 daemon 模式是 Go wrapper（RSS ~20MB），真实游戏 JVM 隔着中间 sh 层；
		// 必须解析到游戏进程本身再采样，否则概览/卡片显示 wrapper 体格（真机 1.4GB 显 20MB）。
		if proc := resolveGameProc(ctx, int32(pid)); proc != nil {
			if memInfo, err := proc.MemoryInfoWithContext(ctx); err == nil && memInfo != nil {
				resp.MemoryMb = int64(memInfo.RSS / 1024 / 1024)
			}
			// 仅探针缺测时采近期增量。CPUPercentWithContext 是进程终生平均值，不能作为实时负载。
			if resp.ProcessCpuFraction == nil {
				if cpu, err := proc.PercentWithContext(ctx, 200*time.Millisecond); err == nil {
					resp.ProcessCpuFraction = processLoadFromCorePercent(cpu, runtime.NumCPU())
				}
			}
			if createMs, err := proc.CreateTimeWithContext(ctx); err == nil && createMs > 0 {
				resp.UptimeSeconds = float64(time.Now().UnixMilli()-createMs) / 1000
			}
		}
	}

	if resp.ProcessCpuFraction != nil {
		resp.CpuPercent = *resp.ProcessCpuFraction * 100 // 兼容旧面板
	}

	// 探针深度指标（TPS/MSPT/JVM/世界）。
	if tel.ProbeAvailable {
		resp.Tps = float32(tel.TPS)
		resp.MsptMillis = float32(tel.MSPTMillis)
		resp.Threads = tel.Threads
		if tel.HeapUsedBytes > 0 {
			resp.MemoryMb = tel.HeapUsedBytes / (1024 * 1024)
		}
		resp.HeapMaxMb = tel.HeapMaxBytes / (1024 * 1024)
		resp.UptimeSeconds = tel.UptimeSeconds
		for name, w := range tel.Worlds {
			resp.Worlds = append(resp.Worlds, &workerpb.WorldMetric{
				Name:         name,
				LoadedChunks: w.LoadedChunks,
				Entities:     w.Entities,
				TileEntities: w.TileEntities,
			})
		}
		resp.ProbeAvailable = true
	}

	// 基础信息（探针 / SLP / Query）：显式可用性位，缺测即「不可用」，不留 -1/-- 伪值。
	resp.DirectOnlinePlayers = tel.DirectOnlinePlayers
	resp.PlayersAvailable = tel.PlayersOnlineAvailable
	if tel.PlayersOnlineAvailable {
		resp.OnlinePlayers = tel.PlayersOnline
	}
	resp.Motd = tel.Motd
	resp.MotdAvailable = tel.MotdAvailable
	resp.Version = tel.Version
	resp.VersionAvailable = tel.VersionAvailable
	// favicon 端到端已通（SLP → 本响应 → CP MetricsData.favicon → 前端 InstanceMetricsData.favicon），
	// 但前端当前仅声明字段、未渲染，属**预留字段**：服务端图标是一张 base64 PNG（可达 ~50KB），
	// 前端若要展示应在详情页 MOTD 卡片按需渲染，而非默认注入卡片列表（审计项 7）。
	resp.Favicon = tel.Favicon
	resp.MaxPlayers = tel.PlayersMax
	resp.MaxPlayersAvailable = tel.PlayersMaxAvailable
	resp.PlayerNames = tel.PlayerNames
	resp.PlayerNamesAvailable = tel.PlayerNamesAvailable
	resp.PlayerNamesPartial = tel.PlayerNamesPartial
	resp.Plugins = tel.Plugins
	resp.PluginsAvailable = tel.PluginsAvailable
	resp.Map = tel.Map
	resp.MapAvailable = tel.MapAvailable
	resp.SlpAvailable = tel.SLPAvailable
	resp.QueryAvailable = tel.QueryAvailable
	resp.SourceMask = []byte{byte(tel.Sources)}
	if req.IncludeObservedRegions {
		resp.ObservedRegionSnapshot = tel.ObservedRegionSnapshot()
		// 只有旧托管推送缺少区域字段才补查。显式空快照、过期及非 Folia 均以原来源为准。
		if collectCfg.ProbeSnapshot != nil && resp.ObservedRegionSnapshot == nil {
			resp.ObservedRegionSnapshot = s.readObservedRegions(ctx, req.InstanceUuid)
		}
	}
	return resp, nil
}

// resolveGameProc 从受管根进程解析真正的游戏进程（JVM）。daemon 模式根进程是 Go wrapper，
// 真实 java 隔着中间 shell 层（wrapper→sh→java）；direct 模式根进程可能就是 shell。
// 深度优先遍历后代：优先返回名为 java 的最深进程，无 java 命名者回退最深后代，无后代回退根进程。
// 指标与运行时环境都读游戏进程本身，而非托管壳。
//
// 选择规则在 resolveGameProcIn 中实现（纯算法，可用内存树验证）；
// 这里只负责取根句柄并把结果还原为 gopsutil 句柄，系统调用顺序与拆分前一致。
func resolveGameProc(ctx context.Context, pid int32) *psproc.Process {
	root, err := psproc.NewProcessWithContext(ctx, pid)
	if err != nil {
		return nil
	}
	return asProcess(resolveGameProcIn(ctx, &gopsutilNode{proc: root}))
}

// GetInstanceEnv 返回运行中实例 Java 进程的实际环境（环境变量下区）。
// 取进程 PID → gopsutil Environ 读进程环境（Linux 走 /proc/pid/environ）；未运行/平台受限则 available=false + note。
func (s *Server) GetInstanceEnv(ctx context.Context, req *workerpb.GetInstanceEnvRequest) (*workerpb.GetInstanceEnvResponse, error) {
	resp := &workerpb.GetInstanceEnvResponse{}
	state, err := s.manager.GetState(req.InstanceUuid)
	if err != nil {
		return nil, instanceNotFound(req.InstanceUuid)
	}
	if state != "RUNNING" {
		resp.Note = "实例未运行，无运行时环境"
		return resp, nil
	}
	pid := s.manager.GetInstancePID(req.InstanceUuid)
	if pid <= 0 {
		resp.Note = "无法获取实例进程 PID"
		return resp, nil
	}
	// 解析到游戏 JVM 本身：wrapper 的环境缺 composeEnv 注入的 JAVA_HOME/PATH 前缀与自定义变量，
	// 直读根进程会把「运行时实际环境」展示成 wrapper 继承的 systemd 环境（下区语义是 JVM）。
	proc := resolveGameProc(ctx, int32(pid))
	if proc == nil {
		resp.Note = "读取进程失败：进程不存在"
		return resp, nil
	}
	environ, err := proc.EnvironWithContext(ctx)
	if err != nil || len(environ) == 0 {
		resp.Note = "读取进程环境不支持或为空（部分平台如 Windows 受限）"
		return resp, nil
	}
	m := make(map[string]string, len(environ))
	for _, kv := range environ {
		if i := strings.IndexByte(kv, '='); i > 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	resp.Env = m
	resp.Available = true
	return resp, nil
}

// IssueTerminalToken 签发终端 token。
// 有意不在 Worker 侧实现：终端 token 由 Control Plane 签发并代理（见决策），
// 浏览器经 CP 拿到 token 后直连 Worker WS。此处返回明确错误而非走 Unimplemented，
// 便于调用方区分「该能力归属 CP」与「Worker 未实现」。
func (s *Server) IssueTerminalToken(ctx context.Context, req *workerpb.IssueTerminalTokenRequest) (*workerpb.IssueTerminalTokenResponse, error) {
	return nil, status.Error(codes.FailedPrecondition, "终端 token 由 Control Plane 签发，Worker 不实现此 RPC")
}

// ListJDKs 列出 Worker 本地 JDK 注册表。
func (s *Server) ListJDKs(ctx context.Context, req *workerpb.ListJDKsRequest) (*workerpb.ListJDKsResponse, error) {
	if s.jdkMgr == nil {
		return &workerpb.ListJDKsResponse{}, nil
	}
	infos, err := s.jdkMgr.List()
	if err != nil {
		return nil, fmt.Errorf("扫描 JDK 失败: %w", err)
	}
	out := make([]*workerpb.JDKInfo, 0, len(infos))
	for _, i := range infos {
		out = append(out, &workerpb.JDKInfo{
			Vendor:       i.Vendor,
			MajorVersion: int32(i.MajorVersion),
			Version:      i.Version,
			Arch:         i.Arch,
			Path:         i.Path,
			Managed:      i.Managed,
		})
	}
	return &workerpb.ListJDKsResponse{Jdks: out}, nil
}

// InstallJDK 下载并安装指定 JDK。
//
// 当 req.TaskId 非空时走**异步**路径：登记内存任务表为 running、
// 启动后台 goroutine 执行下载解压（经进度回调更新任务表），RPC **立即返回** task_id，
// 不再阻塞最长 20min；进度/日志/终态经心跳上报给 CP，CP 据终态落 NodeJDK + 发站内信。
// 当 req.TaskId 为空时回退**同步**路径（向后兼容旧 CP）。
func (s *Server) InstallJDK(ctx context.Context, req *workerpb.InstallJDKRequest) (*workerpb.InstallJDKResponse, error) {
	if s.jdkMgr == nil {
		return &workerpb.InstallJDKResponse{Success: false, Error: "JDK 管理器未启用"}, nil
	}
	finish, err := s.stopGate.begin("InstallJDK", req)
	if err != nil {
		return nil, err
	}

	// 异步路径：启动即返回 task_id，后台执行。
	if req.TaskId != "" {
		taskID := req.TaskId
		// 可取消 context 登记进任务表：强制停止时由心跳侧 registry.Cancel 真中断下载。
		taskCtx, cancel := context.WithCancel(context.Background())
		s.tasks.Start(taskID, cancel)
		// 复制下发参数，goroutine 不持有 req（避免在 RPC 返回后引用其底层内存）。
		vendor, major, arch := req.Vendor, int(req.MajorVersion), req.Arch
		version := req.Version // 具体版本（可选；非空经 foojay 解析）
		installDir, mirrorBase := req.InstallDir, req.MirrorBase
		go func() {
			defer finish() // 心跳可先确认取消，实际安装协程退出后才允许停机。
			defer cancel() // goroutine 退出即释放 context（正常完成/失败/被取消均释放）
			info, err := s.jdkMgr.InstallWithProgress(taskCtx, vendor, major, version, arch, installDir, mirrorBase,
				func(percent int, line string) {
					s.tasks.SetProgress(taskID, int32(percent))
					if line != "" {
						s.tasks.AppendLog(taskID, line)
					}
				})
			if err != nil {
				s.tasks.AppendLog(taskID, "安装失败: "+err.Error())
				s.tasks.Fail(taskID, err.Error())
				return
			}
			// 成功结果序列化进任务 result，供 CP 终态副作用落 NodeJDK。
			result, err := json.Marshal(jdkResult{
				Vendor:       info.Vendor,
				MajorVersion: info.MajorVersion,
				Version:      info.Version,
				Arch:         info.Arch,
				Path:         info.Path,
				Managed:      info.Managed,
			})
			if err != nil {
				s.tasks.Fail(taskID, "序列化 JDK 安装结果失败: "+err.Error())
				return
			}
			s.tasks.Succeed(taskID, string(result))
		}()
		return &workerpb.InstallJDKResponse{Success: true, TaskId: taskID}, nil
	}

	// 旧控制面的同步调用仍按指定版本解析来源，下载随本次 RPC 取消。
	defer finish()
	info, err := s.jdkMgr.InstallWithProgress(ctx, req.Vendor, int(req.MajorVersion), req.Version, req.Arch, req.InstallDir, req.MirrorBase, nil)
	if err != nil {
		return &workerpb.InstallJDKResponse{Success: false, Error: err.Error()}, nil
	}
	return &workerpb.InstallJDKResponse{
		Success: true,
		Jdk: &workerpb.JDKInfo{
			Vendor:       info.Vendor,
			MajorVersion: int32(info.MajorVersion),
			Version:      info.Version,
			Arch:         info.Arch,
			Path:         info.Path,
			Managed:      info.Managed,
		},
	}, nil
}

// jdkResult 是 jdk_install 任务成功时写入 TaskSnapshot.result 的 JSON 结构。
// CP 收到终态 succeeded 时反序列化它落一条 model.NodeJDK。字段与 workerpb.JDKInfo 一一对应。
type jdkResult struct {
	Vendor       string `json:"vendor"`
	MajorVersion int    `json:"majorVersion"`
	Version      string `json:"version"`
	Arch         string `json:"arch"`
	Path         string `json:"path"`
	Managed      bool   `json:"managed"`
}

// ProbeJDK 探测节点上某路径的 JDK 信息，供登记前自动填厂商/版本/架构（不再手填）。
func (s *Server) ProbeJDK(ctx context.Context, req *workerpb.ProbeJDKRequest) (*workerpb.ProbeJDKResponse, error) {
	if s.jdkMgr == nil {
		return &workerpb.ProbeJDKResponse{Valid: false, Error: "JDK 管理器未启用"}, nil
	}
	info, err := s.jdkMgr.Probe(req.Path)
	if err != nil {
		return &workerpb.ProbeJDKResponse{Valid: false, Error: err.Error()}, nil
	}
	return &workerpb.ProbeJDKResponse{
		Valid:        true,
		Vendor:       info.Vendor,
		MajorVersion: int32(info.MajorVersion),
		Version:      info.Version,
		Arch:         info.Arch,
		JavaHome:     info.Path,
	}, nil
}

// TaskSnapshots 返回运行中任务的心跳快照。心跳侧据此随心跳上报给 CP。
func (s *Server) TaskSnapshots() []*workerpb.TaskSnapshot {
	return s.tasks.Snapshot()
}

// DropTask 从内存任务表移除任务（终态被心跳上报后调用，避免重复上报）。
func (s *Server) DropTask(taskID string) {
	s.tasks.Drop(taskID)
}

// CancelTask 强制停止运行中任务：真中断 Worker 操作（取消其下载 context）并置 canceled 终态，
// 由心跳侧收到 CP 下发的 cancel_task_ids 时调用。幂等（不存在/已终态返回 false）。
func (s *Server) CancelTask(taskID string) bool {
	return s.tasks.Cancel(taskID)
}

// RemoveJDK 删除托管 JDK。
func (s *Server) RemoveJDK(ctx context.Context, req *workerpb.RemoveJDKRequest) (*workerpb.RemoveJDKResponse, error) {
	if s.jdkMgr == nil {
		return &workerpb.RemoveJDKResponse{Success: false, Error: "JDK 管理器未启用"}, nil
	}
	if err := s.jdkMgr.Remove(req.Path); err != nil {
		return &workerpb.RemoveJDKResponse{Success: false, Error: err.Error()}, nil
	}
	return &workerpb.RemoveJDKResponse{Success: true}, nil
}

// StreamInstanceEvents 订阅实例状态变更事件流。
// CP 调用此 RPC 后，Worker 持续推送实例状态转换事件（STOPPED→STARTING→RUNNING 等）。
// instance_uuid 为空时表示订阅所有实例。流关闭时自动取消订阅。
func (s *Server) StreamInstanceEvents(req *workerpb.StreamInstanceEventsRequest, stream workerpb.WorkerService_StreamInstanceEventsServer) error {
	ch := make(chan instanceEvent, 64)
	s.eventMu.Lock()
	s.eventSubs = append(s.eventSubs, ch)
	s.eventMu.Unlock()

	defer func() {
		s.eventMu.Lock()
		for i, sub := range s.eventSubs {
			if sub == ch {
				s.eventSubs = append(s.eventSubs[:i], s.eventSubs[i+1:]...)
				break
			}
		}
		s.eventMu.Unlock()
		// **不 close(ch)**（P0 修复 ✓）：dispatch 是非阻塞丢弃语义（见 dispatch 注释 ✓）⇒ 无"唤醒读者"需求 ✗
		// ⇒ 无人有资格 close（"谁停生产者谁才 close"在此处 = 无人 ✓）；通道交 GC；读者由下方
		// `case <-stream.Context().Done():` 退出 ✓（丢弃事件不会卡死读者 ✓）。
	}()

	slog.Info("StreamInstanceEvents 订阅开始", "filter", req.InstanceUuid)

	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case evt, ok := <-ch:
			if !ok {
				return nil
			}
			// 按 instance_uuid 过滤
			if req.InstanceUuid != "" && evt.UUID != req.InstanceUuid {
				continue
			}
			pbEvt := &workerpb.InstanceEvent{
				InstanceUuid: evt.UUID,
				Type:         evt.Kind,
				Timestamp:    evt.Timestamp,
			}
			if evt.Kind == "state_change" {
				pbEvt.Data = fmt.Sprintf("%s→%s", evt.OldState, evt.NewState)
			} else {
				// stdout/stderr：原样下发日志正文
				pbEvt.Data = evt.Data
			}
			if err := stream.Send(pbEvt); err != nil {
				return err
			}
		}
	}
}

// === Bot 操作 ===
//
// Worker 侧 Bot 由 bot.Manager spawn 的 Go mcbot 子进程经本机 gRPC Unix socket 管理，
// 每个分片进程承载本片 Bot。
// botMgr 为 nil 表示本节点未启用 Bot 能力，相关 RPC 返回明确错误而非 panic。
// Bot 状态（connecting/connected/disconnected）由 CP 经 ListBots 拉取回填（懒拉取，见 BotService.refreshStatus）。

// botManager 是 grpc 层对 Bot 管理器的最小依赖面。
//
// 由 *bot.Manager（单进程）与 *bot.ShardedManager（多分片）共同实现。
// 窄接口让上层对分片进程数量保持无知；Fleet RPC 另见 botFleetManager。
type botManager interface {
	botFleetManager
	Start(ctx context.Context) error
	WaitReady(ctx context.Context) error
	IsRunning() bool
	RuntimeSnapshot() bot.RuntimeSnapshot
	GetBot(botID string) (*bot.BotState, bool)
	GetBots() map[string]*bot.BotState
	CreateBots(configs []bot.BotConfig) error
	StopBots(botIDs []string) error
	SetBehavior(botID, behavior, target string) error
	SendBotCommand(botID, command string) error
	RunScript(scriptID string, steps []bot.ScriptStep, botIDs []string) error
	// SubscribeEvents 订阅 mcbot 事件流（含 action journal 窗口）。
	SubscribeEvents(buffer int) (<-chan *bot.BotWorkerEvent, func())
}

// SetBotManager 注入 Bot 管理器，由 Worker 主进程在启动时设置。
func (s *Server) SetBotManager(m botManager) {
	s.botEventMu.Lock()
	if s.botEventCancel != nil {
		s.botEventCancel()
		s.botEventCancel = nil
	}
	s.botMgr = m
	s.botFleet = m
	s.clearBotActionJournalLocked()
	s.botEventMu.Unlock()
	s.clearBotBatchCache()
	s.clearBotOwnership(nil)

	if m == nil {
		return
	}
	// Manager→gRPC 入口缓冲对齐 action journal 窗口，避免旧 4096 队列先于 journal 丢失关键状态。
	events, cancel := m.SubscribeEvents(botActionJournalLimit)
	s.botEventMu.Lock()
	s.botEventCancel = cancel
	s.botEventMu.Unlock()

	go func() {
		for event := range events {
			s.dispatchBotEvent(event)
		}
	}()
}

// dispatchBotEvent 把 mcbot 事件非阻塞地扇出给所有 Bot 事件订阅者。
func (s *Server) dispatchBotEvent(event *bot.BotWorkerEvent) {
	if event == nil {
		return
	}
	var capacity bot.BotCapacitySnapshot
	if s.botFleet != nil {
		capacity = s.botFleet.CapacitySnapshot()
	}
	source, ok := botShardEpoch(capacity, event.ShardIndex)
	if !ok {
		return
	}
	currentGeneration := botFleetGeneration(capacity)
	stale := event.WorkerEpochGeneration != 0 && source.Generation != 0 && event.WorkerEpochGeneration != source.Generation
	if event.Evt == "worker-exit" {
		if stale || (event.WorkerEpoch != "" && source.Epoch != "" && event.WorkerEpoch != source.Epoch) {
			// 迟到的退出只终止旧订阅，不清空当前代缓存和所有权。
			s.dispatchBotWorkerExit(event, currentGeneration, true)
			return
		}
		s.clearBotBatchCache()
		s.clearBotOwnership(event)
		s.dispatchBotWorkerExit(event, currentGeneration, false)
		return
	}
	if stale {
		return
	}
	s.botEventMu.Lock()
	s.appendBotActionJournalLocked(event, currentGeneration)
	overflowed := make([]*botFleetEventSubscriber, 0)
	remaining := s.botEventSubs[:0]
	for _, ch := range s.botEventSubs {
		subscriber, fleet := s.botFleetEventSubs[ch]
		if fleet && subscriber.generation != currentGeneration {
			remaining = append(remaining, ch)
			continue
		}
		if fleet && !subscriber.enqueue(event) {
			delete(s.botFleetEventSubs, ch)
			overflowed = append(overflowed, subscriber)
			continue
		}
		if !fleet {
			dispatchBotEventNonBlocking(ch, event)
		}
		remaining = append(remaining, ch)
	}
	s.botEventSubs = remaining
	s.botEventMu.Unlock()
	for _, subscriber := range overflowed {
		subscriber.stop(status.Error(codes.ResourceExhausted, "Bot Fleet 可靠事件队列已满，请重新订阅"))
	}
}

func (s *Server) dispatchBotWorkerExit(event *bot.BotWorkerEvent, generation int64, stale bool) {
	expired := func(subscribed int64) bool {
		return subscribed < generation || (!stale && subscribed == generation)
	}
	s.botEventMu.Lock()
	if expired(s.botActionJournalGeneration) {
		s.clearBotActionJournalLocked()
	}
	fleetSubscribers := make([]*botFleetEventSubscriber, 0, len(s.botFleetEventSubs))
	remaining := s.botEventSubs[:0]
	for _, ch := range s.botEventSubs {
		subscriber, fleet := s.botFleetEventSubs[ch]
		if fleet && expired(subscriber.generation) {
			fleetSubscribers = append(fleetSubscribers, subscriber)
			delete(s.botFleetEventSubs, ch)
			continue
		}
		if !fleet && !stale {
			dispatchBotEventNonBlocking(ch, event)
		}
		remaining = append(remaining, ch)
	}
	s.botEventSubs = remaining
	s.botEventMu.Unlock()
	exitErr := status.Error(codes.Unavailable, "bot-worker 进程已退出，请重新订阅")
	for _, subscriber := range fleetSubscribers {
		subscriber.stop(exitErr)
	}
}

func (s *Server) currentBotWorkerGeneration() int64 {
	if s.botFleet == nil {
		return 0
	}
	return botFleetGeneration(s.botFleet.CapacitySnapshot())
}

func dispatchBotEventNonBlocking(ch chan *bot.BotWorkerEvent, event *bot.BotWorkerEvent) {
	select {
	case ch <- event:
	default:
		// 旧 BotEvent 流允许丢帧，不能反压 Bot 事件流读取循环。
	}
}

// SetSearchIgnore 设置全文搜索的追加忽略规则（worker.yml search.ignore）。
// 叠加在内置默认忽略集之上，由 Worker 主进程在启动时按配置注入。须在首次 SearchFiles 前调用。
func (s *Server) SetSearchIgnore(rules []string) {
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	s.searchIgnore = rules
}

// ensureBotManager 确保 mcbot 子进程已启动（首次创建 Bot 时懒启动）。
// 子进程生命周期跟随 Worker（用 background 上下文），由 botMgr.Stop() 收束。
func (s *Server) ensureBotManager() error {
	s.botStartMu.Lock()
	defer s.botStartMu.Unlock()
	if s.botMgr == nil {
		return fmt.Errorf("本节点未启用 Bot 能力")
	}
	if !s.botMgr.IsRunning() {
		if err := s.botMgr.Start(context.Background()); err != nil {
			return fmt.Errorf("启动 mcbot 失败: %w", err)
		}
	}
	return nil
}

// CreateBot 创建并连接一个 Bot。
func (s *Server) CreateBot(ctx context.Context, req *workerpb.CreateBotRequest) (*workerpb.CreateBotResponse, error) {
	s.botOwnershipMu.Lock()
	defer s.botOwnershipMu.Unlock()
	if s.rejectLegacyFleetMutationLocked(req.BotUuid) {
		return &workerpb.CreateBotResponse{Success: false, Error: legacyFleetMutationError(req.BotUuid)}, nil
	}
	if bungee := strings.TrimSpace(req.BungeeConfig); bungee != "" && bungee != "null" {
		return &workerpb.CreateBotResponse{Error: "原生 Bot 当前仅支持离线直连"}, nil
	}
	if err := s.ensureBotManager(); err != nil {
		// 失败必须留 Worker 侧日志：此前只装进响应，Worker 日志零痕迹，
		// 二进制缺失等现场问题在节点侧无从排查。
		slog.Warn("CreateBot 拒绝：mcbot 未就绪", "botUuid", req.BotUuid, "error", err)
		return &workerpb.CreateBotResponse{Success: false, Error: err.Error()}, nil
	}
	slog.Info("CreateBot", "botUuid", req.BotUuid, "host", req.Host, "port", req.Port, "username", req.Username, "version", req.Version)
	cfg := bot.BotConfig{
		ID:       req.BotUuid,
		Name:     req.Name,
		Host:     req.Host,
		Port:     int(req.Port),
		Username: req.Username,
		Version:  req.Version,
		Auth:     req.Auth,
		Behavior: req.Behavior,
		Target:   req.Target,
	}
	if req.DisablePhysics {
		// 旧版 CreateBot 只有 bool：true 显式关闭物理；false 保持按 behavior 推导的旧口径。
		disabled := true
		cfg.DisablePhysics = &disabled
	}
	if req.BehaviorConfig != "" {
		cfg.BehaviorConfig = json.RawMessage(req.BehaviorConfig)
	}
	if err := s.botMgr.CreateBots([]bot.BotConfig{cfg}); err != nil {
		return &workerpb.CreateBotResponse{Success: false, Error: err.Error()}, nil
	}
	return &workerpb.CreateBotResponse{Success: true, Status: "connecting"}, nil
}

// DeleteBot 停止并删除 Bot。
func (s *Server) DeleteBot(ctx context.Context, req *workerpb.DeleteBotRequest) (*workerpb.DeleteBotResponse, error) {
	s.botOwnershipMu.Lock()
	defer s.botOwnershipMu.Unlock()
	if s.rejectLegacyFleetMutationLocked(req.BotUuid) {
		return &workerpb.DeleteBotResponse{Success: false, Error: legacyFleetMutationError(req.BotUuid)}, nil
	}
	if s.botMgr == nil {
		return &workerpb.DeleteBotResponse{Success: true}, nil
	}
	if err := s.botMgr.StopBots([]string{req.BotUuid}); err != nil {
		return &workerpb.DeleteBotResponse{Success: false, Error: err.Error()}, nil
	}
	return &workerpb.DeleteBotResponse{Success: true}, nil
}

func (s *Server) rejectLegacyFleetMutationLocked(botID string) bool {
	if s.isFleetOwnedBotLocked(botID) {
		return true
	}
	if s.botMgr == nil {
		return false
	}
	state, exists := s.botMgr.GetBot(botID)
	return exists && isFleetManagedBot(state)
}

func isFleetManagedBot(state *bot.BotState) bool {
	return state != nil && (state.SessionID != "" || state.Generation > 0 || state.ConfigHash != "")
}

func legacyFleetMutationError(botID string) string {
	return fmt.Sprintf("Bot %s 由 Fleet 管理，请使用 Fleet RPC 操作", botID)
}

// SetBotBehavior 切换 Bot 行为模式。
func (s *Server) SetBotBehavior(ctx context.Context, req *workerpb.SetBotBehaviorRequest) (*workerpb.SetBotBehaviorResponse, error) {
	s.botOwnershipMu.Lock()
	defer s.botOwnershipMu.Unlock()
	if s.rejectLegacyFleetMutationLocked(req.BotUuid) {
		return &workerpb.SetBotBehaviorResponse{Success: false, Error: legacyFleetMutationError(req.BotUuid)}, nil
	}
	if s.botMgr == nil {
		return &workerpb.SetBotBehaviorResponse{Success: false, Error: "本节点未启用 Bot 能力"}, nil
	}
	if err := s.botMgr.SetBehavior(req.BotUuid, req.Behavior, req.Target); err != nil {
		return &workerpb.SetBotBehaviorResponse{Success: false, Error: err.Error()}, nil
	}
	return &workerpb.SetBotBehaviorResponse{Success: true}, nil
}

// SendBotCommand 向 Bot 发送聊天/命令。
func (s *Server) SendBotCommand(ctx context.Context, req *workerpb.SendBotCommandRequest) (*workerpb.SendBotCommandResponse, error) {
	s.botOwnershipMu.Lock()
	defer s.botOwnershipMu.Unlock()
	if s.rejectLegacyFleetMutationLocked(req.BotUuid) {
		return &workerpb.SendBotCommandResponse{Error: legacyFleetMutationError(req.BotUuid)}, nil
	}
	if s.botMgr == nil {
		return &workerpb.SendBotCommandResponse{Success: false, Error: "本节点未启用 Bot 能力"}, nil
	}
	if err := s.botMgr.SendBotCommand(req.BotUuid, req.Command); err != nil {
		return &workerpb.SendBotCommandResponse{Success: false, Error: err.Error()}, nil
	}
	return &workerpb.SendBotCommandResponse{Success: true}, nil
}

// RunBotScript 仅向显式指定的单体 Bot 派发原生动作。整批先校验归属，
// 避免跨片时只执行目标列表的一部分，或手动操作接管 Fleet 场景。
func (s *Server) RunBotScript(ctx context.Context, req *workerpb.RunBotScriptRequest) (*workerpb.RunBotScriptResponse, error) {
	reject := func(reason string) (*workerpb.RunBotScriptResponse, error) {
		return &workerpb.RunBotScriptResponse{Error: reason}, nil
	}
	if req == nil || strings.TrimSpace(req.ScriptId) == "" || len(req.BotUuids) == 0 {
		return reject("必须提供脚本 ID 和目标 Bot")
	}
	var steps []bot.ScriptStep
	if err := json.Unmarshal([]byte(req.StepsJson), &steps); err != nil || len(steps) == 0 || len(steps) > 1024 {
		return reject("脚本需要 1 到 1024 个有效步骤")
	}
	for i, step := range steps {
		switch step.Action {
		case "chat", "command", "move", "wait", "log":
		default:
			return reject(fmt.Sprintf("第 %d 步动作不受支持", i+1))
		}
	}
	s.botOwnershipMu.Lock()
	defer s.botOwnershipMu.Unlock()
	if s.botMgr == nil {
		return reject("本节点未启用 Bot 能力")
	}
	seen := make(map[string]bool, len(req.BotUuids))
	for _, id := range req.BotUuids {
		if strings.TrimSpace(id) == "" || seen[id] {
			return reject("目标 Bot 不能为空或重复")
		}
		seen[id] = true
		state, ok := s.botMgr.GetBot(id)
		if !ok || state == nil {
			return reject(fmt.Sprintf("目标 Bot %s 不存在", id))
		}
		if s.isFleetOwnedBotLocked(id) || isFleetManagedBot(state) {
			return reject(legacyFleetMutationError(id))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if err := s.botMgr.RunScript(req.ScriptId, steps, req.BotUuids); err != nil {
		return reject(err.Error())
	}
	return &workerpb.RunBotScriptResponse{Success: true}, nil
}

// ListBots 返回本节点 Bot 的实时状态快照（CP 据此回填 DB）。
func (s *Server) ListBots(ctx context.Context, req *workerpb.ListBotsRequest) (*workerpb.ListBotsResponse, error) {
	if s.botMgr == nil {
		return &workerpb.ListBotsResponse{}, nil
	}
	bots := s.botMgr.GetBots()
	out := make([]*workerpb.BotInfo, 0, len(bots))
	for _, b := range bots {
		info := &workerpb.BotInfo{
			BotUuid:  b.ID,
			Name:     b.Name,
			Status:   b.Status,
			Behavior: b.Behavior,
			Health:   float32(b.Health),
			Food:     int32(b.Food),
		}
		if b.Position != nil {
			info.PosX = float32(b.Position.X)
			info.PosY = float32(b.Position.Y)
			info.PosZ = float32(b.Position.Z)
		}
		out = append(out, info)
	}
	return &workerpb.ListBotsResponse{Bots: out}, nil
}

// StreamBotEvents 推送 Bot 实时状态与行为事件。
func (s *Server) StreamBotEvents(req *workerpb.StreamBotEventsRequest, stream workerpb.WorkerService_StreamBotEventsServer) error {
	if s.botMgr == nil {
		return fmt.Errorf("本节点未启用 Bot 能力")
	}

	filter := req.BotUuid
	ch := make(chan *bot.BotWorkerEvent, 128)
	s.addBotEventSubscriber(ch)
	defer s.removeBotEventSubscriber(ch)

	slog.Info("StreamBotEvents 订阅开始", "botUuid", filter)
	if err := s.sendBotStateSnapshot(filter, stream); err != nil {
		return err
	}

	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-ch:
			if !ok {
				return nil
			}
			for _, pbEvt := range botWorkerEventToProto(event, filter) {
				if err := stream.Send(pbEvt); err != nil {
					return err
				}
			}
		}
	}
}

func (s *Server) sendBotStateSnapshot(filter string, stream workerpb.WorkerService_StreamBotEventsServer) error {
	bots := s.botMgr.GetBots()
	for _, b := range bots {
		if filter != "" && b.ID != filter {
			continue
		}
		data, err := json.Marshal(botStateEventData(b))
		if err != nil {
			continue
		}
		if err := stream.Send(&workerpb.BotEvent{
			BotUuid:   b.ID,
			Type:      "state",
			Data:      string(data),
			Timestamp: time.Now().UnixMilli(),
		}); err != nil {
			return err
		}
	}
	return nil
}

func botWorkerEventToProto(event *bot.BotWorkerEvent, filter string) []*workerpb.BotEvent {
	now := time.Now().UnixMilli()
	switch event.Evt {
	case "bot-state":
		events := make([]*workerpb.BotEvent, 0, len(event.Bots))
		for i := range event.Bots {
			bs := event.Bots[i]
			if filter != "" && bs.ID != filter {
				continue
			}
			data, err := json.Marshal(botStateEventData(&bs))
			if err != nil {
				continue
			}
			events = append(events, &workerpb.BotEvent{
				BotUuid:   bs.ID,
				Type:      "state",
				Data:      string(data),
				Timestamp: now,
			})
		}
		return events
	case "bot-event":
		if filter != "" && event.BotID != filter {
			return nil
		}
		data := string(event.Data)
		if data == "" {
			data = "{}"
		}
		return []*workerpb.BotEvent{{
			BotUuid:   event.BotID,
			Type:      event.Type,
			Data:      data,
			Timestamp: now,
		}}
	case "bot-error":
		if filter != "" && event.BotID != filter {
			return nil
		}
		data, err := json.Marshal(map[string]string{"error": event.Error})
		if err != nil {
			slog.Error("序列化 Bot 错误事件失败", "botId", event.BotID, "error", err)
			return nil
		}
		return []*workerpb.BotEvent{{
			BotUuid:   event.BotID,
			Type:      "error",
			Data:      string(data),
			Timestamp: now,
		}}
	case "script-progress":
		if filter != "" && event.BotID != filter {
			return nil
		}
		data, err := json.Marshal(map[string]any{
			"scriptId": event.ScriptID,
			"progress": event.Progress,
			"total":    event.Total,
			"status":   event.Status,
			"step":     event.Step,
		})
		if err != nil {
			slog.Error("序列化 Bot 脚本进度事件失败", "botId", event.BotID, "error", err)
			return nil
		}
		return []*workerpb.BotEvent{{
			BotUuid:   event.BotID,
			Type:      "script-progress",
			Data:      string(data),
			Timestamp: now,
		}}
	default:
		return nil
	}
}

func botStateEventData(state *bot.BotState) map[string]any {
	data := map[string]any{
		"status":   state.Status,
		"name":     state.Name,
		"behavior": state.Behavior,
	}
	if state.Status == "connected" || state.Health != 0 {
		data["health"] = state.Health
	}
	if state.Status == "connected" || state.Food != 0 {
		data["food"] = state.Food
	}
	if state.Position != nil {
		data["position"] = state.Position
	}
	return data
}
