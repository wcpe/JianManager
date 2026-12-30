package process

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/wcpe/JianManager/internal/worker/daemon"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	processRunning = "running"
	processExited  = "exited"
	processUnknown = "unknown"
)

type daemonObserver interface {
	observeProcesses() *workerpb.InstanceLifecycle
}

// checkStopIdentity 防止旧控制连接断开后的即时拨号误停同一地址上的新一代。
func (d *daemonStrategy) checkStopIdentity() error {
	d.mu.Lock()
	pid, generation := d.wrapperPID, d.generation
	d.mu.Unlock()
	if generation == "" {
		return nil
	}
	pf := daemon.NewPIDFile(daemon.PIDFileName(d.pidDir, d.spec.UUID))
	rec, err := pf.ReadRecord()
	if errors.Is(err, os.ErrNotExist) {
		// 已清理时仍走 Process.Kill 的已退出判定，最终由 stopLocked 核实退出凭据。
		return nil
	}
	if err != nil {
		return fmt.Errorf("停止前读取进程记录失败: %w", err)
	}
	if rec.InstanceUUID != d.spec.UUID || rec.Generation != generation || rec.WrapperPID != pid {
		return errors.New("托管进程记录与本次运行不匹配，取消停止")
	}
	return nil
}

// waitForDaemonExit 在控制帧发送成功后等到同一代的两个进程都退出。
// 旧 wrapper 没有退出凭据，沿用已有的启动前等待，不能据此吞掉停止错误。
func (d *daemonStrategy) waitForDaemonExit(ctx context.Context) error {
	d.mu.Lock()
	pid, generation := d.wrapperPID, d.generation
	d.mu.Unlock()
	if generation == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, daemon.PriorExitBudget(d.spec.GracefulStopTimeoutSeconds))
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		alive, err := d.mgr.probePID(pid)
		if err != nil {
			return fmt.Errorf("核实托管进程退出失败: %w", err)
		}
		if !alive {
			facts := d.observeProcesses()
			if facts.Wrapper == processExited && facts.Business == processExited {
				return nil
			}
			if facts.PendingReason != "" {
				return errors.New(facts.PendingReason)
			}
			return errors.New("托管进程已退出，业务进程仍在运行")
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("等待托管进程退出: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

// Worker 重启后，已收摊的 wrapper 无法经活动 PID 文件接管。
// 仅使用带代号的退出凭据复核，不凭「没有接管到」推断业务停止。
func (m *Manager) restoredDaemon(uuid, workDir string) *daemonStrategy {
	d := newDaemonStrategy(m, CommandSpec{UUID: uuid, WorkDir: workDir, ProcessType: ProcessTypeDaemon})
	pf := daemon.NewPIDFile(daemon.PIDFileName(m.pidDir, uuid))
	if rec, err := pf.ExitReceipt().ReadRecord(); err == nil && rec.Generation != "" && rec.InstanceUUID == uuid {
		d.wrapperPID, d.generation = rec.WrapperPID, rec.Generation
	}
	return d
}

func (m *Manager) probePID(pid int) (bool, error) {
	if m.recoverPIDAlive != nil {
		return m.recoverPIDAlive(pid), nil
	}
	return daemon.ProbePID(pid)
}

// observeProcesses 只读活动记录与退出凭据。不能拨号探活：wrapper 接受新连接会踢掉控制连接。
// wrapper、控制连接、业务进程分别取证，缺记录/权限不足/归属不明都不能作为退出证据。
func (d *daemonStrategy) observeProcesses() *workerpb.InstanceLifecycle {
	d.mu.Lock()
	pid, generation, connected, oomExited := d.wrapperPID, d.generation, d.conn != nil, d.oomExited
	d.mu.Unlock()
	o := &workerpb.InstanceLifecycle{Business: processUnknown, Wrapper: processUnknown, Connected: connected, CheckedAtMs: time.Now().UnixMilli()}
	// 仅在 Wait 已回收本代 wrapper、同一实例组有 OOM 增量并且 populated=0 时成立。
	// 这条内核证据覆盖进程在首次写 PID 之前就耗尽内存的情况。
	if oomExited {
		o.Wrapper, o.Business, o.Connected = processExited, processExited, false
		o.ConfirmedAtMs = o.CheckedAtMs
		return o
	}
	pending := func(reason string) *workerpb.InstanceLifecycle { o.PendingReason = reason; return o }
	if pid <= 0 {
		return pending("缺少托管进程标识")
	}
	pf := daemon.NewPIDFile(daemon.PIDFileName(d.pidDir, d.spec.UUID))
	rec, err := pf.ReadRecord()
	receipt := errors.Is(err, os.ErrNotExist) && generation != ""
	if receipt {
		rec, err = pf.ExitReceipt().ReadRecord()
	}
	if err != nil {
		return pending("无法读取本次运行的进程记录或退出凭据")
	}
	if rec.InstanceUUID != d.spec.UUID || rec.WrapperPID != pid || rec.Generation != generation ||
		(rec.WorkDir != "" && d.spec.WorkDir != "" && !samePath(rec.WorkDir, d.spec.WorkDir)) {
		return pending("托管进程记录与本次运行不匹配")
	}
	wrapper, err := d.mgr.probePID(pid)
	if err != nil {
		return pending("无法核实托管进程是否存活")
	}
	if wrapper {
		if !connected && !d.mgr.verifyProcessOwnership(pid, d.spec.UUID, d.spec.WorkDir, true) {
			return pending("无法确认托管进程归属")
		}
		o.Wrapper = processRunning
	} else {
		o.Wrapper = processExited
		o.Connected = false
	}
	if rec.JavaPID <= 0 || rec.JavaPID == pid {
		return pending("尚无独立的业务进程记录")
	}
	child, err := d.mgr.probePID(rec.JavaPID)
	if err != nil {
		return pending("无法核实业务进程是否存活")
	}
	if child && (receipt || !d.mgr.verifyProcessOwnership(rec.JavaPID, d.spec.UUID, d.spec.WorkDir, false)) {
		return pending("无法确认业务进程归属")
	}
	// 读数期间可能已经切换到新一代或开始下一次自动重启，不能混用两次读数。
	current, err := pf.ReadRecord()
	if receipt {
		if !errors.Is(err, os.ErrNotExist) {
			return pending("托管记录已变化，等待再次核对")
		}
	} else if err != nil || *current != *rec {
		return pending("业务进程记录已变化，等待再次核对")
	}
	o.Business = processExited
	if child {
		o.Business = processRunning
	}
	o.ConfirmedAtMs = o.CheckedAtMs
	return o
}

// 事件和巡检只触发复核。实例已移除或被新一代替换时不回写，由新一代继续上报。
func (m *Manager) refreshLifecycle(uuid string) {
	if _, _, err := m.InspectLifecycle(uuid); err != nil {
		slog.Debug("跳过已变化实例的进程复核", "instanceId", uuid, "error", err)
	}
}

// InspectLifecycle 供心跳、熔断巡检和人工复核共用。只核对，不发起或补发启停。
func (m *Manager) InspectLifecycle(uuid string) (InstanceState, *workerpb.InstanceLifecycle, error) {
	m.mu.RLock()
	inst := m.instances[uuid]
	if inst == nil {
		m.mu.RUnlock()
		return "", nil, fmt.Errorf("%w: %s", ErrInstanceNotFound, uuid)
	}
	state, strategy := inst.State, inst.strategy
	if direct := inst.pendingDirectGroup; direct != nil && strategy == direct && state == StateStopping {
		m.mu.RUnlock()
		return m.recheckDirectStop(inst, direct), nil, nil
	}
	if docker, ok := strategy.(*dockerStrategy); ok && state == StateStarting {
		m.mu.RUnlock()
		return m.recheckDockerStart(inst, docker), nil, nil
	}
	observer, ok := strategy.(daemonObserver)
	_, broken := m.isCircuitBroken(uuid)
	unsupervised := strategy == nil && inst.processType == ProcessTypeDaemon
	restored := unsupervised && broken
	workDir := inst.WorkDir
	if !ok && !unsupervised {
		m.mu.RUnlock()
		return state, nil, nil
	}
	o := &workerpb.InstanceLifecycle{
		Business: processUnknown, Wrapper: processUnknown, CheckedAtMs: time.Now().UnixMilli(),
		ConfirmedAtMs: inst.confirmedAtMs, AutoRestart: inst.AutoRestart,
	}
	m.mu.RUnlock()
	if !inst.operationMu.TryLock() {
		o.InFlight = true
		o.PendingReason = "生命周期操作仍在执行，等待操作结束后复核"
		o.CircuitReason, _ = m.isCircuitBroken(uuid)
		return state, o, nil
	}
	defer inst.operationMu.Unlock()
	switch {
	case restored:
		o = m.restoredDaemon(uuid, workDir).observeProcesses()
	case unsupervised:
		// 重登与接管可并发。旧记录仍存在或无权访问时，不能把初始 STOPPED 当成退出证据。
		if _, err := os.Stat(daemon.PIDFileName(m.pidDir, uuid)); errors.Is(err, os.ErrNotExist) {
			return state, nil, nil
		}
		o.PendingReason = "旧托管进程尚未接管，等待确认进程归属"
	default:
		o = observer.observeProcesses()
	}
	m.mu.Lock()
	if m.instances[uuid] != inst || inst.strategy != strategy || inst.State != state {
		m.mu.Unlock()
		return "", nil, fmt.Errorf("实例 %s 在复核期间已变化", uuid)
	}
	o.CircuitReason, _ = m.isCircuitBroken(uuid)
	o.AutoRestart = inst.AutoRestart && o.CircuitReason == ""
	if o.ConfirmedAtMs != 0 {
		inst.confirmedAtMs = o.ConfirmedAtMs
	}
	o.ConfirmedAtMs = inst.confirmedAtMs
	old := state
	switch {
	case restored && o.Business == processExited && o.Wrapper == processExited:
		state = StateCrashed
	case state == StateStopping:
		switch {
		case o.Business == processExited && o.Wrapper == processExited:
			state = StateStopped
			inst.CrashCount = 0
			inst.stopFailure = ""
			m.clearRestartWindow(uuid)
		case o.Business == processRunning:
			state = StateRunning
		case o.PendingReason == "":
			o.PendingReason = "业务进程已退出，等待托管进程退出"
		}
	case state == StateStarting && o.Business == processRunning:
		state = StateRunning
	case state == StateStarting && o.Business == processExited && o.Wrapper == processExited:
		state = StateCrashed
	case state == StateStarting && o.PendingReason == "":
		o.PendingReason = "业务尚未就绪，等待托管进程确认"
	case !restored && state == StateCrashed && o.Business == processRunning:
		state = StateRunning
	case state == StateRunning && o.Business == processExited && (o.CircuitReason != "" || o.Wrapper == processExited):
		state = StateCrashed
	case state == StateRunning && o.Business == processRunning:
		inst.stopFailure = ""
	}
	if inst.stopFailure != "" && state == StateStopping {
		o.PendingReason = inst.stopFailure + "。" + o.PendingReason
	}
	inst.State = state
	m.mu.Unlock()
	m.emitObservedState(uuid, old, state)
	return state, o, nil
}
