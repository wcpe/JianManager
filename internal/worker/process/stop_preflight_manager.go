package process

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

var errManagedStopping = errors.New("Worker 正在准备停机，暂不接受新的实例操作")

// SetManagedStopping 在复核负载前暂停新操作。已越过准入点的请求仍持有
// operationMu 或已登记 backupOp，快照会据此拒绝停机。取消准备后恢复准入。
func (m *Manager) SetManagedStopping(stopping bool) {
	m.mu.Lock()
	if stopping && m.managedResume == nil {
		m.managedResume = make(chan struct{})
	} else if !stopping && m.managedResume != nil {
		close(m.managedResume)
		m.managedResume = nil
	}
	m.mu.Unlock()
}

// 延迟重拉碰到准备窗口时不丢掉这次重试。等待期间实例或策略被替换就放弃。
func (m *Manager) restartAfterCrash(uuid string, stillCrashed func(IProcessCommand) bool) error {
	ctx := context.Background()
	for {
		inst, err := m.lockInstanceOperationContext(ctx, uuid)
		if err == nil {
			defer inst.operationMu.Unlock()
			return m.startWithPolicy(ctx, uuid, inst, false, stillCrashed)
		}
		if !errors.Is(err, errManagedStopping) {
			return err
		}
		m.mu.RLock()
		resume := m.managedResume
		m.mu.RUnlock()
		if resume != nil {
			<-resume
		}
	}
}

// SnapshotStop 从实例生命周期、进程及未被接管的 PID 记录读取本代停机影响。
// 不拿 Manager 锁等待系统调用，也不经拨号接管或修改运行状态。
func (m *Manager) SnapshotStop(ctx context.Context) StopPreflightEvidence {
	m.mu.RLock()
	e := StopPreflightEvidence{LoadKnown: m.instances != nil, LoadFresh: true, TakeoverPending: len(m.takeoverPending) > 0 || len(m.deleting) > 0}
	instances := make([]*Instance, 0, len(m.instances))
	for _, inst := range m.instances {
		instances = append(instances, inst)
	}
	if len(m.foreignRuntimes) > 0 {
		e.LoadKnown = false
	}
	m.mu.RUnlock()
	slices.SortFunc(instances, func(a, b *Instance) int { return strings.Compare(a.UUID, b.UUID) })
	supervised := make(map[string]bool)
	for _, inst := range instances {
		if ctx.Err() != nil {
			e.LoadFresh = false
			return e
		}
		target, task := m.inspectStopTarget(ctx, inst)
		if task.Active {
			e.Tasks = append(e.Tasks, task)
		}
		if target.Active && target.ProcessType == ProcessTypeDaemon && target.DaemonPreserved {
			supervised[inst.UUID] = true
		}
		e.Targets = append(e.Targets, target)
	}

	// 接管重试耗尽后，仍存活的进程对只留在磁盘。此时内存表为空也不能判空载。
	entries, err := os.ReadDir(m.pidDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		e.LoadKnown = false
	}
	m.checkDockerStop(ctx, entries, &e, nil)
	for _, entry := range entries {
		if id, ok := strings.CutSuffix(entry.Name(), ".pid"); ok && !supervised[id] {
			e.TakeoverPending = true
		}
	}
	m.mu.RLock()
	if len(m.instances) != len(instances) || len(m.foreignRuntimes) > 0 || len(m.takeoverPending) > 0 || len(m.deleting) > 0 {
		e.LoadFresh = false
	}
	m.mu.RUnlock()
	return e
}

func (m *Manager) inspectStopTarget(ctx context.Context, inst *Instance) (StopTargetEvidence, StopTaskEvidence) {
	target := StopTargetEvidence{ID: inst.UUID}
	task := StopTaskEvidence{ID: inst.UUID, Active: true}
	if !inst.operationMu.TryLock() {
		task.Kind, task.Stage = StopTaskOperation, "实例生命周期操作中"
		return target, task
	}
	defer inst.operationMu.Unlock()
	m.mu.RLock()
	target.Name, target.ProcessType = inst.Name, inst.processType
	state, strategy := inst.State, inst.strategy
	// 上次停止可能仅因后代晚于外层命令退出而失败。持有原策略时允许重新核验进程组，
	// 不重发停止命令，也不在预检时改写实例的生命周期状态。
	recheckDirect := inst.pendingDirectGroup != nil && strategy == inst.pendingDirectGroup && state == StateStopping && target.ProcessType == ProcessTypeDirect
	unknown := m.instances[inst.UUID] != inst || inst.AdoptedPID != 0 || (inst.stopFailure != "" && !recheckDirect) || inst.strategyResetting
	backup := inst.backupOp
	m.mu.RUnlock()
	switch {
	case backup == backupWorld:
		task.Kind = StopTaskBackup
	case backup == backupRestore:
		task.Kind = StopTaskRestore
	case state == StateStarting:
		task.Kind = StopTaskStartup
	case state == StateStopping && !recheckDirect:
		task.Kind = StopTaskShutdown
	default:
		task.Active = false
	}
	if task.Active {
		return target, task
	}
	target.Active = state == StateRunning
	if unknown || (!recheckDirect && state != StateRunning && state != StateStopped && state != StateCrashed) {
		target.BlockReason = "实例状态或归属不明，请先在面板核实"
		return target, task
	}

	switch target.ProcessType {
	case ProcessTypeDaemon:
		if strategy == nil && state == StateStopped {
			// 残留的 PID 记录由 SnapshotStop 统一检查。
			break
		}
		if d, ok := strategy.(*daemonStrategy); ok {
			// 准入复核被拒或启动提交前取消时保留了启动规格，但从未持有 wrapper。
			// 仅按静态登记处理，磁盘上的旧代 PID 记录仍由 SnapshotStop 拦截。
			d.mu.Lock()
			unstarted := state == StateStopped && d.state == StateStopped && d.spec.UUID == inst.UUID &&
				d.wrapperCmd == nil && d.wrapperPID == 0 && d.generation == "" && d.conn == nil && !d.recovered
			d.mu.Unlock()
			if unstarted {
				break
			}
			pidFile := daemon.NewPIDFile(daemon.PIDFileName(m.pidDir, inst.UUID))
			before, readErr := pidFile.ReadRecord()
			facts := d.observeProcesses()
			if target.Active && facts.Wrapper == processRunning && facts.Business == processRunning && facts.Connected {
				rec, err := pidFile.ReadRecord()
				d.mu.Lock()
				// wrapper 可在 Worker 之外自动重拉业务，前后两次记录必须仍指向同一子进程。
				if err == nil && readErr == nil && *before == *rec && d.conn != nil && !d.closed &&
					rec.InstanceUUID == inst.UUID && rec.WrapperPID == d.wrapperPID && rec.Generation != "" && rec.Generation == d.generation && rec.JavaPID > 0 {
					target.PID, target.Generation, target.ChildPIDs = rec.WrapperPID, rec.Generation, []int{rec.JavaPID}
					target.DaemonPreserved = true
				}
				d.mu.Unlock()
			} else if !target.Active && facts.Wrapper == processExited && facts.Business == processExited {
				break
			}
		}
		if !target.DaemonPreserved {
			target.BlockReason = "daemon 进程和接管连接未核实，请先在面板核实"
		}
	case ProcessTypeDirect, ProcessTypeDocker:
		if target.ProcessType == ProcessTypeDirect && strategy == nil && state == StateStopped {
			break
		}
		if !inspectManagedProcess(ctx, strategy, &target) {
			target.BlockReason = "无法核实 " + string(target.ProcessType) + " 进程或优雅停止能力，请先通过面板处理"
		}
	default:
		target.BlockReason = "运行类型未知，请先在面板核实"
	}
	m.mu.RLock()
	if m.instances[inst.UUID] != inst || state != inst.State || strategy != inst.strategy {
		target.BlockReason = "实例状态已变化，请重新预检"
	}
	m.mu.RUnlock()
	return target, task
}

// StopManagedTarget 只停止已核对的 direct 或 Docker 实例。保留 daemon 控制连接
// 直到 Worker 正常收尾。旧的 StopAll 有强杀兜底，不能用作受管优雅停止证明。
func (m *Manager) StopManagedTarget(ctx context.Context, target StopTargetEvidence) (StopTargetEvidence, error) {
	if !target.Active || (target.ProcessType != ProcessTypeDirect && target.ProcessType != ProcessTypeDocker) {
		return target, errors.New("不支持的受管停机目标")
	}
	m.mu.RLock()
	inst := m.instances[target.ID]
	m.mu.RUnlock()
	if inst == nil || !inst.operationMu.TryLock() {
		return target, errors.New("实例已变化或正在执行操作")
	}
	defer inst.operationMu.Unlock()

	m.mu.Lock()
	strategy := inst.strategy
	if m.managedResume == nil || m.instances[target.ID] != inst || inst.State != StateRunning || inst.processType != target.ProcessType || strategy == nil || inst.backupOp != backupIdle || ctx.Err() != nil {
		m.mu.Unlock()
		return target, errors.New("实例状态已变化或准备已失效")
	}
	inst.State = StateStopping
	m.mu.Unlock()
	m.emitStateChange(target.ID, StateRunning, StateStopping)
	target.ExitVerified, target.ContainerStopped, target.GracefulStopRequested = false, false, false
	err := stopManagedProcess(ctx, strategy, &target)
	notSent := err != nil && !target.GracefulStopRequested && strategy.State() == StateRunning
	if err == nil && !ClassifyStopResults([]StopTargetEvidence{target}).RestartAllowed {
		err = errors.New("退出结果未核实")
	}
	if d, ok := strategy.(*directStrategy); ok && err != nil && !notSent {
		// 预检已确认的子进程可能另建了进程组。只保留供人工处置后复核的 PID，不向其发信号。
		d.mu.Lock()
		d.unconfirmedChildren = slices.Clone(target.ChildPIDs)
		d.mu.Unlock()
	}
	m.mu.Lock()
	if m.instances[target.ID] != inst || inst.strategy != strategy || inst.State != StateStopping {
		m.mu.Unlock()
		return target, errors.New("停止期间实例状态已变化")
	}
	inst.pendingDirectGroup = nil
	if err != nil {
		if notSent {
			inst.State = StateRunning
			m.mu.Unlock()
			m.emitStateChange(target.ID, StateStopping, StateRunning)
			return target, err
		}
		inst.stopFailure = "本机受管停止未核实"
		m.mu.Unlock()
		return target, fmt.Errorf("实例 %s 停止未核实: %w", target.ID, err)
	}
	inst.State, inst.CrashCount, inst.stopFailure = StateStopped, 0, ""
	m.mu.Unlock()
	m.clearRestartWindow(target.ID)
	m.emitActionResult(target.ID, strategy, StateStopping, StateStopped)
	return target, nil
}
