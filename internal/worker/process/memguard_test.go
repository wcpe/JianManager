package process

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// 只验证 Manager.Start 的内存闸。保留真实的 -Xmx 解析和状态转换，
// 不触发本机 Java 版本探测、子进程退出或异步实例清单落盘。
func memoryGuardFixture(t *testing.T, heap string, reader readSysMem) (*Manager, *fakeStrategy) {
	t.Helper()
	m := NewManager("")
	m.SetMemReader(reader)
	require.NoError(t, createDirect(m, "inst-1", "srv", "test-launcher -Xmx"+heap, "."))
	strategy := &fakeStrategy{state: StateStopped}
	m.mu.Lock()
	m.instances["inst-1"].strategy = strategy
	m.mu.Unlock()
	return m, strategy
}

func TestStart_MemGuardRejects(t *testing.T) {
	m, strategy := memoryGuardFixture(t, "2G", func() (int64, int64, error) { return 2048, 8192, nil })
	require.Error(t, m.Start("inst-1"))
	require.Zero(t, strategy.startCount)
	state, _ := m.GetState("inst-1")
	require.Equal(t, StateStopped, state)
}

func TestStart_MemGuardConfig(t *testing.T) {
	m, strategy := memoryGuardFixture(t, "2G", func() (int64, int64, error) { return 3000, 8192, nil })
	// 预计启动剩余 389 MB，低于默认保留水位 819 MB，高于自定义水位 256 MB。
	require.Error(t, m.Start("inst-1"))
	require.Zero(t, strategy.startCount)
	m.SetMemGuard(MemGuardConfig{ReserveMB: 256})
	require.NoError(t, m.Start("inst-1"))
	require.Equal(t, 1, strategy.startCount)
	state, _ := m.GetState("inst-1")
	require.Equal(t, StateRunning, state)
}

func TestStart_MemGuardFailOpen(t *testing.T) {
	for _, tc := range []struct {
		name      string
		disabled  bool
		wantReads int
	}{
		{"读数失败仍启动", false, 1},
		{"禁用时不读取水位", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			m, strategy := memoryGuardFixture(t, "64G", func() (int64, int64, error) {
				reads++
				if tc.disabled {
					return 100, 8192, nil
				}
				return 0, 0, errors.New("模拟内存读数不可用")
			})
			m.SetMemGuard(MemGuardConfig{Disabled: tc.disabled})
			require.NoError(t, m.Start("inst-1"))
			require.Equal(t, tc.wantReads, reads)
			require.Equal(t, 1, strategy.startCount)
			state, _ := m.GetState("inst-1")
			require.Equal(t, StateRunning, state)
		})
	}
}

func newBudgetedDaemon(t *testing.T, m *Manager, id string) *fakeStrategy {
	t.Helper()
	if m.probeLaunch == nil {
		m.probeLaunch = func(context.Context, string, float64, int64) error { return nil }
	}
	if m.readMemoryBudget == nil {
		m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) { return daemon.MemoryBudget{Isolated: true}, nil }
	}
	require.NoError(t, m.Create(id, id, "test-launcher -Xmx1G", "", t.TempDir(), nil, false, ProcessTypeDaemon, "", "", 0, 0))
	m.instances[id].EnvVars = map[string]string{"JM_DAEMON_MEMORY_MB": "1024"}
	f := &fakeStrategy{state: StateStopped}
	m.instances[id].strategy = f
	return f
}

func TestMemoryAdmissionDaemonHeadroom(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 2000, 8192, nil })
	f := newBudgetedDaemon(t, m, "one")
	checks, err := m.PreflightStart("one")
	require.NoError(t, err)
	var rejected bool
	for _, c := range checks {
		if c.Name == "memory" && !c.OK {
			rejected = true
		}
	}
	require.True(t, rejected, "预检必须计入实际 1280 MiB 硬限")
	require.ErrorContains(t, m.Start("one"), "1280")
	require.Zero(t, f.startCount)
}

func TestMemoryAdmissionConcurrentStarts(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 2600, 8192, nil })
	a, b := newBudgetedDaemon(t, m, "a"), newBudgetedDaemon(t, m, "b")
	var second error
	a.onStart = func() { second = m.Start("b") }
	require.NoError(t, m.Start("a"))
	require.ErrorContains(t, second, "内存")
	require.Zero(t, b.startCount)
	require.Zero(t, a.stopCount)
	state, _ := m.GetState("a")
	require.Equal(t, StateRunning, state)
	state, _ = m.GetState("b")
	require.Equal(t, StateStopped, state)
}

func TestMemoryAdmissionRestartPreservesRunning(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 6000, 8192, nil })
	f := newBudgetedDaemon(t, m, "live")
	require.NoError(t, m.Start("live"))
	m.SetMemReader(func() (int64, int64, error) { return 80, 8192, nil })
	require.ErrorContains(t, m.Restart("live"), "内存")
	require.Zero(t, f.stopCount)
	require.Zero(t, f.killCount)
	state, _ := m.GetState("live")
	require.Equal(t, StateRunning, state)
}

func TestAdmissionAccountsOnlyForRemainingGrowth(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 7000, 8192, nil })
	a := newBudgetedDaemon(t, m, "a")
	b := newBudgetedDaemon(t, m, "b")
	used := int64(0)
	m.readMemoryBudget = func(isolated bool, _ []string) (daemon.MemoryBudget, error) {
		require.True(t, isolated)
		return daemon.MemoryBudget{Isolated: true, Ceilings: []daemon.MemoryCeiling{
			{Group: "app.slice", File: "memory.max", LimitMB: 4096, AvailableMB: 3900 - used},
			{Group: "user.slice", File: "memory.high", LimitMB: 2700, AvailableMB: 2700 - used},
		}, ChargedMB: map[string]int64{"a": used}}, nil
	}
	require.NoError(t, m.Start("a"))
	require.ErrorContains(t, m.Start("b"), "memory.high")
	used = 1200
	// 即使 A 已经实际使用大部分额度，也不能重复扣减 1280 MiB。
	m.SetMemGuard(MemGuardConfig{ReserveMB: 140})
	require.NoError(t, m.Start("b"))
	require.Equal(t, 1, b.startCount)
	require.Zero(t, a.stopCount)
	require.Zero(t, a.killCount)
}

func TestAdmissionReserveReleasedAfterRejectionAndStop(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 3000, 8192, nil })
	a := newBudgetedDaemon(t, m, "a")
	b := newBudgetedDaemon(t, m, "b")
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) {
		return daemon.MemoryBudget{}, errors.New("memory.current read error")
	}
	require.ErrorContains(t, m.Start("a"), "memory.current")
	require.Zero(t, a.startCount)
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) { return daemon.MemoryBudget{Isolated: true}, nil }
	require.NoError(t, m.Start("b"))
	require.Error(t, m.Start("a"))
	require.NoError(t, m.Stop("b"))
	require.NoError(t, m.Start("a"))
	require.Equal(t, 1, a.startCount)
	require.Equal(t, 1, b.stopCount)
}

func TestAdmissionReaderOutsideLockAndConcurrentReservation(t *testing.T) {
	m := NewManager("")
	a := newBudgetedDaemon(t, m, "a")
	b := newBudgetedDaemon(t, m, "b")
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	m.SetMemReader(func() (int64, int64, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return 2200, 8192, nil
	})
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) { return daemon.MemoryBudget{Isolated: true}, nil }
	done := make(chan error, 1)
	go func() { done <- m.Start("a") }()
	<-entered
	second := make(chan error, 1)
	go func() { second <- m.Start("b") }()
	select {
	case e := <-second:
		close(release)
		require.ErrorContains(t, e, "内存")
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("另一实例不能等待第一个实例完成文件读取")
	}
	require.NoError(t, <-done)
	require.Equal(t, 1, a.startCount)
	require.Zero(t, b.startCount)
}

func TestAdmissionRestartCreditsOnlyOwnGroup(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 6500, 8192, nil })
	f := newBudgetedDaemon(t, m, "a")
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) { return daemon.MemoryBudget{Isolated: true}, nil }
	require.NoError(t, m.Start("a"))
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) {
		current := int64(0)
		if f.stopCount == 0 {
			current = 1150
		}
		return daemon.MemoryBudget{Isolated: true, Ceilings: []daemon.MemoryCeiling{{Group: "slice", File: "memory.max", LimitMB: 1600, AvailableMB: 1500 - current}}, ChargedMB: map[string]int64{"a": current}}, nil
	}
	require.NoError(t, m.Restart("a"))
	require.Equal(t, 1, f.stopCount)
	require.Equal(t, 2, f.startCount)
}

func TestAdmissionPreflightDoesNotReserve(t *testing.T) {
	m := NewManager("")
	m.SetMemReader(func() (int64, int64, error) { return 2400, 8192, nil })
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) { return daemon.MemoryBudget{Isolated: true}, nil }
	a := newBudgetedDaemon(t, m, "a")
	b := newBudgetedDaemon(t, m, "b")
	_, err := m.PreflightStart("a")
	require.NoError(t, err)
	require.NoError(t, m.Start("b"))
	require.Zero(t, a.startCount)
	require.Equal(t, 1, b.startCount)
}

func TestAdmissionRefusesSpecChangeDuringRead(t *testing.T) {
	m := NewManager("")
	f := newBudgetedDaemon(t, m, "a")
	m.SetMemReader(func() (int64, int64, error) {
		m.SetLaunchConfig("a", "test-launcher -Xmx1G", "", "", map[string]string{"JM_DAEMON_MEMORY_MB": "1800"}, false)
		return 6000, 8192, nil
	})
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) { return daemon.MemoryBudget{Isolated: true}, nil }
	require.ErrorContains(t, m.Start("a"), "规格已变化")
	require.Zero(t, f.startCount)
	require.Zero(t, m.instances["a"].pendingMemoryMB)
}

func TestAdmissionUnisolatedRunningUsageAlreadyCounted(t *testing.T) {
	m := NewManager("")
	// 用不依赖 Linux 硬限的 direct 路径验证无独立记账时的去重。
	require.NoError(t, createDirect(m, "a", "a", "test -Xmx1G", "."))
	require.NoError(t, createDirect(m, "b", "b", "test -Xmx1G", "."))
	a, b := &fakeStrategy{state: StateStopped}, &fakeStrategy{state: StateStopped}
	m.instances["a"].strategy = a
	m.instances["b"].strategy = b
	m.SetMemReader(func() (int64, int64, error) { return 2400, 8192, nil })
	// 无独立内存记账时，主机读数已包含运行实例，不能再无期限扣除一整份。
	m.readMemoryBudget = func(bool, []string) (daemon.MemoryBudget, error) { return daemon.MemoryBudget{}, nil }
	require.NoError(t, m.Start("a"))
	require.NoError(t, m.Start("b"))
	require.Equal(t, 1, a.startCount)
	require.Equal(t, 1, b.startCount)
}
