package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRepairSystemServiceMissingProgram(t *testing.T) {
	probe, command := inspectRepairService, serviceApplyCommand
	t.Cleanup(func() { serviceApplyCommand = command })
	f := installRepairFixture(t)
	inspectRepairService = probe
	w, err := selectManifestComponent(f.root, f.manifest, "worker", "lobby")
	require.NoError(t, err)
	plan, err := managedRegistrationPlan(f.root, w.Component)
	require.NoError(t, err)
	require.NotEqual(t, "user", plan.ServiceScope)
	serviceApplyCommand = func(_ context.Context, exe string, args ...string) ([]byte, error) {
		require.Equal(t, "systemctl", exe)
		require.Equal(t, "show", args[0])
		require.Equal(t, plan.ServiceName+".service", args[1])
		return []byte(fmt.Sprintf("Id=%s.service\nLoadState=loaded\nActiveState=inactive\nMainPID=0\nFragmentPath=%s\nUnitFileState=linked\nNeedDaemonReload=no\n", plan.ServiceName, plan.unitPath())), nil
	}
	require.NoError(t, os.Remove(f.worker))
	args := []string{"--dir", f.root, "--name", "lobby", "--source", f.source}
	if os.Geteuid() != 0 {
		require.ErrorIs(t, runRepair("worker", args), ErrServicePermission)
		require.NoFileExists(t, f.worker)
		return
	}
	require.ErrorIs(t, verifyRegisteredTarget(t.Context(), f.root, w.Component), os.ErrNotExist)
	dir := filepath.Dir(f.worker)
	require.NoError(t, os.Chmod(dir, 0777))
	require.ErrorIs(t, runRepair("worker", args), ErrServicePermission)
	require.NoFileExists(t, f.worker)
	require.NoError(t, os.Chmod(dir, 0750))
	require.NoError(t, runRepair("worker", args))
	checkRepairBytes(t, f.worker, "worker")
	require.NoError(t, verifyRegisteredTarget(t.Context(), f.root, w.Component))
}

func TestRootServicePaths(t *testing.T) {
	f := mockService(t, "linux")
	p := f.plan
	data := filepath.Join(p.WorkingDirectory, "data")
	require.NoError(t, os.MkdirAll(filepath.Join(data, "etc"), 0700))
	key := filepath.Join(data, "etc", "jmctl-jwt.key")
	require.NoError(t, os.WriteFile(key, []byte("fixture"), 0600))
	if os.Geteuid() != 0 {
		// 普通用户所有的程序不能交给系统管理器以 root 启动。
		require.ErrorIs(t, validateServicePaths(p), ErrServicePermission)
		p.ServiceScope = "user"
		require.NoError(t, validateServicePaths(p))
		return
	}
	require.NoError(t, validateServicePaths(p))
	require.NoError(t, checkUnitFile(p, true))
	for _, path := range []string{p.InstallRoot, p.WorkingDirectory, filepath.Dir(p.ProgramPath), p.ProgramPath, p.Arguments[0], data, key, p.unitPath(), jmctlManifestPath(p.InstallRoot)} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.NoError(t, os.Chmod(path, info.Mode().Perm()|0o020))
		require.ErrorIs(t, validateServicePaths(p), ErrServicePermission, path)
		require.NoError(t, os.Chmod(path, info.Mode().Perm()))
	}
	require.NoError(t, validateServicePaths(p))
	require.NoError(t, os.Remove(p.unitPath()))
	require.NoError(t, os.Symlink(p.ProgramPath, p.unitPath()))
	require.ErrorIs(t, validateServicePaths(p), ErrServicePermission)
}

func TestSystemServiceExceptionalPaths(t *testing.T) {
	f := installRepairFixture(t)
	c, ok := findManifestServiceComponent(f.manifest, "worker", "lobby")
	require.True(t, ok)
	p, err := managedRegistrationPlan(f.root, c)
	require.NoError(t, err)
	if os.Geteuid() != 0 {
		require.ErrorIs(t, checkDiscardServicePaths(p), ErrServicePermission)
		return
	}
	binary := filepath.Join(p.WorkingDirectory, "bin", "mcbot")
	original := readInstalledFile(t, p.Arguments[0])
	cfg := append(original, fmt.Sprintf("\nbot_worker:\n  binary: %q\n", binary)...)
	require.NoError(t, os.WriteFile(p.Arguments[0], cfg, 0600))
	require.ErrorIs(t, checkServicePaths(p), os.ErrNotExist)
	require.NoError(t, os.MkdirAll(filepath.Dir(binary), 0700))
	require.NoError(t, os.WriteFile(binary, []byte("fixture"), 0750))
	require.ErrorContains(t, checkServicePaths(p), "mcbot")
	require.NoError(t, os.Chmod(binary, 0777))
	require.ErrorIs(t, checkServicePaths(p), ErrServicePermission)
	require.NoError(t, os.Remove(binary))
	if src := os.Getenv("JM_TEST_MCBOT_BINARY"); src != "" {
		require.NoError(t, copyLegacyFile(src, binary, nil))
		require.NoError(t, os.Chmod(binary, 0750))
		require.NoError(t, checkServicePaths(p))
		require.NoError(t, os.Chmod(binary, 0600))
		require.ErrorIs(t, checkServicePaths(p), errServiceBotImage)
		require.NoError(t, os.Remove(binary))
	}
	cfg = original
	require.NoError(t, os.Remove(p.Arguments[0]))
	require.ErrorIs(t, checkRepairServicePaths(p), os.ErrNotExist)
	restore := servicePathPolicy{restore: map[string]string{c.ConfigPath: testJmctlSHA(cfg)}, source: t.TempDir()}
	legacyWrite(t, restore.source, c.ConfigPath, string(cfg))
	require.NoError(t, checkExceptionalPaths(p, restore))
	require.NoError(t, os.WriteFile(p.Arguments[0], cfg, 0600))
	require.NoError(t, os.Remove(p.ProgramPath))
	require.NoError(t, os.Remove(f.backup))
	require.NoError(t, os.Remove(filepath.Dir(f.backup)))
	require.NoError(t, os.Remove(filepath.Dir(p.ProgramPath)))
	require.ErrorIs(t, checkRepairServicePaths(p), os.ErrNotExist)
	require.NoError(t, checkDiscardServicePaths(p))
	require.NoError(t, os.Chmod(filepath.Dir(filepath.Dir(p.ProgramPath)), 0777))
	require.ErrorIs(t, checkDiscardServicePaths(p), ErrServicePermission)
}

func TestUserServiceLifecycle(t *testing.T) {
	f := mockService(t, "linux")
	m, err := loadJmctlManifest(f.plan.InstallRoot)
	require.NoError(t, err)
	m.ServiceScope, m.Components[0].ServiceScope = "user", "user"
	require.NoError(t, writeJmctlManifest(f.plan.InstallRoot, m))
	f.plan, err = BuildServiceRegistrationPlan(m.InstallRoot, m.Components[0])
	require.NoError(t, err)
	_, err = ApplyManagedService(t.Context(), ServiceApplyRequest{Root: m.InstallRoot, Role: "cp", Action: ServiceApplyActionApply})
	require.NoError(t, err)
	require.NoError(t, verifyRegisteredTarget(t.Context(), m.InstallRoot, m.Components[0]))
	old := lifecycleCommand
	t.Cleanup(func() { lifecycleCommand = old })
	unit := serviceTarget{Name: "control-plane", Unit: f.plan.ServiceName, Managed: true, Scope: "user"}
	var operations []string
	lifecycleCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		require.Equal(t, "systemctl", name)
		require.Equal(t, "--user", args[0])
		require.Equal(t, unit.Unit, args[2])
		if args[1] == "show" {
			if f.running {
				return []byte("LoadState=loaded\nActiveState=active\nMainPID=42\n"), nil
			}
			return []byte("LoadState=loaded\nActiveState=inactive\nMainPID=0\n"), nil
		}
		operations = append(operations, args[1])
		f.running = args[1] == "start"
		return nil, nil
	}
	for _, action := range []serviceAction{serviceStart, serviceRestart, serviceStop} {
		_, err := manageService(t.Context(), unit, action, time.Second)
		require.NoError(t, err)
	}
	require.Equal(t, []string{"start", "stop", "start", "stop"}, operations)
}

func TestUserServiceLinkedFragment(t *testing.T) {
	f := mockService(t, "linux")
	f.component.ServiceScope, f.component.AutoStart = "user", true
	var err error
	f.plan, err = BuildServiceRegistrationPlan(f.plan.InstallRoot, f.component)
	require.NoError(t, err)
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	// systemd 257 报告的是 link 创建的链接本身。模拟此时和 enable 后的同一路径。
	link := filepath.Join(config, "systemd", "user", filepath.Base(f.plan.unitPath()))
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o700))
	require.NoError(t, os.Symlink(f.plan.unitPath(), link))
	f.unitPath = link
	require.NoError(t, f.apply(t, ServiceApplyActionApply))
	require.True(t, f.registered && f.auto)
	f.mutations = nil

	other := filepath.Join(t.TempDir(), filepath.Base(link))
	require.NoError(t, os.Symlink(f.plan.unitPath(), other))
	f.unitPath = other
	require.ErrorIs(t, f.apply(t, ServiceApplyActionRemove), ErrServiceNotManaged)
	f.unitPath = link
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink(other, link))
	require.ErrorIs(t, f.apply(t, ServiceApplyActionRemove), ErrServiceNotManaged)
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.WriteFile(link, []byte(f.plan.SystemdUnit), 0o644))
	require.ErrorIs(t, f.apply(t, ServiceApplyActionRemove), ErrServiceNotManaged)
	require.Empty(t, f.mutations)
}

func TestLocalCredentialInputsRejectBroadRead(t *testing.T) {
	p := mockService(t, "linux").plan
	etc := filepath.Join(p.WorkingDirectory, "data", "etc")
	require.NoError(t, os.MkdirAll(etc, 0700))
	allow := func(string, os.FileMode, bool) error { return nil }
	for _, name := range []string{"local.key", "mirror-pull.json", "mirror-pull.key", "local-enroll.json"} {
		f := filepath.Join(etc, name)
		require.NoError(t, os.WriteFile(f, []byte("fixture"), 0600))
		require.NoError(t, os.Chmod(f, 0644))
		require.Error(t, servicePathPolicy{}.checkServiceAssets(p, allow))
		require.NoError(t, os.Chmod(f, 0600))
		require.NoError(t, servicePathPolicy{}.checkServiceAssets(p, allow))
	}
}
