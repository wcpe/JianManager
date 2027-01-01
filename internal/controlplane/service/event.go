package service

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// InstanceEvent 实例事件（前端消费）。
type InstanceEvent struct {
	InstanceUUID string `json:"instanceUuid"`
	Type         string `json:"type"`
	Data         string `json:"data"`
	Timestamp    int64  `json:"timestamp"`
	// 只用于内部告警隔离重连前后的输出片段。
	streamID uint64
	// 内部全量订阅用来发现丢弃的事件，不进入浏览器响应。
	broadcastSeq uint64
}

// EventService 订阅所有 Worker 的实例事件流并扇出给前端 SSE 客户端。
//
// 历史（2026-10-29）：这里曾有一个可选的 `logSink`，把实例 stdout/stderr
// 同步写进 CP 本地 `logs` 表。删掉它的原因与删表同源：实例日志的权威副本
// 在 Worker 的 VL 里，再往 CP 写一份只是重复存储 + 让业务库背日志量。
// 实例日志现在由 Worker 采集后经 /logs/federation 联邦查询。
type EventService struct {
	pool     *cpgrpc.ClientPool
	mu       sync.Mutex
	sequence uint64
	subs     map[chan InstanceEvent]bool // true 只订阅状态，不向浏览器分发进程输出。
	ctx      context.Context
	cancel   context.CancelFunc
	// streamMu/streaming 保证每节点只起一条事件流订阅（F4）：重复的 StartWorkerStream
	// 会建立重复长驻订阅，导致 stdout/stderr 双写、事件重复扇出。订阅 goroutine 退出时清除标记，
	// 使节点真正重连后仍能重建订阅。
	streamMu   sync.Mutex
	streaming  map[string]struct{}
	nextStream atomic.Uint64
}

// NewEventService 创建事件服务。
func NewEventService(pool *cpgrpc.ClientPool) *EventService {
	ctx, cancel := context.WithCancel(context.Background())
	return &EventService{pool: pool, ctx: ctx, cancel: cancel}
}

// Subscribe 订阅实例事件，返回只读 channel。取消时调用返回的函数。
func (es *EventService) Subscribe() (<-chan InstanceEvent, func()) {
	return es.subscribe(false)
}

// SubscribeState 是浏览器的状态通知通道。避免实例输出挤掉状态更新，也不让日志进入 SSE。
func (es *EventService) SubscribeState() (<-chan InstanceEvent, func()) {
	return es.subscribe(true)
}

func (es *EventService) subscribe(stateOnly bool) (<-chan InstanceEvent, func()) {
	ch := make(chan InstanceEvent, 128)
	es.mu.Lock()
	defer es.mu.Unlock()
	if es.ctx.Err() != nil {
		close(ch)
		return ch, func() {}
	}
	if es.subs == nil {
		es.subs = make(map[chan InstanceEvent]bool)
	}
	es.subs[ch] = stateOnly
	return ch, func() {
		es.mu.Lock()
		defer es.mu.Unlock()
		if _, ok := es.subs[ch]; ok {
			delete(es.subs, ch)
			close(ch)
		}
	}
}

// refreshInstance 只通知浏览器重新读取面板记录，不把 Worker 回执当成最终状态，也不重复触发崩溃告警。
func (es *EventService) refreshInstance(uuid string) {
	if es != nil && uuid != "" {
		es.broadcast(InstanceEvent{InstanceUUID: uuid, Type: "instance_refresh", Timestamp: time.Now().Unix()})
	}
}

// StartWorkerStream 启动到指定 Worker 的事件流订阅（每节点单飞F4）。
// nodeUUID 为空时自动订阅所有已连接节点。
func (es *EventService) StartWorkerStream(nodeUUID string) {
	_, ok := es.pool.Get(nodeUUID)
	if !ok || es.ctx.Err() != nil {
		slog.Warn("EventService: 无法获取 Worker 客户端", "nodeUUID", nodeUUID)
		return
	}

	// 每节点单飞：已在订阅则忽略重复触发（瞬时 active=2 的 over-trigger 不得起重复长驻流）。
	es.streamMu.Lock()
	if es.streaming == nil {
		es.streaming = make(map[string]struct{})
	}
	if _, busy := es.streaming[nodeUUID]; busy {
		es.streamMu.Unlock()
		slog.Debug("EventService: 事件流已订阅，忽略重复触发", "nodeUUID", nodeUUID)
		return
	}
	es.streaming[nodeUUID] = struct{}{}
	es.streamMu.Unlock()

	go func() {
		defer func() {
			es.streamMu.Lock()
			delete(es.streaming, nodeUUID)
			es.streamMu.Unlock()
			// 断流退出与新隧道上线可能交错。上线回调若已被旧订阅挡住，释放标记后再检查一次。
			if es.ctx.Err() == nil {
				if _, ok := es.pool.Get(nodeUUID); ok {
					es.StartWorkerStream(nodeUUID)
				}
			}
		}()
		es.streamFromWorker(nodeUUID)
	}()
}

// 每轮重新取当前反向隧道绑定的客户端，避免重叠重连后继续使用旧连接。
func (es *EventService) streamFromWorker(nodeUUID string) {
	const initial = 250 * time.Millisecond
	delay := initial
	for es.ctx.Err() == nil {
		client, ok := es.pool.Get(nodeUUID)
		if !ok {
			return
		}
		stream, err := client.Worker.StreamInstanceEvents(es.ctx, &workerpb.StreamInstanceEventsRequest{})
		if err == nil {
			serial := es.nextStream.Add(1)
			for {
				var evt *workerpb.InstanceEvent
				evt, err = stream.Recv()
				if err != nil {
					break
				}
				delay = initial
				es.broadcast(InstanceEvent{
					InstanceUUID: evt.InstanceUuid, Type: evt.Type, Data: evt.Data, Timestamp: evt.Timestamp,
					streamID: serial,
				})
			}
		}
		if es.ctx.Err() != nil {
			return
		}
		slog.Warn("实例事件流断开，等待重新订阅", "nodeUUID", nodeUUID, "err", err, "delay", delay)
		select {
		case <-es.ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, 5*time.Second)
	}
}

// broadcast 扇出事件给所有订阅者。
func (es *EventService) broadcast(evt InstanceEvent) {
	// 仅持有 mu。分配序号和扇出必须同序，每个订阅者只执行一次非阻塞发送。
	es.mu.Lock()
	defer es.mu.Unlock()
	es.sequence++
	evt.broadcastSeq = es.sequence
	for ch, stateOnly := range es.subs {
		if stateOnly && evt.Type != "state_change" && evt.Type != "instance_refresh" {
			continue
		}
		select {
		case ch <- evt:
		default:
			// 订阅者处理过慢，丢弃事件
		}
	}
}

// Stop 停止事件服务。
func (es *EventService) Stop() {
	es.cancel()
	es.mu.Lock()
	for ch := range es.subs {
		close(ch)
	}
	es.subs = nil
	es.mu.Unlock()
}
