package process

import (
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// 先登记管理器收尾，再登记进程回收。清理按逆序执行，即使用例提前失败，
// 也会先退出 wrapper，再等最后一批实例清单写完，最后由测试框架删除目录。
func startManagedTestWrapper(t *testing.T, cfg daemon.WrapperConfig) (*Manager, <-chan error) {
	t.Helper()
	m := newDaemonTestManager(t, cfg.PIDDir)
	t.Setenv("JIANMANAGER_GRACEFUL_STOP_TIMEOUT", "2s")
	t.Setenv("JIANMANAGER_START_WAIT_PRIOR_EXIT_TIMEOUT", "1s")
	ready := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() { defer close(done); done <- daemon.RunWithReady(cfg, ready) }()
	t.Cleanup(func() {
		select {
		case <-done:
			return
		default:
		}
		if conn, err := daemon.Dial(daemon.SocketAddr(cfg.PIDDir, cfg.InstanceUUID)); err == nil {
			_ = (&daemon.Frame{Header: daemon.Header{Channel: daemon.ChannelControl, Type: daemon.TypeCommand}, Payload: []byte(daemon.ControlKill)}).Encode(conn)
			_ = conn.Close()
		}
		waitManagedTestWrapper(t, done)
	})
	waitDaemonWrapperReady(t, ready, done)
	return m, done
}

func waitManagedTestWrapper(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(15 * time.Second):
		t.Fatal("wrapper 未正常退出")
	}
}

// keepAliveCmd 跨平台保持存活命令（daemon 策略集成测试用）。
func keepAliveCmd() string {
	if runtime.GOOS == "windows" {
		return "ping -n 30 127.0.0.1 > nul"
	}
	return "sleep 30"
}

// stdinConsumingCmd 返回一个「保持存活且持续消费 stdin」的替身命令。
//
// 为什么必须与 keepAliveCmd 区分：Windows 命名管道（以及任何 OS 管道）的缓冲是有限的
// （匿名管道约 4KiB）。真实 Minecraft 服务端是常驻读 stdin 的进程，控制台命令写入后即被
// 取走；而 ping/sleep 替身从不读 stdin——并发下发用例一次写入 128 条 1KiB 命令时，第 4 条
// 即塞满 wrapper→替身 的 stdin 管道缓冲，后续写入被阻塞长达替身的剩余寿命（ping -n 30
// 场景下实测 28.9s），替身退出瞬间缓冲数据随之丢失，与测试收尾竞态——这是夹具造成的
// 物理假象，不是产品缺陷（Linux 上 unix socket 缓冲约 208KiB 可整体吸收 128KiB 载荷，
// 表现为「静默堆积」，掩盖了同一夹具问题，故 CI 长期为绿）。
//
// more（Windows）/ cat（unix）逐字节读 stdin 到 EOF 才退出，与真实服务端的消费语义一致；
// EOF 由 wrapper 在 stop/kill 路径关闭 stdin 管道触发，替身随即退出，不产生孤儿。
func stdinConsumingCmd() string {
	if runtime.GOOS == "windows" {
		// more 逐块回显 stdin 到 EOF；输出由 wrapper 的 wrapperOutput 吞掉（stdout 无断言依赖）。
		return "more"
	}
	return "cat"
}

// 注：daemonStrategy.Start 通过 os.Executable() spawn worker 二进制的 daemon 子命令。
// 单元测试环境下 os.Executable() 指向测试二进制、无 daemon 子命令分支，
// 因此真实 spawn 路径留给真机/集成验证（由主控执行）。此处覆盖：
//   - PID 文件恢复（RecoverDaemonInstances）
//   - StopAll 优雅断开（不杀 wrapper）
// 这两条路径直接复用已运行的 wrapper，不依赖 spawn。

// TestManager_DaemonRecover 验证 Worker 重启后通过 PID 文件恢复 daemon 连接。
// 流程：启动 daemon 实例 → 模拟 Worker 重启（新建 Manager，断开旧策略）→
// RecoverDaemonInstances 扫描 PID 文件 reconnect → 实例恢复为 RUNNING。
func TestManager_DaemonRecover(t *testing.T) {
	pidDir := t.TempDir()
	uuid := "daemon-recover"

	// 第一阶段：用 wrapper 直接启动一个存活的 daemon（不经 Manager.Start 的真实 spawn，
	// 而是直接 Run wrapper + 写 PID 文件），模拟「Worker 重启前 wrapper 已在运行」。
	cfg := daemon.WrapperConfig{
		InstanceUUID: uuid,
		StartCommand: stopAwareCommand(),
		WorkDir:      pidDir,
		AutoRestart:  false,
		PIDDir:       pidDir,
	}
	m2, done := startManagedTestWrapper(t, cfg)

	// 等 wrapper 写好 PID 文件
	pidPath := filepath.Join(pidDir, uuid+".pid")
	require.Eventually(t, func() bool {
		rec, err := daemon.NewPIDFile(pidPath).ReadRecord()
		return err == nil && rec.WrapperPID > 0 && daemon.IsPIDAlive(rec.WrapperPID)
	}, 3*time.Second, 100*time.Millisecond)

	// 第二阶段：新 Manager（模拟 Worker 重启），恢复
	recovered, err := m2.RecoverDaemonInstances()
	require.NoError(t, err)
	// 不能断言 recovered==1：两阶段化后 RecoverDaemonInstances 只同步做「快速首拨」，
	// 首拨失败时该记录转入**后台**有界重试、函数立即返回 0，靠后台补上的不计入返回值。
	// 整包并发下首拨会因调度延迟一时拨不通，直接断言 recovered==1 即间歇红。
	// 故与 TestManager_DaemonStopAllGraceful 同口径：先让后台重试收敛，再断言终态。
	require.True(t, m2.WaitStartupTakeover(10*time.Second), "后台接管重试应在超时内收敛")

	st, stErr := m2.GetState(uuid)
	require.NoError(t, stErr)
	require.Equal(t, StateRunning, st,
		fmt.Sprintf("应接管为 RUNNING（同步返回的 recovered=%d，首拨失败时由后台重试补齐）", recovered))

	// 停止并退出，清理 wrapper
	require.NoError(t, m2.Stop(uuid))
	waitManagedTestWrapper(t, done)
}

// TestManager_DaemonStopAllGraceful daemon 模式 StopAll 应只断开连接、不杀游戏服。
// 验证：StopAll 后 wrapper 进程仍存活（进程隔离目标）。
func TestManager_DaemonStopAllGraceful(t *testing.T) {
	pidDir := t.TempDir()
	uuid := "daemon-stopall"
	cfg := daemon.WrapperConfig{
		InstanceUUID: uuid,
		StartCommand: stopAwareCommand(),
		WorkDir:      pidDir,
		AutoRestart:  false,
		PIDDir:       pidDir,
	}
	m, done := startManagedTestWrapper(t, cfg)

	pidPath := filepath.Join(pidDir, uuid+".pid")
	require.Eventually(t, func() bool {
		_, err := daemon.NewPIDFile(pidPath).ReadRecord()
		return err == nil
	}, 3*time.Second, 100*time.Millisecond)
	rec, _ := daemon.NewPIDFile(pidPath).ReadRecord()
	wrapperPID := rec.WrapperPID

	require.NoError(t, m.Create(uuid, "Daemon", stopAwareCommand(), "", pidDir, nil, false, ProcessTypeDaemon, "", "", 0, 0))
	// 用 recover 接管已运行的 wrapper
	recovered, recErr := m.RecoverDaemonInstances()
	t.Logf("recover: recovered=%d err=%v wrapperPID=%d", recovered, recErr, wrapperPID)
	// 同 TestManager_DaemonReArm：同步返回值只反映「首拨是否当场成功」，首拨失败的记录会转后台
	// 有界重试（两阶段化）。断言前必须收敛，否则整包并发下是间歇红。
	require.NoError(t, recErr)
	require.True(t, m.WaitStartupTakeover(10*time.Second), "后台接管重试应在超时内收敛")
	st, stErr := m.GetState(uuid)
	require.NoError(t, stErr)
	require.Equal(t, StateRunning, st, fmt.Sprintf("应接管为 RUNNING（同步返回的 recovered=%d，首拨失败时由后台重试补齐）", recovered))

	m.StopAll() // daemon 模式：只断开，不杀
	t.Logf("StopAll done, wrapper alive=%v", daemon.IsPIDAlive(wrapperPID))

	// wrapper 进程应仍存活（StopAll 不杀游戏服/wrapper）
	assert.True(t, daemon.IsPIDAlive(wrapperPID), "wrapper 应在 StopAll 后存活")

	// StopAll 只断开，重新连接后再显式停止。
	conn, err := daemon.Dial(daemon.SocketAddr(pidDir, uuid))
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, (&daemon.Frame{Header: daemon.Header{Channel: daemon.ChannelControl, Type: daemon.TypeCommand}, Payload: []byte(daemon.ControlStop)}).Encode(conn))
	waitManagedTestWrapper(t, done)
}

// autoRestartToggler 暴露 daemon 策略的禁用/恢复自动重启控制帧能力（wrapper 协议）。
type autoRestartToggler interface {
	DisableAutoRestart() error
	EnableAutoRestart() error
}

// 终验 Major 端到端回归：熔断禁用自动重启后经人工解除（对称 enable 帧），仍在托管的
// wrapper 必须恢复「Java 退出后自动重启」。修复前没有 enable 帧，wrapper 收到禁用后收摊退出，
// 而 Worker/CP 认为熔断已解除 → Java 下次崩溃不再被拉起（假解除）。
func TestManager_DaemonEnableRestartReArmsWrapper(t *testing.T) {
	pidDir := t.TempDir()
	uuid := "daemon-rearm"
	cfg := daemon.WrapperConfig{
		InstanceUUID: uuid,
		StartCommand: stopAwareCommand(),
		WorkDir:      pidDir,
		AutoRestart:  true,
		PIDDir:       pidDir,
	}
	// 这项检查紧挨临时目录回收执行。只等 wrapper 退出时，异步写入仍可能在创建或替换文件。
	var m *Manager
	t.Cleanup(func() {
		if m == nil {
			return
		}
		m.indexMu.Lock()
		defer m.indexMu.Unlock()
		assert.Nil(t, m.indexDone, "回收目录前实例清单应已写完")
		assert.False(t, m.indexDirty, "回收目录前不应有待写的清单变更")
	})
	m, done := startManagedTestWrapper(t, cfg)

	pidPath := filepath.Join(pidDir, uuid+".pid")
	pf := daemon.NewPIDFile(pidPath)
	var firstJavaPID int
	require.Eventually(t, func() bool {
		rec, err := pf.ReadRecord()
		if err != nil || rec.JavaPID == 0 {
			return false
		}
		firstJavaPID = rec.JavaPID
		return true
	}, 5*time.Second, 20*time.Millisecond, "应能读到首个 Java pid")

	require.NoError(t, m.Create(uuid, "Daemon", stopAwareCommand(), "", pidDir, nil, true, ProcessTypeDaemon, "", "", 0, 0))
	recovered, recErr := m.RecoverDaemonInstances()
	require.NoError(t, recErr)
	// RecoverDaemonInstances 现在只同步做「快速首拨」（两阶段化）：首拨失败时该记录转
	// **后台**有界重试、函数立即返回 0，靠后台重试补上的不计入返回 —— 见
	// recover_orphan.go startStartupTakeoverRetries 与 recover_orphan_test.go 的说明。
	// 因此不能直接断言 recovered==1（整包并发下首拨可能一时拨不通，造成间歇红），
	// 必须先收敛后台重试，再断言**最终**已接管为 RUNNING。
	require.True(t, m.WaitStartupTakeover(10*time.Second), "后台接管重试应在超时内收敛")
	st, stErr := m.GetState(uuid)
	require.NoError(t, stErr)
	require.Equal(t, StateRunning, st, fmt.Sprintf("应恢复为 RUNNING（同步返回的 recovered=%d，首拨失败时由后台重试补齐）", recovered))

	m.mu.RLock()
	strategy := m.instances[uuid].strategy
	m.mu.RUnlock()
	toggler, ok := strategy.(autoRestartToggler)
	require.True(t, ok, "daemon 策略应实现禁用/恢复自动重启控制帧")

	// 熔断禁用（此刻 Java 仍在跑：只发禁用帧、保持托管）→ 人工解除（对称 enable 帧复位粘性开关）。
	require.NoError(t, toggler.DisableAutoRestart())
	require.NoError(t, toggler.EnableAutoRestart())
	// 禁用、恢复与 stdin 共用同一条控制连接；两帧都送达后再让首代进程退出。
	require.NoError(t, m.SendCommand(uuid, "exit"))

	// 首个 Java 退出后 wrapper 应自动拉起新 Java（pid 变化）。
	// 修复前 enable 缺失 → wrapper 收摊退出、PID 文件被清理，本断言必失败。
	require.Eventually(t, func() bool {
		rec, readErr := pf.ReadRecord()
		return readErr == nil && rec.JavaPID != 0 && rec.JavaPID != firstJavaPID
	}, 20*time.Second, 100*time.Millisecond, "恢复自动重启后 wrapper 应在 Java 退出后拉起新进程")

	require.NoError(t, m.Stop(uuid))
	waitManagedTestWrapper(t, done)
}
