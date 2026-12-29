//go:build linux

package process

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

func TestDaemonAdmissionFailureRestoresState(t *testing.T) {
	t.Setenv(daemon.EnvCgroupIsolation, "0")
	m := NewManager(t.TempDir())
	m.SetMemGuard(MemGuardConfig{Disabled: true})
	dir := t.TempDir()
	require.NoError(t, m.Create("one", "one", "test-launcher", "", dir, nil, false, ProcessTypeDaemon, "", "", 0, 0))
	m.SetResourceLimits("one", 0, 128)
	for _, from := range []InstanceState{StateStopped, StateCrashed} {
		m.instances["one"].State = from
		err := m.Start("one")
		require.ErrorIs(t, err, errDaemonAdmission)
		require.Contains(t, err.Error(), "cgroup")
		st, e := m.GetState("one")
		require.NoError(t, e)
		require.Equal(t, from, st)
		require.NoFileExists(t, filepath.Join(m.pidDir, "one.pid"))
	}
}

func TestDaemonAdmissionRecheckRejectsChangedBudget(t *testing.T) {
	m := NewManager("")
	newBudgetedDaemon(t, m, "a")
	m.SetMemReader(func() (int64, int64, error) { return 6000, 8192, nil })
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) {
		return daemon.MemoryBudget{Isolated: true, Ceilings: []daemon.MemoryCeiling{{Group: "user.slice", File: "memory.max", LimitMB: 8192, AvailableMB: 1024}}}, nil
	}
	spec := CommandSpec{UUID: "a", StartCommand: "test-launcher -Xmx1G", MemLimitMB: 1024}
	_, err := m.recheckDaemonMemory(spec)
	require.ErrorIs(t, err, errDaemonAdmission)
	require.ErrorContains(t, err, "user.slice")
	spec.MemLimitMB = 512
	_, err = m.recheckDaemonMemory(spec)
	require.ErrorContains(t, err, "规格")
}

func TestAdmissionHostReadFailureStillChecksFiniteLimit(t *testing.T) {
	p := memoryPlan{kind: ProcessTypeDaemon, need: 2048, host: func() (int64, int64, error) { return 0, 0, errors.New("unavailable") },
		groups: func(bool, []string) (daemon.MemoryBudget, error) {
			return daemon.MemoryBudget{Isolated: true, Ceilings: []daemon.MemoryCeiling{{Group: "user.slice", File: "memory.max", LimitMB: 2048, AvailableMB: 2048}}}, nil
		}}
	require.ErrorContains(t, p.check(), "user.slice")
	require.True(t, p.bounded)
	p.cfg.Disabled = true
	p.host = func() (int64, int64, error) { t.Fatal("disabled guard read host"); return 0, 0, os.ErrInvalid }
	require.NoError(t, p.check())
}
