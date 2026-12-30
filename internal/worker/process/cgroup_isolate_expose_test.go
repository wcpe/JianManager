package process

import (
	"errors"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

func TestIsolateAdoptedWrapperSkipsWithoutFailureAudit(t *testing.T) {
	t.Run("运行期开关关闭", func(t *testing.T) {
		t.Setenv(daemon.EnvCgroupIsolation, "off")
		assertAdoptionSkipsIsolation(t)
	})
	if runtime.GOOS == "windows" {
		t.Run("Windows 无需迁移", func(t *testing.T) {
			t.Setenv(daemon.EnvCgroupIsolation, "on")
			assertAdoptionSkipsIsolation(t)
		})
	}
}

func assertAdoptionSkipsIsolation(t *testing.T) {
	t.Helper()
	f := newAdoptFixture(t)
	f.m.recoverMigrate = nil
	f.m.isolateAdoptedWrapper(adoptUUID, &daemon.PIDRecord{
		WrapperPID: adoptWrapperPID, JavaPID: adoptJavaPID, InstanceUUID: adoptUUID,
	})
	require.Zero(t, f.countAudit("cgroup.isolate_failed"))
	require.Empty(t, f.kills)
}

// 真实尝试过迁移但所有写入都失败时，存活的 wrapper 仍须触发审计。
func TestIsolateAdoptedWrapperSurfacesZeroMigration(t *testing.T) {
	f := newAdoptFixture(t)
	// 零迁移、无错误——这正是真机内核拒绝时的返回形态（错误只逐进程记在 wrapper 侧 WARN）。
	f.m.recoverMigrate = func(int, string) (daemon.CgroupMigration, error) { return daemon.CgroupMigration{}, nil }
	// wrapper 仍存活：才会留下「实例仍在单元 cgroup 内」的隐患。
	f.m.recoverPIDAlive = func(pid int) bool { return pid == adoptWrapperPID }

	rec := &daemon.PIDRecord{WrapperPID: adoptWrapperPID, JavaPID: adoptJavaPID, InstanceUUID: adoptUUID}
	f.m.isolateAdoptedWrapper(adoptUUID, rec)

	require.Equal(t, 1, f.countAudit("cgroup.isolate_failed"),
		"零迁移且进程存活必须落审计，否则「实例已无隔离保护」对 CP 完全不可见")
}

// TestIsolateAdoptedWrapperSilentWhenWrapperGone 反向边界：wrapper 已退出即无需保护，不该误报失败。
func TestIsolateAdoptedWrapperSilentWhenWrapperGone(t *testing.T) {
	f := newAdoptFixture(t)
	f.m.recoverMigrate = func(int, string) (daemon.CgroupMigration, error) { return daemon.CgroupMigration{}, nil }
	f.m.recoverPIDAlive = func(int) bool { return false }

	rec := &daemon.PIDRecord{WrapperPID: adoptWrapperPID, JavaPID: adoptJavaPID, InstanceUUID: adoptUUID}
	f.m.isolateAdoptedWrapper(adoptUUID, rec)

	require.Zero(t, f.countAudit("cgroup.isolate_failed"),
		"wrapper 已退出意味着无需保护，不是失败")
}

// TestIsolateAdoptedWrapperMigrateErrorIsAudited 迁移调用本身报错时也要落审计。
func TestIsolateAdoptedWrapperMigrateErrorIsAudited(t *testing.T) {
	f := newAdoptFixture(t)
	f.m.recoverMigrate = func(int, string) (daemon.CgroupMigration, error) {
		return daemon.CgroupMigration{}, errors.New("模拟迁移调用失败")
	}

	rec := &daemon.PIDRecord{WrapperPID: adoptWrapperPID, JavaPID: adoptJavaPID, InstanceUUID: adoptUUID}
	f.m.isolateAdoptedWrapper(adoptUUID, rec)

	require.Equal(t, 1, f.countAudit("cgroup.isolate_failed"), "迁移报错必须落审计")
}

// TestIsolateAdoptedWrapperSuccessDoesNotAuditFailure 成功迁移不得误报失败。
func TestIsolateAdoptedWrapperSuccessDoesNotAuditFailure(t *testing.T) {
	f := newAdoptFixture(t)
	f.m.recoverMigrate = func(int, string) (daemon.CgroupMigration, error) { return daemon.CgroupMigration{Protected: 2}, nil }

	rec := &daemon.PIDRecord{WrapperPID: adoptWrapperPID, JavaPID: adoptJavaPID, InstanceUUID: adoptUUID}
	f.m.isolateAdoptedWrapper(adoptUUID, rec)

	require.Zero(t, f.countAudit("cgroup.isolate_failed"), "成功迁移不得落失败审计")
}
