//go:build linux

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// injectCgroupFS 把 cgroup 挂载点与「自身 cgroup」读数替换为假值，使测试可以完整验证迁移写路径，
// **不触碰真实 cgroup 层级**（真机上这是生产 Worker 的 cgroup，测试绝不能真迁移）。
func injectCgroupFS(t *testing.T, mountRoot, ownCgroup string) {
	t.Helper()
	oldRoot, oldReader := cgroupMountRoot, ownCgroupReader
	cgroupMountRoot = mountRoot
	ownCgroupReader = func() (string, error) { return ownCgroup, nil }
	t.Cleanup(func() { cgroupMountRoot, ownCgroupReader = oldRoot, oldReader })
}

// TestDaemonCgroupRootDerivation 锁定「Worker 单元 cgroup → 隔离根」的推导与全部保守边界。
func TestDaemonCgroupRootDerivation(t *testing.T) {
	const workerUnit = "/user.slice/user-1000.slice/user@1000.service/app.slice/jm-prod-worker.service"
	cases := []struct {
		name string
		own  string
		want string
		ok   bool
	}{
		{"用户会话内 service 单元", workerUnit,
			"/user.slice/user-1000.slice/user@1000.service/app.slice/" + daemonCgroupDirName, true},
		{"系统级 service 单元", "/system.slice/jianmanager-worker.service",
			"/system.slice/" + daemonCgroupDirName, true},
		{"已在隔离目录内（幂等判断）", "/user.slice/user-1000.slice/user@1000.service/app.slice/" + daemonCgroupDirName + "/inst-1", "", false},
		{"session scope（手工前台运行）", "/user.slice/user-1000.slice/user@1000.service/session-3.scope", "", false},
		{"容器内 cgroup 根", "/", "", false},
		{"空路径", "", "", false},
		{"相对路径", "user.slice/x.service", "", false},
		{"非 service 末段", "/system.slice/jianmanager-worker.slice", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := DaemonCgroupRoot(c.own)
			assert.Equal(t, c.ok, ok)
			if c.ok {
				assert.Equal(t, c.want, got)
			}
		})
	}
}

// TestDaemonCgroupDirFor 锁定叶目录拼接：两种自身形态（Worker 单元 / 已隔离）都能推出同一实例目录。
func TestDaemonCgroupDirFor(t *testing.T) {
	const unit = "/user.slice/user-1000.slice/user@1000.service/app.slice/jm-prod-worker.service"
	dir, ok := DaemonCgroupDirFor(unit, "inst-1")
	require.True(t, ok)
	assert.Equal(t, "/user.slice/user-1000.slice/user@1000.service/app.slice/"+daemonCgroupDirName+"/inst-1", dir)

	// 自身已在隔离目录内：返回自身（wrapper 退出时据此清理自己的目录）。
	same, ok := DaemonCgroupDirFor(dir, "inst-1")
	require.True(t, ok)
	assert.Equal(t, dir, same)

	// 无 UUID 一律不迁移。
	_, ok = DaemonCgroupDirFor(unit, "")
	assert.False(t, ok)
}

func TestCgroupPathContains(t *testing.T) {
	assert.True(t, cgroupPathContains("/user.slice/jianmanager-daemons/inst", "/user.slice/jianmanager-daemons"))
	assert.True(t, cgroupPathContains("/user.slice/jianmanager-daemons", "/user.slice/jianmanager-daemons"))
	assert.False(t, cgroupPathContains("/user.slice/jianmanager-daemons-other", "/user.slice/jianmanager-daemons"))
}

func TestWriteCgroupIsolationFailureReceipt(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, writeCgroupIsolationFailureReceipt(dir, "inst/a", 1.5, 2048, errors.New("permission denied")))
	receipt := filepath.Join(dir, "cgroup-isolation-failures", "inst_a.json")
	raw, err := os.ReadFile(receipt)
	require.NoError(t, err)
	var got cgroupIsolationFailureReceipt
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, "cgroup.isolate_failed", got.Action)
	assert.Equal(t, "inst/a", got.InstanceUUID)
	assert.Equal(t, "permission denied", got.Error)
	assert.Equal(t, 1.5, got.CPULimit)
	assert.Equal(t, int64(2048), got.MemLimitMB)
	assert.False(t, got.OccurredAt.IsZero())
}

// TestCgroupIsolationEnabledByEnv 锁定运行期逃生开关的取值口径（默认开启）。
func TestCgroupIsolationEnabledByEnv(t *testing.T) {
	for _, off := range []string{"0", "false", "FALSE", "no", "off", "Off", "disabled", " 0 "} {
		t.Setenv(EnvCgroupIsolation, off)
		assert.False(t, CgroupIsolationEnabled(), "%q 应关闭隔离", off)
	}
	for _, on := range []string{"", "1", "true", "yes", "on", "anything"} {
		t.Setenv(EnvCgroupIsolation, on)
		assert.True(t, CgroupIsolationEnabled(), "%q 应保持隔离开启", on)
	}
}

// TestEscapeWorkerUnitCgroupWritesSelfPID 验证自迁动作的写路径：建隔离目录并把自身 PID 写进 cgroup.procs。
// 用假挂载点，故不会真迁移测试进程。
func TestEscapeWorkerUnitCgroupWritesSelfPID(t *testing.T) {
	root := t.TempDir()
	const unit = "/user.slice/user-1000.slice/user@1000.service/app.slice/jm-lab-worker.service"
	injectCgroupFS(t, root, unit)

	dir, err := EscapeWorkerUnitCgroup("inst-escape")
	require.NoError(t, err)
	want := filepath.Join(root, "/user.slice/user-1000.slice/user@1000.service/app.slice", daemonCgroupDirName, "inst-escape")
	require.Equal(t, want, dir)

	raw, err := os.ReadFile(filepath.Join(want, "cgroup.procs"))
	require.NoError(t, err)
	assert.Equal(t, strconv.Itoa(os.Getpid()), strings.TrimSpace(string(raw)))
}

// TestEscapeWorkerUnitCgroupSkipsNonServiceCgroup 验证保守边界：非 service 单元（手工前台/容器/scope）
// 一律不迁移——此时不存在「重启单元连坐」的问题面，且越权迁移只会带来风险。
func TestEscapeWorkerUnitCgroupSkipsNonServiceCgroup(t *testing.T) {
	root := t.TempDir()
	injectCgroupFS(t, root, "/user.slice/user-1000.slice/user@1000.service/session-3.scope")

	dir, err := EscapeWorkerUnitCgroup("inst-escape")
	require.NoError(t, err)
	assert.Empty(t, dir)
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, entries, "非 service 单元不得创建任何 cgroup 目录")
}

// TestEscapeWorkerUnitCgroupDisabledByEnv 验证开关关闭时不动系统。
func TestEscapeWorkerUnitCgroupDisabledByEnv(t *testing.T) {
	root := t.TempDir()
	injectCgroupFS(t, root, "/user.slice/user-1000.slice/user@1000.service/app.slice/jm-lab-worker.service")
	t.Setenv(EnvCgroupIsolation, "off")

	dir, err := EscapeWorkerUnitCgroup("inst-escape")
	require.NoError(t, err)
	assert.Empty(t, dir)
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestConfigureCgroupLimitsWritesHardLimits(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"cpu.max", "memory.max", "memory.oom.group", "memory.swap.max"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o644))
	}

	hardMB, err := cgroupMemoryLimitMB(2048)
	require.NoError(t, err)
	require.NoError(t, writeCgroupLimits(dir, 1.5, hardMB))

	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		return strings.TrimSpace(string(raw))
	}
	assert.Equal(t, "150000 100000", read("cpu.max"))
	assert.Equal(t, "2684354560", read("memory.max"))
	assert.Equal(t, "1", read("memory.oom.group"))
	assert.Equal(t, "0", read("memory.swap.max"))
}

func TestCgroupMemoryLimitMBAddsTwentyFivePercentHeadroom(t *testing.T) {
	for _, tc := range []struct {
		input int64
		want  int64
	}{
		{input: 1536, want: 1920},
		{input: 2048, want: 2560},
		{input: 6144, want: 7680},
		{input: 8192, want: 10240},
	} {
		got, err := cgroupMemoryLimitMB(tc.input)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got)
	}
}

func TestConfigureCgroupLimitsRejectsInvalidValues(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"cpu.max", "memory.max", "memory.oom.group", "memory.swap.max"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o644))
	}
	assert.Error(t, writeCgroupLimits(dir, -0.1, 1024))
	assert.Error(t, writeCgroupLimits(dir, 1, -1))
}

func TestEnableCgroupControllersWritesMissingControllers(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cgroup.subtree_control"), []byte("pids\n"), 0o644))

	require.NoError(t, enableCgroupControllers(dir, true, true))
	raw, err := os.ReadFile(filepath.Join(dir, "cgroup.subtree_control"))
	require.NoError(t, err)
	assert.Equal(t, "+cpu +memory", strings.TrimSpace(string(raw)))
}

func TestMigratePIDTreeToCgroupDistinguishesSkippedFromDenied(t *testing.T) {
	t.Setenv(EnvCgroupIsolation, "on")
	const instance = "adopt-test"
	const unit = "/system.slice/test-worker.service"
	t.Run("非服务单元不迁移", func(t *testing.T) {
		root := t.TempDir()
		injectCgroupFS(t, root, "/user.slice/session.scope")
		result, err := MigratePIDTreeToCgroup(os.Getpid(), instance)
		require.NoError(t, err)
		require.Equal(t, CgroupMigration{Skipped: true}, result)
		entries, err := os.ReadDir(root)
		require.NoError(t, err)
		require.Empty(t, entries)
	})
	t.Run("目标拒绝写入仍算实际尝试", func(t *testing.T) {
		root := t.TempDir()
		injectCgroupFS(t, root, unit)
		dir, ok := DaemonCgroupDirFor(unit, instance)
		require.True(t, ok)
		// 用目录占住写入目标，即使以特权用户执行也能确定性地拒绝写入。
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir, "cgroup.procs"), 0o755))
		result, err := MigratePIDTreeToCgroup(os.Getpid(), instance)
		require.NoError(t, err)
		require.False(t, result.Skipped)
		require.Zero(t, result.Protected)
	})
	t.Run("目录创建失败保留错误", func(t *testing.T) {
		root := t.TempDir()
		injectCgroupFS(t, root, unit)
		require.NoError(t, os.WriteFile(filepath.Join(root, "system.slice"), nil, 0o600))
		result, err := MigratePIDTreeToCgroup(os.Getpid(), instance)
		require.Error(t, err)
		require.False(t, result.Skipped)
	})
}

// TestMigratePIDTreeToCgroupMovesDescendants 验证接管路径的迁移范围：wrapper 与其 java 是两棵进程组，
// 只迁 wrapper 会漏掉 java——故必须按 PPID 链枚举后代一并迁移。
func TestMigratePIDTreeToCgroupMovesDescendants(t *testing.T) {
	if os.Getenv("JM_TEST_NO_FORK") != "" {
		t.Skip("环境要求禁止 fork")
	}
	root := t.TempDir()
	injectCgroupFS(t, root, "/user.slice/user-1000.slice/user@1000.service/app.slice/jm-lab-worker.service")

	// 造一棵真进程树：父（替身 wrapper）→ 子（替身 java）。子进程继承父进程 cgroup 的时机在 fork，
	// 此处只验证「枚举 + 写 cgroup.procs」这一步，故用假挂载点承接写入。
	// 让子进程阻塞在专用管道。父进程报告其 PID 后再枚举，测试结束关闭管道并回收整棵树。
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	// t.Context 会在 Cleanup 前取消，故在本函数返回前主动收尾。
	defer cancel()
	child := exec.CommandContext(ctx, "sh", "-c", `exec 3<&0; (read -r done <&3 || :) & echo "$!"; wait`)
	release, err := child.StdinPipe()
	require.NoError(t, err)
	ready, err := child.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, child.Start())
	defer func() {
		assert.NoError(t, release.Close())
		assert.NoError(t, child.Wait())
	}()
	var pid int
	_, err = fmt.Fscan(ready, &pid)
	require.NoError(t, err)
	descendants := descendantsOf(child.Process.Pid)
	require.Equal(t, []int{pid}, descendants, "必须找到替身 wrapper 报告的直接后代")

	result, err := MigratePIDTreeToCgroup(child.Process.Pid, "inst-adopt")
	require.NoError(t, err)
	require.False(t, result.Skipped)
	// 只迁 root 会让 java 留在会被连坐的 cgroup 里——故本条锁定「root + 全部后代」都被迁。
	// 注：假挂载点是普通目录，多次 write 会因文件偏移互相覆盖（真实 cgroupfs 的 cgroup.procs 每次
	// write 都是一条独立迁移指令，无此语义），故这里以迁移计数为判据；真实 cgroup 上的成员归属由
	// process 包的端到端用例（cgroup 级 SIGTERM 后 wrapper 与 java 仍存活）出具证据。
	assert.Equal(t, 1+len(descendants), result.Protected, "wrapper 与其后代必须一并迁移")

	dir := filepath.Join(root, "/user.slice/user-1000.slice/user@1000.service/app.slice",
		daemonCgroupDirName, "inst-adopt")
	st, err := os.Stat(dir)
	require.NoError(t, err)
	assert.True(t, st.IsDir())
}

// TestSweepEmptyDaemonCgroupDirsOnlyEmpty 验证启动清扫只删空目录（被 kill -9 的 wrapper 留下的空壳）。
func TestSweepEmptyDaemonCgroupDirsOnlyEmpty(t *testing.T) {
	root := t.TempDir()
	injectCgroupFS(t, root, "/user.slice/user-1000.slice/user@1000.service/app.slice/jm-lab-worker.service")
	rootDir := filepath.Join(root, "/user.slice/user-1000.slice/user@1000.service/app.slice", daemonCgroupDirName)
	require.NoError(t, os.MkdirAll(filepath.Join(rootDir, "empty-uuid"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(rootDir, "live-uuid"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(rootDir, "live-uuid", "cgroup.procs"), []byte("1\n"), 0o644))

	SweepEmptyDaemonCgroupDirs()

	_, err := os.Stat(filepath.Join(rootDir, "empty-uuid"))
	assert.True(t, os.IsNotExist(err), "空目录应被清扫")
	_, err = os.Stat(filepath.Join(rootDir, "live-uuid"))
	assert.NoError(t, err, "仍有进程在册的目录不得被删")
}

// TestRemoveDaemonCgroupDirKeepsNonEmpty 验证退出清理遇到非空目录（java 仍在其中）时保持不动。
func TestRemoveDaemonCgroupDirKeepsNonEmpty(t *testing.T) {
	root := t.TempDir()
	injectCgroupFS(t, root, "/user.slice/user-1000.slice/user@1000.service/app.slice/jm-lab-worker.service")
	dir, ok := DaemonCgroupDirFor("/user.slice/user-1000.slice/user@1000.service/app.slice/jm-lab-worker.service", "inst-1")
	require.True(t, ok)
	fsDir := filepath.Join(root, dir)
	require.NoError(t, os.MkdirAll(fsDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fsDir, "cgroup.procs"), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o644))

	RemoveDaemonCgroupDir("inst-1")
	_, err := os.Stat(fsDir)
	assert.NoError(t, err, "目录非空时不得强删")

	// 清空后即可回收（含空的根目录）。
	require.NoError(t, os.Remove(filepath.Join(fsDir, "cgroup.procs")))
	RemoveDaemonCgroupDir("inst-1")
	_, err = os.Stat(fsDir)
	assert.True(t, os.IsNotExist(err), "目录已空应被回收")
}

// TestWorkerUnitNameFromCgroup 锁定「从自身 cgroup 路径反推 systemd 单元名」的推导。
//
// 用途（2026-10-09 事故的启动自检）：Worker 需知道自己跑在哪个单元里，才能查到该单元的
// KillMode 并告警「重启会连坐杀掉全部实例」。仅靠 `systemctl show <name>` 不可行——查不存在的
// 单元会返回默认值 control-group 且 exit=0（静默误报），故必须先由 cgroup 路径确定真实单元名。
func TestWorkerUnitNameFromCgroup(t *testing.T) {
	cases := []struct {
		name string
		own  string
		want string
		ok   bool
	}{
		{"用户级 service 单元", "/user.slice/user-1000.slice/user@1000.service/app.slice/jm-prod-worker.service",
			"jm-prod-worker.service", true},
		{"系统级 service 单元", "/system.slice/jianmanager-worker.service",
			"jianmanager-worker.service", true},
		{"带 nice/ionice 的 transient 单元（真机形态）",
			"/user.slice/user-1000.slice/user@1000.service/jm.slice/jm-logs.slice/jm-worker-node-main.service",
			"jm-worker-node-main.service", true},
		{"已在隔离目录内（自身单元仍是 Worker 单元）",
			"/user.slice/user-1000.slice/user@1000.service/app.slice/jianmanager-daemons/inst-1", "", false},
		{"非 service（scope/session）", "/user.slice/user-0.slice/session-3.scope", "", false},
		{"cgroup 根", "/", "", false},
		{"空路径", "", "", false},
		{"相对路径", "user.slice/foo.service", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := WorkerUnitNameFromCgroup(c.own)
			assert.Equal(t, c.ok, ok)
			assert.Equal(t, c.want, got)
		})
	}
}

// TestKillModeProtectsDaemonSubtree 锁定「哪些 KillMode 取值能让 daemon 子树活过单元重启」。
//
// systemd 语义（`man systemd.kill`）：
//   - process / none        → 只对主进程发信号（或完全不发）⇒ 子树存活，**有**保护；
//   - control-group（默认） → 向单元 cgroup 内全部进程发 KillSignal ⇒ 子树被杀，无保护；
//   - mixed                 → 对主进程发 KillSignal 后，对其余进程发 SIGKILL ⇒ 子树被杀，无保护。
//
// 真机事故：实际单元是手工 systemd-run 创建的 transient 单元（未带 KillMode），落到默认
// control-group，restart 时 13 个 wrapper + java 全部被 SIGTERM。
func TestKillModeProtectsDaemonSubtree(t *testing.T) {
	cases := []struct {
		killMode string
		want     bool
	}{
		{"process", true},
		{"none", true},
		{"control-group", false},
		{"mixed", false},
		{"PROCESS", true},   // systemd 取值大小写不敏感
		{" Process ", true}, // 容忍空白
		{"", false},         // 未知/空：按最危险处理，宁可告警
		{"bogus", false},    // 未知取值：同上
	}
	for _, c := range cases {
		t.Run(c.killMode, func(t *testing.T) {
			assert.Equal(t, c.want, KillModeProtectsDaemonSubtree(c.killMode))
		})
	}
}

// TestWarnIfUnitKillModeUnprotected 锁定启动自检的判定与「失败即静默」边界。
//
// 背景（2026-10-09 真机事故）：实际运行的 Worker 单元是手工 systemd-run 创建的 transient 单元，
// 未带 KillMode，落到默认 control-group；而该机 13 个实例因源单元归 root 无法运行期隔离，
// KillMode 是唯一防线。代码改不了别人创建的单元属性，但必须让「重启会打死全部服务器」不再沉默。
func TestWarnIfUnitKillModeUnprotected(t *testing.T) {
	const ownCgroup = "/user.slice/user-1000.slice/user@1000.service/app.slice/jm-prod-worker.service"

	withSeams := func(t *testing.T, own string, readErr error, killMode string, readOK bool) *[]string {
		t.Helper()
		called := &[]string{}
		oldOwn, oldReader := ownCgroupReader, workerUnitKillModeReader
		ownCgroupReader = func() (string, error) { return own, readErr }
		workerUnitKillModeReader = func(unit string, isUser bool) (string, bool) {
			*called = append(*called, unit)
			return killMode, readOK
		}
		t.Cleanup(func() { ownCgroupReader, workerUnitKillModeReader = oldOwn, oldReader })
		return called
	}

	t.Run("无保护时查询该单元（触发告警）", func(t *testing.T) {
		called := withSeams(t, ownCgroup, nil, "control-group", true)
		WarnIfUnitKillModeUnprotected()
		require.Equal(t, []string{"jm-prod-worker.service"}, *called,
			"应拿 cgroup 推导出的真实单元名去查（否则查不存在单元会返回默认值而误判）")
	})

	t.Run("有保护时不告警但仍记录", func(t *testing.T) {
		withSeams(t, ownCgroup, nil, "process", true)
		WarnIfUnitKillModeUnprotected() // 不 panic、不阻断即可
	})

	t.Run("非 service 单元（前台/容器）静默跳过", func(t *testing.T) {
		called := withSeams(t, "/user.slice/user-0.slice/session-3.scope", nil, "control-group", true)
		WarnIfUnitKillModeUnprotected()
		require.Empty(t, *called, "非 service 单元不存在连坐问题面，不该去查 KillMode")
	})

	t.Run("读自身 cgroup 失败静默跳过", func(t *testing.T) {
		called := withSeams(t, "", errors.New("cgroup v1"), "control-group", true)
		WarnIfUnitKillModeUnprotected()
		require.Empty(t, *called)
	})

	t.Run("KillMode 查询失败静默跳过（不误报）", func(t *testing.T) {
		withSeams(t, ownCgroup, nil, "", false)
		WarnIfUnitKillModeUnprotected() // ok=false 时不得把空值当无保护
	})

	t.Run("隔离被显式关闭时不告警（前提已不成立）", func(t *testing.T) {
		called := withSeams(t, ownCgroup, nil, "control-group", true)
		t.Setenv(EnvCgroupIsolation, "0")
		WarnIfUnitKillModeUnprotected()
		require.Empty(t, *called, "隔离关闭时 KillMode 不再是唯一防线，避免误导性告警")
	})
}

// TestParseSystemctlProps 锁定 systemctl 输出解析**不依赖行的顺序**。
//
// 为什么单独钉住（2026-10-09 实现期实测）：`systemctl show -p A -p B --value` 的输出顺序
// 与 `-p` 书写顺序**无关**（实测按属性名排序：请求 `-p LoadState -p KillMode` 返回
// `process\nloaded`，即 KillMode 在前）。若按位置取值，会把 KillMode 误当 LoadState，
// 于是 `LoadState == "loaded"` 恒不成立、自检**静默失效**——恰好是本次要消灭的那类沉默。
func TestParseSystemctlProps(t *testing.T) {
	t.Run("真实形态：KillMode 在前 LoadState 在后", func(t *testing.T) {
		props := parseSystemctlProps("KillMode=process\nLoadState=loaded\n")
		assert.Equal(t, "process", props["KillMode"])
		assert.Equal(t, "loaded", props["LoadState"])
	})

	t.Run("反向顺序同样正确", func(t *testing.T) {
		props := parseSystemctlProps("LoadState=loaded\nKillMode=control-group\n")
		assert.Equal(t, "control-group", props["KillMode"])
		assert.Equal(t, "loaded", props["LoadState"])
	})

	t.Run("容忍空行与无等号行", func(t *testing.T) {
		props := parseSystemctlProps("\nKillMode=mixed\nnot-a-property\n\n")
		assert.Equal(t, "mixed", props["KillMode"])
		assert.Len(t, props, 1)
	})

	t.Run("空输出得空映射", func(t *testing.T) {
		assert.Empty(t, parseSystemctlProps(""))
	})
}

func TestCgroupColdCreatesRootBeforeEnabling(t *testing.T) {
	root := t.TempDir()
	injectCgroupFS(t, root, "/app.slice/worker.service")
	t.Setenv(EnvCgroupIsolation, "1")
	// 普通目录没有内核提供的控制器文件。失败也应发生在创建父目录之后、迁入之前。
	_, err := EscapeWorkerUnitCgroupWithLimits("first", 0, 64)
	require.Error(t, err)
	require.DirExists(t, filepath.Join(root, "app.slice", daemonCgroupDirName))
	require.NoFileExists(t, filepath.Join(root, "app.slice", daemonCgroupDirName, "first", "cgroup.procs"))
}

func TestCgroupNeverRetuneLiveLeaf(t *testing.T) {
	root := t.TempDir()
	injectCgroupFS(t, root, "/app.slice/worker.service")
	t.Setenv(EnvCgroupIsolation, "1")
	leaf := filepath.Join(root, "app.slice", daemonCgroupDirName, "active")
	require.NoError(t, os.MkdirAll(leaf, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(leaf), "cgroup.subtree_control"), []byte("memory"), 0644))
	for k, v := range map[string]string{"cgroup.events": "populated 1\nfrozen 0\n", "cgroup.procs": "232\n", "memory.max": "1073741824", "cpu.max": "25000 100000"} {
		require.NoError(t, os.WriteFile(filepath.Join(leaf, k), []byte(v), 0644))
	}
	_, err := EscapeWorkerUnitCgroupWithLimits("active", 0, 64)
	assert.Error(t, err)
	for k, v := range map[string]string{"cgroup.procs": "232\n", "memory.max": "1073741824", "cpu.max": "25000 100000"} {
		data, e := os.ReadFile(filepath.Join(leaf, k))
		require.NoError(t, e)
		assert.Equal(t, v, string(data))
	}
}
