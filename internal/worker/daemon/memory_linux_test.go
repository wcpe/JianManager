//go:build linux

package daemon

import (
	"context"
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
	putControl(t, cgroupMountRoot, "cgroup.controllers", "memory pids")
	dir := filepath.Dir(leaf)
	putControl(t, dir, "cgroup.subtree_control", "memory")
	putControl(t, leaf, "cgroup.events", "populated 0")
	putControl(t, leaf, "memory.events", "oom 0\noom_kill 0")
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

func TestProtectedLaunchChecksRealMemoryController(t *testing.T) {
	_, _, leaf := memoryTree(t)
	require.NoError(t, os.Remove(leaf))
	for _, controllers := range []string{"cpu pids", "", "memory_other"} {
		putControl(t, cgroupMountRoot, "cgroup.controllers", controllers)
		_, err := BindLaunchCgroup(exec.Command("unused"), "a", 0, 32)
		require.ErrorContains(t, err, "cgroup v2")
		require.NoDirExists(t, leaf)
		require.ErrorContains(t, ProbeLaunchCgroup(t.Context(), "a", 0, 32), "memory")
	}
	require.NoError(t, ProbeLaunchCgroup(t.Context(), "a", 0, 0))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, ProbeLaunchCgroup(ctx, "a", 0, 32), context.Canceled)
	putControl(t, cgroupMountRoot, "cgroup.controllers", "memory pids")
	ownCgroupReader = func() (string, error) { return "", errors.New("broken path") }
	_, err := launchDir("a")
	require.ErrorContains(t, err, "broken path")
	ownCgroupReader = func() (string, error) { return "/user.slice/foreground.scope", nil }
	_, err = launchDir("a")
	require.ErrorContains(t, err, "systemd")
}

func TestProtectedLaunchReadbackAndAutoRestart(t *testing.T) {
	_, _, leaf := memoryTree(t)
	own := filepath.Join(filepath.Dir(testWorkerGroup), daemonCgroupDirName, "a")
	ownCgroupReader = func() (string, error) { return own, nil }
	require.NoError(t, verifyWrapperLimit("", 0, 0))
	require.Error(t, verifyWrapperLimit("", 0, 64))
	require.Error(t, verifyMemoryLimit("", 64))
	for _, entry := range []struct{ name, value, wrong string }{
		{"memory.max", "67108864", "max"}, {"memory.swap.max", "0", "max"}, {"memory.oom.group", "1", "0"},
	} {
		require.ErrorContains(t, verifyWrapperLimit(leaf, 0, 64), entry.name)
		putControl(t, leaf, entry.name, entry.wrong)
		require.ErrorContains(t, verifyWrapperLimit(leaf, 0, 64), "未生效")
		putControl(t, leaf, entry.name, entry.value)
	}
	require.ErrorContains(t, verifyWrapperLimit(leaf, 0, 64), "oom_kill")
	putControl(t, leaf, "memory.events", "oom 0\noom_kill 0")
	require.NoError(t, verifyWrapperLimit(leaf, 0, 64))
	ownCgroupReader = func() (string, error) { return testWorkerGroup, nil }
	require.ErrorContains(t, verifyWrapperLimit(leaf, 0, 64), "不在")
	// 自动重启走同一复核。在核实失败时不构建业务命令，也不写工作目录。
	w := &Wrapper{cfg: WrapperConfig{InstanceUUID: "a", HardMemoryMB: 64, WorkDir: t.TempDir()}, cgroupDir: leaf}
	require.ErrorContains(t, w.startJava(), "拒绝启动")
	require.False(t, w.javaStarting)
	require.Nil(t, w.javaCmd)
	require.NoFileExists(t, filepath.Join(w.cfg.WorkDir, ".env"))
	ownCgroupReader = func() (string, error) { return "", os.ErrPermission }
	require.ErrorIs(t, verifyWrapperLimit(leaf, 0, 64), os.ErrPermission)
}

func TestProbeExistingControlDoesNotChangeRunningLeaf(t *testing.T) {
	_, _, leaf := memoryTree(t)
	require.NoError(t, checkExistingControls(filepath.Join(leaf, "absent"), 0, 80))
	putControl(t, leaf, "cgroup.procs", "328")
	putControl(t, leaf, "memory.max", "1073741824")
	putControl(t, leaf, "memory.swap.max", "0")
	putControl(t, leaf, "memory.oom.group", "1")
	require.ErrorContains(t, checkExistingControls(leaf, 0, 64), "cgroup.events")
	putControl(t, leaf, "cgroup.events", "frozen 0")
	require.ErrorContains(t, checkExistingControls(leaf, 0, 64), "cgroup.events")
	putControl(t, leaf, "cgroup.events", "populated 1\nfrozen 0")
	require.ErrorContains(t, checkExistingControls(leaf, 0, 64), "oom_kill")
	putControl(t, leaf, "memory.events", "oom 0")
	require.ErrorContains(t, checkExistingControls(leaf, 0, 64), "oom_kill")
	putControl(t, leaf, "memory.events", "oom 0\noom_kill 7")
	require.NoError(t, checkExistingControls(leaf, 0, 64))
	require.ErrorContains(t, checkExistingControls(leaf, 2, 64), "cpu.max")
	for key, value := range map[string]string{"cgroup.procs": "328\n", "memory.max": "1073741824\n", "memory.swap.max": "0\n", "memory.oom.group": "1\n"} {
		data, err := os.ReadFile(filepath.Join(leaf, key))
		require.NoError(t, err)
		require.Equal(t, value, string(data))
	}
	// 目录不能以只写方式打开，即使单测当前用户是 root 也能模拟权限失败。
	require.NoError(t, os.Remove(filepath.Join(leaf, "memory.max")))
	require.NoError(t, os.Mkdir(filepath.Join(leaf, "memory.max"), 0755))
	require.ErrorContains(t, checkExistingControls(leaf, 0, 80), "memory.max")
}

func TestMemoryPressureTracksSharedAncestorsAndHost(t *testing.T) {
	parent, worker, leaf := memoryTree(t)
	host := filepath.Join(t.TempDir(), "memory")
	root := filepath.Dir(leaf)
	putControl(t, worker, "memory.pressure", "full avg10=99.00 total=990")
	putControl(t, root, "memory.pressure", "some avg10=70.00 total=940\nfull avg10=0.02 total=3")
	putControl(t, parent, "memory.pressure", "some avg10=60.00 total=850\nfull avg10=16.79 avg60=3.06 total=40")
	require.NoError(t, os.WriteFile(host, []byte("full avg10=13.04 total=50\n"), 0600))
	p := readMemoryPressure(root, host)
	require.Equal(t, "user-a.slice", p.Group)
	require.InDelta(t, 16.79, p.FullAvg10, 0.001)
	require.ErrorContains(t, p.Check(), "PSI")
	require.ErrorContains(t, p.Check(), "user-a.slice")
	putControl(t, parent, "memory.pressure", "full avg10=0.02 total=40")
	require.Equal(t, "主机", readMemoryPressure(root, host).Group)
	require.NoError(t, os.Remove(host))
	require.NoError(t, readMemoryPressure(root, host).Check(), "无主机 PSI 时仍应根据可读层级检查")
	putControl(t, cgroupMountRoot, "memory.pressure", "full avg10=11.00 total=44")
	require.Error(t, readMemoryPressure(root, host).Check(), "命名空间挂载点也可能拥塞")
}

func TestMemoryPressureIgnoresHistoricalAndMalformedValues(t *testing.T) {
	_, _, leaf := memoryTree(t)
	host := filepath.Join(t.TempDir(), "missing")
	for _, data := range []string{"", "some avg10=100 total=300", "full avg10=0 avg60=91.7 total=90000", "full avg10=NaN", "full avg10=+Inf", "full avg10=-1", "full avg10=101", "full avg10=x"} {
		putControl(t, leaf, "memory.pressure", data)
		require.NoError(t, readMemoryPressure(leaf, host).Check(), data)
	}
}

func TestWrapperRetryRespectsUpdatedParentCapacity(t *testing.T) {
	parent, _, leaf := memoryTree(t)
	own := filepath.Join(filepath.Dir(testWorkerGroup), daemonCgroupDirName, "a")
	ownCgroupReader = func() (string, error) { return own, nil }
	putControl(t, leaf, "memory.max", "67108864")
	putControl(t, leaf, "memory.swap.max", "0")
	putControl(t, leaf, "memory.oom.group", "1")
	putControl(t, leaf, "memory.current", "4194304")
	putControl(t, leaf, "memory.events", "oom 0\noom_kill 0")
	putControl(t, parent, "memory.high", "134217728")
	putControl(t, parent, "memory.current", "100663296")
	w := &Wrapper{cfg: WrapperConfig{InstanceUUID: "a", HardMemoryMB: 64, StartCommand: "exit 0", WorkDir: filepath.Join(t.TempDir(), "absent")}, cgroupDir: leaf, crashCount: 1}
	require.ErrorContains(t, w.startJava(), "memory.high")
	require.False(t, w.javaStarting)
	require.Nil(t, w.javaCmd)
	require.NoDirExists(t, w.cfg.WorkDir)
}

// 即使内存保护完好，已经丢失的实例 CPU 配额也不能悄悄放行下一代业务进程。
func TestWrapperCPUQuotaDriftPreventsSpawn(t *testing.T) {
	for _, tc := range []struct {
		name, cpuMax string
		hardMB       int64
		retry        bool
	}{
		{"removed", "", 64, true},
		{"unlimited", "max 100000", 64, true},
		{"loosened", "90000 100000", 64, true},
		{"smallerPeriod", "50000 50000", 64, true},
		{"invalid", "no-quota", 64, false},
		{"cpuOnly", "max 100000", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, leaf := memoryTree(t)
			ownCgroupReader = func() (string, error) {
				return filepath.Join(filepath.Dir(testWorkerGroup), daemonCgroupDirName, "a"), nil
			}
			for k, v := range map[string]string{"memory.max": "67108864", "memory.swap.max": "0", "memory.oom.group": "1", "memory.current": "0"} {
				putControl(t, leaf, k, v)
			}
			putControl(t, leaf, "memory.events", "oom 0\noom_kill 0")
			if tc.cpuMax != "" {
				putControl(t, leaf, "cpu.max", tc.cpuMax)
			}
			dir := t.TempDir()
			cfg := WrapperConfig{PIDDir: dir, InstanceUUID: "a", CPULimit: .5, HardMemoryMB: tc.hardMB, WorkDir: filepath.Join(dir, "absent"), StartCommand: "exit 0"}
			w := &Wrapper{cfg: cfg, cgroupDir: leaf}
			if tc.retry {
				w.crashCount = 1
			}
			require.ErrorContains(t, w.startJava(), "cpu.max")
			require.False(t, w.javaStarting)
			require.Nil(t, w.javaCmd)
			require.NoFileExists(t, filepath.Join(dir, "a.oom.json"))
			data, err := os.ReadFile(filepath.Join(dir, "cgroup-isolation-failures", "a.json"))
			require.NoError(t, err)
			var event cgroupIsolationFailureReceipt
			require.NoError(t, json.Unmarshal(data, &event))
			require.Equal(t, 0.5, event.CPULimit)
			require.Equal(t, "cgroup.isolate_failed", event.Action)
			require.Contains(t, event.Error, "cpu.max")
		})
	}
}

// 不因上级 CPU 限流、内存单独委托、等效周期或更严格的管理员限制而误拒绝。
func TestCPUQuotaReadbackHonorsEffectiveRate(t *testing.T) {
	parent, _, leaf := memoryTree(t)
	putControl(t, parent, "cpu.max", "12500 100000")
	putControl(t, parent, "cpu.weight", "50")
	putControl(t, parent, "cpu.stat", "nr_periods 100\nnr_throttled 99")
	require.NoError(t, verifyLaunchLimits(leaf, 0, 0))
	require.ErrorContains(t, verifyLaunchLimits(leaf, .5, 0), "cpu.max")
	for _, v := range []string{"50000 100000", "25000 50000", "40000 100000", "100000 200000"} {
		putControl(t, leaf, "cpu.max", v)
		require.NoError(t, verifyLaunchLimits(leaf, .5, 0), v)
		raw, err := os.ReadFile(filepath.Join(leaf, "cpu.max"))
		require.NoError(t, err)
		require.Equal(t, v+"\n", string(raw))
	}
	for _, v := range []string{"max 100000", "50001 100000", "1000 0", "-1 100000", "0 100000", "1000 1000001", "2000 100000 extra", "18446744073709551615 100000"} {
		putControl(t, leaf, "cpu.max", v)
		require.ErrorContains(t, verifyLaunchLimits(leaf, .5, 0), "cpu.max", v)
	}
	for _, v := range []float64{-1, .001, math.NaN(), math.Inf(1), math.MaxFloat64} {
		require.Error(t, writeCgroupLimits(leaf, v, 0))
	}
}

func TestWrapperCPUOnlyRequiresMembership(t *testing.T) {
	_, _, leaf := memoryTree(t)
	putControl(t, leaf, "cpu.max", "50000 100000")
	require.ErrorContains(t, verifyWrapperLimit(leaf, .5, 0), "不在")
	ownCgroupReader = func() (string, error) {
		return filepath.Join(filepath.Dir(testWorkerGroup), daemonCgroupDirName, "a"), nil
	}
	require.NoError(t, verifyWrapperLimit(leaf, .5, 0))
	require.ErrorContains(t, verifyWrapperLimit(leaf, .5, 64), "memory.max")
}

func TestExistingGroupWriteOnlyLimitsCannotPassPreflight(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("需要非特权账户才能验证只写权限")
	}
	_, _, leaf := memoryTree(t)
	for file, text := range map[string]string{
		"cgroup.procs": "328", "cgroup.events": "populated 1", "memory.events": "oom 0\noom_kill 0",
		"cpu.max": "50000 100000", "memory.max": "67108864", "memory.swap.max": "0", "memory.oom.group": "1",
	} {
		putControl(t, leaf, file, text)
	}
	require.NoError(t, checkExistingControls(leaf, .5, 64))
	for _, name := range []string{"cpu.max", "memory.max", "memory.swap.max", "memory.oom.group"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(leaf, name)
			original, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.Chmod(path, 0200))
			err = checkExistingControls(leaf, .5, 64)
			require.NoError(t, os.Chmod(path, 0600))
			require.ErrorIs(t, err, os.ErrPermission)
			require.ErrorContains(t, err, name)
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, original, got)
		})
	}
}
