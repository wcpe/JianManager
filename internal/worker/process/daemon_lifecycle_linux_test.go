//go:build linux

package process

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// 真实 wrapper 由测试二进制启动。竞态检测器在进程退出时默认再等待一秒，
// 包级测试压缩的一秒预算不足以观察进程回收，两个用例都保留额外的收尾时间。
const realWrapperExitBudget = "5s"

// 真进程与 Unix socket。由测试夹具先 Wait 完旧 wrapper，不向 Manager 投递退出通知。
// 随后的 Stop 会落到 Linux Process.Kill 的 ErrProcessDone，不能靠字符串比较兜底。
func TestDaemonRestartAfterReapedWrapperLinux(t *testing.T) {
	t.Setenv("JIANMANAGER_START_WAIT_PRIOR_EXIT_TIMEOUT", realWrapperExitBudget)
	dir := shortDaemonPIDDir(t)
	const id = "reaped"
	first := startRealWrapper(t, daemon.WrapperConfig{
		InstanceUUID: id, Generation: "first-generation", StartCommand: "read command",
		WorkDir: dir, PIDDir: dir,
	})
	rec := waitPIDRecord(t, dir, id)
	m := NewManager(dir)
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	addInstance(m, id, StateRunning, false, 0, 0)
	d := newDaemonStrategy(m, CommandSpec{UUID: id, WorkDir: dir, ProcessType: ProcessTypeDaemon, StartCommand: "echo started >> starts && read command"})
	d.wrapperCmd, d.wrapperPID, d.generation = first.Cmd, first.PID, rec.Generation
	inst := m.instances[id]
	inst.strategy, inst.processType, inst.WorkDir = d, ProcessTypeDaemon, dir
	require.NoError(t, d.Reconnect(rec.SocketAddr))
	t.Cleanup(func() {
		_ = d.Stop()
		_ = d.Close()
		m.waitInstanceIndexIdle(3 * time.Second)
	})
	before, o, err := m.InspectLifecycle(id)
	require.NoError(t, err)
	require.Equal(t, StateRunning, before)
	require.Equal(t, processRunning, o.Business)
	require.True(t, o.Connected)
	require.NoError(t, d.SendCommand("finish"))
	require.True(t, first.waitExit(5*time.Second))
	require.Eventually(t, func() bool { return !d.controlConnected() }, 2*time.Second, 10*time.Millisecond)
	require.False(t, daemon.IsPIDAlive(rec.JavaPID))
	require.ErrorIs(t, first.Cmd.Process.Kill(), os.ErrProcessDone)
	pf := daemon.NewPIDFile(daemon.PIDFileName(dir, id))
	require.NoFileExists(t, pf.Path())
	proof, err := pf.ExitReceipt().ReadRecord()
	require.NoError(t, err)
	require.Equal(t, *rec, *proof)

	t.Setenv(adoptWrapperHelperEnv, "1")
	t.Setenv(daemon.EnvCgroupIsolation, "0")
	require.NoError(t, m.Restart(id))
	next := waitPIDRecord(t, dir, id)
	require.NotEqual(t, rec.Generation, next.Generation)
	require.Eventually(t, func() bool { return readFileOrEmpty(filepath.Join(dir, "starts")) == "started\n" }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, m.Stop(id))
	require.Eventually(t, func() bool { return !daemon.IsPIDAlive(next.WrapperPID) && !daemon.IsPIDAlive(next.JavaPID) }, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, "started\n", readFileOrEmpty(filepath.Join(dir, "starts")))
}

// 用产生真实退出事件的业务进程串起熔断、Worker 重新登记和人工恢复。
func TestBrokenDaemonRecoversWithRealWorkerRegistrationLinux(t *testing.T) {
	t.Setenv("JIANMANAGER_START_WAIT_PRIOR_EXIT_TIMEOUT", realWrapperExitBudget)
	dir := shortDaemonPIDDir(t)
	t.Setenv(adoptWrapperHelperEnv, "1")
	t.Setenv(daemon.EnvCgroupIsolation, "0")
	const id = "recover"
	register := func() *Manager {
		m := NewManager(dir)
		m.SetMemGuard(MemGuardConfig{Disabled: true})
		require.NoError(t, m.Create(id, id, "echo launched >> launches && read command && exit 1", "stop", dir, nil, true, ProcessTypeDaemon, "", "", 0, 2))
		t.Cleanup(func() {
			if state, _ := m.GetState(id); state == StateRunning {
				_ = m.Stop(id)
			}
			if inst, ok := m.GetInstance(id); ok && inst.strategy != nil {
				_ = inst.strategy.Close()
			}
			m.waitInstanceIndexIdle(3 * time.Second)
		})
		return m
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	first := register()
	require.NoError(t, first.ManualStartContext(ctx, id))
	rec := waitPIDRecord(t, dir, id)
	require.Eventually(t, func() bool {
		_, obs, _ := first.InspectLifecycle(id)
		return obs != nil && obs.Connected && obs.Business == processRunning
	}, 5*time.Second, 20*time.Millisecond)
	scanner := NewHealthScanner(first, true, time.Minute, DefaultHealthPolicy())
	for range DefaultCircuitBreakerThreshold {
		first.noteProcessCrash(id)
	}
	scanner.ScanOnce()
	live := first.GetAllInstanceStates()[0]
	require.Equal(t, string(StateRunning), live.State)
	require.Equal(t, HealthFaultCircuitBroken, live.Health)
	require.False(t, live.Lifecycle.AutoRestart)
	require.NoError(t, first.SendCommand(id, "exit"))
	require.Eventually(t, func() bool {
		state, obs, _ := first.InspectLifecycle(id)
		return state == StateCrashed && obs != nil && obs.Business == processExited && obs.Wrapper == processExited
	}, 5*time.Second, 20*time.Millisecond)
	require.False(t, daemon.IsPIDAlive(rec.JavaPID))
	require.False(t, daemon.IsPIDAlive(rec.WrapperPID))

	second := register()
	recovered := second.GetAllInstanceStates()[0]
	require.Equal(t, string(StateCrashed), recovered.State)
	require.Equal(t, live.StatusReason, recovered.Lifecycle.CircuitReason)
	require.NoError(t, second.ManualStartContext(ctx, id))
	next := waitPIDRecord(t, dir, id)
	require.NotEqual(t, rec.Generation, next.Generation)
	require.NoFileExists(t, daemon.NewPIDFile(daemon.PIDFileName(dir, id)).ExitReceipt().Path())
	require.Eventually(t, func() bool {
		_, obs, _ := second.InspectLifecycle(id)
		return obs != nil && obs.Connected && obs.Business == processRunning && obs.AutoRestart && obs.CircuitReason == ""
	}, 5*time.Second, 20*time.Millisecond)
	require.NoError(t, second.StopContext(ctx, id))
	require.Equal(t, "launched\nlaunched\n", readFileOrEmpty(filepath.Join(dir, "launches")))
}

// wrapper 只保留最后接受的连接。故意让它在 Stop 返回后才开始读，
// 检查禁用和停止帧是否同路，并模拟启动时的后台拨号晚于停止请求。
func TestDaemonLifecycleStopPrecedesInitialConnectLinux(t *testing.T) {
	dir := shortDaemonPIDDir(t)
	const id = "connect-window"
	addr := daemon.SocketAddr(dir, id)
	listener, err := daemon.Listen(addr)
	require.NoError(t, err)
	defer listener.Close()
	d := newDaemonStrategy(NewManager(dir), CommandSpec{UUID: id, WorkDir: dir, ProcessType: ProcessTypeDaemon})
	d.state = StateRunning
	defer d.Close()
	require.NoError(t, d.Stop())

	d.connectLoop(addr, nil, make(chan struct{}))
	require.False(t, d.controlConnected(), "迟到的首次拨号不能替换停止控制连接")
	conn, err := listener.Accept()
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	for _, want := range []string{daemon.ControlDisableRestart, daemon.ControlStop} {
		frame, err := daemon.Decode(conn)
		require.NoError(t, err, "两条控制帧必须发往同一个连接")
		require.Equal(t, want, string(frame.Payload))
	}
}
