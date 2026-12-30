//go:build linux

package process

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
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
	m.instances["one"].EnvVars = map[string]string{"JM_DAEMON_MEMORY_MB": "128"}
	for _, from := range []InstanceState{StateStopped, StateCrashed} {
		m.instances["one"].State = from
		err := m.Start("one")
		require.ErrorIs(t, err, errDaemonAdmission)
		require.Contains(t, err.Error(), "cgroup")
		st, e := m.GetState("one")
		require.NoError(t, e)
		require.Equal(t, from, st)
		require.NoFileExists(t, filepath.Join(m.pidDir, "one.pid"))
		if from == StateStopped {
			require.True(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Allowed, "准入拒绝后不存在待接管进程")
		}
	}
}

func TestDaemonAdmissionRecheckRejectsChangedBudget(t *testing.T) {
	m := NewManager("")
	newBudgetedDaemon(t, m, "a")
	m.SetMemReader(func() (int64, int64, error) { return 6000, 8192, nil })
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) {
		return daemon.MemoryBudget{Isolated: true, Ceilings: []daemon.MemoryCeiling{{Group: "user.slice", File: "memory.max", LimitMB: 8192, AvailableMB: 1024}}}, nil
	}
	spec := CommandSpec{UUID: "a", StartCommand: "test-launcher -Xmx1G", EnvVars: map[string]string{"JM_DAEMON_MEMORY_MB": "1024"}}
	err := m.recheckDaemonMemory(spec, &daemon.WrapperConfig{})
	require.ErrorIs(t, err, errDaemonAdmission)
	require.ErrorContains(t, err, "user.slice")
	spec.EnvVars["JM_DAEMON_MEMORY_MB"] = "512"
	err = m.recheckDaemonMemory(spec, &daemon.WrapperConfig{})
	require.ErrorContains(t, err, "规格")
}

func TestManagedStopAfterDaemonMemoryRecheckRejected(t *testing.T) {
	m := newDaemonTestManager(t, t.TempDir())
	require.NoError(t, m.Create("one", "one", "test-launcher -Xmx128M", "", t.TempDir(), nil, false, ProcessTypeDaemon, "", "", 0, 0))
	m.SetMemReader(func() (int64, int64, error) { return 4096, 8192, nil })
	m.probeLaunch = func(context.Context, string, float64, int64) error { return nil }
	reads := 0
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) {
		reads++
		if reads == 2 {
			return daemon.MemoryBudget{}, errors.New("二次核验失败")
		}
		return daemon.MemoryBudget{Isolated: true}, nil
	}
	err := m.Start("one")
	require.ErrorIs(t, err, errDaemonAdmission)
	require.ErrorContains(t, err, "二次核验失败")
	require.Equal(t, StateStopped, mustGetState(t, m, "one"))
	require.True(t, EvaluateStopPreflight(m.SnapshotStop(t.Context())).Allowed, "未创建 wrapper 的拒绝不能阻断停机")
}

func TestAdmissionHostReadFailureStillChecksFiniteLimit(t *testing.T) {
	p := memoryPlan{kind: ProcessTypeDaemon, need: 2048, limit: 1638, host: func() (int64, int64, error) { return 0, 0, errors.New("unavailable") },
		groups: func(bool, []string) (daemon.MemoryBudget, error) {
			return daemon.MemoryBudget{Isolated: true, Ceilings: []daemon.MemoryCeiling{{Group: "user.slice", File: "memory.max", LimitMB: 2048, AvailableMB: 2048}}}, nil
		}}
	require.ErrorContains(t, p.check(), "user.slice")
	require.True(t, p.isolated)
	p.cfg.Disabled = true
	p.host = func() (int64, int64, error) { t.Fatal("disabled guard read host"); return 0, 0, os.ErrInvalid }
	require.NoError(t, p.check())
}

func TestLinuxDaemonUnsupportedGuardCannotLaunch(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		limit         int64
	}{
		{"explicit", "test-launcher", 256},
		{"heapOnly", "test-launcher -Xmx128M", 0},
		{"hiddenHeap", "./start.sh", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewManager("")
			m.SetMemReader(func() (int64, int64, error) { return 4096, 8192, nil })
			m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) { return daemon.MemoryBudget{}, nil }
			require.NoError(t, m.Create("new", "new", tc.command, "", t.TempDir(), nil, false, ProcessTypeDaemon, "", "", 0, 0))
			m.instances["new"].EnvVars = map[string]string{"JM_DAEMON_MEMORY_MB": strconv.FormatInt(tc.limit, 10)}
			f := &fakeStrategy{state: StateStopped}
			m.instances["new"].strategy = f
			checks, e := m.PreflightStart("new")
			require.NoError(t, e)
			var rejected bool
			for _, item := range checks {
				if item.Name == "memory" && !item.OK {
					rejected = true
				}
			}
			if !rejected {
				t.Error("无法保证独立限额的预检必须拒绝")
			}
			require.ErrorContains(t, m.ManualStartContext(t.Context(), "new"), "cgroup")
			require.Zero(t, f.startCount)
			require.Zero(t, m.instances["new"].pendingMemoryMB)
			require.Equal(t, StateStopped, m.instances["new"].State)
		})
	}
}

func TestLinuxDaemonGuardRejectsBeforeAnyStop(t *testing.T) {
	for _, op := range []string{"manual", "selfHeal", "foreign"} {
		t.Run(op, func(t *testing.T) {
			m := NewManager("")
			m.SetMemReader(func() (int64, int64, error) { return 6000, 8192, nil })
			f := newBudgetedDaemon(t, m, "live")
			m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) { return daemon.MemoryBudget{}, nil }
			inst := m.instances["live"]
			inst.State = StateRunning
			f.state = StateRunning
			var err error
			switch op {
			case "selfHeal":
				err = m.RestartIfRunning("live")
			case "foreign":
				inst.State = StateStopped
				m.SetForeignRuntimes(map[string]ForeignRuntime{"live": {PID: 12345}})
				m.recoverPIDAlive = func(int) bool { return true }
				m.recoverVerifyOwner = func(int, string, string, bool) bool { return false }
				_, err = m.AdoptForeignRuntime("live")
			default:
				err = m.Restart("live")
			}
			require.ErrorContains(t, err, "cgroup")
			require.Zero(t, f.stopCount)
			require.Zero(t, f.killCount)
			require.Equal(t, StateRunning, f.State())
			require.Zero(t, inst.pendingMemoryMB)
		})
	}
}

func TestLinuxDaemonRejectsUnknownHostMemory(t *testing.T) {
	m := NewManager("")
	f := newBudgetedDaemon(t, m, "a")
	m.SetMemReader(func() (int64, int64, error) { return 0, 0, errors.New("no memory read") })
	require.ErrorContains(t, m.Start("a"), "内存")
	require.Zero(t, f.startCount)
}

func TestLinuxDaemonProbeDenialPreservesGeneration(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		m := NewManager("")
		m.SetMemGuard(MemGuardConfig{Disabled: disabled})
		f := newBudgetedDaemon(t, m, "live")
		m.SetMemReader(func() (int64, int64, error) { return 6000, 8192, nil })
		inst := m.instances["live"]
		inst.State = StateRunning
		inst.activeMemoryMB = 1280
		f.state = StateRunning
		var checks int
		m.probeLaunch = func(ctx context.Context, id string, cpu float64, limit int64) error {
			checks++
			require.Equal(t, "live", id)
			require.EqualValues(t, 1280, limit)
			require.Equal(t, StateRunning, mustGetState(t, m, id))
			return os.ErrPermission
		}
		pre, err := m.PreflightStartContext(t.Context(), "live")
		require.NoError(t, err)
		require.Len(t, pre, 1)
		require.False(t, pre[0].OK)
		require.Contains(t, pre[0].Message, "cgroup")
		require.ErrorIs(t, m.Restart("live"), os.ErrPermission)
		require.ErrorIs(t, m.RestartIfRunning("live"), os.ErrPermission)
		require.Equal(t, 3, checks)
		require.Equal(t, StateRunning, inst.State)
		require.EqualValues(t, 1280, inst.activeMemoryMB)
		require.Zero(t, inst.pendingMemoryMB)
		require.Zero(t, f.stopCount)
		require.Zero(t, f.killCount)
		require.Zero(t, f.startCount)
	}
}

func TestLinuxDaemonGuardRequiresDeclaredBudget(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 6000, 8192, nil })
	f := newBudgetedDaemon(t, m, "a")
	inst := m.instances["a"]
	inst.StartCommand = "./start.sh"
	inst.EnvVars = nil
	require.ErrorContains(t, m.Start("a"), "-Xmx")
	require.Zero(t, f.startCount)
	inst.StartCommand = "java -Xmx1G -jar server.jar"
	p, err := m.memoryPlanLocked(inst, false)
	require.NoError(t, err)
	require.NoError(t, p.check())
	hard, err := p.hardLimitMB()
	require.NoError(t, err)
	require.EqualValues(t, 1433, hard, "即使祖先未设置上限也必须有独立硬限")
}

func TestLinuxDaemonCancelledProbeCannotStop(t *testing.T) {
	m := NewManager("")
	f := newBudgetedDaemon(t, m, "a")
	m.SetMemReader(func() (int64, int64, error) { return 6000, 8192, nil })
	inst := m.instances["a"]
	inst.State = StateRunning
	f.state = StateRunning
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.probeLaunch = func(ctx context.Context, _ string, _ float64, _ int64) error { cancel(); return ctx.Err() }
	require.ErrorIs(t, m.RestartContext(ctx, "a"), context.Canceled)
	require.Zero(t, f.stopCount)
	require.Zero(t, inst.pendingMemoryMB)
	require.Equal(t, StateRunning, inst.State)
}

func TestLinuxDaemonForeignProbeRunsBeforeSignal(t *testing.T) {
	m := NewManager("")
	newBudgetedDaemon(t, m, "external")
	m.SetMemReader(func() (int64, int64, error) { return 6000, 8192, nil })
	m.SetForeignRuntimes(map[string]ForeignRuntime{"external": {PID: 222}})
	m.recoverPIDAlive = func(int) bool { return true }
	m.recoverVerifyOwner = func(int, string, string, bool) bool { return true }
	m.recoverTermTree = func(int) error { t.Fatal("限额校验前不能给外部进程发信号"); return nil }
	m.probeLaunch = func(context.Context, string, float64, int64) error { return os.ErrPermission }
	pid, err := m.AdoptForeignRuntime("external")
	require.ErrorIs(t, err, os.ErrPermission)
	require.Zero(t, pid)
	require.Equal(t, 222, m.foreignRuntime("external").PID)
}

func TestDaemonDeclaredHeapExceedsExplicitBudget(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 7000, 8192, nil })
	f := newBudgetedDaemon(t, m, "live")
	inst := m.instances["live"]
	inst.State = StateRunning
	inst.activeMemoryMB = 1280
	f.state = StateRunning
	inst.EnvVars = map[string]string{"JM_DAEMON_MEMORY_MB": "256"}
	require.ErrorContains(t, m.Restart("live"), "-Xmx")
	require.Zero(t, f.stopCount)
	require.Equal(t, StateRunning, inst.State)
	require.Zero(t, inst.pendingMemoryMB)
	require.EqualValues(t, 1280, inst.activeMemoryMB)
}

func TestDaemonUnknownPeerGrowthRejectsWithoutStopping(t *testing.T) {
	for _, pending := range []bool{false, true} {
		m := NewManager("")
		m.SetMemReader(func() (int64, int64, error) { return 7000, 8192, nil })
		running := newBudgetedDaemon(t, m, "old")
		candidate := newBudgetedDaemon(t, m, "new")
		peer := m.instances["old"]
		peer.State, running.state = StateRunning, StateRunning
		peer.activeMemoryMB, peer.EnvVars = 0, nil
		peer.launchSpecPending = pending
		peer.StartCommand = "start.sh"
		require.ErrorContains(t, m.Start("new"), "在服实例")
		require.Zero(t, running.stopCount)
		require.Zero(t, candidate.startCount)
		require.Zero(t, m.instances["new"].pendingMemoryMB)
		peer.activeMemoryMB = 1280
		require.NoError(t, m.Start("new"), "有本代预算的已接管实例不依赖重登规格")
	}
}

func TestDaemonPressureRefusesNewWorkWithoutAffectingLive(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 7000, 8192, nil })
	live := newBudgetedDaemon(t, m, "live")
	fresh := newBudgetedDaemon(t, m, "new")
	require.NoError(t, m.Start("live"))
	pressure := daemon.MemoryPressure{Group: "user-test.slice", FullAvg10: 10.0}
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) {
		return daemon.MemoryBudget{Isolated: true, Pressure: pressure}, nil
	}
	m.probeLaunch = func(context.Context, string, float64, int64) error {
		t.Fatal("内存严重停顿时不应再创建探测进程")
		return nil
	}
	checks, err := m.PreflightStart("new")
	require.NoError(t, err)
	require.Len(t, checks, 1)
	require.False(t, checks[0].OK)
	require.Contains(t, checks[0].Message, "PSI")
	require.ErrorContains(t, m.Start("new"), "user-test.slice")
	require.ErrorContains(t, m.Restart("live"), "10.00%")
	require.ErrorContains(t, m.RestartIfRunning("live"), "PSI")
	err = m.recheckDaemonMemory(CommandSpec{UUID: "new", StartCommand: m.instances["new"].StartCommand, EnvVars: map[string]string{"JM_DAEMON_MEMORY_MB": "1024"}}, &daemon.WrapperConfig{})
	require.ErrorContains(t, err, "PSI")
	require.Zero(t, live.stopCount)
	require.Zero(t, live.killCount)
	require.Zero(t, fresh.startCount)
	require.Zero(t, m.instances["new"].pendingMemoryMB)
	require.Equal(t, StateRunning, m.instances["live"].State)
	pressure.FullAvg10 = 9.99
	m.probeLaunch = func(context.Context, string, float64, int64) error { return nil }
	require.NoError(t, m.Start("new"))
	require.Equal(t, 1, fresh.startCount)
}

func TestDaemonBudgetCannotInheritContainerLimits(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 8000, 8192, nil })
	newBudgetedDaemon(t, m, "a")
	inst := m.instances["a"]
	inst.EnvVars = nil
	inst.CPULimit, inst.MemLimitMB = .1, 32
	spec := CommandSpec{UUID: "a", ProcessType: ProcessTypeDaemon, StartCommand: inst.StartCommand, CPULimit: .1, MemLimitMB: 32}
	cfg := newDaemonStrategy(m, spec).wrapperConfig()
	require.NoError(t, m.recheckDaemonMemory(spec, &cfg))
	require.Zero(t, cfg.CPULimit)
	require.Zero(t, cfg.MemLimitMB)
	require.EqualValues(t, 1433, cfg.HardMemoryMB)
	// 更新后的专属声明必须同时用于预留和实际创建，不能读取被收紧的容器字段。
	inst.EnvVars = map[string]string{"JM_DAEMON_MEMORY_MB": "1536", "JM_DAEMON_CPU_LIMIT": "1.5"}
	require.ErrorContains(t, m.recheckDaemonMemory(spec, &cfg), "规格")
	spec.EnvVars = inst.EnvVars
	require.NoError(t, m.recheckDaemonMemory(spec, &cfg))
	require.Equal(t, 1.5, cfg.CPULimit)
	require.EqualValues(t, 1536, cfg.MemLimitMB)
	require.EqualValues(t, 1920, cfg.HardMemoryMB)
	require.Equal(t, cfg.HardMemoryMB, cfg.BudgetMB)
}
