/**
 * Bot 管理器。
 * 负责 spawn Bot Worker 子进程（Node.js），通过 stdin/stdout JSON 行协议通信，
 * 管理 Bot 生命周期。
 *
 * 架构：Worker Node → (exec + IPC) → Bot Worker (Node.js)
 * 遵循 Bot 必须通过 Node.js 子进程 + stdin/stdout IPC。
 */

package bot

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// BotState Bot 状态。
type BotState struct {
	ID                    string  `json:"id"`
	Status                string  `json:"status"`
	Name                  string  `json:"name,omitempty"`
	Dimension             string  `json:"dimension,omitempty"`
	Health                float64 `json:"health,omitempty"`
	Food                  int     `json:"food,omitempty"`
	Position              *Vec3   `json:"position,omitempty"`
	Behavior              string  `json:"behavior,omitempty"`
	SessionID             string  `json:"sessionId,omitempty"`
	Generation            int64   `json:"generation,omitempty"`
	ConfigHash            string  `json:"configHash,omitempty"`
	WorkerEpoch           string  `json:"workerEpoch,omitempty"`
	WorkerEpochGeneration int64   `json:"workerEpochGeneration,omitempty"`
	EventSeq              int64   `json:"eventSeq,omitempty"`
	CurrentStepID         string  `json:"currentStepId,omitempty"`
	ReconnectCount        int     `json:"reconnectCount,omitempty"`
	ErrorCode             string  `json:"errorCode,omitempty"`
	LastError             string  `json:"lastError,omitempty"`
	ObservedAt            int64   `json:"observedAt,omitempty"`
}

// BotEvent Bot 事件。
type BotEvent struct {
	BotID string                 `json:"botId"`
	Type  string                 `json:"type"`
	Data  map[string]interface{} `json:"data,omitempty"`
}

// ActionEvent 是 Bot Worker 上报的类型化动作事件。
type ActionEvent struct {
	BotID            string          `json:"botId"`
	SessionID        string          `json:"sessionId"`
	Generation       int64           `json:"generation"`
	ActionRunID      string          `json:"actionRunId"`
	StepID           string          `json:"stepId"`
	Attempt          int             `json:"attempt"`
	Status           string          `json:"status"`
	ErrorCode        string          `json:"errorCode,omitempty"`
	Message          string          `json:"message,omitempty"`
	CorrelationToken string          `json:"correlationToken,omitempty"`
	Result           json.RawMessage `json:"result,omitempty"`
	DurationMS       int64           `json:"durationMs,omitempty"`
	ObservedAt       int64           `json:"observedAt,omitempty"`
}

// BotCapacitySnapshot 描述当前 bot-worker 的 fleet 准入与利用率。
type BotCapacitySnapshot struct {
	Ready                 bool
	Legacy                bool
	MaxBots               int
	ActiveBots            int
	ConnectingBots        int
	CapacityGeneration    int64
	WorkerEpoch           string
	WorkerEpochGeneration int64
	BotWorkerVersion      string
	RSSBytes              int64
	EventLoopP95Ms        float64
	DroppedEvents         int64
	Features              []string
	ObservedAt            time.Time
	UnavailableReason     string
}

// RuntimeSnapshot 是已存在 Bot Worker 的只读运行时视图。
// 它绝不启动、重启或探测子进程，供 Heartbeat 上报当前受管资源。
type RuntimeSnapshot struct {
	PID      int
	Running  bool
	Capacity BotCapacitySnapshot
	// ShardPIDs 各分片的 bot-worker 子进程 PID；单进程部署时长度 1 且等于 PID。
	// 由分片管理器填充，供运行时诊断确认「确实起了 N 个进程」。
	ShardPIDs []int
	// Shards 各分片健康与启动重试状态（仅分片管理器填充，单进程部署为 nil）。
	// 暴露它是因为「分片启动失败 → 容量永久为 0」必须能在诊断面看到具体是哪片、
	// 为什么失败、下次何时重试，而不是只看到一句笼统的容量不足（issue #102）。
	Shards []ShardHealthInfo
}

// ScriptProgress 脚本进度。
type ScriptProgress struct {
	ScriptID string `json:"scriptId"`
	BotID    string `json:"botId,omitempty"`
	Progress int    `json:"progress"`
	Total    int    `json:"total"`
	Status   string `json:"status"`
	Step     string `json:"step,omitempty"`
	Error    string `json:"error,omitempty"`
}

// BotWorkerEvent Bot Worker 发出的事件（JSON 解码目标）。
type BotWorkerEvent struct {
	Evt              string                      `json:"evt"`
	RequestID        string                      `json:"requestId,omitempty"`
	BatchID          string                      `json:"batchId,omitempty"`
	IdempotencyKey   string                      `json:"idempotencyKey,omitempty"`
	Bots             []BotState                  `json:"bots,omitempty"`
	Results          []BotItemResult             `json:"results,omitempty"`
	SignalResults    []SignalItemResult          `json:"signalResults,omitempty"`
	CommandResults   []CommandScheduleItemResult `json:"commandResults,omitempty"`
	ScheduleRunID    string                      `json:"scheduleRunId,omitempty"`
	Accepted         bool                        `json:"accepted,omitempty"`
	AlreadyReleased  bool                        `json:"alreadyReleased,omitempty"`
	AlreadyCancelled bool                        `json:"alreadyCancelled,omitempty"`
	ErrorCode        string                      `json:"errorCode,omitempty"`
	Action           *ActionEvent                `json:"action,omitempty"`
	BotID            string                      `json:"botId,omitempty"`
	Type             string                      `json:"type,omitempty"`
	Data             json.RawMessage             `json:"data,omitempty"`
	Error            string                      `json:"error,omitempty"`
	ScriptID         string                      `json:"scriptId,omitempty"`
	Progress         int                         `json:"progress,omitempty"`
	Total            int                         `json:"total,omitempty"`
	Status           string                      `json:"status,omitempty"`
	Step             string                      `json:"step,omitempty"`
	// command-schedule-result 异步 occurrence 终态。
	//
	// 【两种线上形态都必须在场】
	// Bot Worker（apps/bot-worker/src/scheduler/command-schedule.ts emitResult）是把结果字段
	// **直接平铺在事件顶层**写出 stdout 的（runUuid/botUuid/status/actionRunId…），
	// 没有 data、也没有 commandScheduleResult 包裹。此前 Go 只声明了 CommandResult 与 Data，
	// 于是 TS 的实际输出解码后这些字段全部丢失，Fleet 侧收到 0 个终态事件。
	// 下面这组扁平字段用于接住那条路径；CommandResult/Data 保留以兼容内嵌形态。
	RunID      string `json:"runId,omitempty"`
	RunUUID    string `json:"runUuid,omitempty"`
	BotUUID    string `json:"botUuid,omitempty"`
	Generation int64  `json:"generation,omitempty"`
	StepID     string `json:"stepId,omitempty"`
	// ScheduleRunID 已在上方（cancel 事件共用）声明，此处不重复定义。
	ActionRunID           string                        `json:"actionRunId,omitempty"`
	Message               string                        `json:"message,omitempty"`
	CorrelationToken      string                        `json:"correlationToken,omitempty"`
	CommandID             string                        `json:"commandId,omitempty"`
	Occurrence            int                           `json:"occurrence,omitempty"`
	Attempt               int                           `json:"attempt,omitempty"`
	DurationMs            int64                         `json:"durationMs,omitempty"`
	ObservedAtUnixMs      int64                         `json:"observedAtUnixMs,omitempty"`
	PlannedAtUnixMs       int64                         `json:"plannedAtUnixMs,omitempty"`
	SentAtUnixMs          *int64                        `json:"sentAtUnixMs,omitempty"`
	AttemptErrors         []CommandAttemptError         `json:"attemptErrors,omitempty"`
	CommandResult         *CommandScheduleResultPayload `json:"commandScheduleResult,omitempty"`
	WorkerEpoch           string                        `json:"workerEpoch,omitempty"`
	WorkerEpochGeneration int64                         `json:"workerEpochGeneration,omitempty"`
	BotWorkerVersion      string                        `json:"botWorkerVersion,omitempty"`
	MaxBots               int                           `json:"maxBots,omitempty"`
	Features              []string                      `json:"features,omitempty"`
	ActiveBots            int                           `json:"activeBots,omitempty"`
	ConnectingBots        int                           `json:"connectingBots,omitempty"`
	RSSBytes              int64                         `json:"rssBytes,omitempty"`
	EventLoopP95Ms        float64                       `json:"eventLoopP95Ms,omitempty"`
	DroppedEvents         int64                         `json:"droppedEvents,omitempty"`
	CapacityGeneration    int64                         `json:"capacityGeneration,omitempty"`
	// ShardIndex 事件来自哪个 bot-worker 分片；单进程部署恒为 0。
	// 由分片管理器在分发前补写，便于排障时区分事件来源。
	ShardIndex int `json:"shardIndex,omitempty"`
}

// CommandScheduleResultPayload 是 Bot Worker 异步 command-schedule-result 事件载荷。
type CommandScheduleResultPayload struct {
	RunID            string                `json:"runId"`
	RunUUID          string                `json:"runUuid"`
	BotUUID          string                `json:"botUuid"`
	Generation       int64                 `json:"generation"`
	StepID           string                `json:"stepId"`
	ScheduleRunID    string                `json:"scheduleRunId"`
	ActionRunID      string                `json:"actionRunId"`
	CorrelationToken string                `json:"correlationToken"`
	CommandID        string                `json:"commandId"`
	Occurrence       int                   `json:"occurrence"`
	Attempt          int                   `json:"attempt"`
	DurationMs       int64                 `json:"durationMs"`
	ObservedAtUnixMs int64                 `json:"observedAtUnixMs"`
	Status           string                `json:"status"`
	PlannedAtUnixMs  int64                 `json:"plannedAtUnixMs"`
	SentAtUnixMs     *int64                `json:"sentAtUnixMs,omitempty"`
	ErrorCode        string                `json:"errorCode,omitempty"`
	Message          string                `json:"message,omitempty"`
	AttemptErrors    []CommandAttemptError `json:"attemptErrors,omitempty"`
}

// CommandAttemptError 是单次失败尝试的摘要，最多保留 2 条。
type CommandAttemptError struct {
	Attempt          int    `json:"attempt"`
	ErrorCode        string `json:"errorCode"`
	Message          string `json:"message"`
	ObservedAtUnixMs int64  `json:"observedAtUnixMs"`
}

// EventCallback 事件回调函数。
type EventCallback func(event *BotWorkerEvent)

type pendingRequestResult struct {
	event *BotWorkerEvent
	err   error
}

const eventSubscriberQueueLimit = 4096

type eventSubscriber struct {
	mu              sync.Mutex
	out             chan *BotWorkerEvent
	wake            chan struct{}
	done            chan struct{}
	stopped         chan struct{}
	stopOnce        sync.Once
	queue           []*BotWorkerEvent
	limit           int
	dropNonReliable bool // worker-exit 后丢弃尚未送出的 runtime 事件
}

func newEventSubscriber(buffer int) *eventSubscriber {
	limit := eventSubscriberQueueLimit
	if buffer > limit {
		limit = buffer
	}
	subscriber := &eventSubscriber{
		out: make(chan *BotWorkerEvent, buffer), wake: make(chan struct{}, 1),
		done: make(chan struct{}), stopped: make(chan struct{}), limit: limit,
	}
	go subscriber.run()
	return subscriber
}

func (s *eventSubscriber) run() {
	defer close(s.stopped)
	defer close(s.out)
	for {
		event := s.next()
		if event == nil {
			select {
			case <-s.wake:
				continue
			case <-s.done:
				return
			}
		}
		// 已取出但尚未送出的 runtime 事件，在 worker-exit 后必须丢弃，避免占满缓冲并挡住退出信号。
		if s.shouldDropInFlight(event) {
			continue
		}
		select {
		case s.out <- event:
		case <-s.done:
			return
		}
	}
}

func (s *eventSubscriber) shouldDropInFlight(event *BotWorkerEvent) bool {
	if isReliableBotEvent(event) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropNonReliable
}

func (s *eventSubscriber) next() *BotWorkerEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return nil
	}
	event := s.queue[0]
	s.queue[0] = nil
	s.queue = s.queue[1:]
	return event
}

func (s *eventSubscriber) enqueue(event *BotWorkerEvent) bool {
	select {
	case <-s.done:
		return false
	default:
	}
	bufferedReliable := s.drainBufferedForExit(event)
	s.mu.Lock()
	if len(bufferedReliable) > 0 {
		s.queue = append(bufferedReliable, s.queue...)
	}
	if event != nil && event.Evt == "worker-exit" {
		s.dropNonReliable = true
		s.dropQueuedRuntimeLocked()
	}
	accepted := s.enqueueLocked(event)
	s.mu.Unlock()
	if accepted {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return accepted
}

func (s *eventSubscriber) drainBufferedForExit(event *BotWorkerEvent) []*BotWorkerEvent {
	if event == nil || event.Evt != "worker-exit" {
		return nil
	}
	retained := make([]*BotWorkerEvent, 0, cap(s.out))
	for {
		select {
		case buffered, ok := <-s.out:
			if !ok {
				return retained
			}
			if buffered != nil && buffered.Evt == "action-event" {
				retained = append(retained, buffered)
			}
		default:
			return retained
		}
	}
}

func (s *eventSubscriber) dropQueuedRuntimeLocked() {
	retained := s.queue[:0]
	for _, queued := range s.queue {
		if isReliableBotEvent(queued) {
			retained = append(retained, queued)
		}
	}
	for i := len(retained); i < len(s.queue); i++ {
		s.queue[i] = nil
	}
	s.queue = retained
}

func (s *eventSubscriber) enqueueLocked(event *BotWorkerEvent) bool {
	if !isReliableBotEvent(event) && s.mergeRuntimeLocked(event) {
		return true
	}
	if len(s.queue) < s.limit {
		s.queue = append(s.queue, event)
		return true
	}
	if !isReliableBotEvent(event) {
		return true
	}
	for i, queued := range s.queue {
		if !isReliableBotEvent(queued) {
			copy(s.queue[i:], s.queue[i+1:])
			s.queue[len(s.queue)-1] = event
			return true
		}
	}
	return false
}

func (s *eventSubscriber) mergeRuntimeLocked(event *BotWorkerEvent) bool {
	if event == nil || (event.Evt != "bot-state" && event.Evt != "heartbeat") {
		return false
	}
	for i := len(s.queue) - 1; i >= 0; i-- {
		if s.queue[i] != nil && s.queue[i].Evt == event.Evt {
			s.queue[i] = event
			return true
		}
	}
	return false
}

func (s *eventSubscriber) abort() {
	s.stopOnce.Do(func() { close(s.done) })
}

func (s *eventSubscriber) stop() {
	s.abort()
	<-s.stopped
}

func isReliableBotEvent(event *BotWorkerEvent) bool {
	return event != nil && (event.Evt == "action-event" || event.Evt == "worker-exit")
}

// desiredAssignment 是本节点内存中的 Bot 期望 assignment（Worker 重启后丢失由 CP reconcile）。
type desiredAssignment struct {
	Config       BotConfig
	DesiredState string // running/stopped
	Generation   int64
}

// Manager Bot 管理器。
// spawn 一个 Bot Worker 子进程，通过 stdin/stdout JSON 行协议通信。
type Manager struct {
	mu                     sync.Mutex
	writeMu                sync.Mutex
	cmd                    *exec.Cmd
	stdin                  *json.Encoder
	stdinPipe              io.Closer
	stdout                 *bufio.Scanner
	activeReaderGeneration int64
	running                bool
	stopping               bool
	cancel                 context.CancelFunc
	waitDone               chan struct{} // 本代子进程 Wait 归来即关闭（单一 waiter，Stop 复用）
	bots                   map[string]*BotState
	// desired 本节点期望 Bot 集合；bot-worker 崩溃后据此重放。
	desired        map[string]*desiredAssignment
	onEvent        EventCallback
	eventSubs      map[uint64]*eventSubscriber
	nextSubID      uint64
	pending        map[string]chan pendingRequestResult
	requestTimeout time.Duration
	capacity       BotCapacitySnapshot
	readyCh        chan struct{}
	prewarm        int
	botWorker      string        // bot-worker 脚本路径
	nodeRes        *NodeResolver // node 可执行解析器（：托管/扫描 Node 优先，回退 PATH）
	extraEnv       []string      // spawn 追加环境（：NODE_PATH 仅作 CJS 兜底）
	// prepareSpawn 在依赖预检前刷新受控 dist 的 ESM node_modules 链接。
	prepareSpawn func(distDir string) error
	// depsPrecheck spawn 前只按 ESM 可见路径检查依赖，避免裸全局根误放行。
	depsPrecheck func(distDir string) error
	// 崩溃自动恢复：连续 5 次/5 分钟开路 60 秒。
	crashTimes       []time.Time
	circuitOpenUntil time.Time
	autoRestarting   bool
	// 原生客户端模式：mode=grpc 时启用 gRPC 一等契约传输（binaryPath 为 bot-worker 二进制）。
	mode       string
	binaryPath string
	shardIndex int
	transport  *grpcTransport
	// startFn 可注入，便于测试崩溃重放而不真实 spawn。
	startFn func(ctx context.Context) error
	// rootCtx 供后台自动重拉使用；Stop 时取消。
	rootCtx    context.Context
	rootCancel context.CancelFunc
}

// 崩溃熔断参数。
const (
	botWorkerCrashWindow       = 5 * time.Minute
	botWorkerCrashThreshold    = 5
	botWorkerCircuitOpenPeriod = 60 * time.Second
	botWorkerReplayBatchSize   = 50
)

// stderrTailLimit 子进程 stderr 尾巴保留上限（崩溃取证用，防无界增长）。
const stderrTailLimit = 4 * 1024

// tailBuffer 只保留最后 limit 字节的写入缓冲（并发安全）。
type tailBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.limit {
		t.buf = t.buf[len(t.buf)-t.limit:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// ManagerConfig 管理器配置。
type ManagerConfig struct {
	BotWorkerPath string // bot-worker 入口脚本路径（dist/index.js）
	PrewarmCount  int    // 预热 Bot 数量
	// NodePath 显式指定 spawn 用的 node 可执行（V1 无 UI/配置面，仅留结构）。
	NodePath string
	// NodeResolver 可注入的 node 解析器（测试/后续 CP 下发接入点）；
	// nil 时按 NodePath + 本地扫描构造默认解析器。
	NodeResolver *NodeResolver
	// ExtraEnv spawn 时在继承环境上追加的变量（：NODE_PATH 仅作 CJS 兜底）。
	ExtraEnv []string
	// PrepareSpawn 在依赖预检前准备当前入口目录；受控 dist 用它刷新 node_modules 链接。
	PrepareSpawn func(distDir string) error
	// DepsPrecheck spawn 前按 ESM 可见路径预检依赖；nil 时不预检（测试/旧行为）。
	DepsPrecheck func(distDir string) error
	// RequestTimeout 同步 IPC 请求等待逐项回执的超时；零值使用 10 秒。
	RequestTimeout time.Duration
	// ShardIndex 分片下标（非分片场景为 0）：grpc 轨 unix socket 路径的区分维度——
	// 同 worker 进程内各分片 generation 序列相同，仅靠 pid+generation 会路径碰撞，
	// 两片 bind 同一 socket 后 worker 双连接落进同一子进程，分片退化成单点。
	ShardIndex int
	// Mode 传输轨：空/node-ipc=stdin/stdout JSON 行协议（默认）；grpc 为原生客户端模式。
	Mode string
	// BinaryPath grpc 轨 bot-worker 二进制路径（node-ipc 轨忽略）。
	BinaryPath string
}

// NewManager 创建 Bot 管理器。
func NewManager(config ManagerConfig) *Manager {
	resolver := config.NodeResolver
	if resolver == nil {
		resolver = NewNodeResolver(config.NodePath, nil)
	}
	requestTimeout := config.RequestTimeout
	if requestTimeout <= 0 {
		requestTimeout = 10 * time.Second
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	m := &Manager{
		bots:           make(map[string]*BotState),
		desired:        make(map[string]*desiredAssignment),
		eventSubs:      make(map[uint64]*eventSubscriber),
		pending:        make(map[string]chan pendingRequestResult),
		requestTimeout: requestTimeout,
		capacity: BotCapacitySnapshot{
			Legacy:                true,
			MaxBots:               50,
			CapacityGeneration:    1,
			WorkerEpochGeneration: 0,
			ObservedAt:            time.Now(),
			UnavailableReason:     "bot-worker 尚未就绪",
		},
		readyCh:      make(chan struct{}),
		prewarm:      config.PrewarmCount,
		botWorker:    config.BotWorkerPath,
		nodeRes:      resolver,
		extraEnv:     config.ExtraEnv,
		prepareSpawn: config.PrepareSpawn,
		depsPrecheck: config.DepsPrecheck,
		mode:         config.Mode,
		binaryPath:   config.BinaryPath,
		shardIndex:   config.ShardIndex,
		rootCtx:      rootCtx,
		rootCancel:   rootCancel,
	}
	m.startFn = m.Start
	return m
}

// SetBotWorkerPath 运行时更新 bot-worker 入口脚本路径（：自愈下发完成后切到数据根物化副本）。
// 只影响下一次 spawn；已运行的子进程不打扰。
func (m *Manager) SetBotWorkerPath(p string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.botWorker = p
}

// SetEventCallback 设置事件回调。
func (m *Manager) SetEventCallback(cb EventCallback) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onEvent = cb
}

// SubscribeEvents 订阅 Bot Worker 事件。
// 每个订阅者使用单一有界泵：runtime 可合并/丢旧，action/退出事件优先保留，不反压 stdout。
func (m *Manager) SubscribeEvents(buffer int) (<-chan *BotWorkerEvent, func()) {
	if buffer <= 0 {
		buffer = 1
	}
	subscriber := newEventSubscriber(buffer)

	m.mu.Lock()
	if m.eventSubs == nil {
		m.eventSubs = make(map[uint64]*eventSubscriber)
	}
	id := m.nextSubID
	m.nextSubID++
	m.eventSubs[id] = subscriber
	m.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			m.mu.Lock()
			sub, ok := m.eventSubs[id]
			if ok {
				delete(m.eventSubs, id)
			}
			m.mu.Unlock()
			if ok {
				sub.stop()
			}
		})
	}
	return subscriber.out, cancel
}

// Start 启动 Bot Worker 子进程。
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.running {
		return fmt.Errorf("Bot 管理器已在运行")
	}

	if m.mode != "grpc" {
		// node-ipc 轨专属：受控 dist 准备与 mineflayer 依赖预检（grpc 轨无 node 依赖）。
		distDir := filepath.Dir(m.botWorker)
		if m.prepareSpawn != nil {
			if err := m.prepareSpawn(distDir); err != nil {
				return fmt.Errorf("准备 Bot Worker 运行时失败: %w", err)
			}
		}
		// mineflayer 不随 dist 分发；链接刷新后再按 ESM 实际可见路径预检，
		// 避免裸受控根完整但入口仍指向旧根时误放行。
		if m.depsPrecheck != nil {
			if err := m.depsPrecheck(distDir); err != nil {
				return err
			}
		}
	}

	m.capacity.WorkerEpochGeneration++
	m.capacity.Ready = false
	m.capacity.ActiveBots = 0
	m.capacity.ConnectingBots = 0
	m.capacity.UnavailableReason = "bot-worker 正在启动"
	m.capacity.ObservedAt = time.Now()
	m.bumpCapacityGenerationLocked(0)
	m.readyCh = make(chan struct{})

	if m.mode == "grpc" {
		return m.startGRPCLocked(ctx)
	}

	args := []string{m.botWorker, fmt.Sprintf("--worker-epoch-generation=%d", m.capacity.WorkerEpochGeneration)}
	if m.prewarm > 0 {
		args = append(args, fmt.Sprintf("--prewarm=%d", m.prewarm))
	}

	// 三类来源都先真实探测并强制最低版本；只有成功解析才缓存。
	res, err := m.nodeRes.Resolve()
	if err != nil {
		return err
	}
	childCtx, cancel := context.WithCancel(ctx)
	stderrTail, spawnErr := m.spawnLocked(childCtx, res.Path, args)
	if spawnErr != nil {
		// 探测与 spawn 间仍可能发生删除/移动；清缓存重扫后固定重试一次。
		// PATH 来源文本可能仍是 "node"，但实际解析到的可执行已经变化，不能只比较字符串路径。
		retry, refreshErr := m.nodeRes.Refresh()
		if refreshErr != nil {
			cancel()
			return fmt.Errorf("%w；重扫 Node.js 失败: %v", spawnErr, refreshErr)
		}
		slog.Warn("Bot Worker 启动失败，重扫 Node.js 后重试",
			"error", spawnErr, "node", retry.Path, "nodeVersion", retry.Version, "nodeSource", retry.Source)
		res = retry
		stderrTail, spawnErr = m.spawnLocked(childCtx, res.Path, args)
	}
	if spawnErr != nil {
		cancel()
		return spawnErr
	}

	m.cancel = cancel
	m.running = true
	m.activeReaderGeneration = m.capacity.WorkerEpochGeneration
	m.waitDone = make(chan struct{})
	slog.Info("Bot Worker 已启动",
		"pid", m.cmd.Process.Pid, "node", res.Path, "nodeVersion", res.Version, "nodeSource", res.Source)

	// 启动事件读取循环；固定绑定本代 scanner 与本地世代，旧 reader 的迟到事件一律丢弃。
	go m.readLoop(m.stdout, m.activeReaderGeneration)
	// 单一 waiter：子进程退出（崩溃/被杀/正常）即归位 running=false，
	// 使 ensureBotManager 懒重拉恢复生效；否则后续 IPC 全部写入死管道、Bot 永卡 connecting。
	go m.waitChild(m.cmd, m.waitDone, stderrTail)

	return nil
}

// grpcSocketPath unix socket 路径：pid+分片下标+世代三元组保证唯一——
// 分片维度缺失曾致两片同路径 bind 碰撞（worker 双连接落入同一子进程）。
func grpcSocketPath(pid, shardIndex int, generation int64) string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("jm-bw-%d-%d-%d.sock", pid, shardIndex, generation))
}

// startGRPCLocked grpc 轨启动：直接 spawn 二进制+unix socket 拨号（须持有 m.mu）。
// 与 node-ipc 轨的差异：无 node 解析/依赖预检（无 node 依赖）；无 readLoop——
// 事件经 transport 流消费注入同一收敛路径；stdout/stderr 全进取证尾巴（日志解放红利）。
func (m *Manager) startGRPCLocked(ctx context.Context) error {
	if m.binaryPath == "" {
		return fmt.Errorf("grpc 轨未配置 bot_worker.binary")
	}
	generation := m.capacity.WorkerEpochGeneration
	dir, err := os.MkdirTemp("", "jm-bw-")
	if err != nil {
		return fmt.Errorf("创建 Bot 通信目录失败: %w", err)
	}
	socketPath := filepath.Join(dir, filepath.Base(grpcSocketPath(os.Getpid(), m.shardIndex, generation)))
	cleanup := func() { _ = os.Remove(socketPath); _ = os.Remove(dir) }
	if len(socketPath) >= 104 {
		cleanup()
		return fmt.Errorf("Bot 通信套接字路径过长，请设置较短的临时目录")
	}

	args := []string{
		fmt.Sprintf("--grpc-socket=%s", socketPath),
		fmt.Sprintf("--worker-epoch-generation=%d", generation),
	}
	childCtx, cancel := context.WithCancel(ctx)
	stderrTail, spawnErr := m.spawnGRPCLocked(childCtx, m.binaryPath, args)
	if spawnErr != nil {
		cleanup()
		cancel()
		return spawnErr
	}

	m.cancel = cancel
	m.running = true
	m.activeReaderGeneration = generation
	m.waitDone = make(chan struct{})
	slog.Info("Bot Worker 已启动（grpc 轨）", "pid", m.cmd.Process.Pid, "binary", m.binaryPath, "socket", socketPath)

	// 拨号+事件流建立：注入回调绑定本代（旧代流断开不得冲掉新代状态）。
	expectedGeneration := generation
	inject := func(evt *BotWorkerEvent) {
		m.handleReaderEvent(evt, nil, expectedGeneration)
	}
	unhealthy := func(reason string) {
		slog.Warn("gRPC bot-worker 传输不健康，隔离并终止 child", "reason", reason, "generation", expectedGeneration)
		m.mu.Lock()
		if m.activeReaderGeneration == expectedGeneration && m.cmd != nil && m.cmd.Process != nil {
			_ = m.cmd.Process.Kill()
		}
		m.mu.Unlock()
	}
	child, done := m.cmd, m.waitDone
	go func() { defer cleanup(); m.waitChild(child, done, stderrTail) }()
	transport, err := dialGRPCBotWorker(socketPath, generation, inject, unhealthy)
	if err != nil {
		m.running = false
		cancel()
		return err
	}
	m.transport = transport
	return nil
}

// spawnGRPCLocked spawn grpc 轨子进程：无 stdin/stdout 协议管道——
// stdout 与 stderr 合并进取证尾巴（grpc 轨 stdout 不再是协议通道，可自由输出日志）。
func (m *Manager) spawnGRPCLocked(ctx context.Context, binaryPath string, args []string) (*tailBuffer, error) {
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	if len(m.extraEnv) > 0 {
		cmd.Env = append(os.Environ(), m.extraEnv...)
	}
	stderrTail := &tailBuffer{limit: stderrTailLimit}
	cmd.Stderr = stderrTail
	cmd.Stdout = stderrTail
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 Bot Worker（grpc 轨）失败: %w", err)
	}
	m.cmd = cmd
	return stderrTail, nil
}

// spawnLocked 用指定 node 可执行拉起 bot-worker 子进程并接好 stdio（须持有 m.mu）。
// 失败不留半成品：exec.Cmd.Start 出错时会自行关闭已建管道，Manager 状态由调用方决定是否重试。
func (m *Manager) spawnLocked(ctx context.Context, nodePath string, args []string) (*tailBuffer, error) {
	cmd := exec.CommandContext(ctx, nodePath, args...)
	if len(m.extraEnv) > 0 {
		cmd.Env = append(os.Environ(), m.extraEnv...)
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("创建 stdin 管道失败: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("创建 stdout 管道失败: %w", err)
	}

	// 捕获 stderr 尾巴：子进程崩溃时留取证现场（此前直接丢弃，死因不可查）。
	stderrTail := &tailBuffer{limit: stderrTailLimit}
	cmd.Stderr = stderrTail

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 Bot Worker 失败: %w", err)
	}

	m.cmd = cmd
	m.stdin = json.NewEncoder(stdin)
	m.stdinPipe = stdin
	m.stdout = bufio.NewScanner(stdout)
	// 增大扫描缓冲区，避免长行被截断
	m.stdout.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	return stderrTail, nil
}

// waitChild 等待子进程退出并归位运行态（本代 cmd 的唯一 Wait 调用方）。
func (m *Manager) waitChild(cmd *exec.Cmd, done chan struct{}, stderrTail *tailBuffer) {
	err := cmd.Wait()

	m.mu.Lock()
	// 代际守卫：仅当仍是本代子进程时归位，避免旧代 Wait 迟到冲掉重拉后的新状态。
	current := m.cmd == cmd
	wasRunning := m.running
	wasStopping := m.stopping
	var exitEvent *BotWorkerEvent
	var cb EventCallback
	var shouldAutoRestart bool
	if current {
		// 崩溃前把 desired running 的内存 runtime 标 disconnected，避免幽灵 connected。
		m.markDesiredDisconnectedLocked("worker-crashed")
		exitEvent, cb = m.invalidateRuntimeLocked("bot-worker 进程已退出", fmt.Errorf("Bot Worker 进程已退出"))
		m.cmd = nil
		m.stdin = nil
		m.stdinPipe = nil
		m.stdout = nil
		m.cancel = nil
		shouldAutoRestart = wasRunning && !wasStopping && m.hasDesiredRunningLocked()
		if shouldAutoRestart {
			m.recordCrashLocked()
		}
		if m.transport != nil {
			m.transport.close()
			m.transport = nil
		}
	}
	m.mu.Unlock()
	close(done)

	if cb != nil {
		cb(exitEvent)
	}
	if current && wasRunning && !wasStopping {
		// 非 Stop 主动收束的退出（崩溃/自亡）：留取证日志，并尝试自动重拉+重放。
		slog.Error("Bot Worker 子进程意外退出",
			"error", err, "stderrTail", stderrTail.String(), "autoRestart", shouldAutoRestart)
		if shouldAutoRestart {
			m.scheduleAutoRestart()
		}
	}
}

// markDesiredDisconnectedLocked 将 desired running Bot 的本地 runtime 标为 disconnected。
func (m *Manager) markDesiredDisconnectedLocked(errorCode string) {
	for botID, assignment := range m.desired {
		if assignment == nil || assignment.DesiredState != "running" {
			continue
		}
		state, ok := m.bots[botID]
		if !ok {
			copyState := BotState{
				ID: botID, Status: "disconnected", Name: assignment.Config.Name,
				SessionID: assignment.Config.SessionID, Generation: assignment.Generation,
				ConfigHash: assignment.Config.ConfigHash, ErrorCode: errorCode,
				LastError: "bot-worker 子进程崩溃", ObservedAt: time.Now().UnixMilli(),
			}
			m.bots[botID] = &copyState
			continue
		}
		state.Status = "disconnected"
		state.ErrorCode = errorCode
		state.LastError = "bot-worker 子进程崩溃"
		state.ObservedAt = time.Now().UnixMilli()
	}
}

func (m *Manager) hasDesiredRunningLocked() bool {
	for _, item := range m.desired {
		if item != nil && item.DesiredState == "running" {
			return true
		}
	}
	return false
}

func (m *Manager) recordCrashLocked() {
	now := time.Now()
	m.crashTimes = append(m.crashTimes, now)
	// 仅保留窗口内记录。
	cutoff := now.Add(-botWorkerCrashWindow)
	kept := m.crashTimes[:0]
	for _, ts := range m.crashTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	m.crashTimes = kept
	if len(m.crashTimes) >= botWorkerCrashThreshold {
		m.circuitOpenUntil = now.Add(botWorkerCircuitOpenPeriod)
		m.capacity.UnavailableReason = "bot-worker 连续崩溃，熔断开启"
		slog.Error("Bot Worker 连续崩溃触发熔断",
			"count", len(m.crashTimes), "openFor", botWorkerCircuitOpenPeriod)
	}
}

// scheduleAutoRestart 在后台按退避重拉 bot-worker 并重放 desired running。
func (m *Manager) scheduleAutoRestart() {
	m.mu.Lock()
	if m.autoRestarting || m.stopping {
		m.mu.Unlock()
		return
	}
	m.autoRestarting = true
	rootCtx := m.rootCtx
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			m.autoRestarting = false
			m.mu.Unlock()
		}()
		m.runAutoRestart(rootCtx)
	}()
}

func (m *Manager) runAutoRestart(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	for attempt := 0; attempt < 8; attempt++ {
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		stopping := m.stopping
		openUntil := m.circuitOpenUntil
		m.mu.Unlock()
		if stopping {
			return
		}
		if !openUntil.IsZero() {
			wait := time.Until(openUntil)
			if wait > 0 {
				slog.Warn("Bot Worker 熔断中，等待后重试", "wait", wait)
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		}
		// 指数退避启动：0.5s,1s,2s... 上限 30s（首次 attempt=0 立即）。
		if attempt > 0 {
			delay := time.Duration(1<<min(attempt-1, 5)) * 500 * time.Millisecond
			if delay > 30*time.Second {
				delay = 30 * time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		start := m.startFn
		if start == nil {
			start = m.Start
		}
		if err := start(ctx); err != nil {
			// 已在运行时视为可继续等 ready。
			if !strings.Contains(err.Error(), "已在运行") {
				slog.Warn("自动重拉 Bot Worker 失败", "attempt", attempt+1, "error", err)
				continue
			}
		}
		readyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		readyErr := m.WaitReady(readyCtx)
		cancel()
		if readyErr != nil {
			slog.Warn("自动重拉后等待 worker-ready 失败", "error", readyErr)
			continue
		}
		if err := m.replayDesiredRunning(ctx); err != nil {
			slog.Warn("重放 desired Bot 失败", "error", err)
			// 重放失败仍结束本轮；后续 CP reconcile 可补偿。
		}
		return
	}
	slog.Error("Bot Worker 自动重拉达到次数上限，等待 CP reconcile 或人工介入")
}

// replayDesiredRunning 按 batch≤50 重放 desired running，idempotencyKey=replay:<epoch>:<batch>。
func (m *Manager) replayDesiredRunning(ctx context.Context) error {
	m.mu.Lock()
	configs := make([]BotConfig, 0, len(m.desired))
	for _, item := range m.desired {
		if item == nil || item.DesiredState != "running" {
			continue
		}
		configs = append(configs, item.Config)
	}
	epoch := m.capacity.WorkerEpoch
	if epoch == "" {
		epoch = fmt.Sprintf("gen-%d", m.capacity.WorkerEpochGeneration)
	}
	m.mu.Unlock()
	if len(configs) == 0 {
		return nil
	}
	sort.Slice(configs, func(i, j int) bool { return configs[i].ID < configs[j].ID })
	var errs []error
	for start := 0; start < len(configs); start += botWorkerReplayBatchSize {
		end := min(start+botWorkerReplayBatchSize, len(configs))
		chunk := configs[start:end]
		batchOrdinal := start/botWorkerReplayBatchSize + 1
		requestID := fmt.Sprintf("replay-%s-%d", epoch, batchOrdinal)
		idempotencyKey := fmt.Sprintf("replay:%s:%d", epoch, batchOrdinal)
		batchID := fmt.Sprintf("replay-batch-%s-%d", epoch, batchOrdinal)
		if _, err := m.sendRequest(ctx, requestID, CreateBotsCommand{
			Cmd: "create-bots", RequestID: requestID, BatchID: batchID,
			IdempotencyKey: idempotencyKey, Bots: chunk,
		}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) invalidateRuntimeLocked(reason string, pendingErr error) (*BotWorkerEvent, EventCallback) {
	epoch := m.capacity.WorkerEpoch
	generation := m.capacity.WorkerEpochGeneration
	m.running = false
	m.stopping = false
	m.activeReaderGeneration = 0
	m.bots = make(map[string]*BotState)
	m.capacity.Ready = false
	m.capacity.Legacy = true
	m.capacity.ActiveBots = 0
	m.capacity.ConnectingBots = 0
	m.capacity.WorkerEpoch = ""
	m.capacity.BotWorkerVersion = ""
	m.capacity.RSSBytes = 0
	m.capacity.EventLoopP95Ms = 0
	m.capacity.DroppedEvents = 0
	m.capacity.Features = nil
	m.capacity.UnavailableReason = reason
	m.capacity.ObservedAt = time.Now()
	m.bumpCapacityGenerationLocked(0)
	m.failPendingLocked(pendingErr)
	m.closeReadySignalLocked()

	event := &BotWorkerEvent{
		Evt: "worker-exit", Error: reason,
		WorkerEpoch: epoch, WorkerEpochGeneration: generation,
	}
	m.dispatchTerminalEventLocked(event)
	return event, m.onEvent
}

// Stop 停止 Bot 管理器和 Bot Worker 子进程。
func (m *Manager) Stop() {
	m.mu.Lock()
	if m.rootCancel != nil {
		// 取消后台自动重拉，防止 stop 后复活。
		m.rootCancel()
	}
	if !m.running || m.stopping {
		m.mu.Unlock()
		return
	}
	m.stopping = true
	cancel, done, cmd := m.cancel, m.waitDone, m.cmd
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	// 等待 waitChild（唯一 Wait 调用方）确认子进程退出，超时兜底强杀。
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		if cmd != nil && cmd.Process != nil {
			if err := cmd.Process.Kill(); err != nil {
				slog.Warn("强制终止超时的 Bot Worker 失败", "error", err)
			}
		}
		<-done
	}

	slog.Info("Bot Worker 已停止")
}

// IsRunning 是否在运行。
func (m *Manager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

var errBotWriterReplaced = errors.New("Bot Worker stdin 已失效")

// hasWriterLocked 传输无关写者就绪判据（须持有 m.mu）。
func (m *Manager) hasWriterLocked() bool {
	if m.mode == "grpc" {
		return m.transport != nil
	}
	return m.stdin != nil
}

// sendCommand 向 Bot Worker 发送命令。
func (m *Manager) sendCommand(cmd interface{}) error {
	m.mu.Lock()
	if !m.running || !m.hasWriterLocked() {
		m.mu.Unlock()
		return fmt.Errorf("Bot Worker 未运行")
	}
	generation, encoder, timeout := m.activeReaderGeneration, m.stdin, m.requestTimeout
	m.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	writeDone := m.startWrite(generation, encoder, cmd)
	select {
	case err := <-writeDone:
		return err
	case <-timer.C:
		if err, completed := pollWrite(writeDone); completed {
			return err
		}
		err := fmt.Errorf("等待 Bot Worker stdin 写入超时")
		m.isolateBlockedWriter(generation, encoder, err)
		<-writeDone
		return err
	}
}

const maxPendingRequests = 1024

func (m *Manager) sendRequest(ctx context.Context, requestID string, cmd interface{}, customDeadline ...time.Duration) (*BotWorkerEvent, error) {
	if requestID == "" {
		return nil, fmt.Errorf("requestId 不能为空")
	}
	m.mu.Lock()
	if !m.running || !m.hasWriterLocked() {
		m.mu.Unlock()
		return nil, fmt.Errorf("Bot Worker 未运行")
	}
	if len(m.pending) >= maxPendingRequests {
		m.mu.Unlock()
		return nil, fmt.Errorf("Bot Worker 待处理请求过多")
	}
	if _, exists := m.pending[requestID]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("requestId 已存在: %s", requestID)
	}
	resultCh := make(chan pendingRequestResult, 1)
	m.pending[requestID] = resultCh
	generation, encoder, timeout := m.activeReaderGeneration, m.stdin, m.requestTimeout
	if len(customDeadline) > 0 && customDeadline[0] > 0 {
		timeout = customDeadline[0]
	}
	m.mu.Unlock()

	// 超时必须先于 Encode 启动，阻塞管道写也受同一 deadline 约束。
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	writeDone := m.startWrite(generation, encoder, cmd)
	select {
	case err := <-writeDone:
		if err != nil {
			if errors.Is(err, errBotWriterReplaced) {
				select {
				case result := <-resultCh:
					return result.event, result.err
				default:
				}
			}
			m.removePendingRequest(requestID, resultCh)
			if !errors.Is(err, errBotWriterReplaced) {
				m.isolateBlockedWriter(generation, encoder, err)
			}
			return nil, fmt.Errorf("写入 Bot Worker stdin 失败: %w", err)
		}
	case <-ctx.Done():
		m.removePendingRequest(requestID, resultCh)
		if !writeCompleted(writeDone) {
			// 诊断：多分片部署下曾出现启动期误隔离（片被主动 kill）。
			// 记录请求与取消原因，便于区分「调用方主动取消」与「写入真的卡住」。
			slog.Warn("IPC 请求被取消，判定 stdin 是否阻塞",
				"requestId", requestID, "ctxErr", ctx.Err(),
				"writeCompleted", writeCompleted(writeDone))
			m.isolateBlockedWriter(generation, encoder, ctx.Err())
			<-writeDone
		}
		return nil, ctx.Err()
	case <-timer.C:
		m.removePendingRequest(requestID, resultCh)
		if !writeCompleted(writeDone) {
			err := fmt.Errorf("等待 Bot Worker stdin 写入超时: requestId=%s", requestID)
			slog.Warn("IPC 请求写入超时，判定 stdin 阻塞",
				"requestId", requestID, "timeout", timeout, "generation", generation)
			m.isolateBlockedWriter(generation, encoder, err)
			<-writeDone
			return nil, err
		}
		return nil, fmt.Errorf("等待 Bot Worker 回执超时: requestId=%s", requestID)
	}

	select {
	case result := <-resultCh:
		return result.event, result.err
	case <-ctx.Done():
		m.removePendingRequest(requestID, resultCh)
		return nil, ctx.Err()
	case <-timer.C:
		m.removePendingRequest(requestID, resultCh)
		return nil, fmt.Errorf("等待 Bot Worker 回执超时: requestId=%s", requestID)
	}
}

func (m *Manager) startWrite(generation int64, encoder *json.Encoder, cmd interface{}) <-chan error {
	done := make(chan error, 1)
	go func() {
		m.writeMu.Lock()
		defer m.writeMu.Unlock()
		m.mu.Lock()
		// grpc 轨：encoder 恒 nil 不参与判等，写者为 transport（非阻塞入队 unary）。
		var transport *grpcTransport
		var current bool
		if m.mode == "grpc" {
			transport = m.transport
			current = m.running && m.activeReaderGeneration == generation && transport != nil
		} else {
			current = m.running && m.activeReaderGeneration == generation && m.stdin == encoder
		}
		m.mu.Unlock()
		if !current {
			done <- errBotWriterReplaced
			return
		}
		if m.mode == "grpc" {
			done <- transport.write(cmd)
			return
		}
		done <- encoder.Encode(cmd)
	}()
	return done
}

func pollWrite(done <-chan error) (error, bool) {
	select {
	case err := <-done:
		return err, true
	default:
		return nil, false
	}
}

func writeCompleted(done <-chan error) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (m *Manager) isolateBlockedWriter(generation int64, encoder *json.Encoder, cause error) {
	m.mu.Lock()
	if !m.running || m.activeReaderGeneration != generation || m.stdin != encoder {
		m.mu.Unlock()
		return
	}
	cmd, pipe, cancel := m.cmd, m.stdinPipe, m.cancel
	pendingErr := fmt.Errorf("Bot Worker stdin 不可用: %w", cause)
	exitEvent, cb := m.invalidateRuntimeLocked("bot-worker stdin 不可用", pendingErr)
	m.cmd, m.stdin, m.stdinPipe, m.stdout, m.cancel = nil, nil, nil, nil, nil
	if m.transport != nil {
		m.transport.close()
		m.transport = nil
	}
	m.mu.Unlock()

	if pipe != nil {
		_ = pipe.Close()
	}
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		if err := cmd.Process.Kill(); err != nil {
			slog.Warn("终止不健康的 Bot Worker 失败", "error", err)
		}
	}
	if cb != nil {
		cb(exitEvent)
	}
	slog.Warn("Bot Worker stdin 阻塞，已隔离不健康子进程", "error", cause)
}

func (m *Manager) removePendingRequest(requestID string, waiter chan pendingRequestResult) {
	m.mu.Lock()
	if m.pending[requestID] == waiter {
		delete(m.pending, requestID)
	}
	m.mu.Unlock()
}

func (m *Manager) failPendingLocked(err error) {
	for requestID, waiter := range m.pending {
		delete(m.pending, requestID)
		waiter <- pendingRequestResult{err: err}
	}
}

// PendingRequestCount 返回当前同步 IPC 等待者数量。
func (m *Manager) PendingRequestCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

// ApplyBotBatch 先按 generation 更新 desired，再发送 create-bots 并等待 batch-result。
func (m *Manager) ApplyBotBatch(ctx context.Context, requestID, batchID, idempotencyKey string, configs []BotConfig) (*BotWorkerEvent, error) {
	m.rememberDesiredRunning(configs)
	return m.sendRequest(ctx, requestID, CreateBotsCommand{
		Cmd: "create-bots", RequestID: requestID, BatchID: batchID,
		IdempotencyKey: idempotencyKey, Bots: configs,
	})
}

// StopBotBatch 先把 desired 标 stopped，再发送 stop-bots。
func (m *Manager) StopBotBatch(ctx context.Context, requestID string, botIDs []string, generation int64, reason string) (*BotWorkerEvent, error) {
	m.rememberDesiredStopped(botIDs, generation)
	return m.sendRequest(ctx, requestID, StopBotsCommand{
		Cmd: "stop-bots", RequestID: requestID, BotIds: botIDs, Generation: generation, Reason: reason,
	})
}

// rememberDesiredRunning 仅保留更高 generation 的 running assignment。
func (m *Manager) rememberDesiredRunning(configs []BotConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.desired == nil {
		m.desired = make(map[string]*desiredAssignment)
	}
	for _, config := range configs {
		if config.ID == "" {
			continue
		}
		if existing, ok := m.desired[config.ID]; ok && existing.Generation > config.Generation {
			continue
		}
		copyConfig := config
		m.desired[config.ID] = &desiredAssignment{
			Config: copyConfig, DesiredState: "running", Generation: config.Generation,
		}
	}
}

// rememberDesiredStopped 将指定 Bot 标为 stopped；generation 更旧时忽略。
func (m *Manager) rememberDesiredStopped(botIDs []string, generation int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.desired == nil {
		m.desired = make(map[string]*desiredAssignment)
	}
	for _, botID := range botIDs {
		if botID == "" {
			continue
		}
		if existing, ok := m.desired[botID]; ok {
			if generation > 0 && existing.Generation > generation {
				continue
			}
			existing.DesiredState = "stopped"
			if generation > existing.Generation {
				existing.Generation = generation
			}
			continue
		}
		m.desired[botID] = &desiredAssignment{
			Config: BotConfig{ID: botID, Generation: generation}, DesiredState: "stopped", Generation: generation,
		}
	}
}

// DesiredSnapshot 返回当前内存 desired 的副本（测试/诊断）。
func (m *Manager) DesiredSnapshot() map[string]desiredAssignment {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]desiredAssignment, len(m.desired))
	for id, item := range m.desired {
		if item == nil {
			continue
		}
		out[id] = *item
	}
	return out
}

// CircuitOpen 报告崩溃熔断是否开启。
func (m *Manager) CircuitOpen() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.circuitOpenUntil.IsZero() && time.Now().Before(m.circuitOpenUntil)
}

// SignalActions 投递通用外部动作信号并等待 signal-result。
func (m *Manager) SignalActions(ctx context.Context, requestID string, signals []ActionSignal) (*BotWorkerEvent, error) {
	return m.sendRequest(ctx, requestID, SignalActionsCommand{Cmd: "signal-actions", RequestID: requestID, Signals: signals})
}

// ApplyCommandSchedule 下发 command-schedule 并等待 command-schedule-accepted。
func (m *Manager) ApplyCommandSchedule(ctx context.Context, requestID string, cmd CommandScheduleCommand, deadline time.Duration) (*BotWorkerEvent, error) {
	cmd.RequestID = requestID
	return m.sendRequest(ctx, requestID, cmd, deadline)
}

// ReleaseCommandSchedule 下发 command-schedule-release 并等待 command-schedule-release-result。
func (m *Manager) ReleaseCommandSchedule(ctx context.Context, requestID string, cmd CommandScheduleReleaseCommand, deadline time.Duration) (*BotWorkerEvent, error) {
	cmd.RequestID = requestID
	return m.sendRequest(ctx, requestID, cmd, deadline)
}

// CancelCommandSchedule 下发 command-schedule-cancel 并等待 command-schedule-cancel-result。
func (m *Manager) CancelCommandSchedule(ctx context.Context, requestID string, cmd CommandScheduleCancelCommand, deadline time.Duration) (*BotWorkerEvent, error) {
	cmd.RequestID = requestID
	return m.sendRequest(ctx, requestID, cmd, deadline)
}

// RequestFleetSnapshot 请求 bot-worker 返回当前全部 Bot 快照。
func (m *Manager) RequestFleetSnapshot(ctx context.Context, requestID string) (*BotWorkerEvent, error) {
	return m.sendRequest(ctx, requestID, GetFleetSnapshotCommand{Cmd: "get-fleet-snapshot", RequestID: requestID})
}

// CreateBots 批量创建 Bot。
func (m *Manager) CreateBots(configs []BotConfig) error {
	return m.sendCommand(CreateBotsCommand{
		Cmd:  "create-bots",
		Bots: configs,
	})
}

// StopBots 批量停止 Bot。
func (m *Manager) StopBots(botIds []string) error {
	return m.sendCommand(StopBotsCommand{
		Cmd:    "stop-bots",
		BotIds: botIds,
	})
}

// SetBehavior 切换 Bot 行为模式。
func (m *Manager) SetBehavior(botID, behavior, target string) error {
	return m.SetBehaviorConfig(botID, behavior, target, nil)
}

// SetBehaviorConfig 将目标和配置原样交给所属客户端。
func (m *Manager) SetBehaviorConfig(botID, behavior, target string, config any) error {
	return m.sendCommand(SetBehaviorCommand{Config: config,
		Cmd:      "set-behavior",
		BotID:    botID,
		Behavior: behavior,
		Target:   target,
	})
}

// SendBotCommand 向 Bot 发送命令。
func (m *Manager) SendBotCommand(botID, command string) error {
	return m.sendCommand(SendBotCommand{
		Cmd:     "send-command",
		BotID:   botID,
		Command: command,
	})
}

// RunScript 执行脚本。
func (m *Manager) RunScript(scriptID string, steps []ScriptStep, botIds []string) error {
	return m.sendCommand(RunScriptCommand{
		Cmd:      "run-script",
		ScriptID: scriptID,
		Steps:    steps,
		BotIds:   botIds,
	})
}

// StopScript 停止脚本。
func (m *Manager) StopScript(scriptID string) error {
	return m.sendCommand(StopScriptCommand{
		Cmd:      "stop-script",
		ScriptID: scriptID,
	})
}

// GetBots 获取所有 Bot 状态。
func (m *Manager) GetBots() map[string]*BotState {
	m.mu.Lock()
	defer m.mu.Unlock()

	result := make(map[string]*BotState, len(m.bots))
	for k, v := range m.bots {
		cp := *v
		result[k] = &cp
	}
	return result
}

// CapacitySnapshot 返回当前 fleet 容量快照。
func (m *Manager) CapacitySnapshot() BotCapacitySnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := m.capacity
	result.Features = append([]string(nil), m.capacity.Features...)
	return result
}

// RuntimeSnapshot 返回当前 Bot Worker 进程与容量快照，不产生任何生命周期副作用。
func (m *Manager) RuntimeSnapshot() RuntimeSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := RuntimeSnapshot{Running: m.running, Capacity: m.capacity}
	result.Capacity.Features = append([]string(nil), m.capacity.Features...)
	if m.cmd != nil && m.cmd.Process != nil {
		result.PID = m.cmd.Process.Pid
	}
	return result
}

// WaitReady 等待 bot-worker 发出 worker-ready；老版本也会就绪但标记 Legacy。
func (m *Manager) WaitReady(ctx context.Context) error {
	m.mu.Lock()
	if m.capacity.Ready {
		m.mu.Unlock()
		return nil
	}
	if !m.running {
		reason := m.capacity.UnavailableReason
		m.mu.Unlock()
		return fmt.Errorf("Bot Worker 未运行: %s", reason)
	}
	readyCh := m.readyCh
	generation := m.capacity.WorkerEpochGeneration
	m.mu.Unlock()

	select {
	case <-readyCh:
		m.mu.Lock()
		ready := m.running && m.capacity.Ready && m.capacity.WorkerEpochGeneration == generation
		reason := m.capacity.UnavailableReason
		currentGeneration := m.capacity.WorkerEpochGeneration
		m.mu.Unlock()
		if ready {
			return nil
		}
		if currentGeneration != generation {
			return fmt.Errorf("Bot Worker 世代已切换: expected=%d actual=%d", generation, currentGeneration)
		}
		return fmt.Errorf("Bot Worker 进程已退出: %s", reason)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) closeReadySignalLocked() {
	if m.readyCh == nil {
		return
	}
	select {
	case <-m.readyCh:
	default:
		close(m.readyCh)
	}
}

// FleetSnapshot 返回指定会话或全部 Bot 的内存快照。
func (m *Manager) FleetSnapshot(sessionID string) []BotState {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]BotState, 0, len(m.bots))
	for _, state := range m.bots {
		if sessionID != "" && state.SessionID != sessionID {
			continue
		}
		copyState := *state
		if state.Position != nil {
			position := *state.Position
			copyState.Position = &position
		}
		result = append(result, copyState)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

// GetBot 获取单个 Bot 状态。
func (m *Manager) GetBot(botID string) (*BotState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.bots[botID]
	if !ok {
		return nil, false
	}
	cp := *s
	return &cp, true
}

// readLoop 读取指定子进程世代的 Bot Worker stdout 事件。
func (m *Manager) readLoop(scanner *bufio.Scanner, sourceGeneration int64) {
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}

		var event BotWorkerEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			slog.Warn("解析 Bot Worker 事件失败", "error", err, "line", line)
			continue
		}
		m.handleReaderEvent(&event, scanner, sourceGeneration)
	}

	m.mu.Lock()
	current := m.stdout == scanner && m.activeReaderGeneration == sourceGeneration
	m.mu.Unlock()
	if err := scanner.Err(); err != nil && current {
		slog.Error("Bot Worker stdout 读取错误", "error", err)
	}
}

func (m *Manager) handleReaderEvent(event *BotWorkerEvent, scanner *bufio.Scanner, sourceGeneration int64) {
	m.mu.Lock()
	if m.stdout != scanner || m.activeReaderGeneration != sourceGeneration {
		m.mu.Unlock()
		return
	}
	cb, accepted := m.handleEventLocked(event, sourceGeneration)
	m.mu.Unlock()
	if accepted && cb != nil {
		cb(event)
	}
}

// handleEvent 处理测试注入或不绑定 reader 的 Bot Worker 事件。
func (m *Manager) handleEvent(event *BotWorkerEvent) {
	m.mu.Lock()
	cb, accepted := m.handleEventLocked(event, 0)
	m.mu.Unlock()
	if accepted && cb != nil {
		cb(event)
	}
}

func (m *Manager) handleEventLocked(event *BotWorkerEvent, sourceGeneration int64) (EventCallback, bool) {
	if event == nil {
		return nil, false
	}
	if sourceGeneration > 0 && event.Evt == "worker-ready" &&
		event.WorkerEpochGeneration != 0 && event.WorkerEpochGeneration != sourceGeneration {
		return nil, false
	}
	if sourceGeneration > 0 {
		// 本地 reader 世代覆盖 JSON 值，供 Server 在广播前隔离旧 child 已排队事件。
		event.WorkerEpochGeneration = sourceGeneration
	}

	switch event.Evt {
	case "bot-state":
		accepted := event.Bots[:0]
		for i := range event.Bots {
			if state, ok := m.mergeBotState(event.Bots[i], sourceGeneration); ok {
				accepted = append(accepted, state)
			}
		}
		event.Bots = accepted
		if len(event.Bots) == 0 {
			return nil, false
		}
	case "worker-ready":
		m.applyWorkerReady(event, sourceGeneration)
	case "heartbeat":
		m.applyHeartbeat(event)
	case "fleet-snapshot-result":
		m.replaceFleetSnapshotLocked(event, sourceGeneration)
		m.completePendingLocked(event)
	case "batch-result", "signal-result",
		"command-schedule-accepted",
		"command-schedule-release-result",
		"command-schedule-cancel-result":
		m.completePendingLocked(event)
	case "bot-event", "bot-error", "script-progress", "action-event":
		// 事件直接转发给回调和订阅者。
	}

	cb := m.onEvent
	m.dispatchEventLocked(event)
	return cb, true
}

func (m *Manager) completePendingLocked(event *BotWorkerEvent) {
	if waiter, ok := m.pending[event.RequestID]; ok {
		delete(m.pending, event.RequestID)
		waiter <- pendingRequestResult{event: event}
	} else if event.RequestID != "" {
		slog.Debug("收到已超时的 Bot Worker 回执", "requestId", event.RequestID, "event", event.Evt)
	}
}

func (m *Manager) mergeBotState(state BotState, sourceGeneration int64) (BotState, bool) {
	state, ok := m.normalizeBotState(state, sourceGeneration)
	if !ok {
		return BotState{}, false
	}
	existing, exists := m.bots[state.ID]
	if exists && state.WorkerEpochGeneration < existing.WorkerEpochGeneration {
		return BotState{}, false
	}
	if exists && state.WorkerEpochGeneration == existing.WorkerEpochGeneration &&
		existing.EventSeq > 0 && state.EventSeq <= existing.EventSeq {
		return BotState{}, false
	}
	if state.Status == "stopped" || state.Status == "not_found" {
		delete(m.bots, state.ID)
		return state, true
	}
	if !exists {
		copyState := state
		m.bots[state.ID] = &copyState
		return state, true
	}
	mergeBotStateFields(existing, state)
	return state, true
}

func (m *Manager) normalizeBotState(state BotState, sourceGeneration int64) (BotState, bool) {
	if state.ID == "" {
		return BotState{}, false
	}
	if sourceGeneration > 0 {
		if state.WorkerEpochGeneration != 0 && state.WorkerEpochGeneration != sourceGeneration {
			return BotState{}, false
		}
		state.WorkerEpochGeneration = sourceGeneration
	} else if state.WorkerEpochGeneration == 0 {
		state.WorkerEpochGeneration = m.capacity.WorkerEpochGeneration
	}
	if m.capacity.WorkerEpochGeneration > 0 && state.WorkerEpochGeneration < m.capacity.WorkerEpochGeneration {
		return BotState{}, false
	}
	if state.WorkerEpoch == "" {
		state.WorkerEpoch = m.capacity.WorkerEpoch
	}
	if state.ObservedAt == 0 {
		state.ObservedAt = time.Now().UnixMilli()
	}
	return state, true
}

func mergeBotStateFields(existing *BotState, state BotState) {
	if state.Status != "" {
		existing.Status = state.Status
	}
	if state.Name != "" {
		existing.Name = state.Name
	}
	if state.Position != nil {
		existing.Health, existing.Food, existing.Dimension = state.Health, state.Food, state.Dimension
		existing.CurrentStepID, existing.ErrorCode, existing.LastError = state.CurrentStepID, state.ErrorCode, state.LastError
	}
	if state.Health != 0 {
		existing.Health = state.Health
	}
	if state.Food != 0 {
		existing.Food = state.Food
	}
	if state.Position != nil {
		existing.Position = state.Position
	}
	if state.Behavior != "" {
		existing.Behavior = state.Behavior
	}
	if state.SessionID != "" {
		existing.SessionID = state.SessionID
	}
	if state.Generation != 0 {
		existing.Generation = state.Generation
	}
	if state.ConfigHash != "" {
		existing.ConfigHash = state.ConfigHash
	}
	existing.WorkerEpoch = state.WorkerEpoch
	existing.WorkerEpochGeneration = state.WorkerEpochGeneration
	existing.EventSeq = state.EventSeq
	if state.CurrentStepID != "" {
		existing.CurrentStepID = state.CurrentStepID
	}
	if state.ReconnectCount != 0 {
		existing.ReconnectCount = state.ReconnectCount
	}
	if state.ErrorCode != "" {
		existing.ErrorCode = state.ErrorCode
	}
	if state.LastError != "" {
		existing.LastError = state.LastError
	}
	existing.ObservedAt = state.ObservedAt
}

func (m *Manager) replaceFleetSnapshotLocked(event *BotWorkerEvent, sourceGeneration int64) {
	next := make(map[string]*BotState, len(event.Bots))
	accepted := event.Bots[:0]
	for i := range event.Bots {
		state, ok := m.normalizeBotState(event.Bots[i], sourceGeneration)
		if !ok || state.Status == "stopped" || state.Status == "not_found" {
			continue
		}
		copyState := state
		next[state.ID] = &copyState
		accepted = append(accepted, state)
	}
	m.bots = next
	event.Bots = accepted
}

func (m *Manager) applyWorkerReady(event *BotWorkerEvent, sourceGeneration int64) {
	legacy := !hasFeature(event.Features, "fleet-v1")
	maxBots := m.capacity.MaxBots
	if event.MaxBots > 0 {
		maxBots = event.MaxBots
	}
	generation := event.WorkerEpochGeneration
	if sourceGeneration > 0 {
		generation = sourceGeneration
	}
	changed := !m.capacity.Ready || m.capacity.Legacy != legacy || m.capacity.MaxBots != maxBots ||
		m.capacity.WorkerEpoch != event.WorkerEpoch || m.capacity.WorkerEpochGeneration != generation ||
		!slices.Equal(m.capacity.Features, event.Features)

	m.capacity.Ready = true
	m.capacity.Legacy = legacy
	m.capacity.MaxBots = maxBots
	m.capacity.WorkerEpoch = event.WorkerEpoch
	if generation > m.capacity.WorkerEpochGeneration || sourceGeneration > 0 {
		m.capacity.WorkerEpochGeneration = generation
	}
	event.WorkerEpochGeneration = m.capacity.WorkerEpochGeneration
	m.capacity.BotWorkerVersion = event.BotWorkerVersion
	m.capacity.Features = append([]string(nil), event.Features...)
	m.capacity.ObservedAt = time.Now()
	m.capacity.UnavailableReason = ""
	if changed {
		m.bumpCapacityGenerationLocked(event.CapacityGeneration)
	}
	m.closeReadySignalLocked()
}

func (m *Manager) applyHeartbeat(event *BotWorkerEvent) {
	m.capacity.ActiveBots = event.ActiveBots
	m.capacity.ConnectingBots = event.ConnectingBots
	m.capacity.RSSBytes = event.RSSBytes
	m.capacity.EventLoopP95Ms = event.EventLoopP95Ms
	m.capacity.DroppedEvents = event.DroppedEvents
	m.capacity.ObservedAt = time.Now()
	if event.CapacityGeneration > m.capacity.CapacityGeneration {
		m.bumpCapacityGenerationLocked(event.CapacityGeneration)
	}
}

func (m *Manager) bumpCapacityGenerationLocked(reported int64) {
	if reported > m.capacity.CapacityGeneration {
		m.capacity.CapacityGeneration = reported
		return
	}
	m.capacity.CapacityGeneration++
}

func hasFeature(features []string, want string) bool {
	for _, feature := range features {
		if feature == want {
			return true
		}
	}
	return false
}

func (m *Manager) dispatchEventLocked(event *BotWorkerEvent) {
	m.enqueueSubscribersLocked(event)
}

func (m *Manager) dispatchTerminalEventLocked(event *BotWorkerEvent) {
	m.enqueueSubscribersLocked(event)
}

func (m *Manager) enqueueSubscribersLocked(event *BotWorkerEvent) {
	for id, subscriber := range m.eventSubs {
		if subscriber.enqueue(event) {
			continue
		}
		delete(m.eventSubs, id)
		subscriber.abort()
		slog.Error("Bot 可靠事件队列已满，终止慢订阅者", "event", event.Evt)
	}
}
