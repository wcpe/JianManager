package process

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

func legacyPeerFixture(t *testing.T) (*Manager, *daemonStrategy, *daemon.PIDFile, map[int]bool) {
	t.Helper()
	m, wrapper, file, alive := newLifecycleDaemon(t)
	alive[101], alive[102] = true, true
	d := wrapper.daemonStrategy
	local, peer := net.Pipe()
	t.Cleanup(func() { _ = local.Close(); _ = peer.Close() })
	d.conn, d.recovered = local, true
	inst := m.instances["test"]
	inst.strategy, inst.StartCommand, inst.MemLimitMB = d, "./launch.sh", 1
	inst.EnvVars = nil
	m.SetMemGuard(MemGuardConfig{ReserveMB: 512})
	m.SetMemReader(func() (int64, int64, error) { return 2560, 8192, nil })
	newBudgetedDaemon(t, m, "new")
	m.readMemoryBudget = func(_ bool, ids []string) (daemon.MemoryBudget, error) {
		require.Contains(t, ids, "test")
		return daemon.MemoryBudget{Isolated: true, ChargedMB: map[string]int64{"test": 256}}, nil
	}
	return m, d, file, alive
}

func TestLegacyPeerPlanDefersProofOutsideManagerLock(t *testing.T) {
	m, _, _, _ := legacyPeerFixture(t)
	m.mu.RLock()
	p, err := m.memoryPlanLocked(m.instances["new"], false)
	m.mu.RUnlock()
	require.NoError(t, err, "在锁内仅记下待核实的旧守护进程")
	require.Contains(t, p.peers, "test")
}

func TestLegacyPeerBudgetReservesOnlyUnusedLimit(t *testing.T) {
	m, _, file, _ := legacyPeerFixture(t)
	before, err := file.ReadRecord()
	require.NoError(t, err)
	for _, final := range []bool{false, true} {
		for _, pending := range []bool{false, true} {
			m.instances["test"].launchSpecPending = pending
			p, err := m.memoryPlanLocked(m.instances["new"], final)
			require.NoError(t, err)
			p.legacyLimit = func(r daemon.PIDRecord) int64 {
				require.True(t, m.mu.TryLock(), "锁外读取旧进程证据")
				m.mu.Unlock()
				require.Equal(t, *before, r)
				return 1024
			}
			// 本次 1280 + 余量 512 + (旧硬限 1024 - 实际 256) = 2560 MiB。
			require.NoError(t, p.check())
			p.host = func() (int64, int64, error) { return 2559, 8192, nil }
			require.ErrorContains(t, p.check(), "768 MiB")
			p.host = m.readMem
			p.groups = func(bool, []string) (daemon.MemoryBudget, error) {
				return daemon.MemoryBudget{Isolated: true, ChargedMB: map[string]int64{"test": 256}, Pressure: daemon.MemoryPressure{FullAvg10: 10}}, nil
			}
			require.ErrorContains(t, p.check(), "PSI")
			p.groups = func(bool, []string) (daemon.MemoryBudget, error) {
				return daemon.MemoryBudget{Isolated: true, ChargedMB: map[string]int64{"test": 256}, Ceilings: []daemon.MemoryCeiling{{Group: "parent", LimitMB: 8192, AvailableMB: 2559}}}, nil
			}
			require.ErrorContains(t, p.check(), "parent")
		}
	}
	after, err := file.ReadRecord()
	require.NoError(t, err)
	require.Equal(t, *before, *after)
	require.Zero(t, m.instances["test"].activeMemoryMB)
	require.Equal(t, StateRunning, m.instances["test"].State)
}

func TestLegacyPeerBudgetRequiresSameLiveGeneration(t *testing.T) {
	m, d, file, alive := legacyPeerFixture(t)
	p, err := m.memoryPlanLocked(m.instances["new"], false)
	require.NoError(t, err)
	p.legacyLimit = func(daemon.PIDRecord) int64 { return 1024 }
	require.NoError(t, p.check())
	alive[102] = false
	require.ErrorContains(t, p.check(), "在服实例")
	alive[102] = true
	d.recovered = false
	require.ErrorContains(t, p.check(), "在服实例")
	d.recovered = true
	p.legacyLimit = func(daemon.PIDRecord) int64 { return 0 }
	require.ErrorContains(t, p.check(), "在服实例")
	p.legacyLimit = func(r daemon.PIDRecord) int64 {
		r.Generation = "second"
		require.NoError(t, file.WriteRecord(r))
		return 1024
	}
	require.ErrorContains(t, p.check(), "在服实例")
	p.legacyLimit = func(daemon.PIDRecord) int64 { return 1024 }
	require.ErrorContains(t, p.check(), "在服实例")
}

func TestLegacyPeerNeverOverridesConfiguredLimits(t *testing.T) {
	m, _, _, _ := legacyPeerFixture(t)
	peer := m.instances["test"]
	for _, param := range []string{"illegal", "-1"} {
		peer.EnvVars = map[string]string{"JM_DAEMON_MEMORY_MB": param}
		_, err := m.memoryPlanLocked(m.instances["new"], false)
		require.ErrorContains(t, err, "在服实例")
	}
	peer.EnvVars = nil
	peer.StartCommand = "java -Xmx1G -jar server.jar"
	p, err := m.memoryPlanLocked(m.instances["new"], false)
	require.NoError(t, err)
	require.Nil(t, p.peers["test"].legacy)
	require.EqualValues(t, 1433, p.peers["test"].running)
	peer.StartCommand = "./launch.sh"
	peer.EnvVars = map[string]string{"JM_DAEMON_MEMORY_MB": "1024"}
	p, err = m.memoryPlanLocked(m.instances["new"], false)
	require.NoError(t, err)
	require.Nil(t, p.peers["test"].legacy)
	require.EqualValues(t, 1280, p.peers["test"].running)
	peer.activeMemoryMB = 2048
	p, err = m.memoryPlanLocked(m.instances["new"], false)
	require.NoError(t, err)
	require.Nil(t, p.peers["test"].legacy)
	require.EqualValues(t, 2048, p.peers["test"].running)
}
