package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"time"

	pb "github.com/wcpe/JianManager/proto/botworkerpb"
)

var errManagedStopping = errors.New("Worker 正在准备停机，已暂停启动 Bot")

// ManagedStopShard 标识实际运行的分片。Generation 不暴露 Bot 标识或会话明文。
type ManagedStopShard struct {
	Index       int
	PID         int
	Connections int
	Generation  string
	Sessions    []string
}

// SetManagedStopping 暂停启动与创建，保留现有连接和崩溃重拉的重试机会。
func (m *Manager) SetManagedStopping(paused bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if paused && m.managedResume == nil {
		m.managedResume = make(chan struct{})
	} else if !paused && m.managedResume != nil {
		close(m.managedResume)
		m.managedResume = nil
	}
}

// 暂停可能在读通道后、重拉或重放准入前发生。遇到该窗口重新等待，不消耗重试次数。
func (m *Manager) whenManagedResumed(ctx context.Context, action func() error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		m.mu.Lock()
		resume := m.managedResume
		m.mu.Unlock()
		if resume == nil {
			if err := action(); !errors.Is(err, errManagedStopping) {
				return err
			}
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-resume:
		}
	}
}

// 只在 Worker 内部保留原始 Bot ID、进程和传输句柄，绝不信任调用方提供的 PID。
type managedFleet struct {
	shard        ManagedStopShard
	cmd          *exec.Cmd
	done         chan struct{}
	transport    *grpcTransport
	epoch        ShardEpoch
	byGeneration map[int64][]string
}

func (m *Manager) stableManagedChildLocked(f *managedFleet) bool {
	c := m.capacity
	age := time.Since(c.ObservedAt)
	return m.running && !m.starting && !m.stopping && !m.autoRestarting && len(m.pending) == 0 &&
		m.cmd == f.cmd && m.waitDone == f.done && m.transport == f.transport &&
		c.Ready && !c.Legacy && c.WorkerEpoch != "" && c.WorkerEpochGeneration > 0 &&
		c.WorkerEpoch == f.epoch.Epoch && c.WorkerEpochGeneration == f.epoch.Generation &&
		c.WorkerEpochGeneration == m.activeReaderGeneration && age >= 0 && age <= 30*time.Second
}

// 读取已有子进程的完整快照，不通过普通请求路径刷新缓存或发布事件。
// m.mu 仅单独持有，锁内读取句柄和计数；RPC、排序和会话摘要计算全部在锁外。
func (m *Manager) inspectManagedFleet(ctx context.Context) (*managedFleet, bool) {
	m.mu.Lock()
	c := m.capacity
	if !m.running {
		known := !m.starting && !m.stopping && !m.autoRestarting && len(m.pending) == 0 &&
			m.cmd == nil && m.transport == nil && !m.hasDesiredRunningLocked() &&
			!c.Ready && c.ActiveBots == 0 && c.ConnectingBots == 0 && len(m.bots) == 0
		m.mu.Unlock()
		return nil, known && ctx.Err() == nil
	}
	f := &managedFleet{cmd: m.cmd, done: m.waitDone, transport: m.transport}
	f.epoch = ShardEpoch{Epoch: c.WorkerEpoch, Generation: c.WorkerEpochGeneration}
	f.shard = ManagedStopShard{Index: m.shardIndex, Connections: c.ActiveBots + c.ConnectingBots}
	if m.cmd != nil && m.cmd.Process != nil {
		f.shard.PID = m.cmd.Process.Pid
	}
	known := f.shard.PID > 0 && f.done != nil && f.transport != nil && f.transport.client != nil && m.stableManagedChildLocked(f)
	m.mu.Unlock()
	if !known || ctx.Err() != nil {
		return f, false
	}
	ctx, cancel := context.WithTimeout(ctx, grpcUnaryTimeout)
	defer cancel()
	snapshot, err := f.transport.client.GetFleetSnapshot(ctx, &pb.GetFleetSnapshotRequest{})
	if err != nil || snapshot == nil {
		return f, false
	}
	states := make(map[string]*pb.BotStateSnapshot, len(snapshot.Bots))
	for _, state := range snapshot.Bots {
		if state.GetId() == "" || states[state.Id] != nil || state.Generation < 0 ||
			state.WorkerEpoch != c.WorkerEpoch || state.WorkerEpochGeneration != c.WorkerEpochGeneration {
			return f, false
		}
		states[state.Id] = state
	}

	// 对代次和连接集合做稳定摘要。位置、心跳时间等持续变化的字段不影响确认。
	digest := sha256.New()
	fmt.Fprintf(digest, "%d %q %d\n", f.shard.PID, c.WorkerEpoch, c.WorkerEpochGeneration)
	f.byGeneration = make(map[int64][]string)
	sessions := make(map[string]bool)
	var active, connecting int
	for _, id := range slices.Sorted(maps.Keys(states)) {
		state := states[id]
		status := botStatusFromProto(state.Status)
		fmt.Fprintf(digest, "%q %q %d %q %d\n", id, state.SessionId, state.Generation, status, state.ReconnectCount)
		f.byGeneration[state.Generation] = append(f.byGeneration[state.Generation], id)
		switch status {
		case "connected":
			active++
		case "connecting":
			connecting++
		case "disconnected":
			continue
		default:
			return f, false
		}
		// 旧的单 Bot 创建允许没有会话号，使用独立命名空间的 Bot 摘要标识。
		session := "session:" + state.SessionId
		if state.SessionId == "" {
			session = "bot:" + id
		}
		sum := sha256.Sum256([]byte(session))
		sessions[hex.EncodeToString(sum[:6])] = true
	}
	f.shard.Generation = hex.EncodeToString(digest.Sum(nil))
	f.shard.Sessions = slices.Sorted(maps.Keys(sessions))
	m.mu.Lock()
	current := m.capacity
	known = m.stableManagedChildLocked(f) &&
		active == current.ActiveBots && connecting == current.ConnectingBots
	m.mu.Unlock()
	f.shard.Connections = max(active+connecting, current.ActiveBots+current.ConnectingBots)
	return f, known && ctx.Err() == nil
}

// SetManagedStopping 先关分片自愈入口，再暂停每片的崩溃重拉。解除时按相反顺序恢复。
func (s *ShardedManager) SetManagedStopping(paused bool) {
	s.managedMu.Lock()
	defer s.managedMu.Unlock()
	if paused {
		s.mu.Lock()
		s.managedStopping = true
		s.mu.Unlock()
	}
	for _, shard := range s.shards {
		shard.SetManagedStopping(paused)
	}
	if !paused {
		s.mu.Lock()
		s.managedStopping = false
		s.mu.Unlock()
	}
}

// ManagedStopSnapshot 保留可观测的分片，任一分片状态未知时整个快照均不可用于提交停机。
func (s *ShardedManager) ManagedStopSnapshot(ctx context.Context) ([]ManagedStopShard, bool) {
	s.mu.RLock()
	known := true
	for _, state := range s.shardStates {
		known = known && !state.retrying
	}
	s.mu.RUnlock()
	var out []ManagedStopShard
	for i, shard := range s.shards {
		current, ok := shard.inspectManagedFleet(ctx)
		known = known && ok
		if current != nil {
			current.shard.Index = i
			out = append(out, current.shard)
		}
	}
	return out, known
}

// StopManagedShard 仅断开本次确认的分片。Stop 会取消子进程上下文并强杀，
// 因此此处独立发送中断，只复用 waitChild 对该子进程唯一一次 Wait 的结果。
func (s *ShardedManager) StopManagedShard(ctx context.Context, expected ManagedStopShard) error {
	s.mu.RLock()
	paused := s.managedStopping && !s.stopped
	s.mu.RUnlock()
	if !paused || expected.Index < 0 || expected.Index >= len(s.shards) {
		return errors.New("Bot 停机准备已失效")
	}
	m := s.shards[expected.Index]
	f, known := m.inspectManagedFleet(ctx)
	if !known || f == nil || f.shard.PID != expected.PID || f.shard.Generation != expected.Generation ||
		f.shard.Connections != expected.Connections || !slices.Equal(f.shard.Sessions, expected.Sessions) {
		return errors.New("Bot 分片或会话已变化")
	}
	// m.mu 仅检查本代句柄，不跨越任何 RPC、系统信号或 Wait。
	m.mu.Lock()
	valid := m.managedResume != nil && m.stableManagedChildLocked(f)
	m.mu.Unlock()
	if !valid {
		return errors.New("Bot 分片已换代或暂停已解除")
	}
	ctx, cancel := context.WithTimeout(ctx, grpcUnaryTimeout)
	defer cancel()
	for _, generation := range slices.Sorted(maps.Keys(f.byGeneration)) {
		ids := f.byGeneration[generation]
		resp, err := f.transport.client.StopBots(ctx, &pb.StopBotsRequest{
			BotIds: ids, Generation: generation, Reason: "worker-shutdown",
		})
		if err := validateBatchReceipt(nil, ids, resp.GetResults(), err); err != nil {
			return fmt.Errorf("停止 Bot 回执无效: %w", err)
		}
		for _, result := range resp.Results {
			if !result.Accepted || result.Skipped || result.Status != "stopped" || result.ErrorCode != "" || result.Error != "" {
				return errors.New("Bot 未确认断开")
			}
		}
		m.rememberDesiredStopped(ids, generation)
	}
	// 逐项回执不能替代全量复核。即使预览为空，也须确认没有残留或新增连接。
	empty, err := f.transport.client.GetFleetSnapshot(ctx, &pb.GetFleetSnapshotRequest{})
	if err != nil || empty == nil || len(empty.Bots) != 0 || ctx.Err() != nil {
		return errors.New("无法核实 Bot 已全部断开")
	}
	m.mu.Lock()
	if m.managedResume == nil || !m.stableManagedChildLocked(f) || ctx.Err() != nil {
		m.mu.Unlock()
		return errors.New("Bot 分片停止期间已换代")
	}
	m.stopping = true
	clear(m.desired)
	m.mu.Unlock()
	if err := interruptManagedChild(ctx, f.cmd.Process); err != nil {
		m.mu.Lock()
		if m.cmd == f.cmd {
			m.stopping = false
		}
		m.mu.Unlock()
		return fmt.Errorf("请求 Bot 分片优雅退出: %w", err)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.done:
		// mcbot 捕获中断后返回 130，旧版保留系统默认中断状态。仅在停止回执与空快照
		// 均通过后接受本次信号的退出状态，其他信号和异常退出均不能作为收尾凭据。
		state := f.cmd.ProcessState
		if state == nil || !(state.Success() || state.ExitCode() == 130 || managedDefaultInterrupt(state)) {
			return errors.New("Bot 分片未正常退出")
		}
		return ctx.Err()
	}
}
