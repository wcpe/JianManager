package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/stretchr/testify/require"
)

func TestUninstallUnregisteredComponent(t *testing.T) {
	for _, role := range []string{"worker", "control-plane"} {
		t.Run(role, func(t *testing.T) {
			f, _ := offlineUpgradeFixture(t)
			saved := legacyProcesses
			t.Cleanup(func() { legacyProcesses = saved })
			legacyProcesses = func() ([]*process.Process, error) { return nil, nil }
			name := ""
			if role == "worker" {
				name = "lobby"
			}
			target, err := selectManifestComponent(f.root, f.manifest, role, name)
			require.NoError(t, err)
			path := componentConfigPath(target)
			before := readInstalledFile(t, path)
			_, err = uninstallComponent(t.Context(), target, controlFlags{preview: true})
			require.NoError(t, err)
			unchanged, err := loadJmctlManifest(f.root)
			require.NoError(t, err)
			require.Equal(t, f.manifest.Revision, unchanged.Revision)
			_, err = uninstallComponent(t.Context(), target, controlFlags{yes: true})
			require.NoError(t, err)
			m, err := loadJmctlManifest(f.root)
			require.NoError(t, err)
			c, ok := findManifestServiceComponent(m, role, name)
			require.True(t, ok)
			require.Equal(t, "detached", c.InstallPhase)
			require.False(t, c.Managed)
			require.Equal(t, before, readInstalledFile(t, path))
			require.FileExists(t, filepath.Join(f.root, c.ProgramPath))
		})
	}
}

func TestUninstallNeverGuessesUnregistered(t *testing.T) {
	f, _ := offlineUpgradeFixture(t)
	target, err := selectManifestComponent(f.root, f.manifest, "worker", "lobby")
	require.NoError(t, err)
	saved := legacyProcesses
	t.Cleanup(func() { legacyProcesses = saved })
	legacyProcesses = func() ([]*process.Process, error) { return nil, errors.New("process query unavailable") }
	attempt := func() error {
		_, err := uninstallComponent(t.Context(), target, controlFlags{yes: true})
		m, e := loadJmctlManifest(f.root)
		require.NoError(t, e)
		require.Equal(t, f.manifest.Revision, m.Revision)
		return err
	}
	require.ErrorContains(t, attempt(), "process query unavailable")
	legacyProcesses = func() ([]*process.Process, error) { return nil, nil }
	pidFile := filepath.Join(filepath.Dir(componentDataRoot(target)), "logs", "worker.pid")
	require.NoError(t, os.MkdirAll(filepath.Dir(pidFile), 0700))
	require.NoError(t, os.WriteFile(pidFile, []byte("unknown"), 0600))
	require.Error(t, attempt())
	require.NoError(t, os.Remove(pidFile))
	dir := filepath.Join(componentDataRoot(target), "var", "servers")
	require.NoError(t, os.MkdirAll(dir, 0700))
	t.Setenv("DOCKER_HOST", "tcp://engine.example.invalid:2376")
	for _, rec := range []struct{ file, content string }{
		{"incomplete.docker.json", "{}"},
		{"instances.json", `{"instances":[{"uuid":"test-node","state":"RUNNING","processType":"docker"}]}`},
		{"instances.json", `{"instances":[{"uuid":"test-node","state":"RUNNING","processType":"direct"}]}`},
		{"instances.json", "invalid"},
	} {
		file := filepath.Join(dir, rec.file)
		require.NoError(t, os.WriteFile(file, []byte(rec.content), 0600))
		require.Error(t, attempt())
		require.NoError(t, os.Remove(file))
	}
	readSCMRegistration = func(string) (scmRegistration, error) { return scmRegistration{}, ErrServicePermission }
	serviceApplyCommand = func(context.Context, string, ...string) ([]byte, error) { return nil, ErrServicePermission }
	require.ErrorIs(t, attempt(), ErrServicePermission)
}

func TestUninstallStoppedServiceRejectsLeftoverContainer(t *testing.T) {
	f, _ := offlineUpgradeFixture(t)
	target, err := selectManifestComponent(f.root, f.manifest, "worker", "lobby")
	require.NoError(t, err)
	plan, err := managedRegistrationPlan(f.root, target.Component)
	require.NoError(t, err)
	saved := checkServicePaths
	t.Cleanup(func() { checkServicePaths = saved })
	checkServicePaths = func(ServiceRegistrationPlan) error { return nil }
	readSCMRegistration = func(string) (scmRegistration, error) {
		return scmRegistration{registrationState: registrationState{Stopped: true}, ImagePath: plan.scmImagePath(), Environment: plan.Environment}, nil
	}
	serviceApplyCommand = func(_ context.Context, exe string, args ...string) ([]byte, error) {
		require.Equal(t, "systemctl", exe)
		require.Contains(t, args, "show", "不能注销仍有负载的服务")
		return []byte(fmt.Sprintf("ActiveState=inactive\nMainPID=0\nId=%s.service\nLoadState=loaded\nFragmentPath=%s\nUnitFileState=linked\nNeedDaemonReload=no\n", plan.ServiceName, plan.unitPath())), nil
	}
	lifecycleCommand = func(_ context.Context, exe string, args ...string) ([]byte, error) {
		require.Contains(t, []string{"show", "queryex"}, args[0])
		return []byte("ActiveState=inactive\nMainPID=0\nLoadState=loaded\nSTATE : 1 STOPPED\r\nPID : 0\r\n"), nil
	}
	dir := filepath.Join(componentDataRoot(target), "var", "servers")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "leftover.docker.json"), []byte("{}"), 0600))
	for _, flags := range []controlFlags{{preview: true}, {yes: true}} {
		_, err := uninstallComponent(t.Context(), target, flags)
		require.ErrorIs(t, err, errRefused)
		require.ErrorContains(t, err, "Docker")
		m, err := loadJmctlManifest(f.root)
		require.NoError(t, err)
		require.Equal(t, f.manifest.Revision, m.Revision)
	}
}
