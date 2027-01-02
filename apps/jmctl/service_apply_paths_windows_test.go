package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSCMPathTrustChecksRealObjects(t *testing.T) {
	f := mockService(t, "windows")
	p := f.plan
	etc := filepath.Join(p.WorkingDirectory, "data", "etc")
	require.NoError(t, os.MkdirAll(etc, 0700))
	key := filepath.Join(etc, "jmctl-jwt.key")
	require.NoError(t, os.WriteFile(key, []byte("fixture"), 0600))
	// 真实临时目录可能带有共享写权限。用独立的权限判定函数逐项模拟可信目录和漂移。
	if err := validateServicePaths(p); err != nil {
		require.ErrorIs(t, err, ErrServicePermission)
	}
	allow := func(string, bool) string { return "" }
	require.NoError(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow))
	for _, deny := range []string{filepath.Dir(p.InstallRoot), p.InstallRoot, p.WorkingDirectory,
		filepath.Dir(p.ProgramPath), p.ProgramPath, p.Arguments[0], jmctlManifestPath(p.InstallRoot), etc, key} {
		block := func(path string, ancestor bool) string {
			require.Equal(t, !pathWithinJmctlRoot(p.InstallRoot, path), ancestor)
			if path == deny {
				return "acl-owner"
			}
			return ""
		}
		err := checkSCMPathsWithPolicy(p, servicePathPolicy{}, block)
		require.ErrorIs(t, err, ErrServicePermission, deny)
		require.ErrorContains(t, err, "[acl-owner] Windows 系统服务路径的所有者或写权限不可信，请由管理员在受保护目录安装: "+deny)
		require.ErrorIs(t, checkSCMPathsWithPolicy(p, servicePathPolicy{repair: true}, block), ErrServicePermission, deny)
	}
	require.NoError(t, os.Remove(p.ProgramPath))
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow), os.ErrNotExist)
	require.NoError(t, checkSCMPathsWithPolicy(p, servicePathPolicy{repair: true}, allow))
	require.NoError(t, os.Remove(p.Arguments[0]))
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, servicePathPolicy{repair: true}, allow), os.ErrNotExist)
}

func TestSCMWorkerActualBinary(t *testing.T) {
	f := installRepairFixture(t)
	c, ok := findManifestServiceComponent(f.manifest, "worker", "lobby")
	require.True(t, ok)
	p, err := managedRegistrationPlan(f.root, c)
	require.NoError(t, err)
	allow := func(string, bool) string { return "" }
	require.NoError(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow))
	path := filepath.Join(p.WorkingDirectory, "bin", "mcbot.exe")
	original := readInstalledFile(t, p.Arguments[0])
	servers := filepath.Join(p.WorkingDirectory, "data", "var", "servers")
	require.NoError(t, os.MkdirAll(servers, 0700))
	other := fmt.Sprintf("\nservers_dir: %q\n", t.TempDir())
	require.NoError(t, os.WriteFile(p.Arguments[0], append(original, other...), 0600))
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow), ErrServiceNotManaged)
	config := func(key, value string) {
		extra := fmt.Sprintf("\n%s:\n  binary: %q\n", key, value)
		require.NoError(t, os.WriteFile(p.Arguments[0], append(original, extra...), 0600))
	}
	for _, key := range []string{"bot_worker", "Bot_Worker"} {
		config(key, filepath.Join(t.TempDir(), "mcbot.exe"))
		require.Error(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow))
	}
	config("bot_worker", path)
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow), os.ErrNotExist)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, nil, 0700))
	require.ErrorContains(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow), "mcbot")
	require.NoError(t, os.WriteFile(path, []byte("fixture"), 0700))
	require.ErrorContains(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow), "mcbot")
	id := filepath.Join(p.WorkingDirectory, "data", "etc", "node-identity.json")
	require.NoError(t, os.WriteFile(id, []byte("{}"), 0600))
	for _, denied := range []string{path, filepath.Dir(path), id, servers} {
		if denied == id {
			require.NoError(t, os.Remove(path))
			require.NoError(t, os.WriteFile(p.Arguments[0], original, 0600))
		}
		block := func(candidate string, _ bool) string {
			if candidate == denied {
				return "acl-owner"
			}
			return ""
		}
		require.ErrorIs(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, block), ErrServicePermission, denied)
	}
	if src := os.Getenv("JM_TEST_MCBOT_BINARY"); src != "" {
		config("bot_worker", path)
		require.NoError(t, copyLegacyFile(src, path, nil))
		require.NoError(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow))
		require.NoError(t, os.WriteFile(path, []byte("replaced"), 0700))
		require.ErrorContains(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow), "mcbot")
	}
}

func TestSCMRestoreNeedsRegisteredSnapshot(t *testing.T) {
	f := installRepairFixture(t)
	c, ok := findManifestServiceComponent(f.manifest, "control-plane", "")
	require.True(t, ok)
	p, err := managedRegistrationPlan(f.root, c)
	require.NoError(t, err)
	allow := func(string, bool) string { return "" }
	etc := filepath.Join(f.root, "cp", "data", "etc")
	key := filepath.Join(etc, "jmctl-jwt.key")
	snapshot := map[string]string{c.ConfigPath: testJmctlSHA(readInstalledFile(t, p.Arguments[0]))}
	policy := servicePathPolicy{restore: snapshot}
	require.NoError(t, os.Remove(p.Arguments[0]))
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow), os.ErrNotExist)
	require.NoError(t, checkSCMPathsWithPolicy(p, policy, allow))
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, policy, func(path string, _ bool) string {
		if path == p.WorkingDirectory {
			return "acl-owner"
		}
		return ""
	}), ErrServicePermission)
	digest := testJmctlSHA(readInstalledFile(t, key))
	require.NoError(t, os.Remove(key))
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, policy, allow), os.ErrNotExist)
	require.NoError(t, os.Remove(etc))
	snapshot["cp/data/etc/jmctl-jwt.key"] = digest
	require.NoError(t, checkSCMPathsWithPolicy(p, policy, allow))
	require.NoError(t, os.Remove(p.ProgramPath))
	snapshot[c.ProgramPath] = c.SHA256
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, policy, allow), os.ErrNotExist)
}

func TestSCMBrokenBotBlocksActivationOnly(t *testing.T) {
	f := installRepairFixture(t)
	c, ok := findManifestServiceComponent(f.manifest, "worker", "lobby")
	require.True(t, ok)
	p, err := managedRegistrationPlan(f.root, c)
	require.NoError(t, err)
	path := filepath.Join(p.WorkingDirectory, "bin", "mcbot.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte("replaced"), 0700))
	config := append(readInstalledFile(t, p.Arguments[0]), fmt.Sprintf("\nbot_worker:\n  binary: %q\n", path)...)
	require.NoError(t, os.WriteFile(p.Arguments[0], config, 0600))
	oldRead, oldCheck, oldCommand := readSCMRegistration, checkServicePaths, serviceApplyCommand
	t.Cleanup(func() {
		readSCMRegistration, checkServicePaths, serviceApplyCommand = oldRead, oldCheck, oldCommand
	})
	checkServicePaths = func(plan ServiceRegistrationPlan) error {
		return checkSCMPathsWithPolicy(plan, servicePathPolicy{}, func(string, bool) string { return "" })
	}
	registered := true
	readSCMRegistration = func(name string) (scmRegistration, error) {
		require.Equal(t, p.ServiceName, name)
		if !registered {
			return scmRegistration{}, ErrServiceTargetUnknown
		}
		return scmRegistration{registrationState: registrationState{Stopped: true}, ImagePath: p.scmImagePath(), Environment: p.Environment}, nil
	}
	serviceApplyCommand = func(_ context.Context, exe string, args ...string) ([]byte, error) {
		require.Equal(t, "sc.exe", exe)
		require.Equal(t, []string{"delete", p.ServiceName}, args)
		registered = false
		return nil, nil
	}
	ctx := t.Context()
	for _, action := range []serviceAction{serviceStart, serviceRestart, "enable"} {
		require.ErrorIs(t, verifyServiceAction(ctx, f.root, c, action), errServiceBotImage)
	}
	req := ServiceApplyRequest{Root: f.root, Role: "worker", Worker: "lobby", Action: ServiceApplyActionApply}
	_, err = ApplyManagedService(ctx, req)
	require.ErrorIs(t, err, errServiceBotImage)
	_, err = preflightUpgradeService(ctx, f.root, c)
	require.ErrorIs(t, err, errServiceBotImage)
	require.NoError(t, verifyServiceAction(ctx, f.root, c, serviceStop))
	require.NoError(t, verifyRegisteredTarget(ctx, f.root, c))
	_, err = queryRepairRegistration(ctx, p)
	require.NoError(t, err)
	source := t.TempDir()
	legacyWrite(t, source, c.ConfigPath, string(config))
	_, err = inspectRestoreRegistration(ctx, f.root, c, map[string]string{c.ConfigPath: testJmctlSHA(config)}, source)
	require.NoError(t, err)
	req.Action = ServiceApplyActionRemove
	_, err = ApplyManagedService(ctx, req)
	require.NoError(t, err)
	require.False(t, registered)
}

func TestSCMDiscardNeedsTrustedVersionsDirectory(t *testing.T) {
	f := installRepairFixture(t)
	c, ok := findManifestServiceComponent(f.manifest, "control-plane", "")
	require.True(t, ok)
	p, err := managedRegistrationPlan(f.root, c)
	require.NoError(t, err)
	allow := func(string, bool) string { return "" }
	require.NoError(t, os.Remove(p.ProgramPath))
	require.NoError(t, os.Remove(filepath.Dir(p.ProgramPath)))
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, servicePathPolicy{repair: true}, allow), os.ErrNotExist)
	discard := servicePathPolicy{discard: true}
	require.NoError(t, checkSCMPathsWithPolicy(p, discard, allow))
	versions := filepath.Dir(filepath.Dir(p.ProgramPath))
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, discard, func(path string, _ bool) string {
		if path == versions {
			return "acl-owner"
		}
		return ""
	}), ErrServicePermission)
	require.NoError(t, os.Remove(versions))
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, discard, allow), os.ErrNotExist)
}

func TestSCMRestoreRegisteredBrokenWorkerConfig(t *testing.T) {
	b := newBackupFixture(t)
	tgt, err := b.capture("", "backup")
	require.NoError(t, err)
	c, ok := findManifestServiceComponent(b.manifest, "worker", "lobby")
	require.True(t, ok)
	p, err := managedRegistrationPlan(b.root, c)
	require.NoError(t, err)
	allow := func(string, bool) string { return "" }
	require.NoError(t, os.WriteFile(p.Arguments[0], []byte("bot_worker: ["), 0600))
	require.Error(t, checkSCMPathsWithPolicy(p, servicePathPolicy{}, allow))
	policy := servicePathPolicy{restore: tgt.Files, source: tgt.Directory}
	require.NoError(t, checkSCMPathsWithPolicy(p, policy, allow))
	originalRead, originalInspect, originalPolicy := readSCMRegistration, inspectRepairService, checkServicePolicy
	wrong := servicePathPolicy{restore: tgt.Files, source: t.TempDir()}
	legacyWrite(t, wrong.source, c.ConfigPath, "{}")
	require.ErrorContains(t, checkSCMPathsWithPolicy(p, wrong, allow), "登记快照不符")
	require.ErrorIs(t, checkSCMPathsWithPolicy(p, policy, func(path string, _ bool) string {
		if path == p.Arguments[0] {
			return "acl-owner"
		}
		return ""
	}), ErrServicePermission)
	t.Cleanup(func() {
		readSCMRegistration, inspectRepairService, checkServicePolicy = originalRead, originalInspect, originalPolicy
	})
	checkServicePolicy = func(plan ServiceRegistrationPlan, policy servicePathPolicy) error {
		return checkSCMPathsWithPolicy(plan, policy, allow)
	}
	inspectRepairService = func(ctx context.Context, root string, c jmctlManifestComponent) (registrationState, error) {
		return inspectRegistration(ctx, root, c, queryRepairRegistration)
	}
	readSCMRegistration = func(name string) (scmRegistration, error) {
		if name != p.ServiceName {
			return scmRegistration{}, ErrServiceTargetUnknown
		}
		return scmRegistration{registrationState: registrationState{Stopped: true}, ImagePath: p.scmImagePath(), Environment: p.Environment}, nil
	}
	require.ErrorIs(t, b.checkStopped(), errServiceWorkerConfig)
	_, _, err = b.restore(tgt.Directory, true)
	require.NoError(t, err)
	require.NoError(t, b.verifyFiles(b.root, tgt))
}

func TestGuidedSCMSensitiveInputsAreChecked(t *testing.T) {
	p := mockService(t, "windows").plan
	etc := filepath.Join(p.WorkingDirectory, "data", "etc")
	require.NoError(t, os.MkdirAll(filepath.Dir(etc), 0700))
	require.NoError(t, makeInstallPrivateDir(etc))
	for _, file := range []string{"jmctl-jwt.key", "local.crt", "local.key", "private-lan.json", "mirror-pull.json", "mirror-pull.key", "local-enroll.json"} {
		target := filepath.Join(etc, file)
		require.NoError(t, os.WriteFile(target, []byte("fixture"), 0600))
		err := checkSCMPathsWithPolicy(p, servicePathPolicy{}, func(path string, ancestor bool) string {
			if path == target {
				return "acl-writer"
			}
			return ""
		})
		require.ErrorIs(t, err, ErrServicePermission)
	}
}
