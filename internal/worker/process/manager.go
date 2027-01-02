package process

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wcpe/JianManager/internal/worker/daemon"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// InstanceState 实例运行状态。
type InstanceState string

const (
	StateStopped  InstanceState = "STOPPED"
	StateStarting InstanceState = "STARTING"
	StateRunning  InstanceState = "RUNNING"
	StateStopping InstanceState = "STOPPING"
	StateCrashed  InstanceState = "CRASHED"
)

// Instance 运行中的实例记账信息。
// 策略实现（direct/daemon）持有进程/socket 句柄，这里只保留 Manager 路由与查询所需字段。
type Instance struct {
	UUID         string
	Name         string
	StartCommand string
	// StopCommand 优雅停止命令（按角色派生：MC 后端 stop / 代理 end）；空时回退默认 stop。
	StopCommand  string
	WorkDir      string
	EnvVars      map[string]string
	JDKPath      string
	JDKBinPath   string
	RCONPort     int
	RCONPassword string
	// ProbePort 是实例 ServerProbe /metrics 端口（CP 分配后随 Create 下发）。
	// 心跳采集器据此自采每实例富指标；0=未部署探针，心跳跳过该实例。
	ProbePort int
	// ServerPort 是实例 server-port（MC 游戏端口），用于 SLP 直探；0=未知。
	ServerPort int
	// QueryPort 是实例 query.port（Query/GameSpy4 端口），用于 Query 直探；0=未开启。
	QueryPort int
	// GracefulStopTimeoutSeconds 是优雅停止超时（秒，CP 从平台设置下发）。daemon 启动时
	// 透传到 wrapper 做超时强杀兜底；0=未指定，wrapper 回退 env/默认。值在启动时随 spec 定型。
	GracefulStopTimeoutSeconds int
	// Image 是 docker 模式的容器镜像引用；仅 docker 实例使用。
	Image string
	// PortMappings 是 docker 模式的容器端口↔宿主端口映射；仅 docker 实例使用。
	PortMappings []PortMapping
	// 两项均受 m.mu 保护。pending 覆盖预检和重启停机窗口，active 只在本代存活期间计入。
	pendingMemoryMB, activeMemoryMB int64
	// Docker 的 CPU 与内存配置只用于容器，磁盘上限仅记账。
	CPULimit            float64
	MemLimitMB          int64
	DiskLimitMB         int64
	State               InstanceState
	AutoRestart         bool
	autoRestartDisabled bool // 最近一次控制面配置明确关闭，人工解除熔断不得覆盖。
	CrashCount          int
	// StartedAt 是最近一次跨入 RUNNING 的时刻（启动宽限期的纪元起点）。
	// 零值=未知（PID 恢复等路径），此时巡检不做宽限、保持既有判定。
	StartedAt time.Time
	// operationMu 串行同一实例的生命周期操作，不阻塞其他实例。
	operationMu   lifecycleGate
	confirmedAtMs int64  // 最近一次确证业务进程的时间，不随未知读数推进。
	stopFailure   string // 最近一次尚未完成的停止，供断线重连后继续核对。
	// 只有普通停止明确报告进程组尚未清空时，才允许用同一策略的组状态复核。
	pendingDirectGroup *directStrategy
	// backupOp 记录当前实例是否被世界备份占用；仅在管理器锁下读写。
	backupOp backupOperation
	// launchSpecPending 只凭 PID 收养时为真，CP 补齐前不得先停后启。
	launchSpecPending bool
	// AdoptedPID 是「就地收养」持有的外部进程 PID（0 = 非就地收养）。
	//
	// 就地导入（in_place）的实例可能由运维用 tmux/systemd 在平台外启动。
	// 此时平台**不能**去重启它（端口已被占、业务不能断），只能把现有进程登记下来观测。
	// 本字段就是那条通道的句柄：它存在即表示“平台看着一个不属于它 spawn 的进程”，
	// 因此终端输入与优雅停止不可用，生命周期仍归外部管理器。
	// 见 AdoptInPlaceRuntime / ReleaseInPlaceRuntime。
	AdoptedPID int
	// strategy 是该实例的启动策略，按 ProcessType 选择。
	// nil 表示实例已创建但尚未启动（或已 Close）。
	strategy IProcessCommand
	// strategyStale 表示运行期间收到新启动规格；当前策略继续服务，正常停止后再丢弃重建。
	strategyStale bool
	// strategyResetting 防止 Start 在锁外关闭过期策略期间被另一启动请求并发穿透。
	strategyResetting bool
	// processType 记录构造策略时的方式，用于 StopAll 判断优雅退出路径。
	processType ProcessType
}

// CrashInfo 进程非正常退出的现场信息：退出码 ≠ 0，或 RUNNING/STARTING 态
// 意外退出时由策略捕获，经 Manager 崩溃回调扇出、组装崩溃快照上报 CP。
type CrashInfo struct {
	// ExitCode 进程退出码；无法获知（Wait 出错无退出状态 / 容器 Wait 错误）时为 -1。
	ExitCode int
	// Signal 终止信号名（Unix，如 killed）；Windows / 非信号退出为空。
	Signal string
	// DurationMs 本次运行时长（毫秒）。
	DurationMs int64
	// OOMKilled 来自容器状态或本次实例 cgroup 的内核证据。OOMDetail 仅含计数摘要。
	OOMKilled bool
	OOMDetail string
	// OccurredAt 崩溃发生时刻。
	OccurredAt time.Time
}

// Manager 进程管理器。
// 它通过 IProcessCommand 策略接口支持多种启动方式（direct/daemon/docker），
// 守护进程 Wrapper 模式。
type Manager struct {
	nativeProbes sync.Map
	// managedResume 非空时暂停实例生命周期及备份准入，取消准备时关闭以恢复自动拉起。由 mu 保护。
	managedResume chan struct{}
	// 世界备份的外部进程检查。默认核对宿主进程工作目录。
	inspectBackupDir func(context.Context, string) error
	mu               sync.RWMutex
	instances        map[string]*Instance
	registering      map[string]int  // 建目录前登记，直至日志和启动配置同步完成，由 mu 保护。
	deleting         map[string]bool // 删除托管目录期间也保护尚未恢复登记的 UUID，由 mu 保护。
	serversDir       string
	onOutput         func(instanceID string, stream string, data []byte)
	// pidDir 存放 daemon wrapper 的 PID 文件目录。
	pidDir string
	// indexMu / indexDirty / indexDone 是实例清单快照的写盘合并控制
	// （见 instance_index.go 的 refreshInstanceIndexAsync）。
	// 仅信任本代刚写入的快照，避免将新分配但还未启动的 Docker 实例误认成历史部署。
	indexFileMu sync.Mutex
	localIndex  os.FileInfo
	indexMu     sync.Mutex
	indexDirty  bool
	indexDone   chan struct{} // 非空表示写入中，合并的最后一次写盘结束时关闭
	// onStateChange 实例状态变更回调，用于 StreamInstanceEvents 推送。
	onStateChange func(instanceUUID string, oldState, newState InstanceState)
	// onCrash 进程非正常退出回调，用于组装崩溃快照上报 CP。
	onCrash func(instanceID string, info CrashInfo)
	// 恢复 PID 时上报器可能尚未拿到节点身份，每个实例暂存最近一条。
	startupOOM map[string]CrashInfo
	// onInstanceStart 「新一轮运行开始」回调（缺陷修复）；用于按本次运行重置跨运行共享状态。
	onInstanceStart func(instanceID string)
	// outputDecoders 是每实例的流式字符集解码器（见 output_decoder.go）。
	//
	// 为何按实例持有而非每次新建：编码判定必须**按源粘滞**，跨块保留残字节与
	// 已判定结论。每次 Write 新建会让判定逐块翻转，正是旧缺陷的成因。
	// 由 outputDecodersMu 保护，与主锁分离以免输出热路径与实例表锁相互争用。
	outputDecodersMu sync.Mutex
	outputDecoders   map[string]*outputDecoder
	rawRings         map[string]*rawOutputRing
	// outputPublicationLocks 按实例串行「解码+发布」整段动作。人工重解复用同一把锁
	// 包住快照与重绘发布，避免已解码未发布的输出在重绘后重复插队。
	outputPublicationLocks map[string]*outputPublicationLockEntry
	outputPublicationMu    sync.Mutex
	// encodingSpecs 是每实例的控制台编码配置：显式取值（auto/utf8/gbk）+ 实例类型标签
	// （类型记忆键的组成部分）。由 CP 随 CreateInstance 下发登记。
	encodingSpecs map[string]instanceEncodingSpec
	// activeEncodingSpecs 是**本运行纪元**生效的规格快照：编码变更的语义是
	// 「对下次启动生效」（与启动命令一致），运行中的进程仍按原编码输出——
	// 若改编码立即作用于尚未输出的流，旧进程的新流首条输出就会被按新编码误解。
	// 快照在 resetOutputDecoder 的纪元边界更新。
	activeEncodingSpecs map[string]instanceEncodingSpec
	// encodingMemory 是类型编码记忆（见 encoding_memory.go）；nil=未启用（测试零值）。
	encodingMemory *encodingMemory
	// memGuard 启动内存闸配置；readMem 系统内存读数器（nil=真读数，测试注入）。
	memGuard         MemGuardConfig
	readMem          readSysMem
	readMemoryBudget func(bool, []string) (daemon.MemoryBudget, error)
	probeLaunch      launchProbe
	// recoverDial / recoverKillTree / recoverPIDAlive / recoverSleep 是接管扫描兜底路径
	// 的可注入桩：nil=真实现（strategy.Reconnect / daemon.KillPIDTree /
	// daemon.IsPIDAlive / time.Sleep），测试注入以免真拨号、真杀进程、真等待。
	recoverDial     func(s *daemonStrategy, addr string) error
	recoverKillTree func(pid int) error
	recoverPIDAlive func(pid int) bool
	recoverSleep    func(d time.Duration)
	// recoverMigrate 隔离接管子树的测试接缝；nil 使用现有 cgroup 迁移实现。
	recoverMigrate func(pid int, instanceUUID string) (daemon.CgroupMigration, error)
	// recoverBackoff 是接管 reconnect 的有界重试间隔序列（①）的注入点：
	// 空/nil=默认 DefaultRecoverRetryBackoff（≈127s，覆盖分钟级瞬时故障）；
	// 由 worker main 按配置 recover.retry_backoff 经 SetRecoverRetryBackoff 装配（测试注入小值）。
	// 由 mu 保护（装配期写入、运行期重试路径读取）。
	recoverBackoff []time.Duration
	// recoverVerifyOwner 是「处置前置存活复核」（①）的可注入桩：nil=真实现
	// （DefaultVerifyProcessOwnership，读 cmdline/cwd）。返回 false=无法确认 PID 确属目标实例 → 不杀。
	recoverVerifyOwner func(pid int, instanceUUID, workDir string, expectWrapper bool) bool
	// adoptVerifyOwner 是「自动收养」专用归属复核（③）的可注入桩：nil=真实现
	// （DefaultVerifyAdoptOwnership，只认强特征）。与 recoverVerifyOwner 分开是因为两者判据不同：
	// 强杀路径容忍宽口径（放过真孤儿只多等一轮），收养路径必须按强特征判真（会迁移 cgroup、夺控制权）。
	// 第二个返回值是复核口径，落进 orphan.adopt_blocked 审计 detail 的 evidence 字段。
	adoptVerifyOwner func(pid int, instanceUUID, workDir string, expectWrapper bool) (bool, string)
	// recoverTermTree 是「向外来进程树发 SIGTERM」的可注入桩（接管动作）：
	// nil=真实现（signalPIDTree），测试注入以免真向无关进程发信号。
	recoverTermTree func(pid int) error
	// onOrphanAudit 是孤儿处置/误杀拦截的审计回调（456）：由 worker main 注入落结构化审计。
	// nil 时回退 slog（仍保证「不静默」）。的健康/自愈审计复用同一通道（action 前缀 health.*）。
	onOrphanAudit func(action, targetID, detail string, success bool, errMsg string)
	// health健康记账：逐实例健康故障 + 崩溃重启窗口 + 熔断锁（自有锁，见 health_scan.go）。
	health *healthState
	// healthOnce 惰性初始化 health（零值 Manager / 直接结构体构造时的防御）。
	healthOnce sync.Once
	// foreignRuntimes 是「已注册实例工作目录下存在外来活进程」的观测缓存：
	// 由孤儿扫描每轮经 SetForeignRuntimes 写入（60s 一拍），心跳每拍经 GetAllInstanceStates 读取
	// 填充快照（避免心跳自己每拍全机枚举进程）。key=实例 UUID；空/nil 表示无漂移。由 mu 保护。
	foreignRuntimes map[string]ForeignRuntime
	// takeoverPending 记录后台重试或正在周期收养的实例（见 recover_orphan.go）。
	//
	// 这些实例尚未登记或仍在完成登记后的 cgroup 隔离，磁盘上确有活进程对（wrapper + Java）。
	// 运行期孤儿扫描若不知情，会踩两个坑：①第 0 相自动收养并发拨号，与接管重试争抢 wrapper 只保留
	// 最新一条的控制连接；②direct 相把它们的进程判为「无主进程」，auto 档直接强杀在跑的服务器。
	// 接管收尾（完成隔离或失败落审计）后撤销，停机预检也要等到此时才能放行。
	// 由 mu 保护。
	takeoverPending map[string]takeoverPeer
	// takeoverWG 跟踪后台接管重试协程，供测试与关闭路径等待其收敛。
	takeoverWG sync.WaitGroup
}

// healthState 返回健康记账，必要时惰性初始化（对非 NewManager 构造的 Manager 亦安全）。
func (m *Manager) healthState() *healthState {
	m.healthOnce.Do(func() {
		if m.health == nil {
			m.health = newHealthState()
		}
	})
	return m.health
}

// SetOrphanAuditHandler 注入孤儿处置审计回调（456）。
// worker main 装配时调用一次；不调用则回退 slog。
func (m *Manager) SetOrphanAuditHandler(handler func(action, targetID, detail string, success bool, errMsg string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onOrphanAudit = handler
}

// verifyAdoptOwnership 判定 pid 是否确属 instanceUUID 的受管进程——**收养专用**（③）。
//
// 与 verifyProcessOwnership 的分工见 DefaultVerifyAdoptOwnership 的注释：收养会迁移 cgroup 并取得
// 控制权，故只认强特征（实例 UUID 出现在 cmdline 或进程环境）；cwd / cmdline 含工作目录这类弱特征
// 单独不足以判真。第二个返回值是复核口径，供审计解释「为什么没收养」。
func (m *Manager) verifyAdoptOwnership(pid int, instanceUUID, workDir string, expectWrapper bool) (bool, string) {
	if m.adoptVerifyOwner != nil {
		return m.adoptVerifyOwner(pid, instanceUUID, workDir, expectWrapper)
	}
	return DefaultVerifyAdoptOwnership(pid, instanceUUID, workDir, expectWrapper)
}

// verifyProcessOwnership 判定 pid 是否确属 instanceUUID 的受管进程（①）。
// 处置任何 killTree 之前调用；false=无法确认（只告警不杀）。
func (m *Manager) verifyProcessOwnership(pid int, instanceUUID, workDir string, expectWrapper bool) bool {
	if pid <= 0 {
		return false
	}
	if m.recoverVerifyOwner != nil {
		return m.recoverVerifyOwner(pid, instanceUUID, workDir, expectWrapper)
	}
	return DefaultVerifyProcessOwnership(pid, instanceUUID, workDir, expectWrapper)
}

// auditOrphan 记录一条孤儿处置审计（456）：优先经注入回调，缺省回退 slog。
// 保证孤儿处置/误杀拦截「不静默」。
//
// 回调经 RLock 读取（与 SetOrphanAuditHandler 的写锁配对）：装配期 SetOrphanAuditHandler 在
// 锁内写入，运行期扫描/处置路径并发读取——不加锁读取 m.onOrphanAudit 属数据竞争。
// 回调在锁外执行，避免回调内再触达 Manager 造成重入死锁。
func (m *Manager) auditOrphan(action, targetID, detail string, success bool, errMsg string) {
	m.mu.RLock()
	handler := m.onOrphanAudit
	m.mu.RUnlock()
	if handler != nil {
		handler(action, targetID, detail, success, errMsg)
		return
	}
	slog.Warn("孤儿处置审计", "action", action, "target", targetID, "detail", detail, "success", success, "error", errMsg)
}

// ForeignRuntime 一条「已注册实例工作目录下的外来活进程」观测。
//
// 背景：服务器可能被运维在平台之外启动（真机场景：/home/<user>/server 下 60 台农场由 tmux 拉起），
// 平台 DB 记 STOPPED 而磁盘进程在跑。扫描观测到这种「记账与磁盘不一致」后写入本缓存，
// 经心跳上报 CP 供面板标红与人工「接管」，本身**不处置**任何进程。
type ForeignRuntime struct {
	// PID 该外来活进程的 PID。
	PID int
	// Cmdline 该进程命令行摘要（已截断，供运维识别来源）。
	Cmdline string
}

// SetForeignRuntimes 由孤儿扫描每轮写入「实例目录下外来活进程」观测（key=实例 UUID）。
// 传 nil/空表示本轮无漂移。扫描是该缓存的唯一写入方，故整体替换而非增量合并——
// 已被接管/自然退出而消失的漂移必须随本轮快照一起清掉。
func (m *Manager) SetForeignRuntimes(byUUID map[string]ForeignRuntime) {
	if m == nil {
		return
	}
	if len(byUUID) == 0 {
		m.mu.Lock()
		m.foreignRuntimes = nil
		m.mu.Unlock()
		return
	}
	cp := make(map[string]ForeignRuntime, len(byUUID))
	for uuid, fr := range byUUID {
		cp[uuid] = fr
	}
	m.mu.Lock()
	m.foreignRuntimes = cp
	m.mu.Unlock()
}

// foreignRuntime 返回某实例当前观测到的外来活进程（未观测到则零值，PID=0）。
func (m *Manager) foreignRuntime(uuid string) ForeignRuntime {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.foreignRuntimes[uuid]
}

// clearForeignRuntime 清除某实例的漂移观测（接管完成后调用；其余实例的观测不受影响）。
func (m *Manager) clearForeignRuntime(uuid string) {
	m.mu.Lock()
	if m.foreignRuntimes != nil {
		delete(m.foreignRuntimes, uuid)
	}
	m.mu.Unlock()
}

// NewManager 创建进程管理器。
func NewManager(serversDir string) *Manager {
	return &Manager{
		instances:           make(map[string]*Instance),
		serversDir:          serversDir,
		pidDir:              serversDir,
		health:              newHealthState(),
		outputDecoders:      make(map[string]*outputDecoder),
		encodingSpecs:       make(map[string]instanceEncodingSpec),
		activeEncodingSpecs: make(map[string]instanceEncodingSpec),
	}
}

// SetOutputHandler 设置进程输出回调。
// 输出会路由到此处（用于桥接 WebSocket 终端）。
func (m *Manager) SetOutputHandler(handler func(instanceID string, stream string, data []byte)) {
	m.onOutput = handler
}

type outputPublicationLockEntry struct {
	mu   sync.Mutex
	refs int
}

func (m *Manager) acquireOutputPublicationLock(instanceID string) func() {
	m.outputPublicationMu.Lock()
	if m.outputPublicationLocks == nil {
		m.outputPublicationLocks = make(map[string]*outputPublicationLockEntry)
	}
	entry := m.outputPublicationLocks[instanceID]
	if entry == nil {
		entry = &outputPublicationLockEntry{}
		m.outputPublicationLocks[instanceID] = entry
	}
	entry.refs++
	m.outputPublicationMu.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		m.outputPublicationMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(m.outputPublicationLocks, instanceID)
		}
		m.outputPublicationMu.Unlock()
	}
}

// emitOutput 串行完成一路原始输出的解码与发布。重解必须观察「原始帧已留存且
// 对应解码文本已发布」的干净边界；若只串行 WS 写，已解码未发布的帧会被重绘包含、
// 随后又以普通输出重复出现。
func (m *Manager) emitOutput(instanceID, stream string, data []byte) {
	if m != nil && stream == "stdout" {
		if p, ok := m.nativeProbes.Load(instanceID); ok {
			p.(*nativeProbe).observe(data)
		}
	}
	if m == nil || m.onOutput == nil {
		return
	}
	release := m.acquireOutputPublicationLock(instanceID)
	defer release()
	m.onOutput(instanceID, stream, m.decodeOutput(instanceID, stream, data))
}

// decodeOutput 用**按实例 + 流**的流式解码器把原始输出字节转成 UTF-8。
//
// 取代旧的全局部级 gbkToUTF8：后者对每个字节块独立判定，块边界切断多字节字符时
// 会把 UTF-8 误判成 GBK 而产生乱码（详见 output_decoder.go 文件头）。
// stdout 与 stderr 不能共享解码状态：两条流的字节边界互不相关，共享 carry 会把
// stdout 的半个字符拼到 stderr 的下一块前面。
//
// 同时容忍 nil 解码器表（测试可能用零值 Manager），此时退化为原样返回。
func (m *Manager) decodeOutput(instanceID, stream string, data []byte) []byte {
	if m == nil {
		return data
	}
	m.outputDecodersMu.Lock()
	if m.outputDecoders == nil {
		m.outputDecoders = make(map[string]*outputDecoder)
	}
	key := outputDecoderKey(instanceID, stream)
	_, decoderExists := m.outputDecoders[key]
	hasLive := decoderExists
	if !hasLive {
		prefix := instanceID + "\x00"
		for k := range m.outputDecoders {
			if strings.HasPrefix(k, prefix) {
				hasLive = true
				break
			}
		}
	}
	if !hasLive {
		// 所有流都 EOF 后的第一块输出是 wrapper 内部新 Java 运行纪元（自动重启不经过
		// manager.Start）。原始留存必须与解码器同纪元轮转，否则重解会把上一轮崩溃文本
		// 翻进新一轮控制台和崩溃快照。须在捕获本帧前清上一轮留存；实例首次输出时
		// 没有旧 ring，本操作自然为空。
		m.clearRawOutputLocked(instanceID)
		if m.encodingSpecs != nil {
			if m.activeEncodingSpecs == nil {
				m.activeEncodingSpecs = make(map[string]instanceEncodingSpec)
			}
			m.activeEncodingSpecs[instanceID] = m.encodingSpecs[instanceID]
		}
	}
	// 留存未解码原始字节：控制台「按编码重解」以它重放历史——解码后文本不可逆，
	// 误判锁定时替换符已销毁原始信息，重解必须从原始字节出发。
	m.captureRawLocked(instanceID, stream, data)
	if !decoderExists {
		dec := m.newOutputDecoderForInstance(instanceID)
		m.outputDecoders[key] = dec
	}
	dec := m.outputDecoders[key]
	m.outputDecodersMu.Unlock()
	return dec.Write(data)
}

// instanceEncodingSpec 是实例的控制台编码配置：显式取值 + 类型记忆键素材。
type instanceEncodingSpec struct {
	encoding     string // auto / utf8 / gbk；空同 auto
	instanceType string
	processType  string
	startCommand string
}

// SetConsoleEncoding 登记实例的控制台编码配置（CP 随 CreateInstance 下发）。
//
// 取值语义：utf8/gbk 为显式钉死（解码器旁路全部启发式）；auto/空为自动判定+
// 类型记忆。配置在**下一次**解码器创建时生效；已在进行中的输出流不重建
// （编码粘滞是按源语义，中途切换只会制造新的乱码）。
func (m *Manager) SetConsoleEncoding(instanceID, encoding, instanceType, processType, startCommand string) {
	if m == nil {
		return
	}
	m.outputDecodersMu.Lock()
	if m.encodingSpecs == nil {
		m.encodingSpecs = make(map[string]instanceEncodingSpec)
	}
	m.encodingSpecs[instanceID] = instanceEncodingSpec{
		encoding:     encoding,
		instanceType: instanceType,
		processType:  processType,
		startCommand: startCommand,
	}
	mem := m.encodingMemory
	m.outputDecodersMu.Unlock()
	// 显式配置是用户给出的最强类型信号：一台手动配置，同类型全部受益——
	// 百台规模只需配一台（用户运维经验：一类服务器一般都是一个编码不会搞特殊）。
	if mem != nil && (encoding == "utf8" || encoding == "gbk") {
		if key := encodingMemoryKey(instanceType, processType, startCommand); key != "" {
			mem.store(key, encoding)
		}
	}
}

// SetEncodingMemoryPath 启用类型编码记忆并指定持久化文件路径。
func (m *Manager) SetEncodingMemoryPath(path string) {
	if m == nil || path == "" {
		return
	}
	m.outputDecodersMu.Lock()
	m.encodingMemory = loadEncodingMemory(path)
	m.outputDecodersMu.Unlock()
}

// newOutputDecoderForInstance 按实例配置与类型记忆创建解码器。
// 调用方必须已持有 outputDecodersMu。
//
// 优先级：显式配置 > 类型记忆 > 自动判定。
// 显式与记忆命中都跳过启发式（首字节起按结论解码）——同类服务器共用编码，
// 一次判对全群受益，这是 100+ 服规模下免逐实例配置的关键。
func (m *Manager) newOutputDecoderForInstance(instanceID string) *outputDecoder {
	// 优先读本纪元快照；尚未启动过的实例（登记后即输出）回退到最新登记值。
	spec, ok := m.activeEncodingSpecs[instanceID]
	if !ok {
		spec = m.encodingSpecs[instanceID]
	}
	explicit := spec.encoding
	if explicit == "utf8" {
		return newOutputDecoderPinned(false)
	}
	if explicit == "gbk" {
		return newOutputDecoderPinned(true)
	}
	key := encodingMemoryKey(spec.instanceType, spec.processType, spec.startCommand)
	mem := m.encodingMemory
	if mem != nil && key != "" {
		switch mem.lookup(key) {
		case "utf8":
			return newOutputDecoderPinned(false)
		case "gbk":
			return newOutputDecoderPinned(true)
		}
	}
	dec := newOutputDecoder()
	if mem != nil && key != "" {
		dec.onDecision = func(cs outputCharset, strong bool) {
			if !strong {
				return
			}
			if cs == charsetGB {
				mem.store(key, "gbk")
			} else if cs == charsetUTF8 {
				mem.store(key, "utf8")
			}
		}
	}
	return dec
}

// outputDecoderKey 让实例 UUID 与流名之间出现不可见分隔符，避免字符串拼接歧义。
func outputDecoderKey(instanceID, stream string) string {
	return instanceID + "\x00" + stream
}

// flushOutputDecoder 在一条输出流结束时排空缓存，返回最后一段解码输出。
func (m *Manager) flushOutputDecoder(instanceID, stream string) []byte {
	if m == nil {
		return nil
	}
	m.outputDecodersMu.Lock()
	key := outputDecoderKey(instanceID, stream)
	dec := m.outputDecoders[key]
	delete(m.outputDecoders, key)
	m.outputDecodersMu.Unlock()
	if dec == nil {
		return nil
	}
	return dec.Flush()
}

// flushOutputStreams 在进程输出流关闭时把 stdout/stderr 的残留分别交付给输出回调。
func (m *Manager) flushOutputStreams(instanceID string) {
	if m == nil || m.onOutput == nil {
		return
	}
	release := m.acquireOutputPublicationLock(instanceID)
	defer release()
	for _, stream := range []string{"stdout", "stderr"} {
		if data := m.flushOutputDecoder(instanceID, stream); len(data) > 0 {
			m.onOutput(instanceID, stream, data)
		}
	}
}

// resetOutputDecoder 排空并丢弃实例的解码器，使下一次输出按新纪元重新判定编码。
// 排空与删除必须在同一次持锁内完成：先排空再删除存在窗口——窗口内到达的字节会
// 建立新解码器，随后被无排空删除，重启关服期的在途输出就凭空丢失。
// 删除后到达的字节另起新解码器正常投递，仅按新纪元重新判定编码，不构成丢失。
func (m *Manager) resetOutputDecoder(instanceID string) {
	if m == nil {
		return
	}
	prefix := instanceID + "\x00"
	m.outputDecodersMu.Lock()
	// 新运行纪元的原始留存一并清空：重解语义对齐终端环形缓冲（只含本轮输出），
	// 否则上一轮的原始字节会被翻进新一轮的重绘。
	m.clearRawOutputLocked(instanceID)
	// 新纪元开始：把最新登记的编码规格提升为本纪元生效快照（「对下次启动生效」语义）。
	if m.encodingSpecs != nil {
		if m.activeEncodingSpecs == nil {
			m.activeEncodingSpecs = make(map[string]instanceEncodingSpec)
		}
		m.activeEncodingSpecs[instanceID] = m.encodingSpecs[instanceID]
	}
	var pending []flushedStreamOutput
	for key, dec := range m.outputDecoders {
		if strings.HasPrefix(key, prefix) {
			if data := dec.Flush(); len(data) > 0 {
				pending = append(pending, flushedStreamOutput{stream: key[len(prefix):], data: data})
			}
			delete(m.outputDecoders, key)
		}
	}
	m.outputDecodersMu.Unlock()
	// 回调在锁外扇出，与包内既有约定一致。
	if m.onOutput != nil {
		for _, po := range pending {
			m.onOutput(instanceID, po.stream, po.data)
		}
	}
}

type flushedStreamOutput struct {
	stream string
	data   []byte
}

// SetStateChangeHandler 设置实例状态变更回调。
// 每次实例状态发生转换时调用，用于 StreamInstanceEvents 推送。
func (m *Manager) SetStateChangeHandler(handler func(instanceUUID string, oldState, newState InstanceState)) {
	m.onStateChange = handler
}

// SetInstanceStartHandler 设置「实例开始新一轮运行」回调（缺陷修复）。
//
// 与 SetStateChangeHandler 的区别：后者是通用状态流转通知（含 STOPPING/CRASHED 等），
// 本回调只在**一次新的运行真正开始**时触发一次（startLocked 置 STARTING 之后），语义等同
// 「新纪元开始」。用于让终端环形缓冲等「跨运行共享」的状态按本次运行重置——否则上一轮输出
// 会残留并污染本轮崩溃快照的根因归类。
func (m *Manager) SetInstanceStartHandler(handler func(instanceID string)) {
	m.onInstanceStart = handler
}

// SetCrashHandler 设置进程非正常退出回调。// 各策略在崩溃判定路径（direct/docker waitLoop、daemon 经 wrapper 退出事件）捕获现场后
// 经此扇出；回调须快速返回（上报本身应异步），不得阻塞策略的崩溃处理。
func (m *Manager) SetCrashHandler(handler func(instanceID string, info CrashInfo)) {
	// 只交换回调和待上报集合，不能在 Manager 锁内调用外部回调。
	m.mu.Lock()
	m.onCrash = handler
	pending := m.startupOOM
	if handler != nil {
		m.startupOOM = nil
	}
	m.mu.Unlock()
	if handler != nil {
		for id, info := range pending {
			handler(id, info)
		}
	}
}

// emitCrash 触发崩溃回调（未设置则忽略）。
// 同时把本次崩溃计入熔断滚动窗口（覆盖 direct/docker waitLoop 与 daemon 退出事件三条崩溃来源）。
func (m *Manager) emitCrash(instanceID string, info CrashInfo) {
	m.noteProcessCrash(instanceID)
	m.mu.Lock()
	handler := m.onCrash
	if handler == nil && info.OOMDetail != "" {
		if m.startupOOM == nil {
			m.startupOOM = make(map[string]CrashInfo)
		}
		m.startupOOM[instanceID] = info
	}
	m.mu.Unlock()
	if handler != nil {
		handler(instanceID, info)
	}
}

// emitStateChange 触发状态变更回调。调用方需持有或不持有锁均可（回调在锁外执行）。
func (m *Manager) emitStateChange(instanceUUID string, oldState, newState InstanceState) {
	if m.onStateChange != nil && oldState != newState {
		m.onStateChange(instanceUUID, oldState, newState)
	}
}

// emitObservedState 先登记清单刷新，确保状态观察者收到事件后能排空在飞写盘。
func (m *Manager) emitObservedState(uuid string, oldState, newState InstanceState) {
	if oldState == newState {
		return
	}
	m.refreshInstanceIndexAsync("state:" + string(newState))
	m.emitStateChange(uuid, oldState, newState)
}

// 托管进程由 jmctl 读取本机清单。人工恢复和正常启停完成时也要取代上次复核的结论。
func (m *Manager) emitActionResult(uuid string, strategy IProcessCommand, oldState, newState InstanceState) {
	if _, docker := strategy.(*dockerStrategy); docker && oldState != newState {
		// 返回后调用方可能立即关闭 Worker 或导入该目录。复用单飞写盘并在锁外有界等待，
		// 已确认的容器结果不因旁路快照超时而改判。保留未确认启动的过渡态。
		m.refreshInstanceIndexAsync("docker:" + string(newState))
		if !m.waitInstanceIndexIdle(3 * time.Second) {
			slog.Warn("Docker 实例清单仍在写入，请在离线维护前复核状态", "instanceId", uuid, "state", newState)
		}
		m.emitStateChange(uuid, oldState, newState)
		return
	}
	if _, managed := strategy.(daemonObserver); managed {
		m.emitObservedState(uuid, oldState, newState)
		return
	}
	m.emitStateChange(uuid, oldState, newState)
}

// markStrategyState 由策略在检测到自身异步状态变化（如 wrapper/子进程退出 = 崩溃或停止）时回调，
// 把变化同步到 Manager 的实例记账（inst.State）并扇出状态事件。调用方不得持有策略锁。
//
// 修复点：此前策略异步崩溃只更新策略内部状态、未回写 inst.State，Manager 仍记 RUNNING，
// 导致 Start() 守卫（仅允许 STOPPED/CRASHED 启动）拒绝崩溃实例重启，必须重启整个 Worker 才能恢复。
// oldState 取自 Manager 记账（而非策略内部状态），与 Start/Stop 的记账保持单一事实源。
func (m *Manager) markStrategyState(uuid string, newState InstanceState) {
	m.mu.Lock()
	inst, ok := m.instances[uuid]
	if !ok {
		m.mu.Unlock()
		return
	}
	oldState := inst.State
	if oldState == newState {
		m.mu.Unlock()
		return
	}
	// 重启（stop→start）复用同一策略对象时，上一代 wrapper 的优雅退出回报可能晚于新一轮
	// startLocked 置 STARTING（reapWrapper 抢锁先于 Start 替换 wrapperCmd，代际守卫拦不住）。
	// Stop/Start 经 operationMu 串行化，STARTING 期间不可能有真正的停止在飞；而新一代秒崩
	// 上报的是 CRASHED（启动后策略态非 Stopping）。故 STARTING 收到 STOPPED 必属旧代迟到
	// 讣告——忽略，避免把健康的新实例记成 STOPPED（进程活着、面板显停止的脱同步）。
	if newState == StateStopped && oldState == StateStarting {
		m.mu.Unlock()
		slog.Info("忽略上一代 wrapper 的迟到停止回报（新实例正在启动）", "instanceId", uuid)
		return
	}
	inst.State = newState
	m.mu.Unlock()
	m.emitObservedState(uuid, oldState, newState)
}

// InstanceSnapshot 表示单个实例的状态快照（用于心跳上报）。
type InstanceSnapshot struct {
	UUID       string
	State      string // STOPPED, STARTING, RUNNING, STOPPING, CRASHED
	ProbePort  int    // ServerProbe /metrics 端口；>0 且 RUNNING 时心跳采集器自采富指标
	ServerPort int    // server-port（MC 游戏端口）；>0 时心跳做 SLP 直探
	QueryPort  int    // query.port；>0 时心跳做 Query 直探
	PID        int    // 受管实例根进程 PID；>0 时心跳可采集进程 TOPN
	// Health 是健康巡检结论标识（healthy/suspected_dead/dead/crashed/circuit_broken；空=无结论）。
	// 经心跳上报 CP，供健康总览墙与动态基线消费。
	Health string
	// StatusReason 是健康巡检给出的原因说明（假死/熔断等）；空=正常。
	StatusReason string
	Lifecycle    *workerpb.InstanceLifecycle
	// ForeignPID 是「已注册实例工作目录下存在活进程、但本实例未认作运行」时该进程 PID（0=无漂移）。
	// 由孤儿扫描第 4 相观测、经 SetForeignRuntimes 缓存供本快照读取；仅观测，不表示平台已处置。
	ForeignPID int
	// ForeignCmdline 上述漂移进程的命令行摘要（已截断）。
	ForeignCmdline string
}

// snapshotLocked 只读进程内状态。调用方持有管理器锁，不能等待 Docker 请求或启动锁。
// Docker PID 由心跳在锁外刷新，daemon 的业务状态由进程复核更新。
func (inst *Instance) snapshotLocked() (InstanceState, int) {
	state := inst.State
	if inst.strategy == nil {
		return state, 0
	}
	if d, ok := inst.strategy.(*dockerStrategy); ok {
		if !d.mu.TryLock() {
			return state, 0
		}
		defer d.mu.Unlock()
		if state == StateRunning && d.state == StateCrashed {
			state = StateCrashed
		}
		if d.closed || d.state != StateRunning && d.state != StateStopping {
			return state, 0
		}
		return state, d.snapshotPID
	}
	if _, daemonOwned := inst.strategy.(daemonObserver); state == StateRunning && !daemonOwned && inst.strategy.State() == StateCrashed {
		state = StateCrashed
	}
	return state, inst.strategy.GetPID()
}

// GetAllInstanceStates 返回所有实例的状态快照（用于心跳上报）。
func (m *Manager) GetAllInstanceStates() []InstanceSnapshot {
	uuids := m.ListInstances()
	states := make([]InstanceSnapshot, 0, len(uuids))
	for _, uuid := range uuids {
		checked, obs, err := m.InspectLifecycle(uuid)
		m.mu.RLock()
		var docker *dockerStrategy
		if inst := m.instances[uuid]; inst != nil && (inst.State == StateRunning || inst.State == StateStopping) {
			docker, _ = inst.strategy.(*dockerStrategy)
		}
		m.mu.RUnlock()
		if docker != nil {
			docker.GetPID()
		}
		m.mu.RLock()
		inst := m.instances[uuid]
		if inst == nil {
			m.mu.RUnlock()
			continue
		}
		if err != nil || checked != inst.State {
			obs = nil
			if inst.processType == ProcessTypeDaemon {
				obs = &workerpb.InstanceLifecycle{
					Business: processUnknown, Wrapper: processUnknown, CheckedAtMs: time.Now().UnixMilli(),
					ConfirmedAtMs: inst.confirmedAtMs, PendingReason: "进程状态已变化，等待再次复核",
				}
				obs.CircuitReason, _ = m.isCircuitBroken(uuid)
			}
		}
		state, pid := inst.snapshotLocked()
		fault, reason := m.healthFault(uuid)
		if obs != nil && obs.CircuitReason != "" {
			fault, reason = HealthFaultCircuitBroken, obs.CircuitReason
		}
		// 漂移观测：识别由扫描每轮写入本缓存，此处只做搬运（缓存无该 UUID 即零值 0/空）。
		foreign := m.foreignRuntimes[uuid]
		states = append(states, InstanceSnapshot{
			UUID:           uuid,
			State:          string(state),
			ProbePort:      inst.ProbePort,
			ServerPort:     inst.ServerPort,
			QueryPort:      inst.QueryPort,
			PID:            pid,
			Health:         fault,
			StatusReason:   reason,
			Lifecycle:      obs,
			ForeignPID:     foreign.PID,
			ForeignCmdline: foreign.Cmdline,
		})
		m.mu.RUnlock()
	}
	return states
}

var ErrInstanceExists = errors.New("实例已存在")

// BeginRegistration 在创建工作目录和登记日志前占用实例标识。重推规格仍可并发，删除与登记互斥。
// 只在 mu 下检查、增减计数，不持锁执行文件操作或日志注册。
func (m *Manager) BeginRegistration(uuid string) (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.managedResume != nil {
		return nil, errManagedStopping
	}
	if m.deleting[uuid] {
		return nil, fmt.Errorf("实例 %s 正在删除", uuid)
	}
	if m.registering == nil {
		m.registering = make(map[string]int)
	}
	m.registering[uuid]++
	return sync.OnceFunc(func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.registering[uuid]--
		if m.registering[uuid] == 0 {
			delete(m.registering, uuid)
		}
	}), nil
}

// Create 创建实例（但不启动）。processType 决定启动方式（direct/daemon/docker/rcon）。// jdkPath / jdkBinPath 非空时会被注入到实例启动时的环境。
// stopCommand 为优雅停止命令（按角色派生：MC 后端 stop / 代理 end），空时回退默认 stop。
// probePort 为实例 ServerProbe /metrics 端口（CP 分配），供心跳采集器自采富指标；0=未部署。
// gracefulStopTimeoutSeconds 为优雅停止超时（秒，CP 从平台设置下发）；0=未指定，wrapper 回退默认。
func (m *Manager) Create(uuid, name, startCommand, stopCommand, workDir string, envVars map[string]string, autoRestart bool, processType ProcessType, jdkPath, jdkBinPath string, probePort, gracefulStopTimeoutSeconds int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.managedResume != nil {
		return errManagedStopping
	}
	if m.deleting[uuid] {
		return fmt.Errorf("实例 %s 正在删除", uuid)
	}
	if _, exists := m.instances[uuid]; exists {
		return fmt.Errorf("%w: %s", ErrInstanceExists, uuid)
	}
	// 注销会清理本实例的记账。Worker 重启后 CP 重登同一 daemon 时必须保留持久化的熔断。
	restored := processType == ProcessTypeDaemon && m.restorePersistedCircuit(uuid)
	if !restored {
		m.dropHealthAccounting(uuid)
	}

	m.instances[uuid] = &Instance{
		UUID:                       uuid,
		Name:                       name,
		StartCommand:               startCommand,
		StopCommand:                stopCommand,
		WorkDir:                    workDir,
		EnvVars:                    envVars,
		JDKPath:                    jdkPath,
		JDKBinPath:                 jdkBinPath,
		ProbePort:                  probePort,
		GracefulStopTimeoutSeconds: gracefulStopTimeoutSeconds,
		State:                      StateStopped,
		AutoRestart:                autoRestart && !restored,
		autoRestartDisabled:        !autoRestart,
		processType:                processType,
	}

	slog.Info("实例已创建", "instanceId", uuid, "name", name, "autoRestart", autoRestart, "processType", processType, "jdkPath", jdkPath, "probePort", probePort, "gracefulStopTimeoutSeconds", gracefulStopTimeoutSeconds)
	return nil
}

// SetGracefulStopTimeout 更新已登记实例的优雅停止超时（秒）。
// 供 CP 在「重新注册已存在实例」时刷新该值，使设置变更对下一次启动生效（值在 Start 时随 spec 定型）。
// 实例不存在则忽略（与 SetRCONConfig 的容错风格一致，但此处不报错以免阻塞启动路径）。
func (m *Manager) SetGracefulStopTimeout(uuid string, seconds int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.instances[uuid]; ok {
		inst.GracefulStopTimeoutSeconds = seconds
	}
}

// SetProbePort 更新已登记实例的 ServerProbe /metrics 端口（补口）。
// 供 CP 幂等重注册时刷新：导入/历史实例起初 probe_port=0，CP 部署探针前补分配端口后经
// 重注册下发，Worker 内存表随即生效——心跳下一拍即开始采集该实例指标，无需等待实例重启。
// 实例不存在则忽略（容错风格与 SetGracefulStopTimeout 一致）。
func (m *Manager) SetProbePort(uuid string, port int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.instances[uuid]; ok {
		inst.ProbePort = port
	}
}

// SetServerPort 更新已登记实例的 server-port（MC 游戏端口），供 SLP 直探。
// 供 CP 幂等重注册时刷新：端口迁移/导入实例后经重注册下发，Worker 内存表随即生效，
// 心跳下一拍即按新端口直探（无需重启进程）。实例不存在则忽略（容错风格与 SetProbePort 一致）。
func (m *Manager) SetServerPort(uuid string, port int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.instances[uuid]; ok {
		inst.ServerPort = port
	}
}

// SetQueryPort 更新已登记实例的 query.port，供 Query 直探。容错风格与 SetProbePort 一致。
func (m *Manager) SetQueryPort(uuid string, port int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.instances[uuid]; ok {
		inst.QueryPort = port
	}
}

// SetDockerConfig 设置已登记实例的 docker 镜像、端口映射与资源限额。
// 由 CP 在创建/重注册 docker 实例时下发，使镜像/端口/限额对下一次启动生效（值在 Start 时随 spec 定型）。
// 实例不存在则忽略（与 SetGracefulStopTimeout 容错风格一致，不阻塞启动路径）。
func (m *Manager) SetDockerConfig(uuid, image string, mappings []PortMapping, cpuLimit float64, memLimitMB, diskLimitMB int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst, ok := m.instances[uuid]; ok && inst.processType == ProcessTypeDocker {
		inst.Image = image
		inst.PortMappings = mappings
		inst.CPULimit = cpuLimit
		inst.MemLimitMB = memLimitMB
		inst.DiskLimitMB = diskLimitMB
	}
}

// SetResourceLimits 只刷新 Docker 实例记账里的 CPU/内存限额，其余启动配置不动（N-3）。
//
// 与 SetDockerConfig 的区别：后者要求 CP 把镜像/端口映射一并重推（一次完整重注册），
// 而启动/重启请求随附的限额是**运行期配额收紧**这一个字段的变化，不该顺带重写镜像与端口。
//
// 为什么必须标记 strategyStale：启动策略在构造时就定型了限额（见 startLocked 的 CommandSpec），
// 若不置过期标记，startLocked 会**复用旧策略**——收紧值照样不生效，只是把缺陷挪了个位置。
// 置位后由既有路径处理：运行中仅标记（cgroup 限额无法热改，停止时随旧策略一并丢弃），
// 停止/崩溃态则在下次 startLocked 入口锁外 Close 旧策略并重建（复用一条已验证的释放路径，
// 避免在此处重复实现「锁外关闭」而引入新的资源泄漏）。
//
// 仅在**值真的变化**时置过期：startLocked 每次启动都会调用本函数，无条件置位会让停止/崩溃态
// 的实例每次启停都被迫重建策略（多一次多余的构造与资源释放），且掩盖「限额未变」这一事实。
func (m *Manager) SetResourceLimits(uuid string, cpuLimit float64, memLimitMB int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.instances[uuid]
	if !ok || inst.processType != ProcessTypeDocker {
		return
	}
	if inst.CPULimit == cpuLimit && inst.MemLimitMB == memLimitMB {
		return
	}
	inst.CPULimit = cpuLimit
	inst.MemLimitMB = memLimitMB
	if inst.strategy != nil {
		inst.strategyStale = true
	}
}

// SetLaunchConfig 刷新已存在实例的启动配置，供 CP 幂等重注册时下发。
// 运行中或仍持有未退出进程组的策略只标记过期。确认已退出后才允许按新规格重建。
//
// **熔断保护（CP-5，2026-10-12 修复）**：入参 autoRestart 是 CP 的**配置**，而熔断禁用是运行时
// 的**保护态**，两者语义不同。熔断期间 CP 重推（隧道重连的 onOpen/Register/心跳兜底都会触发
// ResyncNode → 本方法）若无条件写回 `inst.AutoRestart = autoRestart`，就会把 breakCircuit
// 刚设的禁用重新打开 ⇒ 崩溃循环实例在熔断后继续自愈重启（的「熔断粘性」被打破）。
// 解除时按最后一份配置恢复，不将“配置关闭”误当成熔断禁用。
func (m *Manager) SetLaunchConfig(uuid, startCommand, jdkPath, jdkBinPath string, envVars map[string]string, autoRestart bool, stopCommand ...string) {
	var stale IProcessCommand
	var resetting *Instance
	m.mu.Lock()
	if inst, ok := m.instances[uuid]; ok {
		inst.StartCommand = startCommand
		inst.JDKPath = jdkPath
		inst.JDKBinPath = jdkBinPath
		inst.EnvVars = envVars
		_, broken := m.isCircuitBroken(uuid)
		inst.autoRestartDisabled = !autoRestart
		inst.AutoRestart = autoRestart && !broken
		if len(stopCommand) > 0 {
			inst.StopCommand = stopCommand[0]
		}
		if strings.TrimSpace(startCommand) != "" || inst.processType == ProcessTypeDocker {
			inst.launchSpecPending = false
		}
		if inst.strategy != nil {
			_, observesDaemon := inst.strategy.(daemonObserver)
			switch {
			case inst.State == StateRunning || inst.State == StateStarting || inst.State == StateStopping || (broken && observesDaemon) || directGroupPending(inst.strategy):
				inst.strategyStale = true
			default:
				stale = inst.strategy
				inst.strategy = nil
				inst.strategyStale = false
				inst.strategyResetting = true
				resetting = inst
			}
		}
	}
	m.mu.Unlock()
	if stale != nil {
		_ = stale.Close()
	}
	if resetting != nil {
		m.mu.Lock()
		if current, ok := m.instances[uuid]; ok && current == resetting {
			current.strategyResetting = false
		}
		m.mu.Unlock()
	}
}

// SetRCONConfig 设置实例的 RCON 配置。
func (m *Manager) SetRCONConfig(uuid string, port int, password string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, exists := m.instances[uuid]
	if !exists {
		return fmt.Errorf("实例 %s 不存在", uuid)
	}

	inst.RCONPort = port
	inst.RCONPassword = password
	return nil
}

// GetRCONConfig 获取实例的 RCON 配置。
func (m *Manager) GetRCONConfig(uuid string) (port int, password string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, exists := m.instances[uuid]
	if !exists {
		return 0, "", fmt.Errorf("实例 %s 不存在", uuid)
	}

	return inst.RCONPort, inst.RCONPassword, nil
}

// GetInstancePID 获取实例进程的 PID。
// 策略未启动或已退出时返回 0。
func (m *Manager) GetInstancePID(uuid string) int {
	m.mu.RLock()
	inst := m.instances[uuid]
	if inst == nil || inst.strategy == nil {
		m.mu.RUnlock()
		return 0
	}
	if docker, ok := inst.strategy.(*dockerStrategy); ok {
		m.mu.RUnlock()
		return docker.GetPID()
	}
	defer m.mu.RUnlock()
	return inst.strategy.GetPID()
}

// dockerStatser 由 docker 策略实现：经 Engine API 采集容器 cgroup 资源指标。
// 仅 docker 实例满足此接口，供 Manager 在宿主 PID 不可见时取容器 CPU%/内存（#6）。
type dockerStatser interface {
	Stats(ctx context.Context) (cpuPercent float64, memBytes int64, memLimitBytes int64, ok bool)
}

// GetInstanceDockerStats 采集容器 CPU 占整机容量的百分比（<0 缺测）、内存及其上限（字节）。
// 非 docker 实例、未运行或采集失败返回 ok=false，调用方据此回退 OS 进程内存路径。
func (m *Manager) GetInstanceDockerStats(ctx context.Context, uuid string) (cpuPercent float64, memBytes int64, memLimitBytes int64, ok bool) {
	m.mu.RLock()
	inst, exists := m.instances[uuid]
	m.mu.RUnlock()
	if !exists || inst.strategy == nil {
		return 0, 0, 0, false
	}
	ds, isDocker := inst.strategy.(dockerStatser)
	if !isDocker {
		return 0, 0, 0, false
	}
	return ds.Stats(ctx)
}

// lockInstanceOperation 获取实例级生命周期锁，并复核等待期间实例未被移除或替换。
func (m *Manager) lockInstanceOperation(uuid string) (*Instance, bool) {
	inst, err := m.lockInstanceOperationContext(context.Background(), uuid)
	return inst, err == nil
}

// lockInstanceOperationContext 排队可取消，获得 gate 后仍须复核实例身份。
func (m *Manager) lockInstanceOperationContext(ctx context.Context, uuid string) (*Instance, error) {
	m.mu.RLock()
	inst, exists := m.instances[uuid]
	m.mu.RUnlock()
	if !exists {
		return nil, fmt.Errorf("实例 %s 不存在", uuid)
	}

	if err := inst.operationMu.LockContext(ctx); err != nil {
		return nil, fmt.Errorf("实例 %s 操作排队取消: %w", uuid, err)
	}
	m.mu.RLock()
	current, stillExists := m.instances[uuid]
	stopping := m.managedResume != nil
	m.mu.RUnlock()
	if stopping {
		inst.operationMu.Unlock()
		return nil, errManagedStopping
	}
	if !stillExists || current != inst {
		inst.operationMu.Unlock()
		return nil, fmt.Errorf("实例 %s 不存在或已被替换", uuid)
	}
	return inst, nil
}

// Start 启动实例。按实例的 ProcessType 选择策略；首次启动时惰性构造策略。
//
// 无 ctx 形态：等价于 StartContext(context.Background(), uuid)（既有调用方沿用）。
func (m *Manager) Start(uuid string) error {
	return m.StartContext(context.Background(), uuid)
}

// StartContext 是可取消的启动形态：ctx 被取消时启动等待立即收手，
// 返回可重试错误（daemon.ErrStartWaitCanceled）且**不把实例记为崩溃**。
//
// 为什么要区分（复审 P1-5）：daemon 策略启动前要等上一代进程退出（预算可达分钟级）。
// 若把「调用方取消」也当作「启动失败」置 CRASHED，一次取消就会污染实例状态，
// 让运维以为是实例崩溃而非请求被取消。
//
// 生产 RPC 传入请求 ctx；进程成功启动后不再受该请求生命周期影响。
func (m *Manager) StartContext(ctx context.Context, uuid string) error {
	return m.startContext(ctx, uuid, false)
}

// ManualStartContext 仅供操作员入口使用。排队取消、状态不符或启动失败都不能解除熔断。
func (m *Manager) ManualStartContext(ctx context.Context, uuid string) error {
	return m.startContext(ctx, uuid, true)
}

func (m *Manager) startContext(ctx context.Context, uuid string, manual bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	inst, err := m.lockInstanceOperationContext(ctx, uuid)
	if err != nil {
		return err
	}
	defer inst.operationMu.Unlock()
	return m.startWithPolicy(ctx, uuid, inst, manual, nil)
}

// startLocked 在已持有实例生命周期锁时启动实例。
func (m *Manager) startLocked(ctx context.Context, uuid string, inst *Instance) error {
	return m.startWithPolicy(ctx, uuid, inst, false, nil)
}

func (m *Manager) startWithPolicy(ctx context.Context, uuid string, inst *Instance, manual bool, retry func(IProcessCommand) bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("启动实例 %s 未执行: %w", uuid, err)
	}
	m.mu.Lock()
	current, exists := m.instances[uuid]
	if !exists || current != inst {
		m.mu.Unlock()
		return fmt.Errorf("实例 %s 不存在或已被替换", uuid)
	}
	// 自动重试必须等到取得生命周期锁才复核策略和代次，防止排队或停机准备期间旧代被替换。
	if retry != nil && (inst.State != StateCrashed || !retry(inst.strategy) || !m.autoRestartAllowed(uuid)) {
		m.mu.Unlock()
		return nil
	}
	if inst.backupOp != backupIdle {
		m.mu.Unlock()
		return ErrWorldBackupInProgress
	}
	if inst.State != StateStopped && inst.State != StateCrashed {
		m.mu.Unlock()
		return fmt.Errorf("实例 %s 当前状态 %s 无法启动", uuid, inst.State)
	}
	if inst.strategyResetting {
		m.mu.Unlock()
		return fmt.Errorf("实例 %s 正在刷新启动策略，请稍后重试", uuid)
	}
	if inst.launchSpecPending {
		m.mu.Unlock()
		return fmt.Errorf("实例 %s 尚未收到完整启动规格，保留现有控制通道", uuid)
	}

	_, broken := m.isCircuitBroken(uuid)
	if broken && inst.processType == ProcessTypeDaemon {
		observer, ok := inst.strategy.(daemonObserver)
		workDir := inst.WorkDir
		m.mu.Unlock()
		if !ok {
			observer = m.restoredDaemon(uuid, workDir)
		}
		o := observer.observeProcesses()
		if o.Business != processExited {
			return fmt.Errorf("实例 %s 原业务进程尚未确认退出，保留熔断", uuid)
		}
		if o.Wrapper == processRunning {
			// 复核与下一拍禁用帧之间可能只剩空 wrapper。先等它收摊，不能给它重新启用自动重启。
			if err := m.stopLocked(ctx, uuid, inst); err != nil {
				return err
			}
		}
		m.mu.Lock()
		if m.instances[uuid] != inst || (inst.State != StateStopped && inst.State != StateCrashed) {
			m.mu.Unlock()
			return fmt.Errorf("实例 %s 在启动复核期间已变化", uuid)
		}
	}

	if directGroupPending(inst.strategy) {
		m.mu.Unlock()
		return errDirectGroupPending
	}

	// Stop 收尾与配置更新可能交错：Stop 已检查 stale 后，SetLaunchConfig 才在 STOPPING 窗口
	// 标记旧策略过期。Start 必须在构造新策略前锁外关闭旧策略，同时阻止并发启动穿透。
	if inst.strategy != nil && inst.strategyStale {
		stale := inst.strategy
		inst.strategy = nil
		inst.strategyStale = false
		inst.strategyResetting = true
		m.mu.Unlock()
		_ = stale.Close()
		m.mu.Lock()
		current, stillExists := m.instances[uuid]
		if !stillExists || current != inst {
			m.mu.Unlock()
			return fmt.Errorf("实例 %s 不存在", uuid)
		}
		inst.strategyResetting = false
		if inst.State != StateStopped && inst.State != StateCrashed {
			state := inst.State
			m.mu.Unlock()
			return fmt.Errorf("实例 %s 当前状态 %s 无法启动", uuid, state)
		}
	}

	// 启动前校验 java 版本（仅宿主进程模式；docker 的 java 在容器内不适用）。
	// 避免无绑定 JDK / 版本不符的 MC 实例以 UnsupportedClassVersionError 静默崩在
	// 游戏服自身日志、面板只见 CRASHED 无因（BUG-012）。校验失败保持原状态、返回明确错误。
	// 启动前实时内存闸（先于 Java 预检——对所有 processType 普适）：
	// 可用内存不足以再塞下这个实例即拒绝，保持原状态返回明确错误。
	// docker 模式同样过闸（容器内存也吃宿主，按 MemLimitMB 估算）。
	beforeAdmission := inst.strategy
	requiredMB, err := m.reserveMemoryLocked(ctx, inst)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if retry != nil && (inst.strategy != beforeAdmission || !m.autoRestartAllowed(uuid)) {
		m.mu.Unlock()
		return nil
	}
	if inst.State != StateStopped && inst.State != StateCrashed || inst.backupOp != backupIdle || inst.strategyStale {
		m.mu.Unlock()
		return fmt.Errorf("实例在启动内存检查期间已变化，请重试")
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}

	if inst.processType != ProcessTypeDocker {
		if err := preflightJavaVersion(CommandSpec{
			StartCommand: inst.StartCommand,
			JavaHome:     inst.JDKPath,
			JDKBinPath:   inst.JDKBinPath,
		}); err != nil {
			m.mu.Unlock()
			return err
		}
	}

	// 惰性构造策略：CRASHED 重启时复用已构造的策略（保留连接），首次启动则新建。
	if inst.strategy == nil {
		spec := CommandSpec{
			UUID:                       inst.UUID,
			Name:                       inst.Name,
			StartCommand:               inst.StartCommand,
			StopCommand:                inst.StopCommand,
			WorkDir:                    inst.WorkDir,
			EnvVars:                    inst.EnvVars,
			JavaHome:                   inst.JDKPath,
			JDKBinPath:                 inst.JDKBinPath,
			AutoRestart:                inst.AutoRestart || (manual && broken && !inst.autoRestartDisabled),
			ProcessType:                inst.processType,
			ProbePort:                  inst.ProbePort,
			GracefulStopTimeoutSeconds: inst.GracefulStopTimeoutSeconds,
			Image:                      inst.Image,
			PortMappings:               inst.PortMappings,
			CPULimit:                   inst.CPULimit,
			MemLimitMB:                 inst.MemLimitMB,
			DiskLimitMB:                inst.DiskLimitMB,
		}
		strategy, err := m.newStrategy(spec)
		if err != nil {
			inst.State = StateCrashed
			m.mu.Unlock()
			return fmt.Errorf("构造启动策略失败: %w", err)
		}
		inst.strategy = strategy
	}
	strategy := inst.strategy
	oldState := inst.State
	inst.activeMemoryMB = requiredMB
	inst.State = StateStarting
	inst.stopFailure = ""
	inst.pendingDirectGroup = nil
	inst.confirmedAtMs = 0
	m.mu.Unlock()

	// 启动即开启新的健康纪元——上一代的假死/崩溃故障标识不再适用，先清空，
	// 避免重启后在启动宽限期内继续对外暴露陈旧原因（宽限期内巡检不动故障标识）。
	m.clearHealthFault(uuid)

	// 缺陷修复：同属「新纪元」的还有终端环形缓冲——它跨运行共享，不清空会把上一轮的
	// 输出（含崩溃文本）带进本轮崩溃快照，使根因归类指向上一轮的原因而非本次。与健康纪元同理，
	// 此处一并重置（回调由装配层接至 ws.TerminalServer.ResetBuffer）。
	if m.onInstanceStart != nil {
		m.onInstanceStart(uuid)
	}

	// 输出解码器同属「新纪元」：上一轮的编码判定（如「该实例是 UTF-8」）属于上一轮的进程。
	// 实例换 JDK、换启动命令或改 locale 后编码可能已不同，必须重新判定而不是继承旧结论。
	// 重置本身原子地完成「排空+丢弃」:重启时旧进程往往还在优雅关服,解码缓存里
	// 可能有未交付的无换行输出——直接丢弃会让关服诊断(常见正是崩溃线索)凭空消失;
	// 持锁内先排空再删键,之后到达的字节另起新纪元解码器正常投递,两端都不丢失。
	m.resetOutputDecoder(uuid)

	m.emitStateChange(uuid, oldState, StateStarting)

	startErr := ctx.Err()
	if startErr == nil {
		startErr = strategy.Start(ctx)
	}
	if err := startErr; err != nil {
		if errors.Is(err, errDaemonAdmission) {
			m.mu.Lock()
			inst.State = oldState
			m.mu.Unlock()
			m.emitStateChange(uuid, StateStarting, oldState)
			return err
		}
		if errors.Is(err, errDockerStartPending) {
			// 容器可能已在运行，保留 STARTING 和策略句柄，直到核对得到确定结果。
			return err
		}
		if errors.Is(err, daemon.ErrStartWaitCanceled) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			// 调用方取消 ⇒ 本次既未启动、也未判定失败（可重试）：**不是崩溃**，保持原状态。
			// 置 CRASHED 会把「请求被取消」污染成「实例崩溃」，运维据此排查会南辕北辙。
			m.mu.Lock()
			prevState := inst.State
			inst.State = oldState
			m.mu.Unlock()
			m.emitActionResult(uuid, strategy, prevState, oldState)
			return fmt.Errorf("启动实例 %s 被取消（可重试）: %w", uuid, err)
		}
		m.mu.Lock()
		prevState := inst.State
		inst.State = StateCrashed
		m.mu.Unlock()
		m.emitActionResult(uuid, strategy, prevState, StateCrashed)
		return fmt.Errorf("启动实例 %s 失败: %w", uuid, err)
	}

	// 仅在记账仍为 STARTING 时才落 RUNNING（CAS）。若进程在 strategy.Start 返回前就极速崩溃，
	// 其 waitLoop 可能已通过 markStrategyState 把记账抢先置为 CRASHED；此处若无条件覆盖为 RUNNING，
	// 会把 CRASHED 改回 RUNNING，导致实例「已死却记 RUNNING」，Start 守卫从此拒绝重启，必须重启
	// 整个 Worker 才能恢复（与 markStrategyState 的修复意图一致，补上其遗留的启动窗口竞态）。
	m.mu.Lock()
	startedClean := inst.State == StateStarting
	if startedClean {
		inst.State = StateRunning
		// 启动宽限期的纪元起点：Start 返回 RUNNING 即开始计时，宽限期内不做假死判定
		// （慢启动 MC 常达 90s+，否则会被连续探针失败误判并反复重启）。
		inst.StartedAt = time.Now()
	}
	m.mu.Unlock()
	if !startedClean {
		// 启动窗口内已被异步崩溃改写（CRASHED 等），保留该状态、不再扇出 RUNNING。
		slog.Warn("实例启动后在启动窗口内即崩溃，保留崩溃记账", "instanceId", uuid)
		return nil
	}
	if manual {
		// 新一代已按当前配置启动，无须再向它拨号或向旧 wrapper 补发启用帧。
		m.releaseCircuitBreaker(uuid, false)
	}
	m.emitActionResult(uuid, strategy, StateStarting, StateRunning)
	slog.Info("实例已启动", "instanceId", uuid)
	return nil
}

// Stop 停止实例。
func (m *Manager) Stop(uuid string) error {
	return m.StopContext(context.Background(), uuid)
}

// StopContext 在下发停止前可取消；已经开始的优雅停止仍正常收尾。
func (m *Manager) StopContext(ctx context.Context, uuid string) error {
	inst, err := m.lockInstanceOperationContext(ctx, uuid)
	if err != nil {
		return err
	}
	defer inst.operationMu.Unlock()
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return m.stopLocked(ctx, uuid, inst)
}

// stopLocked 在已持有实例生命周期锁时停止实例。
func (m *Manager) stopLocked(ctx context.Context, uuid string, inst *Instance) error {
	return m.stopUsing(ctx, uuid, inst, func(strategy IProcessCommand) error { return strategy.Stop() })
}

// stopUsing 复用停止状态和同代退出复核。调用方决定取普通停止还是严格的安全停服帧。
func (m *Manager) stopUsing(ctx context.Context, uuid string, inst *Instance, issue func(IProcessCommand) error) error {
	m.mu.Lock()
	current, exists := m.instances[uuid]
	if !exists || current != inst || inst.strategy == nil {
		m.mu.Unlock()
		return fmt.Errorf("实例 %s 未运行", uuid)
	}
	strategy := inst.strategy
	oldState := inst.State
	inst.State = StateStopping
	m.mu.Unlock()
	m.emitStateChange(uuid, oldState, StateStopping)

	err := issue(strategy)
	if waiter, ok := strategy.(interface{ waitForDaemonExit(context.Context) error }); ok && err == nil {
		err = waiter.waitForDaemonExit(ctx)
	}
	if err != nil {
		// 只有“进程已结束”且同代 wrapper 和业务进程均已退出才算幂等成功。
		// 其他错误不能吞掉，也不能让本次 Restart 继续启动。
		var facts *workerpb.InstanceLifecycle
		if observer, ok := strategy.(daemonObserver); ok {
			facts = observer.observeProcesses()
		}
		if !errors.Is(err, os.ErrProcessDone) || facts == nil || facts.Wrapper != processExited || facts.Business != processExited {
			m.mu.Lock()
			if m.instances[uuid] == inst && inst.strategy == strategy {
				inst.pendingDirectGroup = nil
				if errors.Is(err, errDirectGroupPending) {
					inst.pendingDirectGroup, _ = strategy.(*directStrategy)
				}
				inst.stopFailure = "停止失败：" + err.Error()
				if facts != nil {
					inst.State = StateStopping
					if facts.Business == processRunning {
						inst.State = StateRunning
					}
				}
			}
			state := inst.State
			m.mu.Unlock()
			if state != StateStopping {
				m.emitStateChange(uuid, StateStopping, state)
			}
			return fmt.Errorf("停止实例 %s 失败: %w", uuid, err)
		}
	}

	m.finishStopLocked(inst, strategy)
	return nil
}

// 调用方持有实例生命周期锁，且已经核实当前策略退出。
func (m *Manager) finishStopLocked(inst *Instance, strategy IProcessCommand) {
	uuid := inst.UUID
	// 运行期间保存过新规格时，保持 STOPPING 直到旧策略资源释放，再允许下一次 Start 重建。
	m.mu.Lock()
	replaceStrategy := inst.strategy == strategy && inst.strategyStale
	if replaceStrategy {
		inst.strategy = nil
		inst.strategyStale = false
	}
	m.mu.Unlock()
	if replaceStrategy {
		_ = strategy.Close()
	}

	m.mu.Lock()
	oldState := inst.State
	inst.State = StateStopped
	inst.CrashCount = 0
	inst.stopFailure = ""
	inst.pendingDirectGroup = nil
	m.mu.Unlock()
	// 人工/正常停止清空崩溃重启窗口（给予一次干净的重启配额，避免历史崩溃影响后续熔断判定）。
	m.clearRestartWindow(uuid)
	m.emitActionResult(uuid, strategy, oldState, StateStopped)
}

// Restart 优雅重启实例：运行中先发停止命令让游戏服正常关服（保存世界、释放 world/session.lock、
// 输出关服日志），等旧进程完全退出后再启动；已停止/崩溃则直接启动。整个过程持有同一实例生命周期锁。
//
// 此前用强杀（killLocked）+ 立即启动：daemon 模式强杀 wrapper 进程树时，Unix 上自成进程组的 Java
// 可能未被杀到而沦为孤儿、仍占 world 锁，新进程随即启动即撞 Paper `SessionLock$ExceptionWorldConflict`
// （真机复现）；且强杀无关服日志、跳过世界保存。改走优雅停止——stopLocked 下发 stop 控制帧由
// wrapper 优雅关服（自带超时强杀兜底、复用同一策略）；startLocked 内 strategy.Start() 的
// daemon.WaitForPriorExit 依 PID 文件等旧 wrapper/Java 全退出（best-effort 上限）再拉起新进程，
// reapWrapper 的 `d.wrapperCmd != cmd` 陈旧守卫保证旧 reaper 不误改新实例状态。
func (m *Manager) Restart(uuid string) error {
	return m.RestartContext(context.Background(), uuid)
}

// RestartContext 排队与停止前可取消；停止已经执行时保留 STOPPED，绝不迟到启动。
func (m *Manager) RestartContext(ctx context.Context, uuid string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	inst, err := m.lockInstanceOperationContext(ctx, uuid)
	if err != nil {
		return err
	}
	defer inst.operationMu.Unlock()
	return m.restartLockedContext(ctx, uuid, inst)
}

// restartLocked 在已持有实例生命周期锁时优雅重启：运行类先优雅停止、等旧进程退出，再启动。
func (m *Manager) restartLocked(uuid string, inst *Instance) error {
	return m.restartLockedContext(context.Background(), uuid, inst)
}

func (m *Manager) restartLockedContext(ctx context.Context, uuid string, inst *Instance) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.RLock()
	state := inst.State
	pending := inst.launchSpecPending
	m.mu.RUnlock()
	// PID 收养只证明当前控制通道可用，不能据此先停服务器再用空规格自愈。
	if pending {
		return fmt.Errorf("实例 %s 尚未收到完整启动规格，拒绝重启且保留当前运行时", uuid)
	}
	// 运行中（含启动/停止中）先优雅停止、等旧进程退出；STOPPED/CRASHED 无活跃进程，直接（重）启动。
	if state == StateRunning || state == StateStarting || state == StateStopping {
		// 旧服尚在，若替换所需的增量放不下，不能先停服。保留这笔额度直至新一代接手。
		release, err := m.reserveReplacement(ctx, inst)
		if err != nil {
			return err
		}
		defer release()
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.stopLocked(ctx, uuid, inst); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("实例 %s 已停止但本次重启被取消，未启动新一代: %w", uuid, err)
	}
	return m.startLocked(ctx, uuid, inst)
}

// RestartIfRunning 是假死自愈的受锁入口：与 Restart 相同地优雅重启，但**仅当**实例在
// 持锁复核时仍处 `RUNNING` 才动作。
//
// 只接受 RUNNING（spec §5：自愈不得与人工操作抢状态）：
//   - STOPPED/CRASHED 已被人工停掉或本就未运行 → 拒绝，绝不把「已被人工停止的实例」误启动；
//   - STARTING/STOPPING 是过渡态：假死判定的前提是「进程在跑且不响应」，而过渡态本身尚未定型，
//     此时重启会与人工 Start/Stop 抢生命周期（原实现允许过渡态，与 spec 意图相悖复审项 4）。
//
// 复用 stopLocked/startLocked 既有优雅路径，**不新增杀进程路径**（spec §1/§5）。
func (m *Manager) RestartIfRunning(uuid string) error {
	inst, exists := m.lockInstanceOperation(uuid)
	if !exists {
		return fmt.Errorf("实例 %s 不存在", uuid)
	}
	defer inst.operationMu.Unlock()

	m.mu.RLock()
	state := inst.State
	m.mu.RUnlock()
	if state != StateRunning {
		return fmt.Errorf("实例 %s 当前状态 %s 非运行中，跳过假死自愈", uuid, state)
	}
	return m.restartLocked(uuid, inst)
}

// Kill 强制终止实例。
func (m *Manager) Kill(uuid string) error {
	return m.KillContext(context.Background(), uuid)
}

// KillContext 排队取消不能变成迟到强杀。
func (m *Manager) KillContext(ctx context.Context, uuid string) error {
	inst, err := m.lockInstanceOperationContext(ctx, uuid)
	if err != nil {
		return err
	}
	defer inst.operationMu.Unlock()
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return m.killLocked(uuid, inst)
}

// terminateStrategy 在实例操作锁内调用，等待退出期间不持有 Manager 的全局锁。
// 直接进程或容器未确认退出时保留句柄，避免下一次启动或删除误判。
func (m *Manager) terminateStrategy(inst *Instance, strategy IProcessCommand) error {
	if strategy == nil {
		if inst.processType == ProcessTypeDocker {
			return verifyDetachedDocker(m, inst.UUID)
		}
		return nil
	}
	if err := strategy.Kill(); err != nil {
		if inst.processType == ProcessTypeDirect || inst.processType == "" || inst.processType == ProcessTypeDocker {
			return fmt.Errorf("终止实例 %s 失败，保留进程记录: %w", inst.UUID, err)
		}
		slog.Warn("强制终止实例策略失败，继续清理生命周期状态", "instanceId", inst.UUID, "error", err)
	}
	m.mu.Lock()
	if inst.strategy == strategy {
		inst.strategy = nil
		inst.strategyStale = false
	}
	m.mu.Unlock()
	if err := strategy.Close(); err != nil {
		slog.Warn("关闭实例策略失败", "instanceId", inst.UUID, "error", err)
	}
	return nil
}

// killLocked 在已持有实例生命周期锁时强制终止实例。
func (m *Manager) killLocked(uuid string, inst *Instance) error {
	m.mu.Lock()
	current, exists := m.instances[uuid]
	if !exists || current != inst {
		m.mu.Unlock()
		return fmt.Errorf("实例 %s 不存在或已被替换", uuid)
	}
	strategy := inst.strategy
	m.mu.Unlock()
	if err := m.terminateStrategy(inst, strategy); err != nil {
		return err
	}

	m.mu.Lock()
	oldState := inst.State
	inst.State = StateStopped
	// direct 核实整组清空、Docker 按原容器 ID 完成删除后，解除旧停机失败的阻断。
	// daemon 的强停可能仅完成策略清理，仍须沿用自身的进程核验。
	if inst.processType == ProcessTypeDirect || inst.processType == ProcessTypeDocker {
		inst.stopFailure = ""
		inst.pendingDirectGroup = nil
	}
	m.mu.Unlock()
	// 强制终止同样清空崩溃重启窗口。
	m.clearRestartWindow(uuid)
	m.emitActionResult(uuid, strategy, oldState, StateStopped)
	return nil
}

// 接管：SIGTERM 之后等待进程退出的有界轮询（约 30s）。
// Paper 的 shutdown hook 需保存世界、释放 world/session.lock，秒级到十几秒属正常；
// 超时即升级强杀（进程已不响应，继续等只会拖住 CP 的同步调用）。
const (
	adoptTermWaitAttempts = 30
	adoptTermWaitInterval = time.Second
)

// AdoptForeignRuntime 接管实例工作目录下的外来活进程。
//
// 语义 = 「先让外来进程优雅退场，再以受管方式拉起」：对外来进程树发 SIGTERM（Paper 走 shutdown hook
// 保存世界后正常退出），有界等待其退出，超时升级 SIGKILL 强杀整棵进程树，随后按正常路径 Start，
// 使平台记账与磁盘事实对齐、此后由本平台掌管该实例生命周期。
//
// 与孤儿扫描的分工：那里处置的是**无主**进程（Worker 内存表已丢失该实例），默认只观测；
// 这里处置的是**已注册实例**目录下的进程，是人工确认后的显式接管动作，故允许停止进程。
//
// 返回被停止的外来进程 PID（0=接管前本无漂移，等价于一次正常启动）。
// 实例未注册返回 error；外来进程未能退出时不启动（避免双开），并落审计。
func (m *Manager) AdoptForeignRuntime(uuid string) (int, error) {
	inst, exists := m.lockInstanceOperation(uuid)
	if !exists {
		return 0, fmt.Errorf("实例 %s 不存在", uuid)
	}
	defer inst.operationMu.Unlock()

	m.mu.RLock()
	busy := inst.backupOp != backupIdle
	m.mu.RUnlock()
	if busy {
		return 0, ErrWorldBackupInProgress
	}
	fr := m.foreignRuntime(uuid)
	if fr.PID <= 0 {
		// 无漂移：直接走正常启动路径（幂等；已 RUNNING 时由 startLocked 的状态守卫拒绝并给出明确错误）。
		if err := m.startLocked(context.Background(), uuid, inst); err != nil {
			return 0, err
		}
		return 0, nil
	}
	m.mu.RLock()
	workDir := inst.WorkDir
	m.mu.RUnlock()

	release, err := m.reserveReplacement(context.Background(), inst)
	if err != nil {
		return 0, err
	}
	defer release()

	if err := m.terminateForeignProcessTree(uuid, workDir, fr); err != nil {
		m.auditOrphan("orphan.foreign_runtime_adopt_blocked", uuid,
			m.foreignDriftDetail(uuid, fr, "terminate_failed"), false, err.Error())
		return fr.PID, fmt.Errorf("接管实例 %s 失败：工作目录下的外来进程 pid=%d 未能退出: %w", uuid, fr.PID, err)
	}
	// 漂移进程已退场：先清该实例的观测，避免下一次心跳仍报旧 PID（扫描下一轮也会自然收敛）。
	m.clearForeignRuntime(uuid)

	if err := m.startLocked(context.Background(), uuid, inst); err != nil {
		return fr.PID, fmt.Errorf("外来进程 pid=%d 已退出，但以受管方式启动实例 %s 失败: %w", fr.PID, uuid, err)
	}
	m.auditOrphan("orphan.foreign_runtime_adopted", uuid,
		m.foreignDriftDetail(uuid, fr, "adopted"), true, "")
	slog.Info("已接管实例目录下的外来运行时", "instanceId", uuid, "stoppedPid", fr.PID)
	return fr.PID, nil
}

// foreignDriftDetail 组装漂移/接管审计的 detail JSON。
func (m *Manager) foreignDriftDetail(uuid string, fr ForeignRuntime, phase string) string {
	return fmt.Sprintf(`{"instanceUuid":%q,"pid":%d,"cmdline":%q,"phase":%q,"policy":"adopt"}`,
		uuid, fr.PID, fr.Cmdline, phase)
}

// terminateForeignProcessTree 先对外来进程树发 SIGTERM 等其优雅退出，超时升级 SIGKILL 强杀整树。
// 返回 nil 表示该 PID（连同其进程组）已退出。
//
// 处置前置归属复核（与① 同一纪律）：漂移观测与人工点击之间可能间隔数十秒（扫描 60s 一拍），
// 期间该 PID 可能已被 OS 回收给无关进程。发信号前先用 cmdline/cwd 复核它仍属该实例目录；复核不通过
// 即拒绝处置并返回错误（宁可不接管，也不误杀无关进程）。
func (m *Manager) terminateForeignProcessTree(uuid, workDir string, fr ForeignRuntime) error {
	pid := fr.PID
	if pid <= 0 || !m.pidAlive(pid) {
		return nil // 已自行退出：无需处置，直接进入受管启动
	}
	if !m.verifyProcessOwnership(pid, uuid, workDir, false) {
		return fmt.Errorf("无法确认 pid=%d 仍属实例 %s 的目录（%s），拒绝处置（PID 可能已被回收）", pid, uuid, workDir)
	}
	if err := m.signalTree(pid); err != nil {
		// 发信号失败不立即判死：进程可能恰好已退出，交由下面的存活轮询与强杀兜底。
		slog.Warn("接管：向外来进程树发送 SIGTERM 失败，继续等待其退出", "pid", pid, "error", err)
	} else {
		slog.Info("接管：已向外来进程树发送 SIGTERM，等待其优雅退出", "pid", pid)
	}
	for attempt := 0; attempt < adoptTermWaitAttempts; attempt++ {
		if !m.pidAlive(pid) {
			return nil
		}
		m.retrySleep(adoptTermWaitInterval)
	}
	slog.Warn("接管：外来进程优雅退出超时，升级强杀进程树", "pid", pid)
	if err := m.killTree(pid); err != nil {
		slog.Warn("接管：强杀外来进程树报错（以存活复核为准）", "pid", pid, "error", err)
	}
	if m.waitPIDsGone([]int{pid}) {
		return nil
	}
	return fmt.Errorf("进程 pid=%d 在强杀后仍未退出", pid)
}

// signalTree 向外来进程树发送 SIGTERM；测试经 recoverTermTree 注入假信号器。
func (m *Manager) signalTree(pid int) error {
	if m.recoverTermTree != nil {
		return m.recoverTermTree(pid)
	}
	return signalPIDTree(pid)
}

// ErrInstanceNotFound 表示查询时实例已不在管理器中。
var ErrInstanceNotFound = errors.New("实例不存在")

// GetState 获取实例状态。
func (m *Manager) GetState(uuid string) (InstanceState, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, exists := m.instances[uuid]
	if !exists {
		return "", fmt.Errorf("%w: %s", ErrInstanceNotFound, uuid)
	}
	return inst.State, nil
}

// ListInstances 返回所有实例的 UUID 列表。
func (m *Manager) ListInstances() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	uuids := make([]string, 0, len(m.instances))
	for uuid := range m.instances {
		uuids = append(uuids, uuid)
	}
	return uuids
}

// GetInstance 获取实例信息。
func (m *Manager) GetInstance(uuid string) (*Instance, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	inst, exists := m.instances[uuid]
	return inst, exists
}

// SendCommand 向实例发送命令（通过 stdin）。
func (m *Manager) SendCommand(uuid, command string) error {
	m.mu.RLock()
	if m.managedResume != nil {
		m.mu.RUnlock()
		return errManagedStopping
	}
	inst, exists := m.instances[uuid]
	if !exists || inst.strategy == nil {
		m.mu.RUnlock()
		return fmt.Errorf("实例 %s 未运行", uuid)
	}
	strategy := inst.strategy
	m.mu.RUnlock()
	return strategy.SendCommand(command)
}

// Remove 移除实例记录。
func (m *Manager) Remove(uuid string) error {
	m.mu.RLock()
	inst, exists := m.instances[uuid]
	m.mu.RUnlock()
	if !exists {
		return nil
	}

	inst.operationMu.Lock()
	defer inst.operationMu.Unlock()
	return m.removeLocked(uuid, inst)
}

// removeLocked 在已持有实例生命周期锁时移除实例记录。
func (m *Manager) removeLocked(uuid string, inst *Instance) error {
	return m.removeWithCleanupLocked(uuid, inst, nil)
}

// RemovalDirectory 在同一读锁下取删除预览，执行时仍须复核状态和目录。
func (m *Manager) RemovalDirectory(uuid string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst := m.instances[uuid]
	if inst == nil {
		return "", nil
	}
	if inst.State != StateStopped && inst.State != StateCrashed {
		return "", fmt.Errorf("实例进程仍在运行（状态 %s），拒绝删除工作目录", inst.State)
	}
	return inst.WorkDir, nil
}

// RemoveForDelete 先在实例操作锁内核实目录，再终止残留策略。只有目录清理完成后才撤销登记。
// 注册缺失时也保留 UUID，阻止面板重推或周期接管在磁盘操作期间插入新实例。
func (m *Manager) RemoveForDelete(ctx context.Context, uuid string, work string, cleanup func(string) error) error {
	m.mu.RLock()
	inst := m.instances[uuid]
	m.mu.RUnlock()
	if inst != nil {
		if err := inst.operationMu.LockContext(ctx); err != nil {
			return err
		}
		defer inst.operationMu.Unlock()
	}
	m.mu.Lock()
	_, pending := m.takeoverPending[uuid]
	if m.managedResume != nil || pending || m.deleting[uuid] || m.registering[uuid] > 0 || m.instances[uuid] != inst ||
		inst != nil && (inst.WorkDir != "" && inst.WorkDir != work || inst.backupOp != backupIdle || inst.State != StateStopped && inst.State != StateCrashed) {
		m.mu.Unlock()
		return fmt.Errorf("实例 %s 状态或目录已变化，请重新核对", uuid)
	}
	if m.deleting == nil {
		m.deleting = make(map[string]bool)
	}
	m.deleting[uuid] = true
	m.mu.Unlock()
	defer func() { m.mu.Lock(); delete(m.deleting, uuid); m.mu.Unlock() }()

	verify := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if cleanup != nil {
			if err := m.VerifyDockerWorkDir(ctx, uuid, work); err != nil {
				return fmt.Errorf("无法核对 Docker 工作目录占用，已保留文件: %w", err)
			}
		}
		return nil
	}
	if err := verify(); err != nil {
		return err
	}
	finish := func() error {
		m.ReapDaemonForDelete(uuid)
		if cleanup == nil {
			return nil
		}
		if err := verify(); err != nil {
			return err
		}
		if err := cleanup(work); err != nil {
			return fmt.Errorf("删除工作目录失败: %w", err)
		}
		return nil
	}
	if inst == nil {
		return finish()
	}
	return m.removeWithCleanupLocked(uuid, inst, finish)
}

func (m *Manager) removeWithCleanupLocked(uuid string, inst *Instance, finish func() error) error {
	m.mu.Lock()
	if m.managedResume != nil {
		m.mu.Unlock()
		return errManagedStopping
	}
	current, exists := m.instances[uuid]
	if !exists {
		m.mu.Unlock()
		return nil
	}
	if current != inst {
		m.mu.Unlock()
		return fmt.Errorf("实例 %s 已被替换，拒绝移除新实例", uuid)
	}
	if inst.backupOp != backupIdle {
		m.mu.Unlock()
		return ErrWorldBackupInProgress
	}
	strategy := inst.strategy
	m.mu.Unlock()
	if err := m.terminateStrategy(inst, strategy); err != nil {
		return err
	}
	if finish != nil {
		if err := finish(); err != nil {
			return err
		}
	}

	m.mu.Lock()
	if current, ok := m.instances[uuid]; ok && current == inst {
		if m.pidDir != "" {
			if err := daemon.NewPIDFile(daemon.PIDFileName(m.pidDir, uuid)).ExitReceipt().Remove(); err != nil {
				slog.Warn("移除实例时清理退出凭据失败", "instanceId", uuid, "error", err)
			}
		}
		delete(m.instances, uuid)
		m.dropHealthAccounting(uuid)
	}
	m.mu.Unlock()

	// 控制台编码状态回收前先等输出流自然排空。强杀后管道闭合有毫秒级延迟，若抢先删除
	// 流解码器，waitLoop 的 EOF 排空会找不到解码器，无换行的末行尾部（崩溃/停止
	// 诊断往往正是它）就此丢失——解码器在流 EOF 时由 flushOutputDecoder 自清，
	// 无需在此删除；这里只等它收敛。超时兜底管道被孤立孙进程继承、永不闭合的
	// 病态场景：彼时尾部本就不可达，不再等。
	drained := m.waitOutputDrained(uuid, 2*time.Second)

	// 原始输出留存（重解用，单实例上限 256KiB）按实例键控、无 EOF 自清路径，
	// 实例删除后必须在此释放，否则随建删循环无界累积。管道闭合后不会再有新字节
	// 到达，此时删除不会被迟到输出重建。
	type retainedDecoder struct {
		stream string
		dec    *outputDecoder
	}
	var retained []retainedDecoder
	m.outputDecodersMu.Lock()
	if m.rawRings != nil {
		delete(m.rawRings, uuid)
	}
	if !drained {
		// 超时仍未 EOF 的流解码器在此强清：宿主实例已删除，留着只会随建删循环
		// 无界累积。强清前先取出解码器，锁外 Flush 交付已接收但未排空的尾部——
		// 崩溃/停止诊断常是无换行末行，直接丢弃会把删除前最后的证据抹掉。
		prefix := uuid + "\x00"
		for key, dec := range m.outputDecoders {
			if strings.HasPrefix(key, prefix) {
				delete(m.outputDecoders, key)
				retained = append(retained, retainedDecoder{stream: key[len(prefix):], dec: dec})
			}
		}
	}
	m.outputDecodersMu.Unlock()
	if m.onOutput != nil {
		for _, item := range retained {
			// 超时强清不是 EOF：Flush 只为保留尾部证据，半截字符触发的强判定
			// 不得写入同类实例共享的编码记忆。
			item.dec.mu.Lock()
			item.dec.onDecision = nil
			item.dec.mu.Unlock()
			if data := item.dec.Flush(); len(data) > 0 {
				m.onOutput(uuid, item.stream, data)
			}
		}
	}

	// 排空实例清单的异步写盘：状态复核经 emitObservedState 触发 refreshInstanceIndexAsync，
	// Remove 返回后 serversDir 里可能仍有在飞的 instances.json 写操作，会与调用方清理
	// 数据根（测试里的 t.TempDir）竞出 "directory not empty" 的偶发失败。
	m.waitInstanceIndexIdle(3 * time.Second)
	return nil
}

// waitInstanceIndexIdle 排空实例清单的异步写盘（无脏标记且无在飞写盘）。
// emitObservedState 在状态扇出前已登记刷新（见该函数内注释），故 Remove 走到这里时
// 只需等已在飞的写盘收尾——写盘本就毫秒级，超时只放弃等待、不报错。
func (m *Manager) waitInstanceIndexIdle(timeout time.Duration) bool {
	m.indexMu.Lock()
	done := m.indexDone
	m.indexMu.Unlock()
	if done == nil {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-done:
			// 已唤醒时可能又启动了下一批写盘，沿用原来的等待预算。
			m.indexMu.Lock()
			done = m.indexDone
			m.indexMu.Unlock()
			if done == nil {
				return true
			}
		case <-timer.C:
			return false
		}
	}
}

// waitOutputDrained 等待实例的全部输出流 EOF 自清（流解码器清空）或超时。
// 管道闭合后不会再有新字节到达，是回收实例级输出状态的安全时点。
// 返回是否自然排空（false=超时，调用方须兜底强清）。
func (m *Manager) waitOutputDrained(uuid string, timeout time.Duration) bool {
	prefix := uuid + "\x00"
	deadline := time.Now().Add(timeout)
	for {
		m.outputDecodersMu.Lock()
		remaining := 0
		for key := range m.outputDecoders {
			if strings.HasPrefix(key, prefix) {
				remaining++
			}
		}
		m.outputDecodersMu.Unlock()
		if remaining == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// StopAll 停止所有运行中的实例。
// direct 模式：终止游戏服进程（Worker 退出时一并清理）。
// daemon 模式：仅断开与 wrapper 的连接，wrapper 继续托管游戏服（进程隔离目标）。
func (m *Manager) StopAll() {
	m.mu.RLock()
	uuids := make([]string, 0)
	for uuid, inst := range m.instances {
		if inst.State == StateRunning {
			uuids = append(uuids, uuid)
		}
	}
	m.mu.RUnlock()

	for _, uuid := range uuids {
		inst, ok := m.GetInstance(uuid)
		if !ok {
			continue
		}
		// daemon 模式优雅退出：不杀游戏服，只断开 wrapper 连接。
		if inst.processType == ProcessTypeDaemon {
			m.mu.Lock()
			if inst.strategy != nil {
				_ = inst.strategy.Close()
				inst.strategy = nil
			}
			inst.State = StateStopped
			m.mu.Unlock()
			slog.Info("daemon 实例已断开连接（wrapper 继续运行）", "instanceId", uuid)
			continue
		}
		if err := m.Stop(uuid); err != nil {
			slog.Warn("停止实例失败", "instanceId", uuid, "error", err)
		}
	}
}

// RecoverDaemonInstances 在 Worker 重启后扫描 PID 目录，恢复仍存活的 daemon wrapper 连接。
// 对每个 PID 文件：wrapper pid 存活且 socket 可达则 reconnect 并登记实例为 RUNNING；
// 只清理已核实退出的记录，归属或存活状态不明时保留 PID 文件供停机前核对。
// 平台重启后通过 PID 文件重新连接已有 daemon。
//
// **两阶段执行（可用性缺陷修复）**：把旧实现的「初拨 + 就地 127s 递增重试」拆成
//  1. **快速首拨**（本函数内同步）：每条记录只拨一次，可达者立刻登记 —— 与旧实现的首次拨号完全一致；
//  2. **后台有界重试**（首拨失败者，见 startStartupTakeoverRetries）：沿用
//     DefaultRecoverRetryBackoff / 配置注入序列，逐字保留旧实现的重试窗口与收尾审计。
//
// 为什么要拆：旧实现把每条记录的最长 ~127s 重试**串行阻塞**在启动主流程上，于是一条不可达记录就把
// 运行期孤儿扫描器的启用推迟 127s（N 条僵死记录线性累加），整个启动窗口完全没有扫描能力。
// 现在本函数只在「首拨」上花时间，等待交还调用方——扫描器得以立即启用；接管本身仍然该成功的成功、
// 该落 alive_unreachable 审计的照旧落，语义不变，只是慢的那部分不再挡路。
//
// 返回值 recovered 只统计**本函数返回前**已完成接管的实例数；后台补做的接管另行登记并打日志
// （状态正确性不受影响，只影响启动日志里的即时计数）。
func (m *Manager) RecoverDaemonInstances() (int, error) {
	entries, err := os.ReadDir(m.pidDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("读取 PID 目录失败: %w", err)
	}

	// 空目录仍含上次内核 OOM 证据。先复核 PID 记录，再清扫，防止 Worker 与实例同死时丢失记录。
	defer daemon.SweepEmptyDaemonCgroupDirs()
	recovered := 0
	// pending 收集「首拨失败、需后台继续重试」的记录；非空时在返回前启动后台重试协程。
	pending := make([]startupTakeoverTask, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".pid") {
			continue
		}
		pidPath := filepath.Join(m.pidDir, entry.Name())
		instanceUUID := strings.TrimSuffix(entry.Name(), ".pid")

		rec, err := daemon.NewPIDFile(pidPath).ReadRecord()
		if err != nil {
			slog.Warn("读取 PID 文件失败，保留记录等待核对", "path", pidPath, "error", err)
			continue
		}
		if instanceUUID == "" || (rec.InstanceUUID != "" && rec.InstanceUUID != instanceUUID) {
			slog.Warn("PID 文件归属不符，保留记录等待核对", "path", pidPath)
			continue
		}
		wrapperAlive, err := m.probePID(rec.WrapperPID)
		if err != nil || rec.WrapperPID <= 0 {
			slog.Warn("无法确认 wrapper 进程状态，保留记录等待核对", "instanceId", instanceUUID, "wrapperPid", rec.WrapperPID, "error", err)
			continue
		}

		// wrapper 不存活：先看 Java 是否还在。
		if !wrapperAlive {
			// wrapper 已死但 Java 仍活：**启动期不再强杀**（语义修订）。
			//
			// 旧行为按 PID 记录强杀 Java 树，理由是「wrapper 一走就再没人能
			// stop 它，活着的 Java 会占着服务端口与 Paper session.lock，面板显示 STOPPED 却
			// 再也起不来」。真机事故（2026-09-23）证明该强杀会直接打断正在服务的服务器：换二进制
			// 重启 Worker 时，一条陈旧 PID 记录即触发对在跑农场的强杀（一次 54 台）。
			// 而它原本要解决的问题已有非破坏出口：的启动冲突预检（work_dir_busy / port_free）
			// 拦住双开，漂移观测 + 接管入口把它纳入管理。
			//
			// 故与的 `warn` 默认策略同口径：**只观测、保留 PID 文件**，交由周期孤儿扫描
			// （按 policy 处置，默认 warn 仅告警）与的接管流程处理；显式 `auto` 策略仍由
			// 周期扫描负责强杀，启动路径不再有任何静默破坏。
			if rec.JavaPID > 0 && rec.JavaPID != rec.WrapperPID {
				alive, err := m.probePID(rec.JavaPID)
				if err != nil {
					slog.Warn("无法确认业务进程状态，保留记录等待核对", "instanceId", instanceUUID, "javaPid", rec.JavaPID, "error", err)
					continue
				}
				if alive {
					m.observeOrphanAtStartup(instanceUUID, rec, "startup_wrapper_gone_java_alive")
					continue
				}
			}
			m.captureDaemonOOM(instanceUUID, rec.Generation, rec.WrapperPID, 0)
			slog.Info("daemon wrapper 已不存活，清理残留", "instanceId", rec.InstanceUUID, "wrapperPid", rec.WrapperPID)
			_ = os.Remove(pidPath)
			if rec.SocketAddr != "" {
				daemon.RemoveSocket(rec.SocketAddr)
			}
			continue
		}

		// wrapper 存活：构造 daemon 策略并做**快速首拨**（语义与旧实现的首次拨号一致）。
		// WorkDir 从 PID 记录恢复，否则文件/配置操作会因空工作目录失败（open :）。
		strategy := newDaemonStrategy(m, CommandSpec{UUID: instanceUUID, WorkDir: rec.WorkDir, ProcessType: ProcessTypeDaemon, ProbePort: rec.ProbePort})
		// 首拨与后台重试需核对扫描时的同一代 wrapper，不能接收随后换入的 PID 记录。
		strategy.wrapperPID, strategy.generation = rec.WrapperPID, rec.Generation
		if err := m.dialWrapper(strategy, rec.SocketAddr); err != nil {
			// 首拨失败：不再就地阻塞重试，转入后台按配置序列继续（见 startStartupTakeoverRetries）。
			//
			// 先登记「启动接管在飞」：该实例此刻既未进入 instances 表、磁盘上又确有活进程对，
			// 运行期扫描必须在它身上让路（否则会并发拨号争抢控制连接，或把它的进程当无主进程强杀）。
			// 旧实现不需要这一步——它靠「扫描器在接管之后才启动」的时序来规避；本修复打破该时序，
			// 故改为显式声明。
			m.markTakeoverPending(instanceUUID, rec)
			pending = append(pending, startupTakeoverTask{
				instanceUUID: instanceUUID,
				rec:          rec,
				strategy:     strategy,
				firstErr:     err,
			})
			continue
		}
		if m.registerAdoptedDaemon(instanceUUID, rec, strategy) {
			recovered++
		}
	}
	if len(pending) > 0 {
		m.startStartupTakeoverRetries(pending)
	}
	return recovered, nil
}

// isolateAdoptedWrapper 把接管到的 wrapper 及其 java 子树迁出 Worker 的 systemd 单元 cgroup
// （机制与理由见 internal/worker/daemon/cgroup.go）。
//
// 为什么接管路径必须做这件事：迁移前 spawn 的 wrapper 一律留在 Worker 单元 cgroup 内，systemd
// 重启该单元时按 KillMode=control-group 向其 cgroup 内全部进程发 SIGTERM，wrapper 与 java 一起毙命。
// 新代码 spawn 的 wrapper 会自迁（wrapper.run 开头），但**已在运行**的那些只能由接管方迁移——否则
// 「部署新版本 → 重启 Worker」这一步（本缺陷的验收场景）依旧全灭。
//
// 语义边界：只改 cgroup 归属，不发任何信号、不改 PID 记录与 socket；失败仅告警保持原状，
// 因此与① 接管自动收养、orphan_scan 孤儿治理都不冲突。
func (m *Manager) isolateAdoptedWrapper(instanceUUID string, rec *daemon.PIDRecord) {
	if rec.WrapperPID <= 0 {
		return
	}
	migrate := m.recoverMigrate
	if migrate == nil {
		migrate = daemon.MigratePIDTreeToCgroup
	}
	result, err := migrate(rec.WrapperPID, instanceUUID)
	if err != nil {
		slog.Warn("接管实例的 daemon 子树迁出 Worker 单元 cgroup 失败，保持原状",
			"instanceId", instanceUUID, "wrapperPid", rec.WrapperPID, "error", err)
		m.auditOrphan("cgroup.isolate_failed", instanceUUID,
			fmt.Sprintf(`{"wrapperPid":%d,"moved":%d,"reason":"迁移调用失败"}`, rec.WrapperPID, result.Protected), false, err.Error())
		return
	}
	if result.Skipped {
		return
	}
	if result.Protected > 0 {
		slog.Info("接管的 daemon 进程已在隔离 cgroup 中",
			"instanceId", instanceUUID, "wrapperPid", rec.WrapperPID, "javaPid", rec.JavaPID, "moved", result.Protected)
		return
	}
	// 只有实际尝试过迁移、没有进程受保护且 wrapper 仍存活时才报告失败。
	if !m.pidAlive(rec.WrapperPID) {
		return
	}
	m.auditOrphan("cgroup.isolate_failed", instanceUUID,
		fmt.Sprintf(`{"wrapperPid":%d,"javaPid":%d,"moved":0,"reason":"实例未确认隔离，重启 Worker 单元可能影响该实例"}`,
			rec.WrapperPID, rec.JavaPID), false, "")
	slog.Warn("接管实例未能确认 cgroup 隔离，重启 Worker 单元可能影响该实例",
		"instanceId", instanceUUID, "wrapperPid", rec.WrapperPID)
}

// NativeGame limits the UDP probe to the registered native server and port.
func (m *Manager) NativeGame(id string, port int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	i := m.instances[id]
	return i != nil && i.StartCommand == "./bedrock_server" && port > 0 && i.ServerPort == port
}
