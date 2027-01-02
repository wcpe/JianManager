package process

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/wcpe/JianManager/internal/worker/daemon"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var ErrSafeStopBlocked = errors.New("安全停服条件未满足，请复核业务进程、控制连接、在线人数和操作期限")

// InspectSafeLifecycle 只认可能核验当前业务进程代次的守护进程。
func (m *Manager) InspectSafeLifecycle(ctx context.Context, target *workerpb.SafeLifecycleTarget) (*workerpb.SafeLifecycleReceipt, error) {
	inst, err := m.lockInstanceOperationContext(ctx, target.GetInstanceUuid())
	if err != nil {
		return nil, err
	}
	defer inst.operationMu.Unlock()
	return m.safeReceipt(inst, target)
}

// safeReceipt 在单实例操作门内读取进程凭据。管理器锁只保护内存快照，不跨文件及进程查询。
func (m *Manager) safeReceipt(inst *Instance, target *workerpb.SafeLifecycleTarget) (*workerpb.SafeLifecycleReceipt, error) {
	m.mu.RLock()
	state, port, dir, kind := inst.State, inst.ServerPort, inst.WorkDir, inst.processType
	strategy, _ := inst.strategy.(*daemonStrategy)
	m.mu.RUnlock()
	id := target.GetInstanceUuid()
	if kind != ProcessTypeDaemon || port <= 0 || port > 65535 || uint32(port) != target.GetServerPort() || id == "" {
		return nil, ErrSafeStopBlocked
	}
	file := daemon.NewPIDFile(daemon.PIDFileName(m.pidDir, id))
	if state == StateStopped {
		if _, err := os.Stat(file.Path()); !errors.Is(err, os.ErrNotExist) {
			return nil, ErrSafeStopBlocked
		}
		file = file.ExitReceipt()
		strategy = m.restoredDaemon(id, dir)
	} else if state != StateRunning || strategy == nil {
		return nil, ErrSafeStopBlocked
	}
	readAt := time.Now().UnixMilli()
	record, err := file.ReadRecord()
	if err != nil || record.InstanceUUID != id || record.Generation == "" || !samePath(record.WorkDir, dir) ||
		len(record.JavaRunID) != 36 || uuid.Validate(record.JavaRunID) != nil || record.JavaRunID == uuid.Nil.String() {
		return nil, ErrSafeStopBlocked
	}
	facts := strategy.observeProcesses()
	running := state == StateRunning && record.SafeStopID == "" && facts.Connected && facts.Business == processRunning && facts.Wrapper == processRunning
	stopped := state == StateStopped && facts.Business == processExited && facts.Wrapper == processExited && record.SafeStopID != ""
	after, err := file.ReadRecord()
	if err != nil || *after != *record || (!running && !stopped) {
		return nil, ErrSafeStopBlocked
	}
	if running && !strategy.confirmRunning(record.JavaRunID, readAt) {
		return nil, ErrSafeStopBlocked
	}
	return &workerpb.SafeLifecycleReceipt{
		InstanceUuid: id, ProcessId: record.JavaRunID, State: string(state),
		StoppedOperationId: record.SafeStopID, CheckedAtMs: time.Now().UnixMilli(),
	}, nil
}

type safeStopDispatch struct {
	conn  net.Conn
	runID string
	until int64
}

// 写完控制帧不代表 wrapper 已接受。只有在帧过期后才开始读取、同代进程仍在运行、
// 两次记录一致且都没有停服操作号，才能撤销本连接上的受控停止标记。此处不重发命令。
func (d *daemonStrategy) confirmRunning(runID string, readAt int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.conn == nil {
		return false
	}
	if d.state == StateRunning {
		return true
	}
	pending := d.safeStop
	if d.state != StateStopping || pending == nil || pending.conn != d.conn || pending.runID != runID || readAt <= pending.until {
		return false
	}
	d.state, d.safeStop = StateRunning, nil
	return true
}

// StopSafelyContext 复用单实例操作门，探测只发往该实例在 Worker 登记的端口。
// 不持有全局锁。探测限时，停止等待由现有生命周期预算和 RPC 截止时间共同限制。
func (m *Manager) StopSafelyContext(ctx context.Context, req *workerpb.SafeStopRequest, checkEmpty func(int, int) bool) (*workerpb.SafeLifecycleReceipt, error) {
	if req == nil || checkEmpty == nil || !daemon.ValidSafeStop(req.ExpectedProcessId, req.OperationId, req.ValidUntilMs) {
		return nil, ErrSafeStopBlocked
	}
	id := req.GetTarget().GetInstanceUuid()
	inst, err := m.lockInstanceOperationContext(ctx, id)
	if err != nil {
		return nil, err
	}
	defer inst.operationMu.Unlock()
	before, err := m.safeReceipt(inst, req.Target)
	if err != nil || before.ProcessId != req.ExpectedProcessId {
		return nil, ErrSafeStopBlocked
	}
	if before.State == string(StateStopped) && before.StoppedOperationId == req.OperationId {
		return before, nil
	}
	record, err := daemon.NewPIDFile(daemon.PIDFileName(m.pidDir, id)).ReadRecord()
	if err != nil || record.InstanceUUID != id || record.JavaRunID != before.ProcessId || record.JavaPID <= 0 ||
		before.State != string(StateRunning) || ctx.Err() != nil || !checkEmpty(record.JavaPID, int(req.Target.ServerPort)) {
		return nil, ErrSafeStopBlocked
	}
	checked, err := m.safeReceipt(inst, req.Target)
	if err != nil || checked.ProcessId != before.ProcessId || checked.State != before.State || ctx.Err() != nil {
		return nil, ErrSafeStopBlocked
	}
	err = m.stopUsing(ctx, id, inst, func(s IProcessCommand) error {
		ds, ok := s.(*daemonStrategy)
		if !ok {
			return ErrSafeStopBlocked
		}
		return ds.issueSafeStop(ctx, req)
	})
	if err != nil {
		return nil, err
	}
	exit, err := m.safeReceipt(inst, req.Target)
	if err != nil || exit.ProcessId != req.ExpectedProcessId || exit.StoppedOperationId != req.OperationId || exit.State != string(StateStopped) {
		return nil, ErrSafeStopBlocked
	}
	return exit, nil
}

// issueSafeStop 只向已有连接发送一帧，严禁失败后降级调用普通停止。
// 独立帧写入锁争用时直接退回，实际写入限时一秒，状态锁只用于取当前连接。
func (d *daemonStrategy) issueSafeStop(ctx context.Context, req *workerpb.SafeStopRequest) error {
	if !d.writeMu.TryLock() {
		return ErrSafeStopBlocked
	}
	defer d.writeMu.Unlock()
	d.mu.Lock()
	conn := d.conn
	if conn == nil || d.state != StateRunning || d.closed {
		d.mu.Unlock()
		return ErrSafeStopBlocked
	}
	d.mu.Unlock()
	until := min(req.ValidUntilMs, time.Now().Add(time.Second).UnixMilli())
	if deadline, ok := ctx.Deadline(); ok {
		until = min(until, deadline.UnixMilli())
	}
	if err := conn.SetWriteDeadline(time.UnixMilli(until)); err != nil {
		return ErrSafeStopBlocked
	}
	defer conn.SetWriteDeadline(time.Time{})
	frame := daemon.Frame{Header: daemon.Header{Channel: daemon.ChannelControl, Type: daemon.TypeCommand},
		Payload: []byte(fmt.Sprintf("%s %s %s %d", daemon.CtrlSafeStop, req.ExpectedProcessId, req.OperationId, until))}
	if ctx.Err() != nil || !daemon.ValidSafeStop(req.ExpectedProcessId, req.OperationId, until) {
		return ErrSafeStopBlocked
	}
	d.mu.Lock()
	if d.conn != conn || d.state != StateRunning || d.closed {
		d.mu.Unlock()
		return ErrSafeStopBlocked
	}
	d.state = StateStopping
	d.safeStop = &safeStopDispatch{conn: conn, runID: req.ExpectedProcessId, until: until}
	d.mu.Unlock()
	if err := frame.Encode(conn); err != nil {
		// 只复位本连接的本地过渡状态。上层仍按退出凭据核对，不能自动重发。
		d.mu.Lock()
		if d.conn == conn && d.state == StateStopping {
			d.state, d.safeStop = StateRunning, nil
		}
		d.mu.Unlock()
		_ = conn.Close()
		return err
	}
	return nil
}

// InspectRuntime 在同一实例操作锁内核对守护进程的两份凭据。节点重连或 Java 重启时不能复用旧观测。
func (m *Manager) InspectRuntime(ctx context.Context, target *workerpb.SafeLifecycleTarget,
	observe func(context.Context, int, string, int, *workerpb.SafeLifecycleReceipt) error) (*workerpb.SafeLifecycleReceipt, error) {
	inst, e := m.lockInstanceOperationContext(ctx, target.GetInstanceUuid())
	if e != nil {
		return nil, e
	}
	defer inst.operationMu.Unlock()
	before, e := m.safeReceipt(inst, target)
	if e != nil || before.State != string(StateRunning) {
		return nil, ErrSafeStopBlocked
	}
	file := daemon.NewPIDFile(daemon.PIDFileName(m.pidDir, target.InstanceUuid))
	rec, e := file.ReadRecord()
	if e != nil || rec.JavaPID <= 0 || rec.JavaRunID != before.ProcessId || rec.InstanceUUID != target.InstanceUuid {
		return nil, ErrSafeStopBlocked
	}
	var evidence workerpb.SafeLifecycleReceipt
	if e := observe(ctx, rec.JavaPID, rec.WorkDir, int(target.ServerPort), &evidence); e != nil || (evidence.Velocity == nil) == (evidence.Backend == nil) {
		return nil, ErrSafeStopBlocked
	}
	current, e := file.ReadRecord()
	if e != nil || *current != *rec {
		return nil, ErrSafeStopBlocked
	}
	after, e := m.safeReceipt(inst, target)
	if e != nil || after.ProcessId != before.ProcessId || after.State != before.State || ctx.Err() != nil {
		return nil, ErrSafeStopBlocked
	}
	after.Velocity, after.Backend = evidence.Velocity, evidence.Backend
	return after, nil
}
