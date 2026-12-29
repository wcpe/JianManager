package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 托管模式桥事件类型（与探针侧的帧 event 名逐字一致，协议规格 §3.4.2 / §3.4.3）。
const (
	// ManagedBridgeEventConfigApplied 探针应用配置后的回执。
	ManagedBridgeEventConfigApplied = "config_applied"
	// ManagedBridgeEventConfigState 探针周期性上报的托管状态。
	ManagedBridgeEventConfigState = "config_state"
)

// PlayerEvent 是推送给前端（SSE）的一条玩家/探针事件。
// 由 Worker 经 gRPC StreamPluginEvents 上报的 workerpb.PluginEvent 翻译而来，
// 并按需补充实例 DB ID 与名称（前端按实例/群组订阅、展示所在子服）。
type PlayerEvent struct {
	RosterReset  bool          `json:"rosterReset,omitempty"`
	Roster       *OnlineRoster `json:"-"`
	InstanceUUID string        `json:"instanceUuid"`
	InstanceID   uint          `json:"instanceId"`
	InstanceName string        `json:"instanceName"`
	// Type 取值与探针事件一致：connected | disconnected | heartbeat | player_join | player_quit | chat | cross_server。
	Type       string `json:"type"`
	Timestamp  int64  `json:"timestamp"`
	PlayerName string `json:"playerName,omitempty"`
	PlayerUUID string `json:"playerUuid,omitempty"`
	Message    string `json:"message,omitempty"`
	Server     string `json:"server,omitempty"`     // 子服名（玩家所在/事件发生）
	FromServer string `json:"fromServer,omitempty"` // cross_server：来源子服
	ToServer   string `json:"toServer,omitempty"`   // cross_server：目标子服
	Platform   string `json:"platform,omitempty"`   // bukkit | bungee
}

// rosterPlayer 在线名册中的一名玩家及其当前所在子服（BC 跨服感知）。
type rosterPlayer struct {
	Name   string `json:"name"`
	Server string `json:"server"`
}

// 与 Worker 的桥读超时一致，使用面板接收时间，避免节点时钟偏差。
const probeLease = 90 * time.Second

type rosterEntry struct {
	node       string
	seen       time.Time
	incomplete bool
	players    map[string]string
	revision   uint64
	lastSync   time.Time
	syncing    bool
}

type playerRoster struct {
	mu         sync.RWMutex
	byInstance map[string]*rosterEntry
}

func newPlayerRoster() *playerRoster {
	return &playerRoster{byInstance: make(map[string]*rosterEntry)}
}

func (r *playerRoster) apply(evt *workerpb.PluginEvent) {
	r.observe("", evt, time.Now())
}

// observe 返回是否恢复连接、是否接收本事件。心跳或玩家事件只能证明会话存活，不能证明名单完整。
func (r *playerRoster) observe(node string, evt *workerpb.PluginEvent, now time.Time) (recovered, accepted bool) {
	id := evt.InstanceUuid
	if id == "" {
		return false, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.byInstance[id]
	// 同一实例的新连接已接管状态，不能再向浏览器转发旧节点的迟到帧。
	if entry != nil && entry.node != node && evt.Type != "connected" && now.Sub(entry.seen) < probeLease {
		return false, false
	}
	if evt.Type == "disconnected" {
		if entry == nil || entry.node != node {
			return false, false
		}
		delete(r.byInstance, id)
		return false, true
	}
	switch evt.Type {
	case "player_join", "cross_server":
		if evt.PlayerName == "" {
			return false, true
		}
	case "connected", "heartbeat":
	case "player_quit":
		if entry == nil || entry.node != node {
			return false, true
		}
	default:
		return false, true
	}
	recovered = entry == nil || entry.node != node || now.Sub(entry.seen) >= probeLease
	if recovered || evt.Type == "connected" {
		entry = &rosterEntry{node: node, incomplete: true, players: make(map[string]string)}
		r.byInstance[id] = entry
	}
	entry.seen = now
	if evt.Type != "heartbeat" {
		entry.revision++
	}
	switch evt.Type {
	case "player_join":
		entry.players[evt.PlayerName] = evt.Server
	case "player_quit":
		delete(entry.players, evt.PlayerName)
	case "cross_server":
		dest := evt.ToServer
		if dest == "" {
			dest = evt.Server
		}
		entry.players[evt.PlayerName] = dest
	}
	return recovered, true
}

// OnlineRoster 是在同一把锁内读取的连接状态与玩家集合。
type OnlineRoster struct {
	Connected  bool           `json:"connected"`
	Incomplete bool           `json:"rosterIncomplete,omitempty"`
	Players    []rosterPlayer `json:"players"`
}

func (r *playerRoster) current(id string, now time.Time) OnlineRoster {
	r.mu.RLock()
	entry := r.byInstance[id]
	if entry == nil || now.Sub(entry.seen) >= probeLease {
		r.mu.RUnlock()
		return OnlineRoster{Players: []rosterPlayer{}}
	}
	out := OnlineRoster{Connected: true, Incomplete: entry.incomplete, Players: make([]rosterPlayer, 0, len(entry.players))}
	for name, server := range entry.players {
		out.Players = append(out.Players, rosterPlayer{Name: name, Server: server})
	}
	r.mu.RUnlock()
	sort.Slice(out.Players, func(i, j int) bool { return out.Players[i].Name < out.Players[j].Name })
	return out
}

func (r *playerRoster) snapshot(id string) []rosterPlayer {
	return r.current(id, time.Now()).Players
}

// PlayerEventService 订阅所有 Worker 的插件事件流（StreamPluginEvents），维护实时在线名册，
// 并把玩家事件扇出给前端 SSE 客户端。与 EventService（实例状态/输出流）刻意分开：
// 二者消费方、过滤维度、订阅生命周期均不同。
type PlayerEventService struct {
	pool   *cpgrpc.ClientPool
	db     *gorm.DB
	roster *playerRoster

	mu   sync.RWMutex
	subs []playerSub
	// closed 表示 Stop() 已把订阅表清空并关过全部 channel。
	// 有了它，unsub 才能判断「channel 是我摘下的（我有权关）」还是「Stop 已经关了（不能再关）」。
	closed bool

	ctx    context.Context
	cancel context.CancelFunc

	// streamMu/streaming 保证每节点只起一条插件事件流订阅（F4）：重复订阅会导致事件重复
	// 扇出与业务事件重复落库。订阅 goroutine 退出时清除标记，使节点真正重连后仍能重建订阅。
	streamMu     sync.Mutex
	streaming    map[string]struct{}
	leaseOnce    sync.Once
	updateMu     sync.Mutex // 串行化状态与通知，避免过期通知落在新心跳之后。
	syncSlots    chan struct{}
	leaseSlots   chan struct{}
	leasePending map[string]*bridgeVerification // updateMu 保护，真实连接事件撤销在途核实和待重试项。

	// businessStream 是业务事件（domain 非空）的纯透传出口：本服务作为
	// StreamPluginEvents 的唯一消费点，把业务帧交给它写环形缓冲并扇出，绝不在本服务内解析业务语义。
	// nil 时业务事件被静默丢弃（未装配该能力，不影响监控/玩家事件链路）。
	businessStream *BusinessStreamService

	// probeConnected 是探针（重）连入时的旁路钩子（§8.2）。
	//
	// 为什么挂在这里：StreamPluginEvents 是全平台唯一消费探针 `connected` 事件的地方，
	// 而「离线目标上线后自动补推」需要的正是这一瞬间的信号。另起一条订阅会重复消费同一条
	// 长驻流（F4 明确禁止），轮询则更晚发现且要为每台离线实例反复打库。
	//
	// 契约：回调必须是**非阻塞**的（本方法在事件流的读循环里调用），且不得 panic。
	probeConnected func(instanceUUID string)

	// managedEvent 是托管模式桥事件（config_applied / config_state）的旁路钩子。
	//
	// 为什么也挂在这里：这两类事件同样只经 StreamPluginEvents 到达，另起订阅会重复消费
	// 同一条长驻流（F4 禁止）。由装配期注入 handlers，本服务不解帧、不落库，
	// 只做「谁该收到」的路由——托管语义归 ManagedPushService 所有。
	//
	// 契约同 probeConnected：**非阻塞**、不得 panic（在读循环里同步调用）。
	managedEvent func(instanceUUID, eventType string, raw map[string]any)

	// bridgeState 是桥连接态变化回调（connected / disconnected 事实本身）。
	// 供对账矩阵判定实例是否真的在线——config_state 走同一条桥，断连时发不出去，
	// 只信自报会把掉线实例显示成在线。契约同 probeConnected：非阻塞、不得 panic。
	bridgeState func(instanceUUID string, connected bool)
}

// SetManagedEventHook 注入托管桥事件回调（config_applied / config_state）。传 nil 关闭。
//
// 回调在事件流读循环内被同步调用，实现方必须自己起 goroutine——落库动作一旦阻塞
// 读循环，会把该节点所有实例的实时事件一起拖住。
func (s *PlayerEventService) SetManagedEventHook(fn func(instanceUUID, eventType string, raw map[string]any)) {
	s.managedEvent = fn
}

// SetProbeBridgeStateHook 注入桥连接态变化回调（connected=true / disconnected=false）。传 nil 关闭。
//
// 与 SetProbeConnectedHook 的分工：那个是「探针连入 → 触发补推」的业务钩子，
// 这个是**连接事实**本身，供对账矩阵判定实例是否真的在线上。
// 两者语义不同，不要合并——合并会让「只想补推」和「只想知道通断」互相牵连。
func (s *PlayerEventService) SetProbeBridgeStateHook(fn func(instanceUUID string, connected bool)) {
	s.bridgeState = fn
}

// SetProbeConnectedHook 注入探针连入回调（自动补推入口）。传 nil 关闭。
//
// 回调在事件流读循环内被同步调用，因此实现方必须自己起 goroutine——
// 反序列化/落库这类动作一旦阻塞读循环，会把该节点所有实例的实时事件一起拖住。
func (s *PlayerEventService) SetProbeConnectedHook(fn func(instanceUUID string)) {
	s.probeConnected = fn
}

// SetBusinessStream 注入业务事件纯透传通道。由 CP 装配期调用。
func (s *PlayerEventService) SetBusinessStream(stream *BusinessStreamService) {
	s.businessStream = stream
}

// playerSub 一个 SSE 订阅：channel + 实例 UUID 过滤（空=全部）。
type playerSub struct {
	ch     chan PlayerEvent
	filter string
}

// NewPlayerEventService 创建玩家事件服务。db 用于把实例 UUID 解析为 DB ID/名称（可为 nil，仅测试）。
func NewPlayerEventService(pool *cpgrpc.ClientPool, db *gorm.DB) *PlayerEventService {
	ctx, cancel := context.WithCancel(context.Background())
	return &PlayerEventService{
		pool:         pool,
		db:           db,
		roster:       newPlayerRoster(),
		syncSlots:    make(chan struct{}, 4),
		leaseSlots:   make(chan struct{}, 8),
		leasePending: make(map[string]*bridgeVerification),
		ctx:          ctx,
		cancel:       cancel,
	}
}

// Subscribe 订阅玩家事件，filter 为实例 UUID（空=全部）。取消时调用返回的函数。
func (s *PlayerEventService) Subscribe(filter string) (<-chan PlayerEvent, func()) {
	ch := make(chan PlayerEvent, 128)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	s.subs = append(s.subs, playerSub{ch: ch, filter: filter})
	s.mu.Unlock()

	unsub := func() {
		s.mu.Lock()
		removed := false
		for i, sub := range s.subs {
			if sub.ch == ch {
				s.subs = slices.Delete(s.subs, i, i+1)
				removed = true
				break
			}
		}
		closed := s.closed
		s.mu.Unlock()
		// Stop() 已经把订阅表清空并关过 channel：此时不能再 close 一次（会 panic）。
		// 只有「本次 unsub 真正把 channel 从表里摘掉」才拥有关闭权；进程已停（closed）也不关。
		if removed && !closed {
			close(ch)
		}
	}
	return ch, unsub
}

// OnlineSnapshot 返回某实例当前的实时在线名册（探针在位时由事件流维护）。
func (s *PlayerEventService) OnlineSnapshot(instanceUUID string) []rosterPlayer {
	return s.roster.snapshot(instanceUUID)
}

// InstanceUUIDByID 解析订阅目标。保留查询错误，让调用方区分实例不存在与存储故障。
func (s *PlayerEventService) InstanceUUIDByID(ctx context.Context, id uint) (string, error) {
	if s.db == nil {
		return "", gorm.ErrInvalidDB
	}
	var inst model.Instance
	if err := s.db.WithContext(ctx).Select("uuid").First(&inst, id).Error; err != nil {
		return "", err
	}
	return inst.UUID, nil
}

// LiveRoster 返回供 SSE 初始化使用的原子快照。
func (s *PlayerEventService) LiveRoster(id string) OnlineRoster {
	return s.roster.current(id, time.Now())
}

// IsProbeConnected 即使清理定时器尚未运行，也不能把过期会话当作重启成功的证据。
func (s *PlayerEventService) IsProbeConnected(instanceUUID string) bool {
	s.roster.mu.RLock()
	defer s.roster.mu.RUnlock()
	entry := s.roster.byInstance[instanceUUID]
	return entry != nil && time.Since(entry.seen) < probeLease
}

// 每个节点只有一个读循环。断流时只移除该节点的会话，定时检查则只移除过期项。
func (s *PlayerEventService) invalidateRosters(node string, now time.Time) {
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	for id, pending := range s.leasePending {
		if node != "" && pending.node == node {
			delete(s.leasePending, id)
		}
	}
	var ids []string
	s.roster.mu.Lock()
	for id, entry := range s.roster.byInstance {
		if (node != "" && node == entry.node) || (node == "" && now.Sub(entry.seen) >= probeLease) {
			delete(s.roster.byInstance, id)
			ids = append(ids, id)
		}
	}
	s.roster.mu.Unlock()
	for _, id := range ids {
		if s.bridgeState != nil {
			s.bridgeState(id, false)
		}
		s.broadcast(PlayerEvent{InstanceUUID: id, Type: "disconnected", Timestamp: now.UnixMilli()})
	}
}

func (s *PlayerEventService) watchLeases() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.invalidateRosters("", now)
		}
	}
}

// StartWorkerStream 启动到指定 Worker 的插件事件流订阅（每节点单飞F4）。
func (s *PlayerEventService) StartWorkerStream(nodeUUID string) {
	client, ok := s.pool.Get(nodeUUID)
	if !ok {
		slog.Warn("PlayerEventService: 无法获取 Worker 客户端", "nodeUUID", nodeUUID)
		return
	}
	// 每节点单飞：已在订阅则忽略重复触发（瞬时 active=2 的 over-trigger 不得起重复长驻流）。
	s.streamMu.Lock()
	if s.streaming == nil {
		s.streaming = make(map[string]struct{})
	}
	if _, busy := s.streaming[nodeUUID]; busy {
		s.streamMu.Unlock()
		slog.Debug("PlayerEventService: 插件事件流已订阅，忽略重复触发", "nodeUUID", nodeUUID)
		return
	}
	s.leaseOnce.Do(func() { go s.watchLeases() })
	s.streaming[nodeUUID] = struct{}{}
	s.streamMu.Unlock()

	go func() {
		defer func() {
			s.streamMu.Lock()
			delete(s.streaming, nodeUUID)
			s.streamMu.Unlock()
		}()
		s.streamFromWorker(nodeUUID, client)
	}()
}

// isManagedBridgeEventType 判断是否为托管模式桥事件（回执 / 周期状态）。
//
// 只认这两种：其它事件走名册或业务透传，不该进托管处理器。
func isManagedBridgeEventType(eventType string) bool {
	switch eventType {
	case ManagedBridgeEventConfigApplied, ManagedBridgeEventConfigState:
		return true
	}
	return false
}

func (s *PlayerEventService) dispatchManagedEvent(evt *workerpb.PluginEvent) {
	raw := evt.RawJson
	if strings.TrimSpace(raw) == "" {
		raw = evt.Message
	}
	if strings.TrimSpace(raw) == "" {
		slog.Debug("托管桥事件缺少载荷，已跳过", "instanceUuid", evt.InstanceUuid, "type", evt.Type)
		return
	}
	var frame map[string]any
	if err := json.Unmarshal([]byte(raw), &frame); err != nil {
		slog.Warn("托管桥事件载荷非法，已跳过", "instanceUuid", evt.InstanceUuid, "type", evt.Type, "err", err)
		return
	}
	payload, ok := managedEventPayload(frame)
	if !ok {
		slog.Warn("托管桥事件缺少 payload 段，已跳过",
			"instanceUuid", evt.InstanceUuid, "type", evt.Type)
		return
	}
	s.managedEvent(evt.InstanceUuid, evt.Type, payload)
}

// managedEventPayload 从探针上行的整帧里取出托管事件的实际载荷。
//
// ## 为什么不能把整帧当载荷
//
// 探针的 `config_applied` / `config_state` 帧是这种信封结构（ServerProbe BridgeFrames）：
//
//	{"type":"event","event":"config_applied","instance":"<uuid>","timestamp":<ms>,
//	 "dedupKey":"cfg:7:applied","payload":{"configVersion":7,"result":"applied",...}}
//
// 结构化字段一律在 `payload` 下，与 `metric_snapshot` 一致。早期把整帧直接交给处理器，
// `configVersion` 就恒为 0、`result` 恒为空串——每条回执都被判成 failed，
// 而失败原因永远显示"探针未给出失败原因"，看起来像探针的问题。
//
// 顺序即协议优先级：
//  1. `payload` 段（规范形态）；
//  2. `data` 段（早期草案把字段放这里，仍有存量探针）；
//  3. 整帧（兜底：载荷本身就是平铺对象时，例如测试或将来新增的扁平事件）。
func managedEventPayload(frame map[string]any) (map[string]any, bool) {
	for _, key := range []string{"payload", "data"} {
		if nested, ok := frame[key].(map[string]any); ok && len(nested) > 0 {
			return nested, true
		}
	}
	// 兜底：整帧里已有协议要求的字段，说明是平铺载荷而非信封。
	if _, ok := frame["configVersion"]; ok {
		return frame, true
	}
	if _, ok := frame["connection"]; ok {
		return frame, true
	}
	return nil, false
}

// 每次断流先撤销连接证据，再从池中获取当前隧道。旧客户端不会用于新一轮订阅。
func (s *PlayerEventService) streamFromWorker(nodeUUID string, client *cpgrpc.Client) {
	for s.ctx.Err() == nil {
		stream, err := client.Worker.StreamPluginEvents(s.ctx, &workerpb.StreamPluginEventsRequest{})
		if err == nil {
			streamCtx, cancel := context.WithCancel(s.ctx)
			go s.verifyIdleBridges(streamCtx, nodeUUID, client.Worker)
			for {
				var evt *workerpb.PluginEvent
				evt, err = stream.Recv()
				if err != nil {
					break
				}
				s.consumeEvent(nodeUUID, evt)
			}
			cancel()
		}
		s.invalidateRosters(nodeUUID, time.Now())
		if s.ctx.Err() != nil || s.pool == nil {
			return
		}
		slog.Info("Worker 插件事件流中断", "nodeUUID", nodeUUID, "err", err)
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(time.Second):
		}
		var ok bool
		client, ok = s.pool.Get(nodeUUID)
		if !ok {
			return
		}
	}
}

func (s *PlayerEventService) consumeEvent(node string, evt *workerpb.PluginEvent) {
	if evt.Domain != "" {
		s.businessStream.Ingest(node, evt)
		return
	}
	if s.managedEvent != nil && isManagedBridgeEventType(evt.Type) {
		s.dispatchManagedEvent(evt)
	}
	translated := s.translate(evt)
	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	// 查询桥状态期间到达了新的在线或断线证据。即使旧的实例条目已被删除，也不能让旧回执复活它。
	switch evt.Type {
	case "heartbeat", "connected", "disconnected", "player_join", "player_quit", "cross_server":
		if pending := s.leasePending[evt.InstanceUuid]; pending != nil && (pending.node == node || evt.Type == "connected") {
			delete(s.leasePending, evt.InstanceUuid)
		}
	}
	s.applyEventLocked(node, evt, translated)
}

func (s *PlayerEventService) applyEventLocked(node string, evt *workerpb.PluginEvent, translated PlayerEvent) {
	recovered, accepted := s.roster.observe(node, evt, time.Now())
	if !accepted {
		return
	}
	if recovered {
		// 新节点可能先以心跳恢复，不能被上一节点遗留的重试挡住。
		delete(s.leasePending, evt.InstanceUuid)
	}
	translated.RosterReset = recovered && evt.Type != "connected"
	// 心跳恢复只通知连接事实，配置补推只由真正的连接事件触发。
	if evt.Type == "connected" && s.probeConnected != nil {
		s.probeConnected(evt.InstanceUuid)
	}
	if s.bridgeState != nil && (recovered || evt.Type == "connected" || evt.Type == "disconnected") {
		s.bridgeState(evt.InstanceUuid, evt.Type != "disconnected")
	}
	s.broadcast(translated)
}

// translate 把 workerpb.PluginEvent 翻译为前端事件，并补充实例 DB ID/名称（按 UUID 查 DB）。
func (s *PlayerEventService) translate(evt *workerpb.PluginEvent) PlayerEvent {
	out := PlayerEvent{
		InstanceUUID: evt.InstanceUuid,
		Type:         evt.Type,
		Timestamp:    evt.Timestamp,
		PlayerName:   evt.PlayerName,
		PlayerUUID:   evt.PlayerUuid,
		Message:      evt.Message,
		Server:       evt.Server,
		FromServer:   evt.FromServer,
		ToServer:     evt.ToServer,
		Platform:     evt.Platform,
	}
	if s.db != nil && evt.InstanceUuid != "" {
		var inst model.Instance
		if err := s.db.Select("id", "name").Where("uuid = ?", evt.InstanceUuid).First(&inst).Error; err == nil {
			out.InstanceID = inst.ID
			out.InstanceName = inst.Name
		}
	}
	return out
}

// 一旦丢失增量或完整名册，终止该 SSE 订阅。浏览器自动重连，首帧重新获取当前名册。
// 摘除和写入均持有排它锁，关闭后的订阅不会再次投递或被取消回调重复关闭。
func (s *PlayerEventService) broadcast(evt PlayerEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs = slices.DeleteFunc(s.subs, func(sub playerSub) bool {
		if sub.filter != "" && sub.filter != evt.InstanceUUID {
			return false
		}
		select {
		case sub.ch <- evt:
			return false
		default:
			close(sub.ch)
			// 中止转发已断档的历史积压，有限缓冲已关闭，排空不会等待。
			for range sub.ch {
			}
			return true
		}
	})
}

// Stop 停止服务。
//
// 关闭权归这里：关闭全部 channel 并置 closed，之后仍在世上的 unsub 回调会因
// 「removed=false 或 closed=true」而不再 close 第二次（那是 panic：close of closed channel）。
func (s *PlayerEventService) Stop() {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	for _, sub := range s.subs {
		close(sub.ch)
	}
	s.subs = nil
}
