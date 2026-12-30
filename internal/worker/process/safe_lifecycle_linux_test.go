//go:build linux

package process

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 拉起真实守护进程和读标准输入的业务子进程，故障分支也仅清理本测试启动的进程。
func launchSafeTarget(t *testing.T, command string) (*Manager, *workerpb.SafeStopRequest, string) {
	t.Helper()
	t.Setenv(adoptWrapperHelperEnv, "1")
	t.Setenv(daemon.EnvCgroupIsolation, "0")
	dir := shortDaemonPIDDir(t)
	bin := adoptWorkerBin(t)
	m := newDaemonTestManager(t, dir)
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	const id = "safe-test"
	require.NoError(t, m.Create(id, "测试", command, "stop", dir, nil, false, ProcessTypeDaemon, "", "", 0, 1))
	m.SetServerPort(id, 25565)
	inst := m.instances[id]
	d := newDaemonStrategy(m, CommandSpec{UUID: id, WorkDir: dir, StartCommand: command, StopCommand: "stop", GracefulStopTimeoutSeconds: 1})
	d.wrapperCommand = func(string) *exec.Cmd { return exec.Command(bin, "daemon") }
	inst.strategy, inst.State = d, StateRunning
	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() {
		if daemon.IsPIDAlive(d.GetPID()) {
			_ = d.Kill()
		}
		_ = d.Close()
	})
	target := &workerpb.SafeLifecycleTarget{InstanceUuid: id, ServerPort: 25565}
	var before *workerpb.SafeLifecycleReceipt
	require.Eventually(t, func() bool {
		var err error
		before, err = m.InspectSafeLifecycle(context.Background(), target)
		return err == nil
	}, 8*time.Second, 30*time.Millisecond)
	require.Equal(t, "RUNNING", before.State)
	require.NotEmpty(t, before.ProcessId)
	return m, &workerpb.SafeStopRequest{Target: target, ExpectedProcessId: before.ProcessId,
		OperationId: uuid.NewString(), ValidUntilMs: time.Now().Add(9 * time.Second).UnixMilli()}, filepath.Join(dir, "stopped")
}

func TestSafeStopNeedsSameGenerationAndZeroPlayers(t *testing.T) {
	m, req, file := launchSafeTarget(t, `read cmd; echo "$cmd" > stopped; echo "$JM_GAME_RUN_ID" > seen; exit 0`)
	ctx := context.Background()
	empty := func(port int) bool { return port == 25565 }
	orig := req.ExpectedProcessId
	req.ExpectedProcessId = uuid.NewString()
	_, err := m.StopSafelyContext(ctx, req, empty)
	require.ErrorIs(t, err, ErrSafeStopBlocked)
	req.ExpectedProcessId = orig
	req.Target.ServerPort++
	_, err = m.StopSafelyContext(ctx, req, empty)
	require.ErrorIs(t, err, ErrSafeStopBlocked)
	req.Target.ServerPort--
	_, err = m.StopSafelyContext(ctx, req, func(int) bool { return false })
	require.ErrorIs(t, err, ErrSafeStopBlocked)
	req.ValidUntilMs = time.Now().UnixMilli() - 1
	_, err = m.StopSafelyContext(ctx, req, empty)
	require.ErrorIs(t, err, ErrSafeStopBlocked)
	require.NoFileExists(t, file)
	req.ValidUntilMs = time.Now().Add(9 * time.Second).UnixMilli()
	stop, err := m.StopSafelyContext(ctx, req, empty)
	require.NoError(t, err)
	require.Equal(t, "STOPPED", stop.State)
	require.Equal(t, orig, stop.ProcessId)
	require.Equal(t, req.OperationId, stop.StoppedOperationId)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "stop\n", string(data))
	seen, err := os.ReadFile(filepath.Join(filepath.Dir(file), "seen"))
	require.NoError(t, err)
	require.Equal(t, orig+"\n", string(seen))
	again, err := m.StopSafelyContext(ctx, req, empty)
	require.NoError(t, err)
	require.Equal(t, stop.StoppedOperationId, again.StoppedOperationId)
	req.OperationId = uuid.NewString()
	_, err = m.StopSafelyContext(ctx, req, empty)
	require.ErrorIs(t, err, ErrSafeStopBlocked)
}

func TestSafeStopNeverEscalatesOnTimeout(t *testing.T) {
	m, req, file := launchSafeTarget(t, `read cmd; echo "$cmd" > stopped; sleep 20`)
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	_, err := m.StopSafelyContext(ctx, req, func(int) bool { return true })
	require.Error(t, err)
	require.FileExists(t, file)
	_, err = m.InspectSafeLifecycle(context.Background(), req.Target)
	require.ErrorIs(t, err, ErrSafeStopBlocked, "在途停服不能签发未操作凭据")
	rec := waitPIDRecord(t, m.pidDir, req.Target.InstanceUuid)
	require.Never(t, func() bool { return !daemon.IsPIDAlive(rec.JavaPID) || !daemon.IsPIDAlive(rec.WrapperPID) },
		1700*time.Millisecond, 50*time.Millisecond, "超出普通停止的一秒预算后仍然在运行")
}
