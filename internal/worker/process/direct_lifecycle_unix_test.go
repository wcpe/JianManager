//go:build !windows

package process

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func directTestManager(t *testing.T, command string, seconds int) (*Manager, string, string) {
	t.Helper()
	m := NewManager(t.TempDir())
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	dir := t.TempDir()
	id := "direct-lifecycle"
	require.NoError(t, m.Create(id, id, command, "", dir, nil, false, ProcessTypeDirect, "", "", 0, seconds))
	t.Cleanup(func() {
		_ = m.Remove(id)
		m.waitInstanceIndexIdle(3 * time.Second)
	})
	require.NoError(t, m.Start(id))
	waitDirectFile(t, dir, "ready")
	return m, id, dir
}

func waitDirectFile(t *testing.T, dir, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}, 5*time.Second, 10*time.Millisecond, "等待 %s", name)
}

// 旧代进程响应信号后还要保存数据。确认退出之前不能拉起新代或回报 STOPPED。
func TestDirectRestartWaitsForShutdown(t *testing.T) {
	const cmd = `trap 'echo saving > draining; while [ ! -e release ]; do sleep 0.02; done; echo saved >> events; exit 0' INT TERM
echo started >> events
echo ready > ready
while read -r line; do :; done`
	m, id, dir := directTestManager(t, cmd, 5)
	old := m.GetInstancePID(id)
	require.Positive(t, old)
	release := func() { _ = os.WriteFile(filepath.Join(dir, "release"), nil, 0o600) }
	t.Cleanup(release)
	done := make(chan error, 1)
	go func() { done <- m.Restart(id) }()
	waitDirectFile(t, dir, "draining")
	select {
	case err := <-done:
		t.Fatalf("旧进程仍在关闭，重启提前返回: %v", err)
	default:
	}
	require.Equal(t, old, m.GetInstancePID(id))
	release()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(6 * time.Second):
		t.Fatal("旧进程退出后未能重启")
	}
	require.Eventually(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "events"))
		return strings.TrimSpace(string(b)) == "started\nsaved\nstarted"
	}, 3*time.Second, 10*time.Millisecond)
	require.NotEqual(t, old, m.GetInstancePID(id))
	require.Equal(t, StateRunning, mustGetState(t, m, id))
	require.NoError(t, m.Stop(id))
	require.Zero(t, m.GetInstancePID(id))
}

func TestDirectKillWaitsForInheritedPipes(t *testing.T) {
	// sleep 继承 stdout。若只杀 sh，Wait 要一直等到 sleep 自己退出。
	m, id, _ := directTestManager(t, "sleep 6 & echo ready > ready; wait", 1)
	inst, ok := m.GetInstance(id)
	require.True(t, ok)
	d := inst.strategy.(*directStrategy)
	require.NoError(t, m.Kill(id))
	require.Equal(t, StateStopped, d.State())
	require.Zero(t, d.GetPID())
	require.Equal(t, StateStopped, mustGetState(t, m, id))
}

func TestDirectStopEscalatesOnlyAfterGrace(t *testing.T) {
	m, id, _ := directTestManager(t, "trap '' INT TERM; echo ready > ready; exec sleep 8", 1)
	start := time.Now()
	require.NoError(t, m.Stop(id))
	require.GreaterOrEqual(t, time.Since(start), time.Second)
	require.Less(t, time.Since(start), 7*time.Second)
	require.Zero(t, m.GetInstancePID(id))
	require.Equal(t, StateStopped, mustGetState(t, m, id))
}
