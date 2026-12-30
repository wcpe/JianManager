package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

var errManagedStopping = errors.New("Worker 正在准备停机，已暂停启动 Bot")

// ManagedStopShard 标识实际运行的分片。Generation 不暴露 Bot 标识或会话明文。
type ManagedStopShard struct {
	Index       int
	PID         int
	Connections int
	Generation  string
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

// ManagedStopSnapshot 仅采集已有子进程。子进程切换、心跳过期或容量与连接不符时不能确认空载。
func (m *Manager) ManagedStopSnapshot() ([]ManagedStopShard, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.capacity
	known := !m.starting && !m.stopping && !m.autoRestarting && len(m.pending) == 0
	if !m.running {
		return nil, known && m.cmd == nil && m.transport == nil && !m.hasDesiredRunningLocked() &&
			!c.Ready && c.ActiveBots == 0 && c.ConnectingBots == 0 && len(m.bots) == 0
	}
	pid := 0
	if m.cmd != nil && m.cmd.Process != nil {
		pid = m.cmd.Process.Pid
	}
	age := time.Since(c.ObservedAt)
	known = known && pid > 0 && m.transport != nil && c.Ready && !c.Legacy && c.WorkerEpoch != "" &&
		c.WorkerEpochGeneration > 0 && c.WorkerEpochGeneration == m.activeReaderGeneration &&
		age >= 0 && age <= 30*time.Second

	// 对代次和连接集合做稳定摘要。位置、心跳时间等持续变化的字段不影响确认。
	digest := sha256.New()
	fmt.Fprintf(digest, "%d %q %d\n", pid, c.WorkerEpoch, c.WorkerEpochGeneration)
	var active, connecting int
	for _, id := range slices.Sorted(maps.Keys(m.bots)) {
		state := m.bots[id]
		if state == nil || id == "" || state.ID != id || state.WorkerEpoch != c.WorkerEpoch ||
			state.WorkerEpochGeneration != c.WorkerEpochGeneration {
			known = false
			continue
		}
		switch state.Status {
		case "connected":
			active++
		case "connecting":
			connecting++
		case "disconnected":
			continue
		default:
			known = false
		}
		fmt.Fprintf(digest, "%q %q %d %q %d\n", id, state.SessionID, state.Generation, state.Status, state.ReconnectCount)
	}
	known = known && active == c.ActiveBots && connecting == c.ConnectingBots
	return []ManagedStopShard{{
		Index: m.shardIndex, PID: pid, Connections: max(active+connecting, c.ActiveBots+c.ConnectingBots),
		Generation: hex.EncodeToString(digest.Sum(nil)),
	}}, known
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
func (s *ShardedManager) ManagedStopSnapshot() ([]ManagedStopShard, bool) {
	s.mu.RLock()
	known := true
	for _, state := range s.shardStates {
		known = known && !state.retrying
	}
	s.mu.RUnlock()
	var out []ManagedStopShard
	for i, shard := range s.shards {
		current, ok := shard.ManagedStopSnapshot()
		known = known && ok
		if len(current) > 0 {
			current[0].Index = i
			out = append(out, current[0])
		}
	}
	return out, known
}
