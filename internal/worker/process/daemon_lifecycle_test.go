package process

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// 保留真实 daemon 的进程核对逻辑，拦截可能发信号、派生进程的操作。
// Stop 返回后不再投递任何退出事件，覆盖退出通知先到或丢失的路径。
type lifecycleDaemon struct {
	*daemonStrategy
	stopErr error
	starts  int
	stops   int
}

func (d *lifecycleDaemon) Stop() error {
	d.stops++
	d.state = StateStopping
	return d.stopErr
}

func (d *lifecycleDaemon) Start(context.Context) error {
	d.starts++
	d.state = StateRunning
	return nil
}

func (d *lifecycleDaemon) DisableAutoRestart() error { return nil }
func (d *lifecycleDaemon) EnableAutoRestart() error  { return nil }

// 先注册写盘收尾。后续登记的进程清理会先执行，随后等清单写完，再由测试框架移除目录。
func newDaemonTestManager(t *testing.T, dir string) *Manager {
	t.Helper()
	m := NewManager(dir)
	t.Cleanup(func() {
		require.True(t, m.waitInstanceIndexIdle(3*time.Second), "等待实例清单异步写入结束超时")
	})
	return m
}

func newLifecycleDaemon(t *testing.T) (*Manager, *lifecycleDaemon, *daemon.PIDFile, map[int]bool) {
	t.Helper()
	dir := t.TempDir()
	m := newDaemonTestManager(t, dir)
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	addInstance(m, "test", StateRunning, true, 0, 0)
	d := &lifecycleDaemon{daemonStrategy: newDaemonStrategy(m, CommandSpec{UUID: "test", WorkDir: dir, ProcessType: ProcessTypeDaemon}), stopErr: fmt.Errorf("停止 wrapper 进程树失败: %w", os.ErrProcessDone)}
	d.state, d.wrapperPID, d.generation = StateRunning, 101, "first"
	inst := m.instances["test"]
	inst.strategy, inst.processType, inst.WorkDir = d, ProcessTypeDaemon, dir
	pf := daemon.NewPIDFile(daemon.PIDFileName(dir, "test"))
	require.NoError(t, pf.WriteRecord(daemon.PIDRecord{InstanceUUID: "test", WrapperPID: 101, Generation: d.generation, JavaPID: 102, WorkDir: dir, SocketAddr: daemon.SocketAddr(dir, "test")}))
	alive := map[int]bool{}
	m.recoverPIDAlive = func(pid int) bool { return alive[pid] }
	m.recoverVerifyOwner = func(pid int, uuid, workDir string, wrapper bool) bool {
		return uuid == "test" && workDir == dir && alive[pid]
	}
	return m, d, pf, alive
}

func TestDaemonLifecycleRefreshesInstanceIndexOnExit(t *testing.T) {
	m, _, _, _ := newLifecycleDaemon(t)
	require.NoError(t, m.WriteInstanceIndex(m.serversDir))
	state, facts, err := m.InspectLifecycle("test")
	require.NoError(t, err)
	require.Equal(t, StateCrashed, state)
	require.Equal(t, processExited, facts.Business)
	readState := func() string {
		t.Helper()
		m.waitInstanceIndexIdle(3 * time.Second)
		raw, err := os.ReadFile(filepath.Join(m.serversDir, InstanceIndexFilename))
		require.NoError(t, err)
		var idx InstanceIndex
		require.NoError(t, json.Unmarshal(raw, &idx))
		require.Len(t, idx.Instances, 1)
		return idx.Instances[0].State
	}
	require.Equal(t, string(state), readState(), "业务退出后清单不能保留旧的运行态")
	require.NoError(t, m.ManualStartContext(context.Background(), "test"))
	require.Equal(t, string(StateRunning), readState(), "人工恢复后清单不能保留崩溃状态")
}

func TestDaemonLifecycleIndexMatchesHeartbeatWhenOnlyWrapperExited(t *testing.T) {
	m, d, _, alive := newLifecycleDaemon(t)
	d.state = StateCrashed
	alive[102] = true
	states := m.GetAllInstanceStates()
	require.Len(t, states, 1)
	require.Equal(t, processRunning, states[0].Lifecycle.Business)
	require.Equal(t, processExited, states[0].Lifecycle.Wrapper)
	require.Equal(t, string(StateRunning), states[0].State)
	m.mu.RLock()
	idx := m.buildInstanceIndexLocked()
	m.mu.RUnlock()
	require.Len(t, idx.Instances, 1)
	require.Equal(t, states[0].State, idx.Instances[0].State, "托管进程退出不能把仍存活的业务标为崩溃")
}

func TestDaemonRestartAlreadyExited(t *testing.T) {
	m, d, _, _ := newLifecycleDaemon(t)
	require.NoError(t, m.Restart("test"))
	require.Equal(t, 1, d.stops)
	require.Equal(t, 1, d.starts)
	state, err := m.GetState("test")
	require.NoError(t, err)
	require.Equal(t, StateRunning, state)
}

func TestDaemonRestartRequiresBothExits(t *testing.T) {
	for _, tc := range []string{"child_alive", "wrapper_alive", "unowned", "different_wrapper", "missing_record", "permission"} {
		t.Run(tc, func(t *testing.T) {
			m, d, pf, alive := newLifecycleDaemon(t)
			switch tc {
			case "child_alive":
				alive[102] = true
			case "wrapper_alive":
				alive[101] = true
			case "unowned":
				alive[102] = true
				m.recoverVerifyOwner = func(int, string, string, bool) bool { return false }
			case "different_wrapper":
				require.NoError(t, pf.WriteRecord(daemon.PIDRecord{InstanceUUID: "test", WrapperPID: 103, JavaPID: 104}))
			case "missing_record":
				require.NoError(t, pf.Remove())
			case "permission":
				d.stopErr = os.ErrPermission
			}
			require.ErrorIs(t, m.Restart("test"), d.stopErr)
			require.Zero(t, d.starts)
			state, err := m.GetState("test")
			require.NoError(t, err)
			require.NotEqual(t, StateStopped, state)
			require.Error(t, m.Start("test"))
		})
	}
}

func TestBrokenDaemonRechecksBusinessBeyondWrapper(t *testing.T) {
	for _, liveAtTrip := range []bool{true, false} {
		t.Run(fmt.Sprintf("liveAtTrip=%t", liveAtTrip), func(t *testing.T) {
			m, _, _, alive := newLifecycleDaemon(t)
			alive[101], alive[102] = true, liveAtTrip
			s := NewHealthScanner(m, true, time.Minute, DefaultHealthPolicy())
			// 通用存活证据包含 wrapper，不能用它替代业务进程核对。
			s.probeLiveness = func(uuid string) InstanceEvidence {
				return InstanceEvidence{UUID: uuid, Running: alive[101] || alive[102]}
			}
			for range DefaultCircuitBreakerThreshold {
				m.noteProcessCrash("test")
			}
			s.ScanOnce()
			if liveAtTrip {
				state, _ := m.GetState("test")
				require.Equal(t, StateRunning, state)
				alive[102] = false
				s.ScanOnce()
			}
			state, _ := m.GetState("test")
			require.Equal(t, StateCrashed, state, "只剩 wrapper 不能继续显示业务运行中")
			fault, reason := m.healthFault("test")
			require.Equal(t, HealthFaultCircuitBroken, fault)
			require.Contains(t, reason, "阈值")
			require.False(t, m.autoRestartAllowed("test"))
		})
	}
}

func TestDaemonLifecycleInFlightUnknownAndReconnected(t *testing.T) {
	m, d, pf, alive := newLifecycleDaemon(t)
	alive[101], alive[102] = true, true
	inst := m.instances["test"]
	m.breakCircuit("test", "持续崩溃，已熔断", false)
	snapshot := m.GetAllInstanceStates()[0].Lifecycle
	require.NotNil(t, snapshot)
	require.False(t, snapshot.Connected)
	require.False(t, snapshot.AutoRestart)
	require.Equal(t, processRunning, snapshot.Business)
	require.Positive(t, snapshot.ConfirmedAtMs)
	inst.operationMu.Lock()
	inst.State = StateStopping
	delete(alive, 102)
	busy := m.GetAllInstanceStates()[0]
	inst.operationMu.Unlock()
	require.True(t, busy.Lifecycle.InFlight)
	require.Equal(t, string(StateStopping), busy.State)
	require.EqualValues(t, snapshot.ConfirmedAtMs, busy.Lifecycle.ConfirmedAtMs)
	require.NotEmpty(t, busy.Lifecycle.PendingReason)
	// 同一个 PID 被另一代复用，既不能误报退出，也不能刷新确认时间。
	rec, err := pf.ReadRecord()
	require.NoError(t, err)
	rec.Generation = "another"
	require.NoError(t, pf.WriteRecord(*rec))
	unconfirmed := m.GetAllInstanceStates()[0]
	require.Equal(t, processUnknown, unconfirmed.Lifecycle.Business)
	require.Equal(t, snapshot.ConfirmedAtMs, unconfirmed.Lifecycle.ConfirmedAtMs)
	require.Equal(t, string(StateStopping), unconfirmed.State)
	rec.Generation = d.generation
	require.NoError(t, pf.WriteRecord(*rec))
	alive[102] = true
	local, remote := net.Pipe()
	defer local.Close()
	defer remote.Close()
	d.conn = local
	m.SetLaunchConfig("test", "run", "", "", nil, true)
	connected := m.GetAllInstanceStates()[0]
	require.True(t, connected.Lifecycle.Connected)
	require.Equal(t, string(StateRunning), connected.State)
	require.False(t, connected.Lifecycle.AutoRestart)
	require.Equal(t, snapshot.CircuitReason, connected.Lifecycle.CircuitReason)
	alive[102] = false
	require.Equal(t, string(StateCrashed), m.GetAllInstanceStates()[0].State)
	m.SetLaunchConfig("test", "run", "", "", nil, false)
	final := m.GetAllInstanceStates()[0]
	require.NotNil(t, final.Lifecycle, "重推配置不能丢掉仍在托管的 wrapper")
	require.Equal(t, processExited, final.Lifecycle.Business)
	_, released := m.ReleaseCircuitBreaker("test")
	require.True(t, released)
	require.False(t, m.autoRestartEnabled("test"), "解除熔断须尊重最新的关闭配置")
}

func TestBrokenDaemonRestoresAfterWorkerRestart(t *testing.T) {
	for _, receipt := range []bool{true, false} {
		t.Run(fmt.Sprintf("receipt=%t", receipt), func(t *testing.T) {
			dir := t.TempDir()
			const id = "persisted"
			const reason = "10m0s 内崩溃 5 次（阈值 5），已熔断"
			NewManager(dir).persistCircuit(id, reason)
			if receipt {
				require.NoError(t, daemon.NewPIDFile(daemon.PIDFileName(dir, id)).ExitReceipt().WriteRecord(
					daemon.PIDRecord{InstanceUUID: id, WrapperPID: 101, JavaPID: 102, WorkDir: dir, Generation: "previous"}))
			}
			m := newDaemonTestManager(t, dir)
			m.recoverPIDAlive = func(int) bool { return false }
			require.NoError(t, m.Create(id, id, "run", "stop", dir, nil, true, ProcessTypeDaemon, "", "", 0, 0))
			m.SetLaunchConfig(id, "run", "", "", nil, true)
			fact := m.GetAllInstanceStates()[0]
			require.Equal(t, HealthFaultCircuitBroken, fact.Health)
			require.Equal(t, reason, fact.StatusReason)
			require.NotNil(t, fact.Lifecycle)
			require.False(t, fact.Lifecycle.AutoRestart)
			if receipt {
				require.Equal(t, processExited, fact.Lifecycle.Business)
				require.Equal(t, string(StateCrashed), fact.State)
			} else {
				require.Equal(t, processUnknown, fact.Lifecycle.Business)
				require.NotEmpty(t, fact.Lifecycle.PendingReason)
			}
		})
	}
}

func TestBrokenDaemonRejectsStaleManualStart(t *testing.T) {
	for _, tc := range []string{"running", "unconfirmed", "cancelled", "businessStillAlive", "confirmed"} {
		t.Run(tc, func(t *testing.T) {
			m, d, pf, alive := newLifecycleDaemon(t)
			m.breakCircuit("test", "崩溃达到阈值", false)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m.instances["test"].State = StateCrashed
			switch tc {
			case "running":
				m.instances["test"].State = StateRunning
			case "unconfirmed":
				require.NoError(t, pf.Remove())
			case "cancelled":
				cancel()
			case "businessStillAlive":
				alive[102] = true
			}
			err := m.ManualStartContext(ctx, "test")
			_, broken := m.isCircuitBroken("test")
			if tc == "confirmed" {
				require.NoError(t, err)
				require.False(t, broken)
				require.True(t, m.autoRestartEnabled("test"))
				require.Equal(t, 1, d.starts)
				return
			}
			require.Error(t, err)
			require.True(t, broken, "未实际启动的请求不能解除熔断")
			require.Zero(t, d.starts)
		})
	}
}

func TestDaemonLifecycleRejectsReplacementBeforeSendingStop(t *testing.T) {
	_, d, pf, _ := newLifecycleDaemon(t)
	rec, err := pf.ReadRecord()
	require.NoError(t, err)
	rec.Generation = "replacement"
	require.NoError(t, pf.WriteRecord(*rec))
	require.ErrorContains(t, d.daemonStrategy.Stop(), "本次运行")
}

func TestDaemonLifecycleExitNeedsIndependentBusinessEvidence(t *testing.T) {
	_, d, pf, alive := newLifecycleDaemon(t)
	rec, err := pf.ReadRecord()
	require.NoError(t, err)
	require.NoError(t, d.waitForDaemonExit(context.Background()))

	alive[rec.WrapperPID] = true
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, d.waitForDaemonExit(ctx), context.Canceled)
	delete(alive, rec.WrapperPID)
	for _, pid := range []int{0, rec.WrapperPID} {
		rec.JavaPID = pid
		require.NoError(t, pf.WriteRecord(*rec))
		require.ErrorContains(t, d.waitForDaemonExit(context.Background()), "独立的业务进程记录")
		require.Equal(t, processUnknown, d.observeProcesses().Business)
	}
	rec.JavaPID = 102
	rec.WorkDir = t.TempDir()
	require.NoError(t, pf.WriteRecord(*rec))
	require.ErrorContains(t, d.waitForDaemonExit(context.Background()), "本次运行不匹配")
}

func TestDaemonRestartStopDispatchedIsNotAnExit(t *testing.T) {
	m, d, pf, alive := newLifecycleDaemon(t)
	alive[102] = true
	d.stopErr = nil
	d.generation = "current"
	r, err := pf.ReadRecord()
	require.NoError(t, err)
	r.Generation = d.generation
	require.NoError(t, pf.WriteRecord(*r))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	require.Error(t, m.RestartContext(ctx, "test"))
	require.Zero(t, d.starts)
	state, _ := m.GetState("test")
	require.NotEqual(t, StateStopped, state)
}

// Worker 重启后，控制面可能先于旧 wrapper 的接管重试完成登记。
// 未接管到或记录损坏不代表业务已退出，此时不能用登记默认值确认停止。
func TestDaemonLifecycleRegistrationBeforeAdoption(t *testing.T) {
	const id = "unadopted"
	dir := t.TempDir()
	pf := daemon.NewPIDFile(daemon.PIDFileName(dir, id))
	m := newDaemonTestManager(t, dir)
	require.NoError(t, m.Create(id, id, "run", "stop", dir, nil, true, ProcessTypeDaemon, "", "", 0, 0))
	require.Nil(t, m.GetAllInstanceStates()[0].Lifecycle)
	require.NoError(t, pf.WriteRecord(daemon.PIDRecord{InstanceUUID: id, WrapperPID: os.Getpid(), JavaPID: os.Getpid() + 1, Generation: "prior", WorkDir: dir}))
	t.Run("awaiting_adoption", func(t *testing.T) {
		observation := m.GetAllInstanceStates()[0].Lifecycle
		require.NotNil(t, observation)
		require.Equal(t, processUnknown, observation.Business)
		require.NotEmpty(t, observation.PendingReason)
	})
	require.NoError(t, os.WriteFile(pf.Path(), []byte("{"), 0600))
	t.Run("damaged", func(t *testing.T) {
		require.Error(t, daemon.WaitForPriorExitContext(context.Background(), dir, id, time.Millisecond))
		_, obs, err := m.InspectLifecycle(id)
		require.NoError(t, err)
		require.NotNil(t, obs)
		require.NotEmpty(t, obs.PendingReason)
	})
	require.NoError(t, pf.Remove())
	require.Nil(t, m.GetAllInstanceStates()[0].Lifecycle)
}
