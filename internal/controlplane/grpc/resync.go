package grpc

import (
	"sync"
	"time"
)

// ResyncDeduper 按节点对「实例规格重推」（InstanceService.ResyncNode）做单飞 + 节流（②）。
//
// 背景：重推触发当前多源化——隧道 onOpen、Register 成功、心跳兜底都会触发同一入口。
// 多源必然带来重复触发（如瞬时 active=2 的两次 onOpen、Register 紧随心跳）；由于 Worker 侧
// ResyncInstances 是「只补不覆盖」的幂等语义，重复触发无副作用，但会产生冗余 RPC。本类型
// 以「同节点单飞 + 冷却窗口」吸收重复：心跳兜底走 Trigger 节流，避免每拍全量重推；
// 隧道建立与注册成功走 TriggerNow——Worker 重启后内存注册表为空，重连是唯一的权威信号，
// 若被冷却吞掉，停止实例的备份/文件操作会在最长一个冷却周期内以 INSTANCE_NOT_STOPPED 等
// 误导性错误全部失败。TriggerNow 不受冷却节流，在飞期间的事件合并登记、完成后补推一次。
type ResyncDeduper struct {
	mu       sync.Mutex
	inflight map[string]struct{}
	pending  map[string]func(string)
	last     map[string]time.Time
	cooldown time.Duration
	now      func() time.Time
}

// NewResyncDeduper 创建去重器。cooldown<=0 表示仅单飞、不节流。
func NewResyncDeduper(cooldown time.Duration) *ResyncDeduper {
	if cooldown < 0 {
		cooldown = 0
	}
	return &ResyncDeduper{
		inflight: make(map[string]struct{}),
		pending:  make(map[string]func(string)),
		last:     make(map[string]time.Time),
		cooldown: cooldown,
		now:      time.Now,
	}
}

// run 执行一次重推并按需接力补推：TriggerNow 在飞期间登记的事件不丢。
func (d *ResyncDeduper) run(nodeUUID string, fn func(string)) {
	for {
		fn(nodeUUID)
		d.mu.Lock()
		next, more := d.pending[nodeUUID]
		if more {
			delete(d.pending, nodeUUID)
			d.last[nodeUUID] = d.now()
			fn = next
			d.mu.Unlock()
			continue
		}
		delete(d.inflight, nodeUUID)
		d.mu.Unlock()
		return
	}
}

// Trigger 触发该节点的一次重推：同节点已有在飞、或处于冷却窗口内则跳过（幂等）。
// 心跳兜底走本入口——每拍心跳都调用，节流是必需的；被跳过时无需登记，下一拍会再来。
// fn 在独立 goroutine 中执行，避免阻塞触发方（可能位于心跳/隧道回调路径）。
// 返回 true 表示本次真正发起了重推。
func (d *ResyncDeduper) Trigger(nodeUUID string, fn func(string)) bool {
	if d == nil || nodeUUID == "" || fn == nil {
		return false
	}
	now := d.now()
	d.mu.Lock()
	if _, busy := d.inflight[nodeUUID]; busy {
		d.mu.Unlock()
		return false
	}
	if last, ok := d.last[nodeUUID]; ok && now.Sub(last) < d.cooldown {
		d.mu.Unlock()
		return false
	}
	d.inflight[nodeUUID] = struct{}{}
	d.last[nodeUUID] = now
	d.mu.Unlock()

	go d.run(nodeUUID, fn)
	return true
}

// TriggerNow 触发连接事件（隧道建立/注册成功）的重推：不受冷却窗口节流。
// Worker 重启后内存实例注册表为空，重连是必须送达的信号；在飞期间到达的事件
// 合并登记一次，完成后接力补推（在飞重推可能落在已失效的旧连接上）。
// 执行后同样刷新节流基准，心跳兜底仍按冷却抑制，防止每拍全量重推。
func (d *ResyncDeduper) TriggerNow(nodeUUID string, fn func(string)) bool {
	if d == nil || nodeUUID == "" || fn == nil {
		return false
	}
	now := d.now()
	d.mu.Lock()
	if _, busy := d.inflight[nodeUUID]; busy {
		d.pending[nodeUUID] = fn
		d.mu.Unlock()
		return true
	}
	d.inflight[nodeUUID] = struct{}{}
	d.last[nodeUUID] = now
	d.mu.Unlock()

	go d.run(nodeUUID, fn)
	return true
}
