package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

type repairFixture struct {
	root, source, tool, backup, worker, panel, plan, data string
	manifest                                              *jmctlManifest
}

func installRepairFixture(t *testing.T) repairFixture {
	t.Helper()
	root, source := t.TempDir(), t.TempDir()
	meta := ArtifactManifest{FormatVersion: 1, Version: "v1"}
	for _, role := range []string{"worker", "control-plane", "jmctl"} {
		payload := []byte(role)
		name := role + "-test"
		require.NoError(t, os.WriteFile(filepath.Join(source, name), payload, 0755))
		meta.Artifacts = append(meta.Artifacts, ArtifactEntry{Role: role, Version: "v1", File: name, SHA256: testJmctlSHA(payload), Size: int64(len(payload))})
	}
	encoded, err := json.Marshal(meta)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(source, "manifest.json"), encoded, 0600))
	_, err = InstallFromSource(InstallRequest{Source: source, Destination: root, Mode: InstallAll, WorkerName: "lobby"})
	require.NoError(t, err)
	m, err := loadJmctlManifest(root)
	require.NoError(t, err)
	worker, ok := findManifestServiceComponent(m, "worker", "lobby")
	require.True(t, ok)
	panel, ok := findManifestServiceComponent(m, "control-plane", "")
	require.True(t, ok)
	prev := inspectRepairService
	t.Cleanup(func() { inspectRepairService = prev })
	inspectRepairService = func(_ context.Context, selected string, c jmctlManifestComponent) (registrationState, error) {
		require.Equal(t, root, selected)
		require.NotEmpty(t, c.ServiceName)
		return registrationState{}, ErrServiceTargetUnknown
	}
	return repairFixture{
		root: root, source: source, manifest: m,
		worker: filepath.Join(root, worker.ProgramPath), panel: filepath.Join(root, panel.ProgramPath),
		tool:   filepath.Join(root, installBinaryName("jmctl")),
		backup: filepath.Join(root, filepath.Dir(worker.ProgramPath), "bin", installBinaryName("jmctl")),
		plan:   filepath.Join(root, "services", worker.ServiceName+".json"),
		data:   filepath.Join(root, worker.DataPath),
	}
}

func checkRepairBytes(t *testing.T, path string, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, want, string(got))
}

func TestRunRepairPreservesInstancesAndOtherComponents(t *testing.T) {
	f := installRepairFixture(t)
	pidDir := filepath.Join(f.data, "var", "servers")
	require.NoError(t, os.MkdirAll(pidDir, 0750))
	writePID(t, pidDir, "running-instance", os.Getpid())
	pidRecord := filepath.Join(pidDir, "running-instance.pid")
	before, err := os.ReadFile(pidRecord)
	require.NoError(t, err)
	identity := filepath.Join(f.data, "etc", "node-identity.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(identity), 0750))
	require.NoError(t, os.WriteFile(identity, []byte("unchanged"), 0600))
	for _, path := range []string{f.worker, f.tool, f.panel} {
		require.NoError(t, os.WriteFile(path, []byte("damaged"), 0755))
	}
	require.NoError(t, os.Remove(f.backup))
	require.NoError(t, os.Remove(f.plan))
	require.NoError(t, runRepair("worker", []string{"--dir", f.root, "--source", f.source, "--json"}))
	require.FileExists(t, f.plan)
	checkRepairBytes(t, f.worker, "worker")
	checkRepairBytes(t, f.tool, "jmctl")
	checkRepairBytes(t, f.backup, "jmctl")
	checkRepairBytes(t, f.panel, "damaged")
	checkRepairBytes(t, identity, "unchanged")
	checkRepairBytes(t, pidRecord, string(before))
	require.NoError(t, runRepair("", []string{"cp", "--dir=" + f.root, "--source=" + f.source}))
	checkRepairBytes(t, f.panel, "control-plane")
	require.NoError(t, os.Remove(f.tool))
	require.NoError(t, runRepair("", []string{"--dir", f.root}))
	checkRepairBytes(t, f.tool, "jmctl")
	require.NoError(t, os.Remove(f.backup))
	require.NoError(t, runRepair("", []string{"--dir", f.root, "--name=lobby"}))
	checkRepairBytes(t, f.backup, "jmctl")
}

func TestRunRepairRefusesChangedTargetAndLiveService(t *testing.T) {
	f := installRepairFixture(t)
	args := []string{"--dir", f.root, "--source", f.source}
	require.NoError(t, os.WriteFile(f.worker, []byte("damaged"), 0755))
	for _, tc := range []struct {
		name  string
		state registrationState
		err   error
	}{
		{"running", registrationState{}, nil},
		{"unknown", registrationState{}, ErrServicePermission},
		{"different-owner", registrationState{}, ErrServiceNotManaged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inspectRepairService = func(_ context.Context, _ string, c jmctlManifestComponent) (registrationState, error) {
				require.Equal(t, "lobby", c.NodeName)
				return tc.state, tc.err
			}
			require.ErrorIs(t, runRepair("worker", args), errRefused)
			checkRepairBytes(t, f.worker, "damaged")
		})
	}
	calls := 0
	inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
		calls++
		return registrationState{Stopped: calls == 1}, nil
	}
	require.ErrorIs(t, runRepair("worker", args), errRefused)
	require.Equal(t, 2, calls)
	checkRepairBytes(t, f.worker, "damaged")
	inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
		return registrationState{Stopped: true}, nil
	}
	pid := filepath.Join(filepath.Dir(f.data), "logs", "worker.pid")
	require.NoError(t, os.MkdirAll(filepath.Dir(pid), 0750))
	require.NoError(t, os.WriteFile(pid, []byte(fmt.Sprintf("pid=%d\n", os.Getpid())), 0600))
	require.ErrorContains(t, runRepair("worker", args), "主进程")
	checkRepairBytes(t, f.worker, "damaged")
}

func TestRunRepairPreflightLeavesAllTargetsUntouched(t *testing.T) {
	f := installRepairFixture(t)
	args := []string{"--dir", f.root, "--source", f.source}
	require.NoError(t, os.Remove(f.tool))
	require.NoError(t, os.Remove(f.backup))
	require.NoError(t, os.Remove(f.plan))
	require.NoError(t, os.WriteFile(f.worker, []byte("damaged"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(f.source, "worker-test"), []byte("broken"), 0755))
	require.ErrorIs(t, runRepair("worker", args), errRefused)
	require.NoFileExists(t, f.tool)
	require.NoFileExists(t, f.backup)
	require.NoFileExists(t, f.plan)
	checkRepairBytes(t, f.worker, "damaged")
	for i, c := range f.manifest.Components {
		if c.Role == "worker" {
			f.manifest.Components[i].ProgramPath = "workers/lobby/data/etc/node-identity.json"
		}
	}
	require.NoError(t, writeJmctlManifest(f.root, f.manifest))
	require.ErrorContains(t, runRepair("worker", args), "程序路径")
	require.NoFileExists(t, filepath.Join(f.data, "etc", "node-identity.json"))
}

func TestRepairStagingChecksBytesBeforePublish(t *testing.T) {
	f := installRepairFixture(t)
	c, ok := findManifestServiceComponent(f.manifest, "worker", "lobby")
	require.True(t, ok)
	require.NoError(t, os.WriteFile(f.worker, []byte("damaged"), 0755))
	file, err := planRepairBinary(f.root, c, f.source, nil)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file.Source, []byte("changed"), 0755))
	require.Error(t, applyRepair(f.root, []repairFile{file}, nil))
	checkRepairBytes(t, f.worker, "damaged")
}
