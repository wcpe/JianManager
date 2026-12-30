package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBackupDetachedComponent(t *testing.T) {
	b := newBackupFixture(t)
	target, err := selectManifestComponent(b.root, b.manifest, "worker", "lobby")
	require.NoError(t, err)
	require.NoError(t, updateComponentPhase(target, "detached", false))
	require.NoError(t, os.Remove(filepath.Join(b.root, target.Component.ProgramPath)))
	snapshot := filepath.Join(t.TempDir(), "cp-only")
	require.NoError(t, runBackup("backup", []string{"--dir", b.root, "--output", snapshot}))
	require.NoDirExists(t, filepath.Join(snapshot, "workers"))
	require.NoError(t, runBackup("restore", []string{"--dir", b.root, "--from", snapshot, "--yes"}))
}

func TestBackupImportedTLS(t *testing.T) {
	old, req := legacyFixture(t, InstallAll)
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	srv.Close()
	pair := srv.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
	legacyWrite(t, old, "cp/cp.crt", string(certPEM))
	legacyWrite(t, old, "cp/cp.key", string(keyPEM))
	legacyWrite(t, old, "worker/ca.crt", string(certPEM))
	for name, extra := range map[string]string{
		"cp/configs/control-plane.yaml": "grpc:\n  tls:\n    enabled: true\n    cert_file: cp.crt\n    key_file: cp.key\n",
		"worker/worker.yml":             "grpc:\n  tls:\n    enabled: true\n    ca_file: ca.crt\n    server_name: example.com\n",
	} {
		original := readInstalledFile(t, filepath.Join(old, name))
		legacyWrite(t, old, name, string(original)+extra)
	}
	require.NoError(t, runImport([]string{"--dir", old, "--destination", req.Destination, "--source", req.Source, "--yes"}))
	saved := inspectRepairService
	t.Cleanup(func() { inspectRepairService = saved })
	inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
		return registrationState{Stopped: true}, nil
	}
	snapshot := filepath.Join(t.TempDir(), "tls")
	require.NoError(t, runBackup("backup", []string{"--dir", req.Destination, "--output", snapshot}))
	files := map[string][]byte{"cp/data/etc/import-cert_file.pem": certPEM, "cp/data/etc/import-key_file.pem": keyPEM, "workers/lobby/data/etc/import-ca.pem": certPEM}
	for rel := range files {
		require.NoError(t, os.Remove(filepath.Join(req.Destination, rel)))
	}
	require.NoError(t, runBackup("restore", []string{"--dir", req.Destination, "--from", snapshot, "--yes"}))
	for rel, expected := range files {
		require.Equal(t, expected, readInstalledFile(t, filepath.Join(req.Destination, rel)))
	}
	for _, rel := range []string{"cp/data/etc/import-key_file.pem", "workers/lobby/data/etc/import-ca.pem"} {
		file := filepath.Join(req.Destination, rel)
		require.NoError(t, os.WriteFile(file, []byte("broken"), 0600))
		require.Error(t, runBackup("backup", []string{"--dir", req.Destination}))
		require.NoError(t, os.WriteFile(file, files[rel], 0600))
	}
}

func TestBackupRestoreResumeWithEmptyOriginals(t *testing.T) {
	b := newBackupFixture(t)
	target, err := b.capture("", "backup")
	require.NoError(t, err)
	for name := range target.Files {
		require.NoError(t, os.Remove(filepath.Join(b.root, name)))
	}
	before, err := b.capture("", "before-restore")
	require.NoError(t, err)
	require.Empty(t, before.Files)
	_, err = b.loadSnapshot(before.Directory)
	require.Error(t, err)
	require.NoError(t, b.beginRestore(target, before))
	require.NoError(t, runBackup("restore", []string{"--dir", b.root, "--from", target.Directory, "--yes"}))
	require.NoError(t, b.verifyFiles(b.root, target))
	require.NoError(t, checkPendingRestore(b.root))
}

func TestBackupRestoreMissingRegisteredConfig(t *testing.T) {
	b := newBackupFixture(t)
	target, err := b.capture("", "backup")
	require.NoError(t, err)
	cfg := filepath.Join(b.root, "cp", "control-plane.yml")
	etc := filepath.Join(b.root, "cp", "data", "etc")
	require.NoError(t, os.Remove(cfg))
	require.NoError(t, os.RemoveAll(etc))
	original, restoreOriginal := inspectRepairService, inspectRestoreService
	t.Cleanup(func() { inspectRepairService, inspectRestoreService = original, restoreOriginal })
	inspectRepairService = func(ctx context.Context, root string, c jmctlManifestComponent) (registrationState, error) {
		if c.Role == "control-plane" {
			for _, name := range []string{cfg, etc} {
				if _, err := os.Lstat(name); err != nil {
					return registrationState{}, err
				}
			}
		}
		return original(ctx, root, c)
	}
	stopped, checks := false, 0
	inspectRestoreService = func(_ context.Context, root string, c jmctlManifestComponent, allowed map[string]string, source string) (registrationState, error) {
		checks++
		require.Equal(t, b.root, root)
		require.Equal(t, "control-plane", c.Role)
		require.Equal(t, target.Files, allowed)
		require.Equal(t, target.Directory, source)
		return registrationState{Stopped: stopped}, nil
	}
	args := []string{"--dir", b.root, "--from", target.Directory}
	require.Error(t, runBackup("backup", []string{"--dir", b.root}))
	require.Zero(t, checks)
	require.Error(t, runBackup("restore", append(args, "--yes")))
	require.Positive(t, checks)
	stopped = true
	require.NoError(t, runBackup("restore", args))
	require.NoFileExists(t, cfg)
	require.NoDirExists(t, etc)
	require.NoError(t, runBackup("restore", append(args, "--yes")))
	require.NoError(t, b.verifyFiles(b.root, target))
	require.NoError(t, checkBackupPrivate(etc))
}

func TestBackupRestoreInterrupted(t *testing.T) {
	b := newBackupFixture(t)
	db, wal := "cp/data/jianmanager.db", "cp/data/jianmanager.db-wal"
	for _, name := range []string{db, wal} {
		writeBackupFixture(t, b.root, name, "target")
	}
	target, err := b.capture("", "backup")
	require.NoError(t, err)
	for _, name := range []string{db, wal} {
		writeBackupFixture(t, b.root, name, "before")
	}
	before, err := b.capture("", "before-restore")
	require.NoError(t, err)
	// 第一份文件已经换名，进程在第二份之前退出。
	writeBackupFixture(t, b.root, db, "target")
	marker := filepath.Join(b.root, ".jmctl", "restore.json")
	raw, err := json.Marshal(map[string]any{"revision": b.manifest.Revision, "source": target.Directory, "before": before.Directory})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(marker, raw, 0600))
	args := []string{"--dir", b.root, "--from", target.Directory}
	require.Error(t, runBackup("backup", []string{"--dir", b.root}))
	require.NoError(t, runBackup("restore", args))
	require.FileExists(t, marker)
	checkRepairBytes(t, filepath.Join(b.root, wal), "before")
	writeBackupFixture(t, b.root, wal, "foreign-change")
	require.Error(t, runBackup("restore", append(args, "--yes")))
	require.FileExists(t, marker)
	checkRepairBytes(t, filepath.Join(b.root, wal), "foreign-change")
	writeBackupFixture(t, b.root, wal, "before")
	require.NoError(t, runBackup("restore", append(args, "--yes")))
	require.NoFileExists(t, marker)
	require.NoError(t, b.verifyFiles(b.root, target))
	records, err := b.list()
	require.NoError(t, err)
	require.Len(t, records, 2)
	require.NoError(t, runBackup("restore", append(args, "--yes")))
}

// 子进程在恢复开始和全量换名之后直接退出，保证被测行为不依赖 defer。
func TestBackupRestoreProcessExit(t *testing.T) {
	if root := os.Getenv("JMCTL_TEST_RESTORE_ROOT"); root != "" {
		source := os.Getenv("JMCTL_TEST_RESTORE_SOURCE")
		expect := os.Getenv("JMCTL_TEST_RESTORE_EXIT_AT")
		inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
			_, err := os.Lstat(filepath.Join(root, ".jmctl", "restore.json"))
			if err == nil && string(readInstalledFile(t, filepath.Join(root, "cp/data/jianmanager.db"))) == expect {
				os.Exit(74)
			}
			return registrationState{Stopped: true}, nil
		}
		require.NoError(t, runBackup("restore", []string{"--dir", root, "--from", source, "--yes"}))
		t.Fatal("未在持久化检查点触发进程退出")
	}
	for _, phase := range []string{"before", "target"} {
		t.Run(phase, func(t *testing.T) {
			b := newBackupFixture(t)
			const db = "cp/data/jianmanager.db"
			writeBackupFixture(t, b.root, db, "target")
			target, err := b.capture("", "backup")
			require.NoError(t, err)
			writeBackupFixture(t, b.root, db, "before")
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestBackupRestoreProcessExit$")
			cmd.Env = append(os.Environ(), "JMCTL_TEST_RESTORE_ROOT="+b.root,
				"JMCTL_TEST_RESTORE_SOURCE="+target.Directory, "JMCTL_TEST_RESTORE_EXIT_AT="+phase)
			out, err := cmd.CombinedOutput()
			require.Error(t, err)
			require.NotNil(t, cmd.ProcessState)
			require.Equal(t, 74, cmd.ProcessState.ExitCode(), string(out))
			require.ErrorIs(t, checkPendingRestore(b.root), errPartial)
			checkRepairBytes(t, filepath.Join(b.root, db), phase)
			entries, err := os.ReadDir(b.index)
			require.NoError(t, err)
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), "restore-") {
					require.NoFileExists(t, filepath.Join(b.index, entry.Name(), "cp/control-plane.yml"))
				}
			}
			// 已换名或已暂存的文件不能因续办再复制。模拟没有空间创建新的副本。
			copyFile := copySnapshotFile
			t.Cleanup(func() { copySnapshotFile = copyFile })
			copySnapshotFile = func(src, dst *os.Root, rel string) (string, error) {
				if dst != nil {
					return "", syscall.ENOSPC
				}
				return copyFile(src, dst, rel)
			}
			require.NoError(t, runBackup("restore", []string{"--dir", b.root, "--from", target.Directory, "--yes"}))
			require.NoError(t, checkPendingRestore(b.root))
			entries, err = os.ReadDir(b.index)
			require.NoError(t, err)
			for _, entry := range entries {
				require.False(t, strings.HasPrefix(entry.Name(), "restore-"))
			}
			require.NoError(t, b.verifyFiles(b.root, target))
			records, err := b.list()
			require.NoError(t, err)
			require.Len(t, records, 2)
		})
	}
}

func TestBackupOutputVolumeBeforeAndAfterCreation(t *testing.T) {
	for _, when := range []string{"parent", "created"} {
		t.Run(when, func(t *testing.T) {
			b := newBackupFixture(t)
			parent := t.TempDir()
			dest := filepath.Join(parent, "new")
			old := probeBackupVolume
			t.Cleanup(func() { probeBackupVolume = old })
			probeBackupVolume = func(path string) error {
				if when == "parent" && sameJmctlPath(path, parent) {
					return syscall.EXDEV
				}
				if when == "created" && sameJmctlPath(path, dest) {
					if _, e := os.Stat(path); e == nil {
						items, err := os.ReadDir(path)
						require.NoError(t, err)
						require.Empty(t, items)
						return syscall.EXDEV
					}
				}
				return old(path)
			}
			_, err := b.capture(dest, "backup")
			require.ErrorIs(t, err, syscall.EXDEV)
			require.NoDirExists(t, dest)
		})
	}
}
