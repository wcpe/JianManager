package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/process"
)

func TestWorkerManagementRequiresVerifiedDaemonTakeover(t *testing.T) {
	f := newStopFixture(t)
	dir := t.TempDir()
	f.manager = process.NewManager(dir)
	status := func() map[string]any {
		return f.call(t, "status", nil).(map[string]any)
	}
	require.Equal(t, true, status()["ready"])
	f.takeoverFailed = true
	require.Equal(t, false, status()["ready"], "启动恢复失败，即使隧道在线也不能宣告就绪")
	f.takeoverFailed = false

	// 后台重试结束后仍有未接管记录，不能将空实例表解释为恢复成功。
	file := filepath.Join(dir, "unresolved.pid")
	require.NoError(t, os.WriteFile(file, []byte("bad record"), 0600))
	s := status()
	require.Equal(t, true, s["tunnelOnline"])
	require.Equal(t, false, s["ready"])
	require.NotEmpty(t, f.inspect(t).Blocked)
	require.NoError(t, os.Remove(file))
	require.Equal(t, true, status()["ready"])
}

func TestWorkerManagementDistinguishesReconnectingFromReady(t *testing.T) {
	f := newStopFixture(t)
	f.tunnelOnline = nil
	state := f.call(t, "status", nil).(map[string]any)
	require.Equal(t, false, state["ready"])
	require.Equal(t, true, state["reconnecting"])
	require.Equal(t, true, state["identitySaved"])
	require.Equal(t, false, state["tunnelOnline"])
	p := f.inspect(t)
	require.Empty(t, p.Blocked)
	require.Equal(t, []process.DaemonIdentity{}, p.Daemons)
	require.Equal(t, p.Daemons, state["takeover"].(process.DaemonTakeoverReport).Daemons)
}
