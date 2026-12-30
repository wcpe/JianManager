package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/register"
)

// 仅允许查询不存在的服务。离线切换必须更新计划文件，不能向系统注册、启动或停止服务。
func offlineUpgradeFixture(t *testing.T) (repairFixture, string) {
	t.Helper()
	scm, command, lifecycle := readSCMRegistration, serviceApplyCommand, lifecycleCommand
	t.Cleanup(func() {
		readSCMRegistration, serviceApplyCommand, lifecycleCommand = scm, command, lifecycle
	})
	readSCMRegistration = func(string) (scmRegistration, error) {
		return scmRegistration{}, ErrServiceTargetUnknown
	}
	serviceApplyCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		require.Equal(t, "systemctl", name)
		require.NotEmpty(t, args)
		require.Equal(t, "show", args[0])
		return []byte("LoadState=not-found\nActiveState=inactive\nFragmentPath=\n"), nil
	}
	lifecycleCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		t.Fatalf("离线升级不应调用 %s %v", name, args)
		return nil, nil
	}
	f := installRepairFixture(t)
	source := t.TempDir()
	meta := ArtifactManifest{FormatVersion: 1, Version: "v2", OS: runtime.GOOS, Arch: runtime.GOARCH}
	for _, role := range []string{"worker", "control-plane", "jmctl"} {
		payload := []byte(role + "-v2")
		file := installBinaryName(role)
		require.NoError(t, os.WriteFile(filepath.Join(source, file), payload, 0o755))
		meta.Artifacts = append(meta.Artifacts, ArtifactEntry{
			Role: role, Version: meta.Version, File: file, SHA256: testJmctlSHA(payload), Size: int64(len(payload)),
		})
	}
	data, err := json.Marshal(meta)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(source, "manifest.json"), data, 0o600))
	return f, source
}

func upgradeFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			files[path] = "dir"
		} else {
			files[path] = testJmctlSHA(readInstalledFile(t, path))
		}
		return nil
	}))
	return files
}

func assertUpgradeVersions(t *testing.T, root, tool, panel string, workers map[string]string) *jmctlManifest {
	t.Helper()
	m, err := loadJmctlManifest(root)
	require.NoError(t, err)
	require.Len(t, m.Components, len(workers)+2)
	for _, c := range m.Components {
		want := tool
		switch c.Role {
		case "worker":
			want = workers[c.NodeName]
		case "control-plane":
			want = panel
		case "jmctl":
		default:
			t.Fatalf("意外组件 %s", c.Role)
		}
		require.Equal(t, want, c.Version, "%s/%s", c.Role, c.NodeName)
		suffix := ""
		if want == "v2" {
			suffix = "-v2"
		}
		program := filepath.Join(root, c.ProgramPath)
		checkRepairBytes(t, program, c.Role+suffix)
		require.Equal(t, testJmctlSHA([]byte(c.Role+suffix)), c.SHA256)
		if c.Role == "jmctl" {
			continue
		}
		require.Equal(t, want, filepath.Base(filepath.Dir(program)))
		if c.Role == "worker" {
			checkRepairBytes(t, filepath.Join(filepath.Dir(program), "bin", installBinaryName("jmctl")), "jmctl"+suffix)
		}
		var plan ServiceRegistrationPlan
		require.NoError(t, json.Unmarshal(readInstalledFile(t, filepath.Join(root, "services", c.ServiceName+".json")), &plan))
		wantPlan, err := BuildServiceRegistrationPlan(root, c)
		require.NoError(t, err)
		require.Equal(t, wantPlan, plan)
		if plan.SystemdUnit != "" {
			checkRepairBytes(t, plan.unitPath(), wantPlan.SystemdUnit)
		}
	}
	return m
}

func TestUpgradeOfflineAndRollbackPreserveState(t *testing.T) {
	f, source := offlineUpgradeFixture(t)
	worker, ok := findManifestServiceComponent(f.manifest, "worker", "lobby")
	require.True(t, ok)
	var cfg installWorkerConfig
	require.NoError(t, readInstallConfig(f.root, worker, &cfg))
	etc := filepath.Join(f.data, "etc")
	binding, err := register.NewBinding(cfg.ControlPlane, cfg.GRPC.TLS)
	require.NoError(t, err)
	require.NoError(t, register.SaveBinding(etc, binding))
	require.NoError(t, register.SaveIdentity(etc, &register.Identity{NodeName: worker.NodeName, NodeUUID: "node-a", NodeSecret: "fixture"}))
	db := filepath.Join(f.root, "cp", "data", "jianmanager.db")
	require.NoError(t, os.WriteFile(db, []byte("fixture data"), 0o600))
	before := upgradeFiles(t, f.root)
	checkPreserved := func() {
		t.Helper()
		for _, path := range []string{
			filepath.Join(f.root, "cp", "control-plane.yml"), filepath.Join(f.root, worker.ConfigPath),
			filepath.Join(f.root, "cp", "data", "etc", "jmctl-jwt.key"), db,
			register.IdentityPath(etc), register.BindingPath(etc), f.worker, f.panel, f.backup,
		} {
			require.Equal(t, before[path], testJmctlSHA(readInstalledFile(t, path)), path)
		}
	}
	args := []string{"--dir", f.root, "--source", source, "--json"}
	require.NoError(t, runUpgrade("", "upgrade", append(args, "--dry-run")))
	require.Equal(t, before, upgradeFiles(t, f.root))
	require.NoError(t, runUpgrade("", "update", args))
	upgraded := assertUpgradeVersions(t, f.root, "v2", "v2", map[string]string{"lobby": "v2"})
	checkPreserved()
	for _, c := range upgraded.Components {
		require.NotNil(t, c.PreviousVersion)
		require.NotEmpty(t, c.PreviousVersion.BackupID)
		old, ok := findManifestServiceComponent(f.manifest, c.Role, c.NodeName)
		require.True(t, ok)
		backup := filepath.Join(f.root, "backups", c.PreviousVersion.BackupID)
		checkRepairBytes(t, filepath.Join(backup, old.ProgramPath), c.Role)
		if old.ConfigPath != "" {
			path := filepath.Join(backup, old.ConfigPath)
			require.Equal(t, before[filepath.Join(f.root, old.ConfigPath)], testJmctlSHA(readInstalledFile(t, path)))
			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				require.NoError(t, err)
				require.Zero(t, info.Mode().Perm()&0o077)
			}
		}
	}
	after := upgradeFiles(t, f.root)
	require.NoError(t, runUpgrade("", "upgrade", args))
	require.Equal(t, after, upgradeFiles(t, f.root))
	require.NoError(t, runUpgrade("", "rollback", []string{"--dir", f.root, "--dry-run"}))
	require.Equal(t, after, upgradeFiles(t, f.root))
	require.NoError(t, runUpgrade("", "rollback", []string{"--dir", f.root}))
	assertUpgradeVersions(t, f.root, "v1", "v1", map[string]string{"lobby": "v1"})
	checkPreserved()
}

func TestUpgradeOfflineSelection(t *testing.T) {
	f, source := offlineUpgradeFixture(t)
	_, err := InstallFromSource(InstallRequest{Source: f.source, Destination: f.root, Mode: InstallWorker, WorkerName: "survival"})
	require.NoError(t, err)
	args := []string{"--dir", f.root, "--source", source}
	before := upgradeFiles(t, f.root)
	require.Error(t, runUpgrade("worker", "upgrade", args))
	require.Error(t, runUpgrade("worker", "upgrade", append(args, "--worker=missing")))
	require.Error(t, runUpgrade("cp", "upgrade", append(args, "--worker=survival")))
	require.Equal(t, before, upgradeFiles(t, f.root))
	require.NoError(t, runUpgrade("cp", "upgrade", args))
	assertUpgradeVersions(t, f.root, "v1", "v2", map[string]string{"lobby": "v1", "survival": "v1"})
	require.NoError(t, runUpgrade("worker", "upgrade", append(args, "--worker=lobby")))
	assertUpgradeVersions(t, f.root, "v1", "v2", map[string]string{"lobby": "v2", "survival": "v1"})
	require.NoError(t, runUpgrade("worker", "rollback", []string{"--dir", f.root, "--name=lobby"}))
	assertUpgradeVersions(t, f.root, "v1", "v2", map[string]string{"lobby": "v1", "survival": "v1"})
	require.NoError(t, runUpgrade("control-plane", "rollback", []string{"--dir", f.root}))
	assertUpgradeVersions(t, f.root, "v1", "v1", map[string]string{"lobby": "v1", "survival": "v1"})
}

func TestUpgradeOfflinePreflightRejectsUnsafeChanges(t *testing.T) {
	for _, scenario := range []string{"bad-source", "changed-worker", "changed-plan", "redirected-path", "deployment-locked", "no-backup"} {
		t.Run(scenario, func(t *testing.T) {
			f, source := offlineUpgradeFixture(t)
			action := "upgrade"
			args := []string{"--dir", f.root, "--source", source}
			switch scenario {
			case "bad-source":
				require.NoError(t, os.WriteFile(filepath.Join(source, installBinaryName("worker")), []byte("worker-v3"), 0o755))
			case "changed-worker":
				require.NoError(t, os.WriteFile(f.worker, []byte("changed"), 0o755))
			case "changed-plan":
				require.NoError(t, os.WriteFile(f.plan, []byte("{}"), 0o600))
			case "redirected-path":
				// 目标是根内、内容摘要匹配的真实文件，仍应因布局不符拒绝。
				redirected := "workers/lobby/data/other-program"
				require.NoError(t, os.WriteFile(filepath.Join(f.root, redirected), readInstalledFile(t, f.worker), 0o755))
				for i := range f.manifest.Components {
					if f.manifest.Components[i].Role == "worker" {
						f.manifest.Components[i].ProgramPath = redirected
					}
				}
				require.NoError(t, writeJmctlManifest(f.root, f.manifest))
			case "deployment-locked":
				unlock, err := lockDeployment(f.root)
				require.NoError(t, err)
				defer unlock()
			case "no-backup":
				action, args = "rollback", []string{"--dir", f.root}
			}
			before := upgradeFiles(t, f.root)
			require.Error(t, runUpgrade("", action, args))
			require.Equal(t, before, upgradeFiles(t, f.root))
		})
	}
}

func TestUpgradeRollbackRequiresIntactBackup(t *testing.T) {
	for _, scenario := range []string{"missing", "tampered"} {
		t.Run(scenario, func(t *testing.T) {
			f, source := offlineUpgradeFixture(t)
			require.NoError(t, runUpgrade("", "upgrade", []string{"--dir", f.root, "--source", source}))
			m := assertUpgradeVersions(t, f.root, "v2", "v2", map[string]string{"lobby": "v2"})
			c, ok := findManifestServiceComponent(m, "worker", "lobby")
			require.True(t, ok)
			require.NotNil(t, c.PreviousVersion)
			old, ok := findManifestServiceComponent(f.manifest, "worker", "lobby")
			require.True(t, ok)
			backup := filepath.Join(f.root, "backups", c.PreviousVersion.BackupID, old.ProgramPath)
			if scenario == "missing" {
				require.NoError(t, os.Remove(backup))
			} else {
				require.NoError(t, os.WriteFile(backup, []byte("wrong"), 0o755))
			}
			before := upgradeFiles(t, f.root)
			require.Error(t, runUpgrade("", "rollback", []string{"--dir", f.root}))
			require.Equal(t, before, upgradeFiles(t, f.root))
		})
	}
}
