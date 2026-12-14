package process

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWorldBackupExcludesLifecycleWithoutHoldingLocks(t *testing.T) {
	m := NewManager(t.TempDir())
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	for _, id := range []string{"target", "other"} {
		require.NoError(t, m.Create(id, id, "test", "", t.TempDir(), nil, false, ProcessTypeDirect, "", "", 0, 0))
		m.instances[id].strategy = &launchConfigStrategy{state: StateStopped}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dir, release, err := m.BeginWorldBackup(ctx, "target")
	require.NoError(t, err)
	defer release()
	require.Equal(t, m.instances["target"].WorkDir, dir)
	require.NoError(t, m.instances["target"].operationMu.LockContext(ctx))
	m.instances["target"].operationMu.Unlock()
	_, _, err = m.BeginWorldBackup(ctx, "target")
	require.ErrorIs(t, err, ErrWorldBackupInProgress)
	_, err = m.PreflightStart("target")
	require.ErrorIs(t, err, ErrWorldBackupInProgress)
	require.ErrorIs(t, m.StartContext(ctx, "target"), ErrWorldBackupInProgress)
	require.ErrorIs(t, m.RestartContext(ctx, "target"), ErrWorldBackupInProgress)
	_, err = m.AdoptForeignRuntime("target")
	require.Error(t, err)
	_, err = m.AdoptInPlaceRuntime("target")
	require.Error(t, err)
	require.Error(t, m.RestartIfRunning("target"))
	require.ErrorIs(t, m.Remove("target"), ErrWorldBackupInProgress)
	require.NoError(t, m.Start("other"))
	require.NoError(t, m.CheckWorldBackupStopped(ctx, "target"))
	release()
	_, nextRelease, err := m.BeginWorldBackup(ctx, "target")
	require.NoError(t, err)
	release()
	require.ErrorIs(t, m.Start("target"), ErrWorldBackupInProgress)
	nextRelease()
	require.NoError(t, m.Start("target"))
	_, _, err = m.BeginWorldBackup(ctx, "target")
	require.ErrorIs(t, err, ErrWorldBackupNotStopped)
}

func TestWorldBackupRejectsUncertainStateAndLiveProcesses(t *testing.T) {
	ctx := context.Background()
	m := NewManager(t.TempDir())
	const id = "server"
	require.NoError(t, m.Create(id, id, "test", "", t.TempDir(), nil, false, ProcessTypeDaemon, "", "", 0, 0))
	inst := m.instances[id]
	assertBlocked := func() {
		t.Helper()
		_, _, err := m.BeginWorldBackup(ctx, id)
		require.ErrorIs(t, err, ErrWorldBackupNotStopped)
	}
	for _, state := range []InstanceState{"", StateRunning, StateStarting, StateStopping, StateCrashed} {
		inst.State = state
		assertBlocked()
	}
	inst.State = StateStopped
	inst.strategy = &launchConfigStrategy{state: StateStopping}
	assertBlocked()
	inst.strategy = nil
	inst.AdoptedPID = os.Getpid()
	assertBlocked()
	inst.AdoptedPID = 0
	m.SetForeignRuntimes(map[string]ForeignRuntime{id: {PID: os.Getpid()}})
	assertBlocked()
	m.SetForeignRuntimes(nil)
	pidFile := filepath.Join(m.pidDir, id+".pid")
	for _, contents := range []string{"invalid", strconv.Itoa(os.Getpid())} {
		require.NoError(t, os.WriteFile(pidFile, []byte(contents), 0600))
		assertBlocked()
	}
	require.NoError(t, os.Remove(pidFile))
	_, release, err := m.BeginWorldBackup(ctx, id)
	require.NoError(t, err)
	defer release()
	m.SetForeignRuntimes(map[string]ForeignRuntime{id: {PID: os.Getpid()}})
	require.ErrorIs(t, m.CheckWorldBackupStopped(ctx, id), ErrWorldBackupNotStopped)
}
