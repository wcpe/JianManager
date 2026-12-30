package process

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// directStrategy 直接子进程启动方式。
// Worker 作为游戏服进程的父进程，Worker 退出时游戏服随之退出。
// 适用于开发/测试，或不需要进程隔离的场景。与 daemon 方式互补。
type directStrategy struct {
	mu    sync.Mutex
	spec  CommandSpec
	mgr   *Manager
	cmd   *exec.Cmd
	group directProcessGroup // 受管实例每代独立跟踪。外层命令退出后仍可能有进程。
	// 受管停止未核实的已知后代。仅供人工停止或终止时重新核实。
	unconfirmedChildren []int
	stdin               io.WriteCloser
	exited              chan struct{} // 每次启动独有，Wait 和输出收尾完成后才关闭。
	state               InstanceState
	// crashCount 记录连续崩溃次数，用于指数退避。成功重启后不清零，
	// 持续崩溃退避逐步加长；正常停止时由 Manager 重置实例账面 CrashCount。
	crashCount int
	// startedAt 本次进程启动时刻，供崩溃快照计算运行时长。
	startedAt time.Time
	wg        sync.WaitGroup
	closed    bool
}

// newDirectStrategy 构造 direct 策略。
func newDirectStrategy(mgr *Manager, spec CommandSpec) *directStrategy {
	return &directStrategy{
		spec:  spec,
		mgr:   mgr,
		state: StateStopped,
	}
}

func (d *directStrategy) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.closed || d.cmd != nil {
		return fmt.Errorf("实例 %s 启动策略已关闭或上一代尚未退出", d.spec.UUID)
	}
	if d.groupPendingLocked() {
		return fmt.Errorf("实例 %s 上一代进程组尚未确认退出", d.spec.UUID)
	}
	// 跨平台 shell 命令执行
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// 不加 chcp — instanceWriter 会将 GBK 输出转换为 UTF-8
		cmd = exec.Command("cmd.exe", "/c", d.spec.StartCommand)
	} else {
		cmd = exec.Command("sh", "-c", d.spec.StartCommand)
	}
	cmd.Dir = d.spec.WorkDir
	cmd.Stdout = &instanceWriter{manager: d.mgr, instanceID: d.spec.UUID, stream: "stdout"}
	cmd.Stderr = &instanceWriter{manager: d.mgr, instanceID: d.spec.UUID, stream: "stderr"}

	// 创建 stdin 管道（必须在 Start 前）
	stdin, err := cmd.StdinPipe()
	if err != nil {
		d.state = StateCrashed
		return fmt.Errorf("创建 stdin 管道失败: %w", err)
	}

	cmd.Env = ComposeEnv(os.Environ(), d.spec)

	// 只在提交启动前取消；成功启动的实例生命周期独立于请求。
	if err := ctx.Err(); err != nil {
		stdin.Close()
		return err
	}
	group, err := startDirectProcess(cmd, managedsvc.Enabled())
	if err != nil {
		stdin.Close()
		d.state = StateCrashed
		return fmt.Errorf("启动进程失败: %w", err)
	}

	d.cmd = cmd
	d.group = group
	d.exited = make(chan struct{})
	d.stdin = stdin
	d.state = StateRunning
	d.startedAt = time.Now()
	slog.Info("direct 实例已启动", "instanceId", d.spec.UUID, "pid", cmd.Process.Pid)

	d.wg.Add(1)
	go d.waitLoop(cmd, d.exited)
	return nil
}

// waitLoop 等待进程退出并按需触发指数退避重启。
// 重启通过回调 Manager.Start 完成，使状态机统一在 Manager 层记账。
func (d *directStrategy) waitLoop(cmd *exec.Cmd, exited chan struct{}) {
	defer d.wg.Done()
	err := cmd.Wait()
	// Wait 返回时 stdout/stderr 拷贝已经结束；进程不会再补齐无换行的尾部。
	// 先排空两条流的解码缓存，避免「Missing server.jar」这类短崩溃诊断消失。
	d.mgr.flushOutputStreams(d.spec.UUID)

	d.mu.Lock()
	// Cmd.Wait 已关闭本代 stdin。不要让旧的回收协程清空新代句柄。
	if d.cmd != cmd {
		close(exited)
		d.mu.Unlock()
		return
	}
	d.stdin = nil
	d.cmd = nil
	// 子进程仍存活时保留观测句柄，供受管停机和后续启动复核。
	d.groupDrainedLocked()
	// Stopping/Stopped 视为正常停止（Windows Kill 返回非零退出码）
	if d.state == StateStopping || d.state == StateStopped {
		d.state = StateStopped
		close(exited)
		d.mu.Unlock()
		slog.Info("direct 实例已停止", "instanceId", d.spec.UUID)
		return
	}
	d.state = StateCrashed
	close(exited)
	d.crashCount++
	crashCount := d.crashCount
	startedAt := d.startedAt
	d.mu.Unlock()

	// 同步崩溃状态到 Manager 记账并扇出（否则 Manager 仍记 RUNNING，
	// 后续手动 /start 与下方自动重启的 Start() 守卫都会因状态不是 STOPPED/CRASHED 而拒绝）。
	d.mgr.markStrategyState(d.spec.UUID, StateCrashed)

	// 非正常退出：捕获退出码/信号/时长扇出崩溃现场，供组装快照上报 CP。
	exitCode, sig := daemon.ExitInfo(cmd.ProcessState)
	d.mgr.emitCrash(d.spec.UUID, CrashInfo{
		ExitCode:   exitCode,
		Signal:     sig,
		DurationMs: time.Since(startedAt).Milliseconds(),
		OccurredAt: time.Now(),
	})

	slog.Warn("direct 实例崩溃", "instanceId", d.spec.UUID, "err", err, "crashCount", crashCount)

	// 指数退避自动重启交给 Manager.Start（它会在 CRASHED 状态下允许重启）。
	// 熔断期间（窗口内崩溃重启超限）不再自动重启——镜像 wrapper.javaWait 的 fastCrashes 守卫。
	if d.spec.AutoRestart && d.mgr.autoRestartAllowed(d.spec.UUID) {
		delay := backoffDelay(crashCount)
		slog.Info("将在延迟后自动重启", "instanceId", d.spec.UUID, "delay", delay, "crashCount", crashCount)
		time.Sleep(delay)

		stillCrashed := func(current IProcessCommand) bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return current == d && d.state == StateCrashed && !d.closed && d.exited == exited
		}
		if restartErr := d.mgr.restartAfterCrash(d.spec.UUID, stillCrashed); restartErr != nil {
			slog.Error("自动重启失败", "instanceId", d.spec.UUID, "error", restartErr)
		}
	}
}

// 调用方持有策略锁。只有确认本代已清空，才能释放跟踪资源并允许下一代启动。
func (d *directStrategy) groupDrainedLocked() bool {
	if d.group == 0 {
		return true
	}
	if !d.group.empty() {
		return false
	}
	d.group.close()
	d.group = 0
	return true
}

var errDirectGroupPending = errors.New("direct 实例上一代进程组尚未确认退出，保留进程记录")

// 外层命令结束后，策略仍可能持有本代所有后代的唯一跟踪句柄。
// 配置重推和重新启动都必须在丢弃旧策略前检查，不能只看实例状态。
func directGroupPending(strategy IProcessCommand) bool {
	d, ok := strategy.(*directStrategy)
	if !ok {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.groupPendingLocked()
}

func (d *directStrategy) groupPendingLocked() bool {
	return len(d.unconfirmedChildren) != 0 || (d.group != 0 && (d.cmd != nil || !d.groupDrainedLocked()))
}

// 心跳或面板人工复核可以收尾已退出的同一代，但不能补发停止或影响新一代。
func (m *Manager) recheckDirectStop(inst *Instance, d *directStrategy) InstanceState {
	if !inst.operationMu.TryLock() {
		return StateStopping
	}
	defer inst.operationMu.Unlock()
	m.mu.RLock()
	state := inst.State
	same := m.instances[inst.UUID] == inst && inst.strategy == d && state == StateStopping &&
		inst.pendingDirectGroup == d && !inst.strategyResetting && inst.AdoptedPID == 0
	m.mu.RUnlock()
	target := StopTargetEvidence{ID: inst.UUID, ProcessType: ProcessTypeDirect}
	if !same || !inspectManagedProcess(context.Background(), d, &target) {
		return state
	}
	m.finishStopLocked(inst, d)
	return StateStopped
}

func (d *directStrategy) Stop() error { return d.terminateAndVerify(false) }

func (d *directStrategy) Kill() error { return d.terminateAndVerify(true) }

func (d *directStrategy) terminateAndVerify(force bool) error {
	if err := d.terminate(force); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, pid := range d.unconfirmedChildren {
		alive, err := daemon.ProbePID(pid)
		if err != nil || alive {
			return fmt.Errorf("direct 实例子进程 %d 尚未确认退出，请先核实", pid)
		}
	}
	d.unconfirmedChildren = nil
	if d.groupPendingLocked() {
		return errDirectGroupPending
	}
	return nil
}

// terminate 在 Manager 的单实例操作锁内调用。等待时释放策略锁，否则 waitLoop 无法通知退出。
// 不能等待整个 wg：崩溃退避中的旧协程还可能在等同一把单实例锁。
func (d *directStrategy) terminate(force bool) error {
	d.mu.Lock()
	cmd, stdin, exited := d.cmd, d.stdin, d.exited
	if cmd == nil {
		d.state = StateStopped
		d.mu.Unlock()
		return nil
	}
	d.state = StateStopping
	d.mu.Unlock()

	if !force {
		grace := time.Duration(d.spec.GracefulStopTimeoutSeconds) * time.Second
		if grace <= 0 {
			grace = 30 * time.Second
		}
		if d.gracefulExit(cmd, stdin, exited, grace) {
			return nil
		}
	}
	select {
	case <-exited:
		return nil
	default:
	}
	if err := signalDirectProcess(cmd, true); err != nil && !errors.Is(err, os.ErrProcessDone) {
		select {
		case <-exited:
			return nil
		default:
			return err
		}
	}
	select {
	case <-exited:
		return nil
	case <-time.After(5 * time.Second):
		return fmt.Errorf("未能确认 direct 进程 %d 退出", cmd.Process.Pid)
	}
}

func (d *directStrategy) gracefulExit(cmd *exec.Cmd, stdin io.Writer, exited <-chan struct{}, grace time.Duration) bool {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	// 对支持控制台关服的 Java 服务先发 stop/end。写管道也受同一个超时限制。
	sent := false
	if d.spec.StopCommand != "" && isJavaStartCommand(d.spec.StartCommand) {
		written := make(chan error, 1)
		go func() {
			_, err := fmt.Fprintln(stdin, d.spec.StopCommand)
			written <- err
		}()
		select {
		case <-exited:
			return true
		case err := <-written:
			sent = err == nil
		case <-timer.C:
			return false
		}
	}
	if !sent {
		if err := signalDirectProcess(cmd, false); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return false
		}
	}
	select {
	case <-exited:
		return true
	case <-timer.C:
		return false
	}
}

// killProcessTree 终止进程及其子进程树。
// direct 策略经 cmd.exe/sh 包裹真实进程（如 node/java），父进程的 Kill 在 Windows 上
// 只杀 wrapper、遗留真实游戏服进程（导致「停止实例后服务器仍在跑」）。
// Windows 用 taskkill /T 递归终止整棵树；其他平台回退到进程 Kill。
func killProcessTree(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if runtime.GOOS == "windows" {
		return exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
	return cmd.Process.Kill()
}

func (d *directStrategy) SendCommand(command string) error {
	d.mu.Lock()
	stdin := d.stdin
	d.mu.Unlock()
	if stdin == nil {
		return fmt.Errorf("实例 %s 的 stdin 不可用", d.spec.UUID)
	}
	_, err := fmt.Fprintln(stdin, command)
	return err
}

func (d *directStrategy) State() InstanceState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

func (d *directStrategy) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	if d.groupPendingLocked() {
		return errDirectGroupPending
	}
	d.closed = true
	// direct 模式没有持久连接，Close 不终止进程（由 Stop/Kill 负责）
	return nil
}

// GetPID 返回实例进程的 PID，未启动或已退出时返回 0。
func (d *directStrategy) GetPID() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cmd == nil || d.cmd.Process == nil {
		return 0
	}
	return d.cmd.Process.Pid
}

// instanceWriter 将进程输出路由到 Manager 的 onOutput 回调。
// 字符集转码按实例粘滞、跨块续传（见 output_decoder.go）。
type instanceWriter struct {
	manager    *Manager
	instanceID string
	stream     string // "stdout" or "stderr"
}

func (w *instanceWriter) Write(p []byte) (n int, err error) {
	if w.manager != nil {
		// 输出可能为 GBK（Windows cmd / 中文 locale JVM）；按实例流式解码为 UTF-8。
		w.manager.emitOutput(w.instanceID, w.stream, p)
	}
	return len(p), nil
}

// backoffDelay 计算指数退避延迟。
// 1s → 2s → 4s → 8s → 16s → 30s (上限)。
func backoffDelay(crashCount int) time.Duration {
	delay := time.Second * time.Duration(1<<uint(crashCount-1))
	maxDelay := 30 * time.Second
	if delay > maxDelay {
		delay = maxDelay
	}
	return delay
}
