package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// 两个平台均复用内存中的注册记录，所有系统命令都必须被模拟接管。
func mockServiceSwitch(t *testing.T, platform string, auto bool) (*mockRegistration, serviceSwitch) {
	t.Helper()
	f := mockService(t, platform)
	root := f.plan.InstallRoot
	f.component.Version = "v1"
	f.component.ProgramPath = "cp/versions/v1/" + installBinaryName("control-plane")
	f.component.AutoStart = auto
	next := f.component
	next.Version, next.ProgramPath = "v2", "cp/versions/v2/"+installBinaryName("control-plane")
	next.SHA256 = testJmctlSHA([]byte("new"))
	var err error
	f.plan, err = buildServiceRegistrationPlan(root, f.component, platform)
	require.NoError(t, err)
	to, err := buildServiceRegistrationPlan(root, next, platform)
	require.NoError(t, err)
	require.NoError(t, writeJmctlManifest(root, &jmctlManifest{
		SchemaVersion: 1, DeploymentID: deploymentID(root), ServiceScope: "system",
		Revision: 1, Components: []jmctlManifestComponent{f.component},
	}))
	require.NoError(t, os.MkdirAll(filepath.Dir(to.ProgramPath), 0o700))
	require.NoError(t, os.WriteFile(f.plan.ProgramPath, []byte("program"), 0o755))
	require.NoError(t, os.WriteFile(to.ProgramPath, []byte("new"), 0o755))
	writeSwitchFixturePlan(t, f.plan)
	if platform == "linux" {
		require.NoError(t, atomicWrite(f.unitPath, []byte(f.plan.SystemdUnit), 0o644))
	}
	f.registered, f.auto, f.env, f.imagePath = true, auto, f.plan.Environment, f.plan.scmImagePath()
	command := serviceApplyCommand
	serviceApplyCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if platform == "windows" {
			require.Equal(t, "sc.exe", name)
			require.Len(t, args, 4)
			require.Equal(t, []string{"config", f.plan.ServiceName, "binPath="}, args[:3])
			f.imagePath = args[3]
			f.mutations = append(f.mutations, args[0])
			return nil, nil
		}
		require.Equal(t, "systemctl", name)
		require.Contains(t, []string{"show", "daemon-reload"}, args[0])
		return command(ctx, name, args...)
	}
	return f, serviceSwitch{from: f.plan, to: to, registered: true}
}

func writeSwitchFixturePlan(t *testing.T, plan ServiceRegistrationPlan) {
	t.Helper()
	data, err := json.MarshalIndent(plan, "", "  ")
	require.NoError(t, err)
	require.NoError(t, atomicWrite(switchPlanPath(plan), append(data, '\n'), 0o600))
}

func checkSwitchFixture(t *testing.T, f *mockRegistration, want ServiceRegistrationPlan) {
	t.Helper()
	var got ServiceRegistrationPlan
	require.NoError(t, json.Unmarshal(readInstalledFile(t, switchPlanPath(want)), &got))
	require.Equal(t, want, got)
	if want.Platform == "linux" {
		require.Equal(t, want.SystemdUnit, string(readInstalledFile(t, want.unitPath())))
	} else if f.registered {
		require.Equal(t, want.scmImagePath(), f.imagePath)
	}
	require.Equal(t, want.AutoStart, f.auto)
	require.False(t, f.running)
}

func TestServiceSwitchPreservesStartupAndResumes(t *testing.T) {
	for _, platform := range []string{"linux", "windows"} {
		for _, auto := range []bool{true, false} {
			t.Run(platform, func(t *testing.T) {
				f, s := mockServiceSwitch(t, platform, auto)
				stale := s.from
				stale.AutoStart = !auto
				writeSwitchFixturePlan(t, stale)
				require.NoError(t, s.apply(t.Context()))
				checkSwitchFixture(t, f, s.to)
				// 服务已切换、JSON 尚未发布时续办不重复修改服务。完整续办也应无副作用。
				writeSwitchFixturePlan(t, s.from)
				require.NoError(t, s.apply(t.Context()))
				require.NoError(t, s.apply(t.Context()))
				checkSwitchFixture(t, f, s.to)
				require.Len(t, f.mutations, 1)
				s.to, s.from = s.from, s.to
				require.NoError(t, s.apply(t.Context()))
				checkSwitchFixture(t, f, s.to)
				require.Len(t, f.mutations, 2)
			})
		}
	}
}

func TestServiceSwitchRejectsConflicts(t *testing.T) {
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			f, s := mockServiceSwitch(t, platform, true)
			f.running = true
			require.ErrorContains(t, s.apply(t.Context()), "尚未停止")
			f.running = false
			f.registered = false
			require.ErrorIs(t, s.apply(t.Context()), ErrServiceTargetUnknown)
			f.registered, s.registered = true, false
			require.ErrorIs(t, s.apply(t.Context()), ErrServiceNotManaged)
			s.registered = true
			f.imagePath += " --other"
			f.unitPath += ".other"
			require.ErrorIs(t, s.apply(t.Context()), ErrServiceNotManaged)
			f.imagePath, f.unitPath = s.from.scmImagePath(), s.from.unitPath()
			checkSwitchFixture(t, f, s.from)
			if platform == "linux" {
				require.NoError(t, os.WriteFile(f.unitPath, []byte("other"), 0o644))
			} else {
				f.env = []string{"OTHER=1"}
			}
			require.ErrorIs(t, s.apply(t.Context()), ErrServiceNotManaged)
			require.Empty(t, f.mutations)
		})
		t.Run(platform+"-unregistered", func(t *testing.T) {
			f, s := mockServiceSwitch(t, platform, false)
			f.registered, s.registered = false, false
			require.NoError(t, s.apply(t.Context()))
			checkSwitchFixture(t, f, s.to)
			require.Empty(t, f.mutations)
		})
	}
}

func TestServiceSwitchCompensatesInterruptedCommand(t *testing.T) {
	for _, platform := range []string{"linux", "windows"} {
		t.Run(platform, func(t *testing.T) {
			f, s := mockServiceSwitch(t, platform, true)
			command := serviceApplyCommand
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			serviceApplyCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				out, err := command(ctx, name, args...)
				if args[0] != "show" && len(f.mutations) == 1 {
					cancel()
					return nil, context.Canceled
				}
				if args[0] == "show" && len(f.mutations) == 1 {
					out = bytes.ReplaceAll(out, []byte("NeedDaemonReload=no"), []byte("NeedDaemonReload=yes"))
				}
				return out, err
			}
			require.ErrorIs(t, s.apply(ctx), context.Canceled)
			require.Len(t, f.mutations, 2)
			checkSwitchFixture(t, f, s.from)
		})
	}
}

func TestServiceSwitchResumesPendingReload(t *testing.T) {
	f, s := mockServiceSwitch(t, "linux", false)
	command := serviceApplyCommand
	serviceApplyCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		out, err := command(ctx, name, args...)
		if len(f.mutations) == 0 {
			out = bytes.ReplaceAll(out, []byte("NeedDaemonReload=no"), []byte("NeedDaemonReload=yes"))
		}
		return out, err
	}
	require.ErrorIs(t, s.apply(t.Context()), ErrServiceNotManaged)
	require.Empty(t, f.mutations)
	require.NoError(t, atomicWrite(f.unitPath, []byte(s.to.SystemdUnit), 0o644))
	require.NoError(t, s.apply(t.Context()))
	require.Equal(t, []string{"daemon-reload"}, f.mutations)
	checkSwitchFixture(t, f, s.to)
}

func TestServiceSwitchUserUnitUsesUserManager(t *testing.T) {
	f, s := mockServiceSwitch(t, "linux", true)
	s.from.ServiceScope, s.to.ServiceScope = "user", "user"
	s.from.SystemdUnit, s.to.SystemdUnit = RenderSystemdUnit(s.from), RenderSystemdUnit(s.to)
	writeSwitchFixturePlan(t, s.from)
	require.NoError(t, atomicWrite(f.unitPath, []byte(s.from.SystemdUnit), 0o644))
	command := serviceApplyCommand
	serviceApplyCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		require.Equal(t, "--user", args[0])
		return command(ctx, name, args[1:]...)
	}
	require.NoError(t, s.apply(t.Context()))
	require.Equal(t, []string{"daemon-reload"}, f.mutations)
	checkSwitchFixture(t, f, s.to)
}

func TestServiceSwitchLeavesForeignPlanUntouched(t *testing.T) {
	f, s := mockServiceSwitch(t, "windows", true)
	command := serviceApplyCommand
	serviceApplyCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if len(f.mutations) == 0 {
			require.NoError(t, os.WriteFile(switchPlanPath(s.from), []byte("other"), 0o600))
		}
		return command(ctx, name, args...)
	}
	require.ErrorIs(t, s.apply(t.Context()), ErrServiceNotManaged)
	require.Len(t, f.mutations, 2)
	require.Equal(t, s.from.scmImagePath(), f.imagePath)
	require.Equal(t, "other", string(readInstalledFile(t, switchPlanPath(s.from))))
}

func TestServiceSwitchRefusesCompensationAfterOwnershipChange(t *testing.T) {
	f, s := mockServiceSwitch(t, "windows", true)
	command := serviceApplyCommand
	serviceApplyCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		_, err := command(ctx, name, args...)
		require.NoError(t, err)
		f.imagePath = "other-service"
		return nil, os.ErrPermission
	}
	err := s.apply(t.Context())
	require.ErrorIs(t, err, os.ErrPermission)
	require.ErrorIs(t, err, ErrServiceNotManaged)
	require.ErrorContains(t, err, "恢复失败")
	require.Len(t, f.mutations, 1)
	require.Equal(t, "other-service", f.imagePath)
	_, err = readSwitchPlan(s.from, s.from)
	require.NoError(t, err)
}

func TestServiceSwitchChecksManifestAndArtifact(t *testing.T) {
	f, s := mockServiceSwitch(t, runtime.GOOS, true)
	ctx, root := t.Context(), s.from.InstallRoot
	next := f.component
	next.ProgramPath, next.Version = "cp/versions/v2/"+installBinaryName("control-plane"), "v2"
	next.SHA256 = testJmctlSHA([]byte("new"))
	f.registered = false
	_, err := preflightUpgradeService(ctx, root, f.component)
	require.ErrorIs(t, err, ErrServiceTargetUnknown)
	f.registered = true
	other := s.from
	other.Arguments = []string{"other"}
	writeSwitchFixturePlan(t, other)
	_, err = preflightUpgradeService(ctx, root, f.component)
	require.ErrorIs(t, err, ErrServiceNotManaged)
	writeSwitchFixturePlan(t, s.from)
	_, err = preflightUpgradeService(ctx, root, f.component)
	require.NoError(t, err)
	bad := next
	bad.AutoStart = false
	require.ErrorIs(t, switchManagedServiceBinary(ctx, root, f.component, bad, true), ErrServiceNotManaged)
	bad = next
	bad.SHA256 = f.component.SHA256
	require.ErrorContains(t, switchManagedServiceBinary(ctx, root, f.component, bad, true), "校验失败")
	require.Empty(t, f.mutations)
	require.NoError(t, switchManagedServiceBinary(ctx, root, f.component, next, true))
	checkSwitchFixture(t, f, s.to)
	require.NoError(t, switchManagedServiceBinary(ctx, root, next, f.component, true))
	checkSwitchFixture(t, f, s.from)
}
