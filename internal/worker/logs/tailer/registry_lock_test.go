package tailer

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 延迟采样只在基准测试执行。锁的范围和快照一致性由下面的暂停写盘测试验证。
func BenchmarkRegistryFlushUnderReads(b *testing.B) {
	path := filepath.Join(b.TempDir(), "registry.jsonl")
	r, err := OpenRegistry(path)
	require.NoError(b, err)
	const n = 4000
	for i := range n {
		r.Put(FileState{Identity: FileIdentity{Fingerprint: strconv.Itoa(i)}, Offset: int64(i)})
	}
	require.Len(b, r.Snapshot(), n)
	var maxWaitNs int64
	var samples int64
	ready := make(chan struct{})
	stop := make(chan struct{})
	done := make(chan struct{})
	id := FileIdentity{Fingerprint: "0"}
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			start := time.Now()
			r.Get(id)
			wait := time.Since(start).Nanoseconds()
			maxWaitNs = max(maxWaitNs, wait)
			samples++
			if samples == 1 {
				close(ready)
			}
		}
	}()
	<-ready
	defer func() {
		close(stop)
		<-done
		b.ReportMetric(float64(maxWaitNs), "max-read-ns")
		b.ReportMetric(float64(samples), "reads")
	}()
	var offset int64
	for b.Loop() {
		offset++
		r.Put(FileState{Identity: id, Offset: offset})
		if err := r.Flush(); err != nil {
			b.Fatal(err)
		}
	}
}

// 在完成快照和开始写盘之间暂停 Flush，直到读写检查结束。
// 此时只存在一个落盘协程，TryLock 可以直接辨别锁是否被它占用，避免回退时测试死锁。
func withPausedRegistryWrite(t *testing.T, r *Registry, check func()) {
	t.Helper()
	ready := make(chan struct{})
	resume := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- r.flush(func(path string, snapshot []FileState) error {
			close(ready)
			<-resume
			return writeRegistrySnapshot(path, snapshot)
		})
	}()

	select {
	case err := <-done:
		t.Fatalf("Flush 未进入写盘阶段就返回了，错误为 %v", err)
	case <-ready:
	}
	defer func() {
		close(resume)
		require.NoError(t, <-done)
	}()

	require.True(t, r.mu.TryLock(), "写盘时仍持有位点表的锁")
	r.mu.Unlock()
	check()
}

func TestRegistry_FlushDoesNotStarveWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.jsonl")
	r, err := OpenRegistry(path)
	require.NoError(t, err)
	first := FileState{Identity: FileIdentity{Fingerprint: "first"}, Offset: 10}
	late := FileState{Identity: FileIdentity{Fingerprint: "late"}, Offset: 20}
	r.Put(first)

	withPausedRegistryWrite(t, r, func() {
		r.Put(late)
		got, ok := r.Get(late.Identity)
		require.True(t, ok)
		require.Equal(t, late, got)
	})

	// 本轮文件只包含暂停前的快照，新增位点必须在下一轮落盘。
	disk, err := OpenRegistry(path)
	require.NoError(t, err)
	require.Equal(t, []FileState{first}, disk.Snapshot())
	require.NoError(t, r.Flush())
	disk, err = OpenRegistry(path)
	require.NoError(t, err)
	require.ElementsMatch(t, []FileState{first, late}, disk.Snapshot())
}

// 基本的持久化正确性：Flush 后重启能读回。
func TestRegistry_FlushRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry.jsonl")
	r, err := OpenRegistry(path)
	require.NoError(t, err)

	want := FileState{
		Identity: FileIdentity{Dev: 7, Inode: 42, Fingerprint: "abcd"},
		Path:     "/srv/x/logs/latest.log",
		Offset:   1234,
		Size:     5678,
	}
	r.Put(want)
	require.NoError(t, r.Flush())

	_, err = os.Stat(path)
	require.NoError(t, err, "Flush 后应有位点文件")

	r2, err := OpenRegistry(path)
	require.NoError(t, err)
	got, ok := r2.Get(want.Identity)
	require.True(t, ok, "重启后应能读回位点")
	require.Equal(t, want.Offset, got.Offset)
	require.Equal(t, want.Path, got.Path)
}

// 同一文件在写盘期间继续推进时，快照与内存中的新位点必须相互独立。
func TestRegistry_PutsDuringFlushSurviveInMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.jsonl")
	r, err := OpenRegistry(path)
	require.NoError(t, err)
	before := FileState{Identity: FileIdentity{Fingerprint: "log"}, Offset: 10, Size: 20}
	after := before
	after.Offset = 20
	r.Put(before)

	withPausedRegistryWrite(t, r, func() {
		r.Put(after)
	})

	got, ok := r.Get(after.Identity)
	require.True(t, ok)
	require.Equal(t, after, got)
	disk, err := OpenRegistry(path)
	require.NoError(t, err)
	require.Equal(t, []FileState{before}, disk.Snapshot())

	require.NoError(t, r.Flush())
	disk, err = OpenRegistry(path)
	require.NoError(t, err)
	require.Equal(t, []FileState{after}, disk.Snapshot())
}

func TestRegistry_RetriesFlushAfterFailure(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "pending")
	path := filepath.Join(parent, "registry.jsonl")
	r, err := OpenRegistry(path)
	require.NoError(t, err)
	want := FileState{Identity: FileIdentity{Dev: 1, Inode: 42, Fingerprint: "fp"}, Offset: 12, Size: 12}
	r.Put(want)
	require.NoError(t, os.WriteFile(parent, nil, 0o600))
	require.Error(t, r.Flush())
	require.NoError(t, os.Remove(parent))
	require.NoError(t, r.Flush())
	recovered, err := OpenRegistry(path)
	require.NoError(t, err)
	got, ok := recovered.Get(want.Identity)
	require.True(t, ok)
	require.Equal(t, want, got)
}
