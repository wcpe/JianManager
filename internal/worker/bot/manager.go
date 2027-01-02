/**
 * Bot 管理器。
 * 负责 spawn Go mcbot 子进程，通过本机 gRPC 通信，
 * 管理 Bot 生命周期。
 *
 * 架构：Worker Node → (exec + gRPC Unix socket) → Go mcbot
 */

package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wcpe/JianManager/internal/platform/managedsvc"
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

// ShardEpoch 标识一个分片当前的子进程，供 Worker 本机校验事件来源与 Bot 归属。
type ShardEpoch struct {
	Epoch      string
	Generation int64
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
	ShardEpochs           []ShardEpoch `json:"-"`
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

// BotWorkerEvent Bot Worker 事件流与命令回执的统一投影。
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
	// gRPC 适配器把结果映射到顶层，内嵌形态保留用于兼容既有事件。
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

// pendingRequest 在回执与请求仍匹配时提交准入状态，避免子进程退出后才登记重放。
type pendingRequest struct {
	result   chan pendingRequestResult
	creating []BotConfig
}

type pendingRequestResult struct {
	event *BotWorkerEvent
	err   error
}

const eventSubscriberQueueLimit = 4096

type eventSubscriber struct {
	mu             sync.Mutex
	out            chan *BotWorkerEvent
	wake           chan struct{}
	done           chan struct{}
	stopped        chan struct{}
	stopOnce       sync.Once
	queue          []*BotWorkerEvent
	limit          int
	retiredThrough int64 // 退出代次及更早的运行时消息失效，跨代复用的订阅仍接收新进程事件
}

func newEventSubscriber(buffer int) *eventSubscriber {
	limit := eventSubscriberQueueLimit
	if buffer > limit {
		limit = buffer
	}
	subscriber := &eventSubscriber{
		out: make(chan *BotWorkerEvent, buffer), wake: make(chan struct{}, 1),
		done: make(chan struct{}), stopped: make(chan struct{}), limit: limit, retiredThrough: -1,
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
	return event != nil && event.WorkerEpochGeneration <= s.retiredThrough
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
	retained := s.drainBufferedForExit(event)
	s.mu.Lock()
	if len(retained) > 0 {
		s.queue = append(retained, s.queue...)
	}
	if event != nil && event.Evt == "worker-exit" {
		s.retiredThrough = max(s.retiredThrough, event.WorkerEpochGeneration)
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
			if buffered != nil && (buffered.Evt == "action-event" || buffered.WorkerEpochGeneration > event.WorkerEpochGeneration) {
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
		if isReliableBotEvent(queued) || (queued != nil && queued.WorkerEpochGeneration > s.retiredThrough) {
			retained = append(retained, queued)
		}
	}
	for i := len(retained); i < len(s.queue); i++ {
		s.queue[i] = nil
	}
	s.queue = retained
}

func (s *eventSubscriber) enqueueLocked(event *BotWorkerEvent) bool {
	// 先过滤迟到的状态，避免合并队列时旧消息替换新进程的最新状态。
	if event != nil && !isReliableBotEvent(event) && event.WorkerEpochGeneration <= s.retiredThrough {
		return true
	}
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
// spawn 一个 Go mcbot 子进程，通过 gRPC Unix socket 通信。
type Manager struct {
	mu                     sync.Mutex
	cmd                    *exec.Cmd
	activeReaderGeneration int64
	running                bool
	starting               bool
	stopping               bool
	startCancel            context.CancelFunc
	startDone              chan struct{}
	cancel                 context.CancelFunc
	waitDone               chan struct{} // 本代子进程 Wait 归来即关闭（单一 waiter，Stop 复用）
	bots                   map[string]*BotState
	// desired 本节点期望 Bot 集合；bot-worker 崩溃后据此重放。
	desired        map[string]*desiredAssignment
	onEvent        EventCallback
	eventSubs      map[uint64]*eventSubscriber
	nextSubID      uint64
	pending        map[string]pendingRequest
	requestTimeout time.Duration
	capacity       BotCapacitySnapshot
	readyCh        chan struct{}
	// 崩溃自动恢复：连续 5 次/5 分钟开路 60 秒。
	crashTimes       []time.Time
	circuitOpenUntil time.Time
	autoRestarting   bool
	// managedResume 非空时暂停启动和重拉，取消受管停机时关闭并清空。
	managedResume chan struct{}
	binaryPath    string
	extraEnv      []string
	shardIndex    int
	transport     *grpcTransport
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
	// RequestTimeout 批量请求等待逐项回执的超时；零值使用 10 秒。
	RequestTimeout time.Duration
	// ShardIndex 分片下标（非分片场景为 0）：grpc 轨 unix socket 路径的区分维度——
	// 同 worker 进程内各分片 generation 序列相同，仅靠 pid+generation 会路径碰撞，
	// 两片 bind 同一 socket 后 worker 双连接落进同一子进程，分片退化成单点。
	ShardIndex int
	// BinaryPath Go mcbot 二进制路径。
	BinaryPath string
	// ExtraEnv 是传给 Go mcbot 子进程的运行参数环境变量。
	ExtraEnv []string
}

// NewManager 创建 Bot 管理器。
func NewManager(config ManagerConfig) *Manager {
	requestTimeout := config.RequestTimeout
	if requestTimeout <= 0 {
		requestTimeout = 10 * time.Second
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	m := &Manager{
		bots:           make(map[string]*BotState),
		desired:        make(map[string]*desiredAssignment),
		eventSubs:      make(map[uint64]*eventSubscriber),
		pending:        make(map[string]pendingRequest),
		requestTimeout: requestTimeout,
		capacity: BotCapacitySnapshot{
			Legacy:                false,
			MaxBots:               50,
			CapacityGeneration:    1,
			WorkerEpochGeneration: 0,
			ObservedAt:            time.Now(),
			UnavailableReason:     "bot-worker 尚未就绪",
		},
		readyCh:    make(chan struct{}),
		binaryPath: config.BinaryPath,
		extraEnv:   config.ExtraEnv,
		shardIndex: config.ShardIndex,
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
	}
	m.startFn = m.Start
	return m
}

// SetEventCallback 设置事件回调。
func (m *Manager) SetEventCallback(cb EventCallback) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onEvent = cb
}

// SubscribeEvents 订阅 Bot Worker 事件。
// 每个订阅者使用单一有界泵：runtime 可合并/丢旧，action/退出事件优先保留，不反压事件流。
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
	if m.managedResume != nil {
		m.mu.Unlock()
		return errManagedStopping
	}
	if m.running {
		m.mu.Unlock()
		return fmt.Errorf("Bot 管理器已在运行")
	}
	if m.stopping || m.starting {
		m.mu.Unlock()
		return fmt.Errorf("Bot 管理器正在收束或启动")
	}
	if m.rootCtx.Err() != nil && ctx.Err() == nil {
		m.rootCtx, m.rootCancel = context.WithCancel(context.Background())
	}
	m.starting = true
	startCtx, startCancel := context.WithCancel(ctx)
	m.startCancel = startCancel
	m.startDone = make(chan struct{})

	m.capacity.WorkerEpochGeneration++
	m.capacity.Ready = false
	m.capacity.ActiveBots = 0
	m.capacity.ConnectingBots = 0
	m.capacity.UnavailableReason = "bot-worker 正在启动"
	m.capacity.ObservedAt = time.Now()
	m.bumpCapacityGenerationLocked(0)
	m.readyCh = make(chan struct{})
	m.mu.Unlock()

	err := m.startGRPC(startCtx)
	m.mu.Lock()
	if err == nil {
		err = startCtx.Err()
	}
	if err != nil {
		// 等待本代子进程退出后才释放启动权，避免旧清理读到下一代的句柄。
		m.mu.Unlock()
		startCancel()
		m.cleanupFailedStart()
		m.mu.Lock()
	}
	m.startCancel = nil
	close(m.startDone)
	m.startDone = nil
	m.starting = false
	if !m.running && m.cmd == nil {
		m.stopping = false
	}
	m.mu.Unlock()
	return err
}

func (m *Manager) cleanupFailedStart() {
	m.mu.Lock()
	cancel, done, cmd := m.cancel, m.waitDone, m.cmd
	transport := m.transport
	if transport != nil {
		transport.close()
	}
	m.running = false
	m.cancel = nil
	m.transport = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
	}
	m.mu.Lock()
	if m.cmd == cmd {
		m.cmd = nil
		m.waitDone = nil
	}
	m.mu.Unlock()
}

// grpcSocketPath unix socket 路径：pid+分片下标+世代三元组保证唯一——
// 分片维度缺失曾致两片同路径 bind 碰撞（worker 双连接落入同一子进程）。
func grpcSocketPath(pid, shardIndex int, generation int64) string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("jm-bw-%d-%d-%d.sock", pid, shardIndex, generation))
}

// startGRPC grpc 轨启动：spawn 二进制后在锁外建立 Unix socket 事件流。
// 事件经 transport 流消费注入同一收敛路径，stdout/stderr 全进取证尾巴。
type grpcStartInfo struct {
	socketPath string
	generation int64
	child      *exec.Cmd
}

func (m *Manager) startGRPC(ctx context.Context) error {
	// 子进程按需拉起或自动重试时，制品和目录权限可能已与服务登记时不同。
	if managedsvc.Enabled() && m.binaryPath != "" {
		if err := managedsvc.ValidateBotBinary(m.binaryPath); err != nil {
			return fmt.Errorf("受管 mcbot 启动校验失败: %w", err)
		}
	}
	m.mu.Lock()
	info, err := m.startGRPCLocked(ctx)
	m.mu.Unlock()
	if err != nil {
		return err
	}

	return m.attachGRPC(ctx, info, nil, "")
}

func (m *Manager) attachGRPC(ctx context.Context, info grpcStartInfo, previous *grpcTransport, epoch string) error {
	transport, err := newGRPCBotWorker(info.socketPath, info.generation)
	if err != nil {
		return err
	}
	transport.inject = func(evt *BotWorkerEvent) { m.handleReaderEvent(evt, info.generation) }
	transport.unhealthy = func(reason string) { m.onGRPCStreamLost(ctx, info, transport, reason) }
	var resume *ShardEpoch
	if previous != nil {
		resume = &ShardEpoch{Epoch: epoch, Generation: info.generation}
	}
	consume, err := transport.prepareStream(ctx, resume)
	if err != nil {
		transport.close()
		return err
	}
	m.mu.Lock()
	if ctx.Err() != nil || !m.running || m.stopping || m.cmd != info.child || m.activeReaderGeneration != info.generation ||
		m.transport != previous || (previous != nil && (m.managedResume != nil || m.capacity.WorkerEpoch != epoch)) {
		m.mu.Unlock()
		transport.close()
		return fmt.Errorf("Bot Worker 启动状态已变化")
	}
	m.transport = transport
	m.mu.Unlock()
	if previous != nil {
		previous.close()
	}
	go consume()
	return nil
}

// startGRPCLocked 仅在短暂装配阶段持有 m.mu；gRPC 拨号在锁外执行。
func (m *Manager) startGRPCLocked(ctx context.Context) (grpcStartInfo, error) {
	if m.managedResume != nil {
		return grpcStartInfo{}, errManagedStopping
	}
	if m.binaryPath == "" {
		return grpcStartInfo{}, fmt.Errorf("未配置 bot_worker.binary")
	}
	generation := m.capacity.WorkerEpochGeneration
	dir, err := os.MkdirTemp("", "jm-bw-")
	if err != nil {
		return grpcStartInfo{}, fmt.Errorf("创建 Bot 通信目录失败: %w", err)
	}
	socketPath := filepath.Join(dir, filepath.Base(grpcSocketPath(os.Getpid(), m.shardIndex, generation)))
	cleanup := func() { _ = os.Remove(socketPath); _ = os.Remove(dir) }
	if len(socketPath) >= 104 {
		cleanup()
		return grpcStartInfo{}, fmt.Errorf("Bot 通信套接字路径过长，请设置较短的临时目录")
	}

	args := []string{
		fmt.Sprintf("--grpc-socket=%s", socketPath),
		fmt.Sprintf("--worker-epoch-generation=%d", generation),
	}
	stderrTail, spawnErr := m.spawnGRPCLocked(ctx, m.binaryPath, args)
	if spawnErr != nil {
		cleanup()
		return grpcStartInfo{}, spawnErr
	}

	m.cancel = m.startCancel
	m.running = true
	m.activeReaderGeneration = generation
	m.waitDone = make(chan struct{})
	slog.Info("Bot Worker 已启动（grpc 轨）", "pid", m.cmd.Process.Pid, "binary", m.binaryPath, "socket", socketPath)

	child, done := m.cmd, m.waitDone
	go func() { defer cleanup(); m.waitChild(ctx, child, done, stderrTail) }()
	return grpcStartInfo{socketPath: socketPath, generation: generation, child: child}, nil
}

// spawnGRPCLocked spawn grpc 轨子进程：无 stdin/stdout 协议管道——
// stdout 与 stderr 合并进取证尾巴（grpc 轨 stdout 不再是协议通道，可自由输出日志）。
func (m *Manager) spawnGRPCLocked(ctx context.Context, binaryPath string, args []string) (*tailBuffer, error) {
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	prepareManagedChild(cmd)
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

// waitChild 等待子进程退出并归位运行态（本代 cmd 的唯一 Wait 调用方）。
func (m *Manager) waitChild(ctx context.Context, cmd *exec.Cmd, done chan struct{}, stderrTail *tailBuffer) {
	err := cmd.Wait()

	m.mu.Lock()
	// 代际守卫：仅当仍是本代子进程时归位，避免旧代 Wait 迟到冲掉重拉后的新状态。
	current := m.cmd == cmd
	wasRunning := m.running
	wasStopping := m.stopping || ctx.Err() != nil
	var exitEvent *BotWorkerEvent
	var cb EventCallback
	var shouldAutoRestart bool
	if current {
		// 崩溃前把 desired running 的内存 runtime 标 disconnected，避免幽灵 connected。
		m.markDesiredDisconnectedLocked("worker-crashed")
		exitEvent, cb = m.invalidateRuntimeLocked("bot-worker 进程已退出", fmt.Errorf("Bot Worker 进程已退出"))
		m.cmd = nil
		cancel := m.cancel
		m.cancel = nil
		shouldAutoRestart = wasRunning && !wasStopping && m.hasDesiredRunningLocked()
		if shouldAutoRestart {
			m.recordCrashLocked()
		}
		if m.transport != nil {
			m.transport.close()
			m.transport = nil
		}
		if cancel != nil {
			cancel()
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
		if err := m.whenManagedResumed(ctx, func() error { return start(ctx) }); err != nil {
			if ctx.Err() != nil {
				return
			}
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
		cmd := CreateBotsCommand{
			Cmd: "create-bots", RequestID: requestID, BatchID: batchID,
			IdempotencyKey: idempotencyKey, Bots: chunk,
		}
		if err := m.whenManagedResumed(ctx, func() error {
			_, err := m.sendRequest(ctx, requestID, cmd)
			return err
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
	if m.starting {
		// Start 负责等待这一次启动的清理。不能递归 Stop，否则可能误停随后启动的进程。
		m.stopping = true
		if m.transport != nil {
			m.transport.close()
		}
		m.startCancel()
		startDone := m.startDone
		m.mu.Unlock()
		<-startDone
		return
	}
	if !m.running || m.stopping {
		m.mu.Unlock()
		return
	}
	m.stopping = true
	// 先关闭订阅，再终止子进程；主动停止不应被报告成传输故障。
	if m.transport != nil {
		m.transport.close()
	}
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

var errBotWriterReplaced = errors.New("Bot Worker gRPC transport 已失效")

func (m *Manager) hasWriterLocked() bool {
	return m.transport != nil
}

// sendCommand 向 Bot Worker 发送命令。
func (m *Manager) sendCommand(cmd interface{}) error {
	m.mu.Lock()
	if _, creating := cmd.(CreateBotsCommand); creating && m.managedResume != nil {
		m.mu.Unlock()
		return errManagedStopping
	}
	if !m.running || m.stopping || !m.hasWriterLocked() {
		m.mu.Unlock()
		return fmt.Errorf("Bot Worker 未运行")
	}
	transport := m.transport
	m.mu.Unlock()
	return transport.write(cmd)
}

const maxPendingRequests = 1024

func (m *Manager) sendRequest(ctx context.Context, requestID string, cmd interface{}, customDeadline ...time.Duration) (*BotWorkerEvent, error) {
	if requestID == "" {
		return nil, fmt.Errorf("requestId 不能为空")
	}
	m.mu.Lock()
	if _, creating := cmd.(CreateBotsCommand); creating && m.managedResume != nil {
		m.mu.Unlock()
		return nil, errManagedStopping
	}
	if !m.running || m.stopping || !m.hasWriterLocked() {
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
	waiter := pendingRequest{result: resultCh}
	if create, ok := cmd.(CreateBotsCommand); ok {
		waiter.creating = create.Bots
	}
	m.pending[requestID] = waiter
	transport, timeout := m.transport, m.requestTimeout
	if len(customDeadline) > 0 && customDeadline[0] > 0 {
		timeout = customDeadline[0]
	}
	m.mu.Unlock()
	if err := transport.write(cmd); err != nil {
		m.removePendingRequest(requestID, resultCh)
		return nil, fmt.Errorf("写入 Bot Worker gRPC 请求失败: %w", err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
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

func (m *Manager) removePendingRequest(requestID string, waiter chan pendingRequestResult) {
	m.mu.Lock()
	if m.pending[requestID].result == waiter {
		delete(m.pending, requestID)
	}
	m.mu.Unlock()
}

func (m *Manager) failPendingLocked(err error) {
	for requestID, waiter := range m.pending {
		delete(m.pending, requestID)
		waiter.result <- pendingRequestResult{err: err}
	}
}

// PendingRequestCount 返回当前同步请求等待者数量。
func (m *Manager) PendingRequestCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pending)
}

// ApplyBotBatch 仅将本代子进程明确准入的配置用于崩溃重放。
func (m *Manager) ApplyBotBatch(ctx context.Context, requestID, batchID, idempotencyKey string, configs []BotConfig) (*BotWorkerEvent, error) {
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

// rememberDesiredRunningLocked 按代次记录已准入的运行配置。
func (m *Manager) rememberDesiredRunningLocked(configs []BotConfig, results []BotItemResult) {
	if m.desired == nil {
		m.desired = make(map[string]*desiredAssignment)
	}
	for i, config := range configs {
		if i >= len(results) || !results[i].Accepted || results[i].BotID != config.ID {
			continue
		}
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
	event, err := m.sendRequest(ctx, requestID, GetFleetSnapshotCommand{Cmd: "get-fleet-snapshot", RequestID: requestID})
	if err != nil {
		return nil, err
	}
	if event != nil && event.Error != "" {
		return nil, fmt.Errorf("Bot fleet 快照失败: %s", event.Error)
	}
	return event, nil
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

func (m *Manager) handleReaderEvent(event *BotWorkerEvent, sourceGeneration int64) {
	m.mu.Lock()
	// 事件流和异步命令回执都可能在子进程退出后到达，不能覆盖新进程的状态。
	if !m.running || m.stopping || m.activeReaderGeneration != sourceGeneration {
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
		// 本地事件流世代覆盖上报值，供 Server 在广播前隔离旧 child 已排队事件。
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
		if event.Error != "" {
			m.completePendingLocked(event)
			return nil, false
		}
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
		if event.Evt == "batch-result" && event.Error == "" && len(waiter.creating) != 0 {
			m.rememberDesiredRunningLocked(waiter.creating, event.Results)
		}
		waiter.result <- pendingRequestResult{event: event}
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
