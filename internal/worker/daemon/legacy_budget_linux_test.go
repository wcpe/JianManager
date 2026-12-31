package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// 只在测试临时目录提供 cgroup 叶与进程关系，不读取或改动在服实例。
func TestLegacyLeafMemoryLimit(t *testing.T) {
	_, _, leaf := memoryTree(t)
	rec := PIDRecord{InstanceUUID: "a", WrapperPID: 101, JavaPID: 102}
	rel, ok := DaemonCgroupDirFor(testWorkerGroup, rec.InstanceUUID)
	require.True(t, ok)
	members := map[int]string{101: rel, 102: rel, 103: rel}
	groups := func(pid int) (string, error) { return members[pid], nil }
	parent := func(pid int) (int, bool) { return pid - 1, true }
	read := func() int64 { return legacyLeafMemoryMB(rec, groups, parent) }
	write := func(max, procs string) {
		putControl(t, leaf, "memory.max", max)
		putControl(t, leaf, "cgroup.procs", procs)
	}
	write("1342177281", "101\n102\n103")
	require.EqualValues(t, 1281, read(), "非整 MiB 上界向上取整，不能再次添加 25%")
	require.Zero(t, LegacyMemoryMaxMB(rec), "普通目录不能冒充 cgroup v2")
	for _, invalid := range []string{"", "0", "max", "-1", "xyz", "9223372036854775807", "9223372036854775808"} {
		write(invalid, "101\n102")
		require.Zero(t, read(), invalid)
	}
	for _, invalid := range []string{"", "101", "102", "101\n102\n202", "101\n102\nx", "0\n102"} {
		write("1342177280", invalid)
		require.Zero(t, read(), invalid)
	}
	write("1342177280", "101\n102")
	for _, id := range []int{101, 102} {
		members[id] = rel + "/other"
		require.Zero(t, read())
		members[id] = rel
	}
	require.Zero(t, legacyLeafMemoryMB(rec, groups, func(int) (int, bool) { return 999, true }))
	require.Zero(t, legacyLeafMemoryMB(rec, func(int) (string, error) { return "", os.ErrPermission }, parent))
	rec.InstanceUUID = "../a"
	require.Zero(t, read())
	rec.InstanceUUID = "a"
	require.EqualValues(t, 1280, read())
	require.NoError(t, os.Remove(filepath.Join(leaf, "memory.max")))
	require.Zero(t, read())
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(leaf), "memory.max"), []byte("1342177280"), 0600))
	require.NoError(t, os.Symlink("../memory.max", filepath.Join(leaf, "memory.max")))
	require.Zero(t, read(), "不允许从相邻或父级借用上限")
}
