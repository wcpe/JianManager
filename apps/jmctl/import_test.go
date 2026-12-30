package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/internal/worker/register"
	"gopkg.in/yaml.v3"
)

func legacyWrite(t *testing.T, base, rel, content string) {
	t.Helper()
	path := filepath.Join(base, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
}

func legacyFixture(t *testing.T, mode InstallMode) (string, InstallRequest) {
	t.Helper()
	check, procs, apply := legacyServiceCheck, legacyProcesses, applyImportService
	t.Cleanup(func() { legacyServiceCheck, legacyProcesses, applyImportService = check, procs, apply })
	legacyServiceCheck = func(string) error { return nil }
	legacyProcesses = func() ([]*process.Process, error) { return nil, nil }
	applyImportService = func(context.Context, ServiceApplyRequest) (ServiceApplyResult, error) {
		t.Fatal("导入测试不得访问系统服务")
		return ServiceApplyResult{}, nil
	}
	t.Setenv("JIANMANAGER_JWT_SECRET", "")
	req := installTestRequest(t)
	req.Mode = mode
	root := filepath.Join(t.TempDir(), "旧部署 数据")
	cp, worker := root, root
	if mode == InstallAll {
		cp, worker = filepath.Join(root, "cp"), filepath.Join(root, "worker")
	}
	if mode != InstallWorker {
		legacyWrite(t, cp, installBinaryName("jianmanager-cp"), "original cp")
		legacyWrite(t, cp, "configs/control-plane.yaml", "server:\n  port: 18000\n  host: 127.0.0.1\ndatabase:\n  driver: sqlite\n  dsn: db/legacy.db\njwt:\n  refresh_ttl: 30h\n")
		legacyWrite(t, cp, "service.env", "JIANMANAGER_JWT_SECRET="+strings.Repeat("a", 33)+"\n")
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			legacyWrite(t, cp, "db/legacy.db"+suffix, "db"+suffix)
		}
		legacyWrite(t, cp, "data/etc/ws-token-secret.key", "old ws")
		legacyWrite(t, cp, "logs/control-plane.log", "old service log")
	}
	if mode != InstallCP {
		legacyWrite(t, worker, installBinaryName("jianmanager-worker"), "original worker")
		config := fmt.Sprintf("name: Lobby\ncontrol_plane: localhost:9100\ndata_dir: %q\nws:\n  port: 19202\nbot_worker:\n  binary: %q\nlog:\n  level: warn\n", filepath.Join(worker, "node-data"), "bin/"+installBinaryName("mcbot"))
		legacyWrite(t, worker, "worker.yml", config)
		legacyWrite(t, worker, filepath.Join("bin", installBinaryName("mcbot")), "original bot")
		legacyWrite(t, worker, "node-data/var/servers/lobby/world/level.dat", "world")
		legacyWrite(t, worker, "node-data/var/servers/lobby/logs/latest.log", "game log")
		require.NoError(t, register.SaveIdentity(filepath.Join(worker, "node-data", "etc"), &register.Identity{NodeName: "Lobby", NodeUUID: "node-test", NodeSecret: "original identity", WSTokenSecret: "old ws"}))
	}
	return root, req
}

func TestImportPreviewAndManagedLayout(t *testing.T) {
	root, req := legacyFixture(t, InstallAll)
	args := []string{"--dir", root, "--destination", req.Destination, "--source", req.Source, "--json"}
	require.NoError(t, runImport(args))
	require.NoError(t, runImport(append(args, "--yes", "--dry-run", "--apply")))
	require.NoDirExists(t, req.Destination)
	require.NoFileExists(t, filepath.Join(root, "cp", legacyMarker))
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	data, err := json.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(data), "original identity")
	require.NotContains(t, string(data), strings.Repeat("a", 33))
	require.NoError(t, runImport(append(args, "--yes")))
	dst := req.Destination
	m, err := loadJmctlManifest(dst)
	require.NoError(t, err)
	require.Equal(t, "import", m.LastOperation.Kind)
	require.Equal(t, defaultServiceScope(), m.ServiceScope)
	require.Equal(t, "enrolled", m.Components[2].InstallPhase)
	require.Equal(t, "localhost:9100", m.Components[2].ControlPlaneAddress)
	for _, c := range m.Components {
		require.False(t, c.AutoStart)
		if c.Role == "jmctl" {
			continue
		}
		require.True(t, c.DisableAutostart)
		require.FileExists(t, filepath.Join(dst, "services", c.ServiceName+".json"))
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		for _, file := range []string{filepath.Join(root, "cp", "db", "legacy.db"), filepath.Join(dst, "legacy-backup", "cp", "db", "legacy.db"), filepath.Join(dst, "cp", "data", "jianmanager.db")} {
			require.Equal(t, "db"+suffix, string(readInstalledFile(t, file+suffix)))
		}
	}
	for rel, want := range map[string]string{
		"cp/data/etc/jmctl-jwt.key":                                       strings.Repeat("a", 33),
		"cp/data/etc/ws-token-secret.key":                                 "old ws",
		"cp/logs/control-plane.log":                                       "old service log",
		"workers/lobby/data/var/servers/lobby/world/level.dat":            "world",
		"workers/lobby/data/var/servers/lobby/logs/latest.log":            "game log",
		"workers/lobby/bin/" + installBinaryName("mcbot"):                 "original bot",
		"legacy-backup/worker/" + installBinaryName("jianmanager-worker"): "original worker",
	} {
		require.Equal(t, want, string(readInstalledFile(t, filepath.Join(dst, rel))), rel)
	}
	workerConfig := readInstalledFile(t, filepath.Join(dst, "workers", "lobby", "worker.yml"))
	require.Contains(t, string(workerConfig), "level: warn")
	require.NotContains(t, string(workerConfig), "original identity")
	cfg := readInstalledFile(t, filepath.Join(dst, "cp", "control-plane.yml"))
	require.NotContains(t, string(cfg), strings.Repeat("a", 33))
	require.Contains(t, string(cfg), "refresh_ttl: 30h")
	etc := filepath.Join(dst, "workers", "lobby", "data", "etc")
	require.Equal(t, readInstalledFile(t, filepath.Join(root, "worker", "node-data", "etc", "node-identity.json")), readInstalledFile(t, register.IdentityPath(etc)))
	bound, err := register.LoadBinding(etc)
	require.NoError(t, err)
	require.Equal(t, "localhost:9100", bound.ControlPlane)
	require.NoFileExists(t, filepath.Join(etc, "jmctl-enroll.token"))
	_, err = PlanLocalInstall(req)
	require.NoError(t, err, "导入后应可同版续办")
	_, err = planLegacyImport(root, filepath.Join(t.TempDir(), "another"), req.Source, false)
	require.ErrorContains(t, err, legacyMarker)
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(dst, "legacy-backup"))
		require.NoError(t, err)
		require.Zero(t, st.Mode().Perm()&0077)
	}
}

func TestImportKeepsBindingAndDefaults(t *testing.T) {
	root, req := legacyFixture(t, InstallWorker)
	etc := filepath.Join(root, "node-data", "etc")
	b, err := register.NewBinding("localhost:9100", grpctransport.ClientTLS{})
	require.NoError(t, err)
	require.NoError(t, register.SaveBinding(etc, b))
	require.NoError(t, runImport([]string{"--dir", root, "--source", req.Source, "--yes"}))
	target := filepath.Join(defaultImportDestination(root), "workers", "lobby")
	require.Equal(t, readInstalledFile(t, register.BindingPath(etc)), readInstalledFile(t, register.BindingPath(filepath.Join(target, "data", "etc"))))
	var cfg installWorkerConfig
	require.NoError(t, yaml.Unmarshal(readInstalledFile(t, filepath.Join(target, "worker.yml")), &cfg))
	require.Equal(t, 19202, cfg.WS.Port)
	require.Equal(t, "lobby", cfg.Name)
}

func TestImportBlocksUnsafeLayouts(t *testing.T) {
	require.ErrorIs(t, runImport(nil), errUsage)
	require.ErrorIs(t, runImport([]string{"--dir", "one", "--dir", "two"}), errUsage)
	for _, tc := range []struct {
		name        string
		mode        InstallMode
		path, value string
	}{
		{"managed", InstallCP, jmctlManifestFile, "{}"},
		{"missing JWT", InstallCP, "service.env", ""},
		{"missing database", InstallCP, "db/legacy.db", ""},
		{"external database", InstallCP, "configs/control-plane.yaml", "database:\n  dsn: ../external.db\n"},
		{"mysql", InstallCP, "configs/control-plane.yaml", "database:\n  driver: mysql\n  dsn: do-not-print-me\n"},
		{"two configs", InstallCP, "control-plane.yml", "{}"},
		{"two programs", InstallWorker, installBinaryName("worker"), "different"},
		{"identity", InstallWorker, "node-data/etc/node-identity.json", "{}"},
		{"inflight", InstallWorker, "node-data/etc/jmctl-enroll.token.inflight", "do-not-print-me"},
		{"plaintext", InstallWorker, "worker.yml", "data_dir: node-data\ncontrol_plane: cp.example.com:9100\n"},
		{"drift", InstallWorker, "node-data/etc/node-binding.json", "{\"controlPlane\":\"localhost:9200\",\"boundAt\":\"2026-01-01T00:00:00Z\"}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, req := legacyFixture(t, tc.mode)
			legacyWrite(t, root, tc.path, tc.value)
			err := runImport([]string{"--dir", root, "--source", req.Source, "--destination", req.Destination, "--yes"})
			require.ErrorIs(t, err, errRefused)
			require.NotContains(t, err.Error(), "do-not-print-me")
			require.NoDirExists(t, req.Destination)
			require.NoFileExists(t, filepath.Join(root, legacyMarker))
		})
	}
}

func TestImportNoMutationOnDriftOrActiveService(t *testing.T) {
	root, req := legacyFixture(t, InstallCP)
	p, err := planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	legacyWrite(t, root, "service.env", "JIANMANAGER_JWT_SECRET="+strings.Repeat("b", 32))
	require.ErrorIs(t, p.execute(), errRefused)
	require.NoDirExists(t, req.Destination)
	calls := 0
	legacyServiceCheck = func(string) error {
		calls++
		if calls > 1 {
			return errors.New("still running")
		}
		return nil
	}
	p, err = planLegacyImport(root, req.Destination, req.Source, false)
	require.NoError(t, err)
	require.ErrorIs(t, p.execute(), errRefused)
	require.NoFileExists(t, filepath.Join(root, legacyMarker))
	require.NoFileExists(t, jmctlManifestPath(req.Destination))
	require.ErrorIs(t, p.print(true), errReported)
	_, err = planLegacyImport(root, filepath.Join(root, "nested"), req.Source, false)
	require.Error(t, err)
}

func TestImportRegistrationRollback(t *testing.T) {
	root, req := legacyFixture(t, InstallAll)
	var calls []string
	applyImportService = func(_ context.Context, r ServiceApplyRequest) (ServiceApplyResult, error) {
		calls = append(calls, r.Role+" "+string(r.Action))
		if r.Role == "worker" {
			return ServiceApplyResult{}, os.ErrPermission
		}
		return ServiceApplyResult{Changed: true}, nil
	}
	err := runImport([]string{"--dir", root, "--source", req.Source, "--destination", req.Destination, "--yes", "--apply"})
	require.ErrorIs(t, err, errPartial)
	require.Equal(t, []string{"control-plane apply", "worker apply", "control-plane remove"}, calls)
	require.FileExists(t, jmctlManifestPath(req.Destination))
	require.FileExists(t, filepath.Join(root, "worker", legacyMarker))
	require.FileExists(t, filepath.Join(req.Destination, "legacy-backup", "cp", "service.env"))
}
