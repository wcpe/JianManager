package tailer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// 只对采集输入做真实读写。同步推进实际扫描和读取周期，由内存接收快照，
// 不依赖磁盘时间戳精度，也不需要等待定时器或推测后台协程是否运行过。
func writeAmpFixture(t *testing.T) (string, func() []FileState) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "input.log")
	require.NoError(t, os.WriteFile(path, []byte("a\n"), 0o600))
	reg, err := OpenRegistry(filepath.Join(dir, "registry.jsonl"))
	require.NoError(t, err)
	cfg := CollectorConfig{Paths: []string{filepath.Join(dir, "*.log")}, ReadFromHead: true}
	c := NewCollector(cfg, reg, SinkFunc(func(context.Context, []Line) error { return nil }))
	t.Cleanup(c.shutdown)
	return path, func() []FileState {
		t.Helper()
		require.NoError(t, c.scanOnce(t.Context()))
		require.NoError(t, c.readOnce(t.Context()))
		var persisted []FileState
		require.NoError(t, reg.flush(func(_ string, snapshot []FileState) error {
			require.Nil(t, persisted)
			persisted = snapshot
			return nil
		}))
		return persisted
	}
}

func TestNoWriteWhenNothingChanged(t *testing.T) {
	_, tick := writeAmpFixture(t)
	first := tick()
	require.Len(t, first, 1)
	require.Equal(t, int64(2), first[0].Offset)
	for i := 0; i < 12; i++ {
		require.Nil(t, tick(), "空闲周期 %d 不应重复写盘", i)
	}
}

func TestWriteOnlyWhenOffsetAdvances(t *testing.T) {
	path, tick := writeAmpFixture(t)
	before := tick()
	require.Len(t, before, 1)
	require.Equal(t, int64(2), before[0].Offset)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString("b\nc\n")
	closeErr := f.Close()
	require.NoError(t, err)
	require.NoError(t, closeErr)
	after := tick()
	require.Len(t, after, 1)
	require.Equal(t, int64(6), after[0].Offset)
	require.Nil(t, tick(), "新位点只应持久化一次")
}
