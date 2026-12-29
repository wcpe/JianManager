//go:build linux

package daemon

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

const testWorkerGroup = "/users.slice/user-a.slice/app.slice/jm-worker.service"

func memoryTree(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv(EnvCgroupIsolation, "1")
	injectCgroupFS(t, root, testWorkerGroup)
	worker := filepath.Join(root, testWorkerGroup)
	parent := filepath.Dir(filepath.Dir(worker))
	leaf := filepath.Join(filepath.Dir(worker), daemonCgroupDirName, "a")
	require.NoError(t, os.MkdirAll(leaf, 0755))
	require.NoError(t, os.MkdirAll(worker, 0755))
	return parent, worker, leaf
}

func putControl(t *testing.T, dir, file, text string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(text+"\n"), 0644))
}

func TestReadMemoryBudgetUsesActualAncestors(t *testing.T) {
	parent, worker, leaf := memoryTree(t)
	putControl(t, worker, "memory.max", "1024")
	putControl(t, worker, "memory.current", "0")
	putControl(t, parent, "memory.max", "268435456")
	putControl(t, parent, "memory.high", "134217728")
	putControl(t, parent, "memory.current", "33554433")
	putControl(t, filepath.Dir(parent), "memory.high", "max")
	putControl(t, filepath.Dir(parent), "memory.max", "536870912")
	putControl(t, filepath.Dir(parent), "memory.current", "545259520")
	putControl(t, filepath.Dir(leaf), "memory.max", "max")
	putControl(t, leaf, "memory.current", "16777217")
	putControl(t, leaf, "memory.max", "1")
	view, err := ReadMemoryBudget(true, []string{"a", "missing", ".."})
	require.NoError(t, err)
	require.Equal(t, map[string]int64{"a": 16}, view.ChargedMB)
	require.Equal(t, []MemoryCeiling{
		{Group: "user-a.slice", File: "memory.high", LimitMB: 128, AvailableMB: 95},
		{Group: "users.slice", File: "memory.max", LimitMB: 512, AvailableMB: 0},
	}, view.Ceilings)
	for _, isolated := range []bool{false, true} {
		t.Setenv(EnvCgroupIsolation, "off")
		v, err := ReadMemoryBudget(isolated, nil)
		require.NoError(t, err)
		require.Equal(t, "jm-worker.service", v.Ceilings[0].Group)
	}
}

func TestMemoryBudgetRefusesBrokenFiniteReading(t *testing.T) {
	parent, _, leaf := memoryTree(t)
	putControl(t, parent, "memory.max", "33554432")
	_, err := ReadMemoryBudget(true, nil)
	require.ErrorIs(t, err, os.ErrNotExist)
	for _, value := range []string{"max", "garbage", "-1"} {
		putControl(t, parent, "memory.current", value)
		_, err = ReadMemoryBudget(true, nil)
		require.Error(t, err)
	}
	putControl(t, leaf, "memory.current", "bad")
	_, err = ReadMemoryBudget(true, []string{"a"})
	require.Error(t, err)
	putControl(t, parent, "memory.max", "bad")
	_, err = ReadMemoryBudget(true, nil)
	require.Error(t, err)
	ownCgroupReader = func() (string, error) { return "invalid", nil }
	_, err = ReadMemoryBudget(true, nil)
	require.Error(t, err)
	ownCgroupReader = func() (string, error) { return "", errors.New("cgroup v1") }
	v, err := ReadMemoryBudget(true, nil)
	require.NoError(t, err)
	require.Empty(t, v.Ceilings)
	putControl(t, cgroupMountRoot, "cgroup.controllers", "memory")
	_, err = ReadMemoryBudget(true, nil)
	require.Error(t, err)
}

func TestBindLaunchCgroupCreatesOnlyEmptyLimitedLeaf(t *testing.T) {
	_, _, leaf := memoryTree(t)
	dir := filepath.Dir(leaf)
	putControl(t, dir, "cgroup.subtree_control", "memory")
	putControl(t, leaf, "cgroup.events", "populated 0")
	cmd := exec.Command("unused")
	f, err := BindLaunchCgroup(cmd, "a", 0, 40)
	require.NoError(t, err)
	defer f.Close()
	require.True(t, cmd.SysProcAttr.UseCgroupFD)
	require.Equal(t, int(f.Fd()), cmd.SysProcAttr.CgroupFD)
	b, err := os.ReadFile(filepath.Join(leaf, "memory.max"))
	require.NoError(t, err)
	require.Equal(t, "41943040\n", string(b))
	putControl(t, leaf, "cgroup.events", "populated 1")
	_, err = BindLaunchCgroup(cmd, "a", 0, 64)
	require.Error(t, err)
	for _, id := range []string{"", "..", ".", "a/b", "/outside"} {
		_, err = BindLaunchCgroup(cmd, id, 0, 32)
		require.Error(t, err, id)
	}
	ownCgroupReader = func() (string, error) {
		return filepath.Join(filepath.Dir(testWorkerGroup), daemonCgroupDirName, "a"), nil
	}
	actual, err := EscapeWorkerUnitCgroupWithLimits("a", 0, 32)
	require.NoError(t, err)
	require.Equal(t, leaf, actual)
	t.Setenv(EnvCgroupIsolation, "off")
	_, err = BindLaunchCgroup(cmd, "a", 0, 40)
	require.Error(t, err)
	_, err = EscapeWorkerUnitCgroupWithLimits("a", 0, 32)
	require.Error(t, err)
	f, err = BindLaunchCgroup(cmd, "a", 0, 0)
	require.NoError(t, err)
	require.Nil(t, f)
}

func TestOOMBaselineRequiresLocalDeltaAndSameGroup(t *testing.T) {
	parent, _, leaf := memoryTree(t)
	putControl(t, leaf, "memory.events.local", "oom 3\noom_kill 7")
	putControl(t, parent, "memory.events.local", "oom 1\noom_kill 0")
	first := memoryBaseline(leaf)
	require.NotZero(t, first.GroupID)
	require.EqualValues(t, 1, first.ParentOOM)
	rec := PIDRecord{InstanceUUID: "a", Generation: "one", Memory: first}
	_, ok := InspectOOM(rec)
	require.False(t, ok, "历史 kill 不属于本次启动")
	putControl(t, parent, "memory.events.local", "oom 2\noom_kill 0")
	_, ok = InspectOOM(rec)
	require.False(t, ok, "只有祖先事件不能定位受害者")
	putControl(t, leaf, "memory.events.local", "oom 3\noom_kill 9\noom_group_kill 1")
	putControl(t, leaf, "memory.peak", "1234")
	putControl(t, leaf, "memory.max", "max")
	putControl(t, leaf, "memory.pressure", "some avg10=1 total=20\nfull avg10=0 total=9")
	record, ok := InspectOOM(rec)
	require.True(t, ok)
	require.Contains(t, record.Detail(), "上级")
	require.EqualValues(t, 1234, record.PeakBytes)
	require.Zero(t, record.LimitBytes)
	require.EqualValues(t, 9, record.PressureFullUS)
	dir := t.TempDir()
	saved, err := SaveOOM(dir, record)
	require.NoError(t, err)
	require.True(t, saved)
	raw, err := os.ReadFile(filepath.Join(dir, "a.oom.json"))
	require.NoError(t, err)
	var stored OOMRecord
	require.NoError(t, json.Unmarshal(raw, &stored))
	require.Equal(t, record.After, stored.After)
	saved, err = SaveOOM(dir, record)
	require.NoError(t, err)
	require.False(t, saved)
	// 同一次整组 OOM 可陆续增加多个 kill。只能对新一轮基线发第二条。
	record.After.Kills++
	saved, err = SaveOOM(dir, record)
	require.NoError(t, err)
	require.False(t, saved)
	rec.Memory = stored.After
	putControl(t, leaf, "memory.events.local", "oom 4\noom_kill 10")
	record, ok = InspectOOM(rec)
	require.True(t, ok)
	require.Contains(t, record.Detail(), "范围=实例")
	saved, err = SaveOOM(dir, record)
	require.NoError(t, err)
	require.True(t, saved)
	rec.Memory.GroupID++
	_, ok = InspectOOM(rec)
	require.False(t, ok, "目录重建时不能比较两代计数")
	rec.Memory = first
	for _, s := range []string{"oom_kill 0", "oom_kill nope", "oom 4", "oom bad\noom_kill 12"} {
		putControl(t, leaf, "memory.events.local", s)
		_, ok = InspectOOM(rec)
		require.False(t, ok, s)
	}
	require.NoError(t, os.Remove(filepath.Join(leaf, "memory.events.local")))
	putControl(t, leaf, "memory.events", "oom 4\noom_kill "+strconv.Itoa(12))
	_, ok = InspectOOM(rec)
	require.True(t, ok)
	rec.Memory = MemoryBaseline{}
	_, ok = InspectOOM(rec)
	require.False(t, ok)
	_, err = SaveOOM(dir, OOMRecord{InstanceID: "bad/path"})
	require.Error(t, err)
	_, err = cgroupMemoryLimitMB(math.MaxInt64)
	require.Error(t, err)
}

func TestMemoryBudgetNamespaceRootAndServiceCeiling(t *testing.T) {
	_, worker, _ := memoryTree(t)
	ownCgroupReader = func() (string, error) { return "/", nil }
	putControl(t, cgroupMountRoot, "memory.max", "209715200")
	putControl(t, cgroupMountRoot, "memory.current", "52428800")
	view, err := ReadMemoryBudget(true, nil)
	require.NoError(t, err)
	require.Len(t, view.Ceilings, 1)
	require.EqualValues(t, 150, view.Ceilings[0].AvailableMB)
	ownCgroupReader = func() (string, error) { return testWorkerGroup, nil }
	putControl(t, worker, "memory.max", "3145728")
	putControl(t, worker, "memory.current", "3145728")
	view, err = ReadMemoryBudget(true, nil)
	require.NoError(t, err)
	require.Len(t, view.Ceilings, 1)
	plain, err := ReadMemoryBudget(false, nil)
	require.NoError(t, err)
	require.Len(t, plain.Ceilings, 2)
	require.Zero(t, plain.Ceilings[0].AvailableMB)
}

func TestCgroupFreshGenerationReleasesPreviousLimits(t *testing.T) {
	_, _, leaf := memoryTree(t)
	putControl(t, filepath.Dir(leaf), "cgroup.subtree_control", "memory cpu")
	putControl(t, leaf, "cgroup.events", "populated 0")
	previous := map[string]string{"memory.max": "41943040", "memory.swap.max": "0", "memory.oom.group": "1", "cpu.max": "150000 100000"}
	for name, v := range previous {
		putControl(t, leaf, name, v)
	}
	_, err := EscapeWorkerUnitCgroup("a")
	require.NoError(t, err)
	for file, want := range map[string]string{"memory.max": "max", "memory.swap.max": "max", "memory.oom.group": "0", "cpu.max": "max 100000"} {
		text, err := os.ReadFile(filepath.Join(leaf, file))
		require.NoError(t, err)
		require.Equal(t, want+"\n", string(text), file)
	}
}

func TestCgroupPrelaunchOOMBeforePID(t *testing.T) {
	_, _, leaf := memoryTree(t)
	putControl(t, leaf, "memory.events.local", "oom 0\noom_kill 0")
	putControl(t, leaf, "cgroup.events", "populated 0")
	require.Zero(t, MemoryAtLaunch(nil))
	f, err := os.Open(leaf)
	require.NoError(t, err)
	defer f.Close()
	before := MemoryAtLaunch(f)
	require.NotZero(t, before.GroupID)
	rec := PIDRecord{InstanceUUID: "a", Generation: "boot", Memory: before}
	putControl(t, leaf, "memory.events.local", "oom 1\noom_kill 1")
	putControl(t, leaf, "cgroup.events", "populated 1")
	evidence, ok := InspectOOM(rec)
	require.True(t, ok)
	require.False(t, evidence.Empty)
	putControl(t, leaf, "cgroup.events", "populated 0")
	evidence, ok = InspectOOM(rec)
	require.True(t, ok)
	require.True(t, evidence.Empty)
}

func TestCgroupOOMMissingTelemetryPreservesEvidence(t *testing.T) {
	_, _, leaf := memoryTree(t)
	putControl(t, leaf, "memory.events.local", "oom 0\noom_kill 0")
	rec := PIDRecord{InstanceUUID: "a", Generation: "one", Memory: memoryBaseline(leaf)}
	putControl(t, leaf, "memory.events.local", "oom 1\noom_kill 1")
	for _, value := range []string{"", "bogus", "18446744073709551616"} {
		if value != "" {
			putControl(t, leaf, "memory.pressure", "full total="+value)
			putControl(t, leaf, "memory.peak", value)
			putControl(t, leaf, "memory.max", value)
		}
		evidence, ok := InspectOOM(rec)
		require.True(t, ok)
		require.Zero(t, evidence.PressureFullUS)
		require.Zero(t, evidence.PeakBytes)
		require.Zero(t, evidence.LimitBytes)
		require.Contains(t, evidence.Detail(), "oom_kill=0→1")
		require.NotContains(t, evidence.Detail(), "硬限")
	}
}
