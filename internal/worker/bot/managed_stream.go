package bot

import (
	"context"
	"log/slog"
	"time"
)

// 受管停机提交后只等本代 Wait 确认退出。若仅在准备时断流，原进程仍可能
// 持有会话，取消准备后只重连同一分片，不启动第二份，也不重放创建请求。
func (m *Manager) onGRPCStreamLost(ctx context.Context, info grpcStartInfo, old *grpcTransport, reason string) {
	m.mu.Lock()
	if ctx.Err() != nil || !m.running || m.activeReaderGeneration != info.generation || m.cmd != info.child || m.transport != old {
		m.mu.Unlock()
		return
	}
	if !m.stopping && m.managedResume == nil {
		slog.Warn("gRPC bot-worker 传输不健康，隔离并终止 child", "reason", reason, "generation", info.generation)
		_ = m.cmd.Process.Kill()
		m.mu.Unlock()
		return
	}
	if m.capacity.Ready {
		m.readyCh = make(chan struct{})
		m.bumpCapacityGenerationLocked(0)
	}
	m.capacity.Ready = false
	m.capacity.UnavailableReason = "Bot 停机期间事件流已断开"
	epoch, committed := m.capacity.WorkerEpoch, m.stopping
	m.mu.Unlock()
	if committed {
		return
	}
	delay := 200 * time.Millisecond
	for ctx.Err() == nil {
		m.mu.Lock()
		active := m.running && !m.stopping && m.cmd == info.child && m.activeReaderGeneration == info.generation &&
			m.transport == old && m.capacity.WorkerEpoch == epoch
		resume := m.managedResume
		m.mu.Unlock()
		if !active {
			return
		}
		if resume != nil {
			select {
			case <-ctx.Done():
				return
			case <-resume:
				continue
			}
		}
		if err := m.attachGRPC(ctx, info, old, epoch); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			delay = min(delay*2, 5*time.Second)
		}
	}
}
