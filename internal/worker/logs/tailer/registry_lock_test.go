package tailer

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 只记录延迟，不以耗时或调度次数判断锁的范围。锁的约束由下面的暂停写盘测试验证。
func TestRegistry_FlushLatencyObservation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry.jsonl")
	r, err := OpenRegistry(path)
	require.NoError(t, err)

	// 指纹优先于 inode。指纹相同的 4000 次 Put 实际只会更新同一条记录。
	const n = 4000
	for i := range n {
		r.Put(FileState{Identity: FileIdentity{Fingerprint: strconv.Itoa(i)}, Offset: int64(i)})
	}
	require.Len(t, r.Snapshot(), n)

	var maxWaitNs atomic.Int64
	var samples atomic.Int64
	ready := make(chan struct{})
	stop := make(chan struct{})
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		id := FileIdentity{Fingerprint: "0"}
		for {
			select {
			case <-stop:
				return
			default:
			}
			t0 := time.Now()
			r.Get(id)
			wait := time.Since(t0).Nanoseconds()
			for {
				cur := maxWaitNs.Load()
				if wait <= cur || maxWaitNs.CompareAndSwap(cur, wait) {
					break
				}
			}
			if samples.Add(1) == 1 {
				close(ready)
			}
		}
	}()

	<-ready

	flushStart := time.Now()
	err = r.Flush()
	flushCost := time.Since(flushStart)
	close(stop)
	wg.Wait()
	require.NoError(t, err)

	maxWait := time.Duration(maxWaitNs.Load())
	var ratio float64
	if flushCost > 0 {
		ratio = 100 * float64(maxWait) / float64(flushCost)
	}
	t.Logf("观测：Flush %v（%d 条）｜单次锁等待最长 %v｜占比 %.0f%%｜采样 %d 次",
		flushCost, n, maxWait, ratio, samples.Load())

	// 弱断言：探针确实跑起来了（否则上面的读数无意义）。
	require.Greater(t, samples.Load(), int64(0), "观测探针未能采样")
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
