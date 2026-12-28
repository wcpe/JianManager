package daemon

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// keepAliveCommand 返回一个跨平台的「保持存活」命令。
// wrapper 用它作为 Java 进程的替身，便于测试控制停止与 PID 恢复。
// 注意：buildJavaCmd 已用 cmd.exe /c（Windows）或 sh -c（unix）包裹，
// 此处只给原始命令体，不要重复 shell 前缀。
func keepAliveCommand() string {
	if runtime.GOOS == "windows" {
		// ping 保持存活 30s
		return "ping -n 30 127.0.0.1 > nul"
	}
	return "sleep 30"
}

// runWrapperWithReady 在后台启动 wrapper，返回就绪通道与退出通道。
func runWrapperWithReady(t *testing.T, cfg WrapperConfig) (ready <-chan struct{}, done <-chan error) {
	t.Helper()
	r := make(chan struct{}, 1)
	d := make(chan error, 1)
	// 非交互替身可能无法消费 stop，只缩短当前用例的超时。
	t.Setenv(envGracefulStopTimeout, "2s")
	go func() { defer close(d); d <- RunWithReady(cfg, r) }()
	// 断言提前退出时也回收实际拉起的子进程。已关闭的完成通道可以重复等待。
	t.Cleanup(func() {
		select {
		case <-d:
			return
		default:
		}
		if conn, err := Dial(SocketAddr(cfg.PIDDir, cfg.InstanceUUID)); err == nil {
			defer conn.Close()
			_ = (&Frame{Header: Header{Channel: ChannelControl, Type: TypeCommand}, Payload: []byte(ControlKill)}).Encode(conn)
		}
		select {
		case <-d:
		case <-time.After(15 * time.Second):
			t.Error("wrapper 清理超时")
		}
	})
	return r, d
}

// captureJavaPID 从 PID 文件读取 Java pid（stop 后 wrapper 会清理 PID 文件，届时无法再读）。
func captureJavaPID(t *testing.T, pidDir, uuid string) int {
	t.Helper()
	pf := NewPIDFile(PIDFileName(pidDir, uuid))
	var javaPID int
	require.Eventually(t, func() bool {
		rec, err := pf.ReadRecord()
		if err != nil {
			return false
		}
		javaPID = rec.JavaPID
		return javaPID != 0
	}, 15*time.Second, 50*time.Millisecond, "应能读到 Java pid")
	return javaPID
}

// waitForProcGone 轮询等待 pid 对应进程真正退出。Windows 上 taskkill /T /F 异步终止
// 进程树，子进程（及其 CWD 句柄）可能在 wrapper 退出后仍短暂占用 pidDir，导致
// t.TempDir() 的 RemoveAll 清理失败（偶发 fatal）。测试结束前显式等待进程消失、
// 句柄释放后再返回（复用 TestWrapper_PIDFileCleanup 的既有等待模式）。
func waitForProcGone(t *testing.T, pid int) {
	t.Helper()
	if pid == 0 {
		return
	}
	require.Eventually(t, func() bool {
		return !IsPIDAlive(pid)
	}, 5*time.Second, 50*time.Millisecond, "子进程应已退出")
}

// testWorkDir 返回本用例专属工作目录，由 testing 框架（t.TempDir）负责回收，
// 不再用 os.MkdirTemp("") 往系统 /tmp 堆积目录（开发机 /tmp 常为 tmpfs）。
//
// 观察项（2026-09-07）：全量并行负载下本包曾偶发 runtime netpoll fatal
// （单跑/复跑均未复现）。同轮已修复 wrapper 停止后 server 侧连接句柄
// 泄漏与测试 TempDir 句柄残留两类确定性 flake，netpoll 若再复现，
// 从「stop 未等 goroutine 退出即关 pipe」的并发 close 方向深挖。
func testWorkDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// TestWrapper_StopControl 验证 wrapper 端到端：
//   - wrapper 监听就绪（就绪信号）
//   - Worker 拨号连接 socket
//   - PID 文件已写入且 wrapper pid 存活
//   - stop 控制命令使 Java 退出、wrapper 结束
func TestWrapper_StopControl(t *testing.T) {
	pidDir := testWorkDir(t)
	uuid := "test-stop"
	command, env := javaStartFixture(t, filepath.Join(pidDir, "stop"))
	cfg := WrapperConfig{
		InstanceUUID: uuid,
		StartCommand: command,
		EnvVars:      env,
		WorkDir:      pidDir,
		AutoRestart:  false,
		PIDDir:       pidDir,
	}

	ready, done := runWrapperWithReady(t, cfg)
	addr := SocketAddr(pidDir, uuid)

	// 等待 wrapper 监听就绪
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("wrapper 在就绪前退出: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("wrapper 监听就绪超时")
	}

	conn, err := Dial(addr)
	require.NoError(t, err)
	defer conn.Close()

	// PID 文件已写入，wrapper pid 存活（顺带捕获 Java pid，stop 后无法再读）
	var javaPID int
	pf := NewPIDFile(PIDFileName(pidDir, uuid))
	require.Eventually(t, func() bool {
		rec, err := pf.ReadRecord()
		if err != nil {
			return false
		}
		javaPID = rec.JavaPID
		return javaPID > 0 && IsPIDAlive(javaPID) && IsPIDAlive(rec.WrapperPID)
	}, 3*time.Second, 100*time.Millisecond, "wrapper pid 应存活")

	// 下发 stop 控制命令
	stopFrame := &Frame{
		Header:  Header{Channel: ChannelControl, Type: TypeCommand},
		Payload: []byte(ControlStop),
	}
	require.NoError(t, stopFrame.Encode(conn))

	// stop 可能落在 Java 启动窗口：请求会先暂存，Java 登记后再执行优雅停止，
	// Windows runner 在高负载下还要叠加 taskkill 异步收尾。等待覆盖完整生命周期，
	// 不把调度/进程创建延迟误报成 wrapper 未处理 stop。
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("wrapper 在 stop 后未退出")
	}
	conn.Close()

	// Windows 上 taskkill /T /F 异步终止进程树：等待 Java pid 真正消失、
	// 句柄释放后再让 t.TempDir() 的 RemoveAll 清理 pidDir（否则偶发清理失败 fatal）。
	waitForProcGone(t, javaPID)
}

// TestWrapperJavaStartFixture 模拟响应 stdin stop 的服务端；独立停止文件只供失败清理使用。
func TestWrapperJavaStartFixture(t *testing.T) {
	stopFile := os.Getenv("JIANMANAGER_WRAPPER_START_TEST_STOP_FILE")
	if stopFile == "" {
		return
	}
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			if scanner.Text() == ControlStop {
				os.Exit(0)
			}
			// 子进程按行回显输入，父进程只观察真实协议帧。
			if _, err := os.Stdout.WriteString(scanner.Text() + "\n"); err != nil {
				os.Exit(4)
			}
		}
		// 仅收到真正的 stop 才成功；单纯关 stdin 不得满足外层断言。
		os.Exit(2)
	}()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		if _, err := os.Stat(stopFile); err == nil {
			os.Exit(3)
		}
	}
}

// TestWrapper_StopDuringJavaStartDoesNotOrphanJava 锁定真机验收（轮次）发现的产品缺陷：
// stop/kill 落在「startJava 已发起、javaCmd 尚未登记」的窗口内时，旧实现直接 signalClose 收摊退出，
// 而 startJava 随后拉起的 Java 无人托管——真机表现为 wrapper 已退出、Java 仍在跑并占着实例工作目录
// （Worker 侧显示已停止；用例侧则表现为 t.TempDir 的 RemoveAll 撞上该进程的 CWD 句柄而失败）。
//
// 修复后：启动窗口内的停止请求被暂存，javaCmd 登记完成即补发停止——wrapper 退出前 Java 必已终止。
func TestWrapper_StopDuringJavaStartDoesNotOrphanJava(t *testing.T) {
	checkWrapperDeferredStop(t, false)
}

// 强制终止也要由 javaWait 收尾。Kill 返回时进程可能尚未回收，不能提前清掉退出凭据。
func TestWrapper_DeferredKillWaitsForExitReceipt(t *testing.T) {
	checkWrapperDeferredStop(t, true)
}

func javaStartFixture(t *testing.T, stopFile string) (string, map[string]string) {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	command := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "' -test.run=^TestWrapperJavaStartFixture$"
	if runtime.GOOS == "windows" {
		command = `%JIANMANAGER_WRAPPER_START_TEST_EXECUTABLE% -test.run=TestWrapperJavaStartFixture$`
	}
	return command, map[string]string{
		"JIANMANAGER_WRAPPER_START_TEST_STOP_FILE":  stopFile,
		"JIANMANAGER_WRAPPER_START_TEST_EXECUTABLE": `"` + executable + `"`,
		// 去掉替身的 race 默认退出延迟，避免其与测试的 优雅停止上限竞争。
		"GORACE": "atexit_sleep_ms=0",
	}
}

func checkWrapperDeferredStop(t *testing.T, force bool) {
	t.Helper()
	workDir := t.TempDir()
	stopFile := filepath.Join(workDir, "java-start-fixture.stop")
	t.Setenv(envGracefulStopTimeout, "2s")
	command, env := javaStartFixture(t, stopFile)
	cfg := WrapperConfig{
		InstanceUUID: "test-stop-race",
		Generation:   "test-run",
		StartCommand: command,
		EnvVars:      env,
		WorkDir:      workDir,
		AutoRestart:  false,
		PIDDir:       workDir,
	}
	// 直接构造 Wrapper（不起监听/不跑 run）：本用例只验「启动窗口 + 停止」这段状态机。
	w := &Wrapper{
		cfg:     cfg,
		pidFile: NewPIDFile(PIDFileName(cfg.PIDDir, cfg.InstanceUUID)),
		addr:    SocketAddr(cfg.PIDDir, cfg.InstanceUUID),
		state:   StateStopped,
		closing: make(chan struct{}),
	}

	// 模拟 startJava 已进入启动临界区：javaStarting=true，javaCmd 仍为 nil。此时收到 stop。
	w.mu.Lock()
	w.state = StateStarting
	w.javaStarting = true
	w.mu.Unlock()
	w.stopJava(force)

	if w.isClosed() {
		t.Fatal("启动窗口内的 stop 不得让 wrapper 收摊退出：随后拉起的 Java 会无人托管")
	}
	w.mu.Lock()
	deferred := w.stopDeferred
	w.mu.Unlock()
	require.True(t, deferred, "启动窗口内的 stop 必须被暂存，待 javaCmd 登记后补发")

	// 模拟 startJava 走出启动临界区（登记 javaCmd/javaStdin，清 javaStarting）并补发暂存请求，
	// 随后像 startJava 一样起 javaWait 善后（补发把 state 置为 StateStopping → 不误判崩溃重启）。
	javaCmd := buildJavaCmd(cfg)
	stdin, err := javaCmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, javaCmd.Start())
	w.mu.Lock()
	w.javaCmd = javaCmd
	w.javaStdin = stdin
	w.state = StateRunning
	w.javaStarting = false
	w.mu.Unlock()

	rec := PIDRecord{InstanceUUID: cfg.InstanceUUID, Generation: cfg.Generation, WrapperPID: os.Getpid(), JavaPID: javaCmd.Process.Pid}
	writeErr := w.pidFile.WriteRecord(rec)
	w.applyDeferredStop()
	closedBeforeWait := w.isClosed()
	javaWaitDone := make(chan struct{})
	go func() {
		defer close(javaWaitDone)
		w.javaWait(javaCmd)
	}()
	t.Cleanup(func() {
		select {
		case <-javaWaitDone:
			return
		default:
		}
		// 兜底只触发该替身的私有停止信号，不按可能已回收或复用的 PID 终止进程。
		if err := os.WriteFile(stopFile, nil, 0600); err != nil {
			t.Errorf("写入 Java 替身停止信号失败: %v", err)
		}
		select {
		case <-javaWaitDone:
		case <-time.After(5 * time.Second):
			t.Error("兜底终止后 Java 未完成回收")
		}
	})

	// closing 必须由 javaWait 在 cmd.Wait 完成后触发，不能用 Windows 上仅检查
	// OpenProcess 成功与否的 PID 探测代替：已退出但尚存句柄的进程仍可能被探测到。
	select {
	case <-w.closing:
	case <-time.After(5 * time.Second):
		t.Fatal("补发停止后 wrapper 未收摊退出")
	}
	w.mu.Lock()
	javaReaped := w.javaCmd == nil
	w.mu.Unlock()
	require.True(t, javaReaped, "wrapper 收摊前必须完成 Java 回收")
	select {
	case <-javaWaitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("wrapper 收摊后 Java 回收协程未退出")
	}
	require.NoError(t, writeErr)
	require.False(t, closedBeforeWait, "收到终止请求时不能提前关闭 wrapper")
	require.NotNil(t, javaCmd.ProcessState, "Java 必须已由 cmd.Wait 回收")
	if !force {
		require.Zero(t, javaCmd.ProcessState.ExitCode(), "替身必须实际响应暂存的 stdin stop，而非启动失败或强杀退出")
	}
	w.cleanupPIDFile()
	proof, err := w.pidFile.ExitReceipt().ReadRecord()
	require.NoError(t, err)
	require.Equal(t, rec, *proof)
}

// TestWrapper_StdoutForward 验证 wrapper 把 Java 的 stdout 转发为帧给 Worker。
func TestWrapper_StdoutForward(t *testing.T) {
	pidDir := testWorkDir(t)
	uuid := "test-stdout"
	command, env := javaStartFixture(t, filepath.Join(pidDir, "stop"))
	cfg := WrapperConfig{
		InstanceUUID: uuid,
		StartCommand: command,
		EnvVars:      env,
		WorkDir:      pidDir,
		AutoRestart:  false,
		PIDDir:       pidDir,
	}

	ready, done := runWrapperWithReady(t, cfg)
	addr := SocketAddr(pidDir, uuid)

	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("wrapper 监听就绪超时")
	}

	conn, err := Dial(addr)
	require.NoError(t, err)
	defer conn.Close()

	// PID 登记后 stdin 才可用。按协议有效载荷验证整帧，允许管道分片。
	javaPID := captureJavaPID(t, pidDir, uuid)
	request := []byte("echo-" + uuid + "\n")
	require.NoError(t, conn.SetDeadline(time.Now().Add(15*time.Second)))
	require.NoError(t, (&Frame{Header: Header{Channel: ChannelStdin, Type: TypeData}, Payload: request}).Encode(conn))
	var got []byte
	for len(got) < len(request) {
		fr, err := Decode(conn)
		require.NoError(t, err)
		if fr.Channel != ChannelStdout {
			continue
		}
		require.Equal(t, TypeData, fr.Type)
		got = append(got, fr.Payload...)
	}
	require.Equal(t, request, got)
	stopFrame := &Frame{Header: Header{Channel: ChannelControl, Type: TypeCommand}, Payload: []byte(ControlStop)}
	require.NoError(t, stopFrame.Encode(conn))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(15 * time.Second):
		t.Fatal("回显进程未完成停止")
	}
	conn.Close()
	waitForProcGone(t, javaPID)
}

// TestWrapper_PIDFileCleanup wrapper 退出后 PID 文件应被清理。
func TestWrapper_PIDFileCleanup(t *testing.T) {
	pidDir := testWorkDir(t)
	uuid := "test-cleanup"
	cmd := "read -r stopCommand"
	if runtime.GOOS == "windows" {
		cmd = "set /p stopCommand="
	}
	cfg := WrapperConfig{
		InstanceUUID: uuid,
		StartCommand: cmd,
		WorkDir:      pidDir,
		AutoRestart:  false,
		PIDDir:       pidDir,
	}

	ready, done := runWrapperWithReady(t, cfg)
	addr := SocketAddr(pidDir, uuid)
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("wrapper 提前退出: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("等待监听超时")
	}

	conn, err := Dial(addr)
	require.NoError(t, err)
	defer conn.Close()

	// 捕获 Java pid：stop 后 wrapper 会清理 PID 文件，届时无法再读。
	javaPID := captureJavaPID(t, pidDir, uuid)

	stopFrame := &Frame{Header: Header{Channel: ChannelControl, Type: TypeCommand}, Payload: []byte(ControlStop)}
	require.NoError(t, stopFrame.Encode(conn))
	// 等待 wrapper 处理 stop 后再关闭连接，避免 EOF 抢先于 stop 帧
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(15 * time.Second):
		t.Fatal("wrapper 未退出")
	}

	// PID 文件应已清理
	_, err = os.Stat(filepath.Join(pidDir, uuid+".pid"))
	assert.True(t, os.IsNotExist(err), "PID 文件应已被清理")

	// Windows 上 taskkill /T /F 异步终止进程树，Java 进程的句柄可能仍占用
	// 工作目录导致 t.TempDir() 清理失败。等待 Java pid 真正消失后再返回，
	// 让 TempDir 的 RemoveAll 能成功（统一走 waitForProcGone helper）。
	waitForProcGone(t, javaPID)
}

// crashImmediatelyCommand 返回一个「启动即崩溃」的命令（跨平台），
// 用于验证崩溃熔断的 daemon 生效路径：wrapper 收到「禁用自动重启」后不得再拉起 Java。
func crashImmediatelyCommand() string {
	if runtime.GOOS == "windows" {
		return "exit /b 1"
	}
	return "exit 1"
}

// TestWrapper_DisableRestartStopsAutoRestart 验证blocker 的 daemon 生效路径：
// AutoRestart=true 且 Java 启动即崩溃时，wrapper 本会按退避自动重启；一旦 Worker 下发
// ControlDisableRestart（崩溃熔断），wrapper 必须停止自动重启并自行收摊退出。
//
// ## 两条合法收摊路径（原先只覆盖了第一条，导致换管道实现后误报）
//
// 熔断帧与「Java 崩溃」是两个并发事件，到达顺序不确定，产品对两种顺序都正确：
//
//	A. 帧到达时 Java 已崩（退避窗口，javaCmd==nil）→ disableAutoRestart 判定 idle，
//	   立即 signalClose 收摊。
//	B. 帧到达时 Java 仍在启动/运行 → 不打断在跑的服务，置粘性 autoRestartOff 后
//	   保持托管；等 Java 退出，由 javaWait 的复核点拦下重启再收摊。
//
// 旧的 npipe 管道拨号较慢，帧几乎总是落在路径 A 之后；改用 go-winio 后连接建立更快，
// 帧稳定先于崩溃到达，于是走路径 B，而本用例只等 5s、只认路径 A，遂 100% 失败。
// 那是**测试对连接延迟的隐含依赖**，不是产品回归（两条路径的日志均已实测确认）。
//
// 因此这里把等待窗口放宽到能覆盖「启动 + 崩溃 + 首次退避」并只断言最终收摊——
// 无论走哪条路径，共同的可观测结果都是 wrapper 退出。
func TestWrapper_DisableRestartStopsAutoRestart(t *testing.T) {
	pidDir := testWorkDir(t)
	uuid := "test-disable-restart"
	cfg := WrapperConfig{
		InstanceUUID: uuid,
		StartCommand: crashImmediatelyCommand(),
		WorkDir:      pidDir,
		AutoRestart:  true,
		PIDDir:       pidDir,
	}

	ready, done := runWrapperWithReady(t, cfg)
	addr := SocketAddr(pidDir, uuid)
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("wrapper 在就绪前退出: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("wrapper 监听就绪超时")
	}

	conn, err := Dial(addr)
	require.NoError(t, err)
	defer conn.Close()

	// 下发「禁用自动重启」（崩溃熔断）。
	frame := &Frame{Header: Header{Channel: ChannelControl, Type: TypeCommand}, Payload: []byte(ControlDisableRestart)}
	require.NoError(t, frame.Encode(conn))

	// wrapper 最终必须收摊退出（不区分走路径 A 还是 B）。
	// 窗口取 20s：最坏情况要等当前这次 Java 启动失败结束 + 首次退避 1s 后再收摊。
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("收到禁用自动重启后 wrapper 仍未退出（崩溃熔断未生效）")
	}
}

// TestWrapper_DisableAutoRestartIsSticky 验证禁用自动重启是粘性状态（不复位），
// 且不误伤正在启动中的 Java（避免熔断帧把在启动的 Java 变成孤儿）。
func TestWrapper_DisableAutoRestartIsSticky(t *testing.T) {
	w := &Wrapper{cfg: WrapperConfig{AutoRestart: true}, closing: make(chan struct{}), state: StateStopped}
	require.False(t, w.isAutoRestartOff())

	// Java 启动在飞：不得立即收摊（否则新拉起的 Java 无人托管）。
	w.mu.Lock()
	w.javaStarting = true
	w.mu.Unlock()
	w.disableAutoRestart()
	require.True(t, w.isAutoRestartOff())
	require.False(t, w.isClosed(), "启动在飞时不得立即关闭 wrapper")

	// Java 在跑：同样保持托管。
	w.mu.Lock()
	w.javaStarting = false
	w.javaCmd = &exec.Cmd{Process: &os.Process{Pid: os.Getpid()}}
	w.mu.Unlock()
	w.disableAutoRestart()
	require.False(t, w.isClosed(), "Java 在跑时不得立即关闭 wrapper")

	// 状态变化（崩溃/停止）不得复位熔断标志。
	w.setState(StateCrashed)
	require.True(t, w.isAutoRestartOff(), "禁用自动重启在状态变化后仍保持")

	// 确无 Java 在跑也无启动在飞（崩溃退避窗口）→ 立即收摊。
	w.mu.Lock()
	w.javaCmd = nil
	w.mu.Unlock()
	w.disableAutoRestart()
	require.True(t, w.isClosed(), "空闲态应立即收摊，避免空占进程")
}

// 终验 Major：对称的 enable_restart 控制帧必须清掉粘性「禁用自动重启」，使 wrapper
// 恢复自动重启（人工解除熔断的 daemon 复位路径）。
func TestWrapper_EnableAutoRestartClearsSticky(t *testing.T) {
	w := &Wrapper{cfg: WrapperConfig{AutoRestart: true}, closing: make(chan struct{}), state: StateStopped}

	// Java 在跑时禁用不立即收摊（保持托管）。
	w.mu.Lock()
	w.javaCmd = &exec.Cmd{Process: &os.Process{Pid: os.Getpid()}}
	w.mu.Unlock()

	w.handleControl(ControlDisableRestart)
	require.True(t, w.isAutoRestartOff(), "禁用帧应置位粘性开关")
	require.False(t, w.isClosed(), "Java 在跑时禁用不得关闭 wrapper")

	// 对称复位帧：清除粘性开关且不得关闭 wrapper。
	w.handleControl(ControlEnableRestart)
	require.False(t, w.isAutoRestartOff(), "enable_restart 必须复位粘性禁用")
	require.False(t, w.isClosed(), "恢复自动重启不得关闭 wrapper")

	// 幂等：重复下发无副作用。
	w.handleControl(ControlEnableRestart)
	require.False(t, w.isAutoRestartOff())
}

// 终验 Low #5：startJava 在临界区内复核「已关闭/已禁用」，消除 javaWait 复核点与 startJava
// 取锁之间的 TOCTOU——否则该窗口内到达的禁用帧会误判空闲而收摊，紧接着 startJava 却拉起 Java，
// 造成 wrapper 已退出、Java 无人托管的孤儿。
func TestWrapper_StartJavaRefusesWhenAutoRestartDisabled(t *testing.T) {
	w := &Wrapper{cfg: WrapperConfig{AutoRestart: true, StartCommand: crashImmediatelyCommand()},
		closing: make(chan struct{}), state: StateStopped}

	w.mu.Lock()
	w.autoRestartOff = true
	w.mu.Unlock()

	err := w.startJava()
	require.ErrorIs(t, err, errAutoRestartSuppressed, "已禁用自动重启时 startJava 必须拒绝拉起")
	w.mu.Lock()
	defer w.mu.Unlock()
	require.Nil(t, w.javaCmd, "拒绝启动时不得登记 Java 进程（避免孤儿）")
	require.False(t, w.javaStarting, "拒绝启动不得遗留「启动在飞」标记")
	require.Equal(t, StateStopped, w.state, "拒绝启动不得改写状态")
}
