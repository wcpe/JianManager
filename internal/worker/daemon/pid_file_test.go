package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPIDFile_WriteReadRecord 验证 PID 记录 JSON 往返。
func TestPIDFile_WriteReadRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inst.pid")
	pf := NewPIDFile(path)

	rec := PIDRecord{
		WrapperPID:   12345,
		JavaPID:      67890,
		SocketAddr:   "/tmp/inst.sock",
		InstanceUUID: "uuid-abc",
		WorkDir:      "/srv/inst",
		ProbePort:    29940,
	}
	require.NoError(t, pf.WriteRecord(rec))

	got, err := pf.ReadRecord()
	require.NoError(t, err)
	assert.Equal(t, rec, *got)
}

// TestPIDFile_ReadLegacyPID 兼容旧版裸 PID 数字格式。
func TestPIDFile_ReadLegacyPID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.pid")
	require.NoError(t, os.WriteFile(path, []byte("9999"), 0644))

	pf := NewPIDFile(path)
	got, err := pf.ReadRecord()
	require.NoError(t, err)
	assert.Equal(t, 9999, got.WrapperPID)
	assert.Equal(t, 0, got.JavaPID)
}

// TestPIDFile_IsProcessAlive_Nonexistent 不存在的 PID 应判为非存活。
func TestPIDFile_IsProcessAlive_Nonexistent(t *testing.T) {
	// 99999999 几乎必然不存在
	assert.False(t, IsPIDAlive(99999999))
}

// TestPIDFile_IsProcessAlive_Current 当前进程必然存活。
func TestPIDFile_IsProcessAlive_Current(t *testing.T) {
	assert.True(t, IsPIDAlive(os.Getpid()))
}

// TestPIDFile_Remove 删除后读取失败。
func TestPIDFile_Remove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inst.pid")
	pf := NewPIDFile(path)
	require.NoError(t, pf.WriteRecord(PIDRecord{WrapperPID: 1}))

	require.NoError(t, pf.Remove())
	_, err := pf.ReadRecord()
	assert.Error(t, err)

	// 重复删除不报错
	assert.NoError(t, pf.Remove())
}

// 固定读写交错点，直接检查替换前、替换失败和替换成功的所有可见状态。
func TestPIDFile_WriteRecord_Atomic_ReaderNeverSeesPartial(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{true: "替换失败", false: "替换成功"}[fail], func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "inst.pid")
			pf := NewPIDFile(path)
			old := PIDRecord{WrapperPID: 1000, InstanceUUID: "uuid-atomic"}
			next := old
			next.JavaPID = 2000
			require.NoError(t, pf.WriteRecord(old))
			replaced := false
			err := pf.writeRecord(next, func(tmp, dest string) error {
				replaced = true
				require.Equal(t, path, dest)
				require.Equal(t, dir, filepath.Dir(tmp))
				visible, err := pf.ReadRecord()
				require.NoError(t, err)
				require.Equal(t, old, *visible)
				staged, err := NewPIDFile(tmp).ReadRecord()
				require.NoError(t, err)
				require.Equal(t, next, *staged)
				if fail {
					return os.ErrPermission
				}
				return renamePIDFile(tmp, dest)
			})
			require.True(t, replaced)
			expected := next
			if fail {
				require.ErrorIs(t, err, os.ErrPermission)
				expected = old
			} else {
				require.NoError(t, err)
			}
			actual, err := pf.ReadRecord()
			require.NoError(t, err)
			require.Equal(t, expected, *actual)
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.Equal(t, "inst.pid", entries[0].Name())
		})
	}
}

// 持续并发读写作为基准运行，单测无需靠数百次 fsync 碰运气。
func BenchmarkPIDFileAtomicReadWrite(b *testing.B) {
	pf := NewPIDFile(filepath.Join(b.TempDir(), "inst.pid"))
	rec := PIDRecord{WrapperPID: 1000, InstanceUUID: "uuid-atomic"}
	require.NoError(b, pf.WriteRecord(rec))
	done := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		for {
			select {
			case <-done:
				result <- nil
				return
			default:
			}
			current, err := pf.ReadRecord()
			if err != nil {
				result <- err
				return
			}
			if current.InstanceUUID != "uuid-atomic" || current.WrapperPID != 1000 {
				result <- fmt.Errorf("读取不完整 PID 记录")
				return
			}
		}
	}()
	defer func() { close(done); require.NoError(b, <-result) }()
	for b.Loop() {
		rec.JavaPID++
		require.NoError(b, pf.WriteRecord(rec))
	}
}
