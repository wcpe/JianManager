package process

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"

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
	stdin io.WriteCloser
	state InstanceState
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
	if err := cmd.Start(); err != nil {
		stdin.Close()
		d.state = StateCrashed
		return fmt.Errorf("启动进程失败: %w", err)
	}

	d.cmd = cmd
	d.stdin = stdin
	d.state = StateRunning
	d.startedAt = time.Now()
	slog.Info("direct 实例已启动", "instanceId", d.spec.UUID, "pid", cmd.Process.Pid)

	d.wg.Add(1)
	go d.waitLoop()
	return nil
}

// waitLoop 等待进程退出并按需触发指数退避重启。
// 重启通过回调 Manager.Start 完成，使状态机统一在 Manager 层记账。
func (d *directStrategy) waitLoop() {
	defer d.wg.Done()
	cmd := d.cmd
	err := cmd.Wait()
	// Wait 返回时 stdout/stderr 拷贝已经结束；进程不会再补齐无换行的尾部。
	// 先排空两条流的解码缓存，避免「Missing server.jar」这类短崩溃诊断消失。
	d.mgr.flushOutputStreams(d.spec.UUID)

	d.mu.Lock()
	if d.stdin != nil {
		d.stdin.Close()
	}
	// Stopping/Stopped 视为正常停止（Windows Kill 返回非零退出码）
	if d.state == StateStopping || d.state == StateStopped {
		d.state = StateStopped
		d.cmd = nil
		d.mu.Unlock()
		slog.Info("direct 实例已停止", "instanceId", d.spec.UUID)
		return
	}
	d.state = StateCrashed
	d.cmd = nil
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

		d.mu.Lock()
		currentState := d.state
		d.mu.Unlock()
		if currentState == StateCrashed {
			if restartErr := d.mgr.Start(d.spec.UUID); restartErr != nil {
				slog.Error("自动重启失败", "instanceId", d.spec.UUID, "error", restartErr)
			}
		}
	}
}

func (d *directStrategy) Stop() error {
	d.mu.Lock()
	cmd := d.cmd
	d.state = StateStopping
	d.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	// Windows 上 os.Interrupt 对多数进程无效，直接 Kill 更可靠
	if runtime.GOOS == "windows" {
		return killProcessTree(cmd)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		return killProcessTree(cmd)
	}
	return nil
}

func (d *directStrategy) Kill() error {
	d.mu.Lock()
	cmd := d.cmd
	// 先落 StateStopping（对齐 docker 策略）：waitLoop 以 Stopping/Stopped 判定「正常停止」，
	// 否则强杀会被记成崩溃——既污染崩溃熔断窗口，又误发崩溃快照（复审项 8）。
	d.state = StateStopping
	d.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return killProcessTree(cmd)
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
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.mu.Unlock()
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
	if w.manager != nil && w.manager.onOutput != nil {
		// 输出可能为 GBK（Windows cmd / 中文 locale JVM）；按实例流式解码为 UTF-8。
		w.manager.onOutput(w.instanceID, w.stream, w.manager.decodeOutput(w.instanceID, w.stream, p))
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
