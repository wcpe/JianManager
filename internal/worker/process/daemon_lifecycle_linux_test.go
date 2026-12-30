//go:build linux

package process

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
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
	m := newDaemonTestManager(t, dir)
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	addInstance(m, id, StateRunning, false, 0, 0)
	d := newDaemonStrategy(m, CommandSpec{UUID: id, WorkDir: dir, ProcessType: ProcessTypeDaemon, StartCommand: "echo started >> starts && read command"})
	d.wrapperCmd, d.wrapperPID, d.generation = first.Cmd, first.PID, rec.Generation
	inst := m.instances[id]
	inst.strategy, inst.processType, inst.WorkDir = d, ProcessTypeDaemon, dir
	inst.StartCommand = d.spec.StartCommand
	require.NoError(t, d.Reconnect(rec.SocketAddr))
	t.Cleanup(func() {
		_ = d.Stop()
		_ = d.Close()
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
		m := newDaemonTestManager(t, dir)
		m.SetMemGuard(MemGuardConfig{Disabled: true})
		require.NoError(t, m.Create(id, id, "echo launched >> launches && read command && exit 1", "stop", dir, nil, true, ProcessTypeDaemon, "", "", 0, 2))
		t.Cleanup(func() {
			if state, _ := m.GetState(id); state == StateRunning {
				_ = m.Stop(id)
			}
			if inst, ok := m.GetInstance(id); ok && inst.strategy != nil {
				_ = inst.strategy.Close()
			}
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

// 在受 CPU 配额约束的节点，wrapper 可能晚于快速连接窗口才开始监听。
// 使用虚拟时钟跨过十秒，真实 Unix socket 核实首次连接无需用户先发命令。
func TestLateWrapperListenerConnectsWithoutManualCommand(t *testing.T) {
	dir := shortDaemonPIDDir(t)
	const id = "delayed"
	addr := daemon.SocketAddr(dir, id)
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(dir)
		d := newDaemonStrategy(m, CommandSpec{UUID: id, WorkDir: dir, ProcessType: ProcessTypeDaemon})
		d.state, d.wrapperCmd, d.wrapperPID, d.generation = StateRunning, &exec.Cmd{}, os.Getpid(), "first"
		defer d.Close()
		done := make(chan struct{})
		go d.connectLoop(addr, d.wrapperCmd, done)
		time.Sleep(10500 * time.Millisecond)
		require.False(t, d.controlConnected())
		ln, err := daemon.Listen(addr)
		require.NoError(t, err)
		defer ln.Close()
		require.NoError(t, daemon.NewPIDFile(daemon.PIDFileName(dir, id)).WriteRecord(daemon.PIDRecord{
			InstanceUUID: id, WrapperPID: os.Getpid(), Generation: "first", SocketAddr: addr, WorkDir: dir,
		}))
		select {
		case <-done:
			require.True(t, d.controlConnected(), "迟到的同代 wrapper 应恢复首次控制连接")
		case <-time.After(5 * time.Second):
			t.Fatal("首次建连没有完成")
		}
	})
}

func TestLateWrapperMustMatchCurrentGeneration(t *testing.T) {
	for _, cause := range []string{"instance", "pid", "generation", "socket", "workDir", "dead", "replaced"} {
		t.Run(cause, func(t *testing.T) {
			dir := shortDaemonPIDDir(t)
			const id = "late-check"
			addr := daemon.SocketAddr(dir, id)
			synctest.Test(t, func(t *testing.T) {
				m := NewManager(dir)
				m.SetRecoverRetryBackoff([]time.Duration{time.Second, 2 * time.Second})
				if cause == "dead" {
					m.recoverPIDAlive = func(int) bool { return false }
				}
				d := newDaemonStrategy(m, CommandSpec{UUID: id, WorkDir: dir, ProcessType: ProcessTypeDaemon})
				d.state, d.wrapperCmd, d.wrapperPID, d.generation = StateRunning, &exec.Cmd{}, os.Getpid(), "first"
				defer d.Close()
				done := make(chan struct{})
				go d.connectLoop(addr, d.wrapperCmd, done)
				time.Sleep(10500 * time.Millisecond)
				ln, err := daemon.Listen(addr)
				require.NoError(t, err)
				defer ln.Close()
				rec := daemon.PIDRecord{InstanceUUID: id, WrapperPID: os.Getpid(), Generation: "first", SocketAddr: addr, WorkDir: dir}
				switch cause {
				case "instance":
					rec.InstanceUUID = "other"
				case "pid":
					rec.WrapperPID++
				case "generation":
					rec.Generation = "second"
				case "socket":
					rec.SocketAddr = daemon.SocketAddr(dir, "other")
				case "workDir":
					rec.WorkDir = filepath.Join(dir, "different")
				case "replaced":
					d.mu.Lock()
					d.wrapperCmd = &exec.Cmd{}
					d.mu.Unlock()
				}
				pf := daemon.NewPIDFile(daemon.PIDFileName(dir, id))
				require.NoError(t, pf.WriteRecord(rec))
				select {
				case <-done:
				case <-time.After(4 * time.Second):
					t.Fatal("重试未按配置结束")
				}
				require.False(t, d.controlConnected(), "不能接入不匹配的 wrapper")
				got, err := pf.ReadRecord()
				require.NoError(t, err)
				require.Equal(t, rec, *got)
			})
		})
	}
}

func TestLateWrapperRetryInterruptedByStopOrClose(t *testing.T) {
	for _, op := range []string{"stop", "close", "kill"} {
		t.Run(op, func(t *testing.T) {
			dir := shortDaemonPIDDir(t)
			synctest.Test(t, func(t *testing.T) {
				m := NewManager(dir)
				m.SetRecoverRetryBackoff([]time.Duration{time.Minute})
				d := newDaemonStrategy(m, CommandSpec{UUID: "late-stop", WorkDir: dir, ProcessType: ProcessTypeDaemon})
				d.state, d.wrapperCmd = StateRunning, &exec.Cmd{}
				done := make(chan struct{})
				go d.connectLoop(daemon.SocketAddr(dir, "late-stop"), d.wrapperCmd, done)
				time.Sleep(11 * time.Second)
				select {
				case <-done:
					t.Fatal("后台建连提前结束")
				default:
				}
				switch op {
				case "stop":
					require.NoError(t, d.Stop())
				case "close":
					require.NoError(t, d.Close())
				case "kill":
					require.NoError(t, d.Kill())
				}
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("退避等待没有及时取消")
				}
				require.False(t, d.controlConnected())
			})
		})
	}
}
