package process

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

func TestDaemonOOMRecoveryBeforeReporterIsReady(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	now := time.Now()
	rec := daemon.OOMRecord{
		InstanceID: "one", Generation: "first", ObservedAt: now,
		Before:    daemon.MemoryBaseline{GroupID: 42, Kills: 4},
		After:     daemon.MemoryBaseline{GroupID: 42, Kills: 6, ParentOOM: 1},
		PeakBytes: 512 << 20, LimitBytes: 640 << 20,
	}
	require.True(t, m.reportDaemonOOM(rec, 0))
	stat, err := os.Stat(filepath.Join(dir, "one.oom.json"))
	require.NoError(t, err)
	require.Positive(t, stat.Size())
	var events []CrashInfo
	handler := func(id string, info CrashInfo) {
		// 回调可重入查询，不能持有 Manager 锁。
		_ = m.ListInstances()
		require.Equal(t, "one", id)
		events = append(events, info)
	}
	m.SetCrashHandler(handler)
	require.Len(t, events, 1)
	require.True(t, events[0].OOMKilled)
	require.Equal(t, "killed", events[0].Signal)
	require.Equal(t, -1, events[0].ExitCode)
	require.Equal(t, now, events[0].OccurredAt)
	require.Contains(t, events[0].OOMDetail, "上级")
	require.Contains(t, events[0].OOMDetail, "Out of memory")
	m.SetCrashHandler(handler)
	require.True(t, m.reportDaemonOOM(rec, 0))
	next := NewManager(dir)
	next.SetCrashHandler(handler)
	require.True(t, next.reportDaemonOOM(rec, 0))
	require.Len(t, events, 1)
	rec.Generation = "second"
	rec.Before = rec.After
	rec.After.Kills++
	rec.After.OOM++
	require.True(t, next.reportDaemonOOM(rec, 210))
	require.Len(t, events, 2)
	require.EqualValues(t, 210, events[1].DurationMs)
	require.Contains(t, events[1].OOMDetail, "范围=实例")
}

func TestDaemonOOMUnverifiedAndStaleSignals(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	var events []CrashInfo
	m.SetCrashHandler(func(_ string, info CrashInfo) { events = append(events, info) })
	d := newDaemonStrategy(m, CommandSpec{UUID: "one"})
	d.wrapperPID = 30
	d.generation = "generation"
	rec := daemon.PIDRecord{WrapperPID: 30, Generation: "generation", InstanceUUID: "one"}
	pf := daemon.NewPIDFile(daemon.PIDFileName(dir, "one"))
	require.NoError(t, pf.WriteRecord(rec))
	require.False(t, m.captureDaemonOOM("one", "old", 30, 0))
	require.False(t, m.captureDaemonOOM("one", "generation", 12, 0))
	require.False(t, m.captureDaemonOOM("one", "", 30, 0))
	d.reportExitEvent(daemon.ExitEvent{ExitCode: -1, Signal: "killed", DurationMs: 235})
	require.Len(t, events, 1)
	require.False(t, events[0].OOMKilled)
	require.Empty(t, events[0].OOMDetail)
	require.EqualValues(t, 235, events[0].DurationMs)
	require.NoFileExists(t, filepath.Join(dir, "one.oom.json"))
}

func TestDaemonOOMWriteFailureStillReports(t *testing.T) {
	m := NewManager(filepath.Join(t.TempDir(), "missing"))
	var got CrashInfo
	m.SetCrashHandler(func(_ string, info CrashInfo) { got = info })
	m.reportDaemonOOM(daemon.OOMRecord{InstanceID: "one", Generation: "g", After: daemon.MemoryBaseline{Kills: 1}}, 0)
	require.True(t, got.OOMKilled)
	require.NotEmpty(t, got.OOMDetail)
}
