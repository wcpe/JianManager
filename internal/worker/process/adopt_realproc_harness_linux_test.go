//go:build linux

package process

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// 验收补足 · 任务 2 的公共夹具：真实 wrapper 子进程 + 真实 java 游戏服夹具 + 真 Manager。
//
// 这一层刻意**不注入任何桩**：归属复核走 DefaultVerifyAdoptOwnership（读真实 /proc）、存活探测走
// 真内核、拨号走真 Unix socket、Stop 走真控制帧与真进程树。测试里唯一被替换的东西是
// 「pidDir 放在短路径下」（Unix socket 有 107 字节上限）与「测试二进制冒充 worker 二进制」（见
// startRealWrapper 的长注释）。这两处替换都不触及被测逻辑。
type realAdoptHarness struct {
	pidDir  string
	workDir string
	uuid    string
	wrapper *realWrapperProc
	m       *Manager
	s       *OrphanScanner
	// audits 收养/巡检路径落下的审计（经 onOrphanAudit）。
	audits    *[]scanAudit
	events    net.Conn
	probePort int
}

type stubProbeMode int

const (
	noStubProbe stubProbeMode = iota
	healthyStubProbe
	unreachableStubProbe
)

// 真实 wrapper 已在运行，Worker 尚未登记实例。探针模式决定 PID 记录与监听状态。
func newRealAdoptHarness(t *testing.T, mode stubProbeMode) *realAdoptHarness {
	t.Helper()
	classes := compileMCStub(t)

	// pidDir 必须短：Unix socket 路径上限 ≈107 字节。
	pidDir, err := os.MkdirTemp("", "adopt-p-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(pidDir) })
	workDir, err := os.MkdirTemp("", "adopt-d-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(workDir) })

	uuid := "adopt-" + filepath.Base(pidDir)
	command, ln := mcStubStartCommand(t, classes, uuid, mode == healthyStubProbe)
	h := &realAdoptHarness{pidDir: pidDir, workDir: workDir, uuid: uuid, audits: &[]scanAudit{}}

	// wrapper 的 StartCommand 是真实 java 夹具启动串：它会写日志、读 stdin 的 stop、可选监听端口。
	h.wrapper = startRealWrapper(t, daemon.WrapperConfig{
		InstanceUUID: uuid,
		StartCommand: command,
		StopCommand:  "stop",
		WorkDir:      workDir,
		AutoRestart:  false,
		PIDDir:       pidDir,
	})
	// 等 Java 真的被拉起（PID 记录里出现 JavaPID），否则收养的前置条件「两者均存活」不成立。
	rec := waitPIDRecord(t, pidDir, uuid)
	require.True(t, isPIDAliveLocal(rec.WrapperPID), "wrapper 应存活")
	require.True(t, isPIDAliveLocal(rec.JavaPID), "Java 应存活")

	// 拿到 JVM 实际绑定的端口后再登记，避免先申请、释放、再尝试绑定同一端口的竞态。
	h.events, h.probePort = awaitMCStub(t, ln)
	switch mode {
	case healthyStubProbe:
		require.Positive(t, h.probePort)
	case unreachableStubProbe:
		require.Zero(t, h.probePort)
		h.probePort = unavailableProbePort(t)
	}
	if h.probePort > 0 {
		rec.ProbePort = h.probePort
		require.NoError(t, daemon.NewPIDFile(daemon.PIDFileName(pidDir, uuid)).WriteRecord(*rec))
	}

	m := newDaemonTestManager(t, pidDir)
	m.onOrphanAudit = func(action, targetID, detail string, success bool, errMsg string) {
		*h.audits = append(*h.audits, scanAudit{action: action, targetID: targetID, detail: detail, success: success})
	}
	s := NewOrphanScanner(m, time.Minute, OrphanPolicyWarn)
	s.listProcesses = func() ([]ScannedProcess, error) { return nil, nil }
	s.listContainers = func(context.Context) ([]ManagedContainer, error) { return nil, nil }
	s.removeContainer = func(context.Context, string) error { return nil }
	h.m, h.s = m, s
	return h
}

// adopt 跑一轮孤儿扫描并断言收养成功，返回收养后的实例。
func (h *realAdoptHarness) adopt(t *testing.T) *Instance {
	t.Helper()
	findings := h.s.ScanOnce()
	require.Len(t, findings, 1, "PID 目录中应恰有一条未纳管活进程记录")
	require.True(t, findings[0].Adopted, "真实 wrapper 形态必须收养成功，审计：%+v", *h.audits)
	inst, ok := h.m.GetInstance(h.uuid)
	require.True(t, ok)
	require.Equal(t, StateRunning, inst.State)
	return inst
}

// countAudit 统计某 action 的审计条数。
func (h *realAdoptHarness) countAudit(action string) int {
	n := 0
	for _, a := range *h.audits {
		if a.action == action {
			n++
		}
	}
	return n
}

// startDecoy 起一个与实例无关的存活进程（自成进程组），用于断言「Stop 没有误杀无关进程」。
func startDecoy(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "120")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_, _ = cmd.Process.Wait()
	})
	return pid
}
