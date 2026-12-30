package process

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestManagedStopSnapshotRequiresConnectedDaemon(t *testing.T) {
	m, d, pf, alive := newLifecycleDaemon(t)
	alive[101], alive[102] = true, true
	inst := m.instances["test"]
	inst.strategy = d.daemonStrategy
	read := func() StopPreflightEvidence { return m.SnapshotStop(t.Context()) }
	require.False(t, EvaluateStopPreflight(read()).Allowed)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	d.conn = a
	e := read()
	r := EvaluateStopPreflight(e)
	require.True(t, r.Allowed)
	require.False(t, r.RequiresConfirmation)
	require.True(t, e.Targets[0].DaemonPreserved)
	require.Equal(t, []int{102}, e.Targets[0].ChildPIDs)
	require.Equal(t, "first", e.Targets[0].Generation)
	alive[102] = false
	require.False(t, EvaluateStopPreflight(read()).Allowed)
	alive[102] = true
	rec, err := pf.ReadRecord()
	require.NoError(t, err)
	rec.Generation = "second"
	require.NoError(t, pf.WriteRecord(*rec))
	require.False(t, EvaluateStopPreflight(read()).Allowed)
	delete(m.instances, "test")
	require.True(t, read().TakeoverPending)
	require.NoError(t, pf.Remove())
	require.True(t, EvaluateStopPreflight(read()).Allowed)
}

func TestManagedStopSnapshotBlocksUnstableAndBackup(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	require.NoError(t, createDirect(m, "one", "one", "echo hi", dir))
	inst := m.instances["one"]
	read := func() StopPreflightEvidence { return m.SnapshotStop(t.Context()) }
	require.True(t, EvaluateStopPreflight(read()).Allowed)
	inst.operationMu.Lock()
	require.Equal(t, StopTaskOperation, read().Tasks[0].Kind)
	inst.operationMu.Unlock()
	for state, kind := range map[InstanceState]StopTaskKind{StateStarting: StopTaskStartup, StateStopping: StopTaskShutdown} {
		inst.State = state
		e := read()
		require.Equal(t, kind, e.Tasks[0].Kind)
		require.False(t, EvaluateStopPreflight(e).Allowed)
	}
	inst.State = StateStopped
	m.inspectBackupDir = func(context.Context, string) error { return nil }
	_, release, err := m.BeginWorldBackup(t.Context(), "one")
	require.NoError(t, err)
	require.Equal(t, StopTaskBackup, read().Tasks[0].Kind)
	release()
	m.SetForeignRuntimes(map[string]ForeignRuntime{"one": {PID: 1}})
	require.False(t, read().LoadKnown)
	m.SetForeignRuntimes(nil)
	inst.AdoptedPID = 1
	require.False(t, EvaluateStopPreflight(read()).Allowed)
	inst.AdoptedPID = 0
	inst.State = StateRunning
	require.False(t, EvaluateStopPreflight(read()).Allowed)
	inst.State = StateStopped
	require.NoError(t, os.WriteFile(filepath.Join(dir, "unclaimed.pid"), nil, 0600))
	require.True(t, read().TakeoverPending)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, m.SnapshotStop(ctx).LoadFresh)
}

func TestManagedStopGatePreservesAutoRestart(t *testing.T) {
	dir := t.TempDir()
	m := newDaemonTestManager(t, dir)
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	require.NoError(t, createDirect(m, "one", "one", "echo hi", dir))
	inst := m.instances["one"]
	fake := &fakeStrategy{state: StateCrashed}
	inst.State, inst.strategy = StateCrashed, fake
	m.SetManagedStopping(true)
	defer m.SetManagedStopping(false)
	require.ErrorIs(t, createDirect(m, "two", "two", "echo hi", dir), errManagedStopping)
	require.ErrorIs(t, m.SendCommand("one", "stop"), errManagedStopping)
	require.ErrorIs(t, m.Remove("one"), errManagedStopping)
	require.ErrorIs(t, m.Restart("one"), errManagedStopping)
	require.ErrorIs(t, m.Start("one"), errManagedStopping)
	restart := make(chan error, 1)
	go func() { restart <- m.restartAfterCrash("one", fake) }()
	select {
	case <-restart:
		t.Fatal("准备期间不应自动拉起")
	case <-time.After(30 * time.Millisecond):
	}
	m.SetManagedStopping(false)
	select {
	case err := <-restart:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("恢复后未重新拉起")
	}
	require.Equal(t, 1, fake.startCount)
	target := StopTargetEvidence{ID: "one", ProcessType: ProcessTypeDirect, Active: true}
	_, err := m.StopManagedTarget(t.Context(), target)
	require.Error(t, err)
	m.SetManagedStopping(true)
	_, err = m.StopManagedTarget(t.Context(), target)
	require.ErrorIs(t, err, errManagedTargetChanged)
	require.Equal(t, StateRunning, inst.State)
	require.Zero(t, fake.killCount)
	require.Zero(t, fake.stopCount)
}
