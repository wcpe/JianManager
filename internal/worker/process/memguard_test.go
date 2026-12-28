package process

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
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
