package process

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestManagedDirectAbnormalHelper(t *testing.T) {
	if os.Getenv("JM_TEST_MANAGED_STOP") != "abnormal" {
		return
	}
	require.NoError(t, os.WriteFile("ready", nil, 0600))
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "end\n", line)
	os.Exit(7)
}

func TestManagedDirectAbnormalExitRemainsBlocked(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("此平台不提供受管进程树核验")
	}
	checkUnverifiedDirectStop(t, "TestManagedDirectAbnormalHelper", false)
}

func checkUnverifiedDirectStop(t *testing.T, helper string, outsideGroup bool) {
	t.Helper()
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "1")
	fakePreflightDocker(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	})
	dir := t.TempDir()
	command := strings.Replace(directJavaFixture(t, dir), "TestManagedStopHelper", helper, 1)
	m := NewManager(t.TempDir())
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	id := "unverified-stop"
	require.NoError(t, m.Create(id, id, command, "end", dir, map[string]string{"JM_TEST_MANAGED_STOP": "abnormal"},
		false, ProcessTypeDirect, "", "", 0, 5))
	require.NoError(t, m.Start(id))
	exists := func(file string) bool {
		_, err := os.Stat(filepath.Join(dir, file))
		return err == nil
	}
	release := func() { require.NoError(t, os.WriteFile(filepath.Join(dir, "release"), nil, 0600)) }
	t.Cleanup(func() {
		m.SetManagedStopping(false)
		release()
		if outsideGroup && exists("alive") {
			require.Eventually(t, func() bool { return exists("released") }, 10*time.Second, 25*time.Millisecond)
		}
		_ = m.Remove(id)
		m.waitInstanceIndexIdle(3 * time.Second)
	})
	require.Eventually(t, func() bool {
		return exists("ready") && (!outsideGroup || exists("alive"))
	}, 15*time.Second, 25*time.Millisecond)
	m.SetManagedStopping(true)
	snapshot := m.SnapshotStop(t.Context())
	require.Len(t, snapshot.Targets, 1)
	target := snapshot.Targets[0]
	if outsideGroup {
		raw, err := os.ReadFile(filepath.Join(dir, "ready"))
		require.NoError(t, err)
		pid, err := strconv.Atoi(string(raw))
		require.NoError(t, err)
		require.Contains(t, target.ChildPIDs, pid)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	target, err := m.StopManagedTarget(ctx, target)
	require.True(t, target.GracefulStopRequested)
	if outsideGroup {
		require.ErrorIs(t, err, context.DeadlineExceeded)
	} else {
		require.ErrorContains(t, err, "实例退出状态异常")
	}
	m.SetManagedStopping(false)
	require.False(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Allowed)
	state, _, err := m.InspectLifecycle(id)
	require.NoError(t, err)
	require.Equal(t, StateStopping, state)
	require.False(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Allowed)
	if outsideGroup {
		require.Error(t, m.Kill(id))
		require.Error(t, m.Stop(id))
		release()
		require.Eventually(t, func() bool { return exists("released") }, 10*time.Second, 20*time.Millisecond)
	}
	// 受管停止失败必须经人工处置，不能凭进程组为空自动放行。
	require.False(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Allowed)
	require.Eventually(t, func() bool { return m.Stop(id) == nil }, 10*time.Second, 50*time.Millisecond)
	require.True(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Allowed)
}

// 临时副本仅用于让普通面板停止走 Java 控制台的 end 分支。
func directJavaFixture(t *testing.T, dir string) string {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	in, err := os.Open(exe)
	require.NoError(t, err)
	defer in.Close()
	dest := filepath.Join(dir, "java.exe")
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	require.NoError(t, err)
	_, err = io.Copy(out, in)
	require.NoError(t, out.Close())
	require.NoError(t, err)
	withJavaProbe(t, func(string) (int, bool) { return 21, true })
	return "." + string(filepath.Separator) + "java.exe -test.run=TestManagedStopHelper$"
}

func TestDirectManagerRetainsGroupAcrossConfigRefresh(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("此平台不提供受管进程树核验")
	}
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "1")
	fakePreflightDocker(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	})
	for _, action := range []string{"stop", "crash"} {
		t.Run(action, func(t *testing.T) {
			dir := t.TempDir()
			command := directJavaFixture(t, dir)
			m := NewManager(t.TempDir())
			m.SetMemGuard(MemGuardConfig{Disabled: true})
			id := "direct-refresh"
			env := map[string]string{"JM_TEST_MANAGED_STOP": "late-parent"}
			require.NoError(t, m.Create(id, id, command, "end", dir, env, false, ProcessTypeDirect, "", "", 0, 10))
			require.NoError(t, m.Start(id))
			d := m.instances[id].strategy.(*directStrategy)
			exists := func(file string) bool {
				_, err := os.Stat(filepath.Join(dir, file))
				return err == nil
			}
			release := func() {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "release"), nil, 0600))
			}
			t.Cleanup(func() {
				release()
				if exists("saved") {
					require.Eventually(t, func() bool { return exists("released") }, 10*time.Second, 20*time.Millisecond)
				}
				_ = m.Remove(id)
				d.wg.Wait()
				m.waitInstanceIndexIdle(3 * time.Second)
			})
			require.Eventually(t, func() bool { return exists("ready") }, 15*time.Second, 25*time.Millisecond)
			var stopErr error
			if action == "stop" {
				m.SetLaunchConfig(id, command, "", "", env, false)
				stopErr = m.Stop(id)
			} else {
				// 未经面板停止就退出，实例记为崩溃。此时重推配置也不能抹掉原进程组。
				require.NoError(t, m.SendCommand(id, "end"))
				require.Eventually(t, func() bool {
					state, err := m.GetState(id)
					return err == nil && state == StateCrashed
				}, 10*time.Second, 20*time.Millisecond)
				m.SetLaunchConfig(id, command, "", "", env, false)
			}
			require.Eventually(t, func() bool { return exists("alive") && exists("saved") }, 10*time.Second, 20*time.Millisecond)
			require.NotEmpty(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Blockers)
			if action == "stop" {
				require.Error(t, stopErr)
				state, _, err := m.InspectLifecycle(id)
				require.NoError(t, err)
				require.Equal(t, StateStopping, state)
			}
			require.Same(t, d, m.instances[id].strategy)
			require.Error(t, m.Start(id))
			require.Error(t, m.Restart(id))
			require.Error(t, m.Kill(id))
			require.Error(t, m.Remove(id))
			require.Error(t, d.Close())
			require.Same(t, d, m.instances[id].strategy)
			require.NotEmpty(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Blockers)
			release()
			require.Eventually(t, func() bool {
				if !exists("released") {
					return false
				}
				snapshot := m.SnapshotStop(t.Context())
				return len(snapshot.Targets) == 1 && snapshot.Targets[0].ExitVerified && EvaluateStopPreflight(snapshot).Allowed
			}, 10*time.Second, 50*time.Millisecond)
			if action == "stop" {
				state, _, err := m.InspectLifecycle(id)
				require.NoError(t, err)
				require.Equal(t, StateStopped, state)
				require.Empty(t, m.instances[id].stopFailure)
			} else {
				require.NoError(t, m.Stop(id))
			}
			require.Nil(t, m.instances[id].strategy)
			require.Empty(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Blockers)
		})
	}
}
