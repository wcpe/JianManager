package main

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/internal/worker/register"
)

func newBackupFixture(t *testing.T) backupTarget {
	t.Helper()
	f := installRepairFixture(t)
	inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
		return registrationState{Stopped: true}, nil
	}
	b := backupTarget{root: f.root, manifest: f.manifest, index: filepath.Join(f.root, ".jmctl", "backups")}
	require.NoError(t, b.prepare())
	return b
}

func writeBackupFixture(t *testing.T, root, path, data string) {
	t.Helper()
	dst := filepath.Join(root, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(dst), 0700))
	require.NoError(t, os.WriteFile(dst, []byte(data), 0600))
}

func TestBackupRestorePrivateSnapshot(t *testing.T) {
	b := newBackupFixture(t)
	require.NoError(t, runBackup("backup", []string{"list", "--dir", b.root}))
	etc := filepath.Join(b.root, "workers/lobby/data/etc")
	binding, err := register.NewBinding("127.0.0.1:9100", grpctransport.ClientTLS{})
	require.NoError(t, err)
	id := register.Identity{NodeUUID: "test-node", NodeName: "lobby", NodeSecret: "test-secret"}
	require.NoError(t, register.SaveBinding(etc, binding))
	require.NoError(t, register.SaveIdentity(etc, &id))
	writeBackupFixture(t, b.root, "workers/lobby/data/var/servers/world/level.dat", "untouched")
	writeBackupFixture(t, b.root, "workers/lobby/data/etc/other.key", "excluded")
	writeBackupFixture(t, b.root, "cp/data/etc/jmctl-enroll.token", "excluded")
	for _, path := range []string{"cp/data/jianmanager.db", "cp/data/jianmanager.db-wal", "cp/data/jianmanager.db-shm", "cp/data/etc/installation.identity", "cp/data/etc/private-authority.pem", "cp/data/etc/private-listener.json", "cp/data/etc/client-key-enc.key", "cp/data/etc/ws-token-secret.key", "cp/data/etc/qq/qq-123.key"} {
		writeBackupFixture(t, b.root, path, "before")
	}
	out := filepath.Join(t.TempDir(), "private")
	require.NoError(t, runBackup("backup", []string{"--dir", b.root, "--output", out, "--json"}))
	require.NoError(t, checkBackupPrivate(out))
	require.NoError(t, runBackup("backup", []string{"list", "--dir", b.root, "--json"}))
	records, err := b.list()
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, out, records[0].Directory)
	require.DirExists(t, filepath.Join(out, "workers/lobby/data/etc"))
	require.NoDirExists(t, filepath.Join(out, "workers/lobby/data/var"))
	require.NoFileExists(t, filepath.Join(out, "workers/lobby/data/etc/other.key"))
	require.NoFileExists(t, filepath.Join(out, "cp/data/etc/jmctl-enroll.token"))
	require.FileExists(t, filepath.Join(out, "cp/data/etc/jmctl-jwt.key"))
	require.NoError(t, os.Remove(filepath.Join(b.root, "cp/data/etc/installation.identity")))
	require.FileExists(t, filepath.Join(out, "cp/data/etc/qq/qq-123.key"))
	for _, name := range []string{"node-identity.json", "node-binding.json"} {
		require.FileExists(t, filepath.Join(out, "workers/lobby/data/etc", name))
		require.NoError(t, os.Remove(filepath.Join(etc, name)))
	}
	writeBackupFixture(t, b.root, "cp/data/jianmanager.db", "after")
	writeBackupFixture(t, b.root, "cp/data/jianmanager.db-journal", "stale")
	writeBackupFixture(t, b.root, "cp/control-plane.yml", "damaged")
	require.NoError(t, os.Remove(filepath.Join(b.root, "cp/data/jianmanager.db-wal")))
	args := []string{"--dir", b.root, "--from", out}
	require.NoError(t, runBackup("restore", args))
	checkRepairBytes(t, filepath.Join(b.root, "cp/data/jianmanager.db"), "after")
	checkRepairBytes(t, filepath.Join(b.root, "cp/data/jianmanager.db-journal"), "stale")
	records, err = b.list()
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.NoError(t, runBackup("restore", append(args, "--yes")))
	require.NoError(t, runBackup("restore", append(args, "--yes", "--json")))
	records, err = b.list()
	require.NoError(t, err)
	require.Len(t, records, 2)
	require.Equal(t, "before-restore", records[0].Kind)
	checkRepairBytes(t, filepath.Join(records[0].Directory, "cp/data/jianmanager.db"), "after")
	checkRepairBytes(t, filepath.Join(records[0].Directory, "cp/data/jianmanager.db-journal"), "stale")
	checkRepairBytes(t, filepath.Join(b.root, "cp/data/jianmanager.db"), "before")
	checkRepairBytes(t, filepath.Join(b.root, "cp/data/jianmanager.db-wal"), "before")
	checkRepairBytes(t, filepath.Join(b.root, "cp/data/etc/installation.identity"), "before")
	checkRepairBytes(t, filepath.Join(b.root, "workers/lobby/data/var/servers/world/level.dat"), "untouched")
	require.NoFileExists(t, filepath.Join(b.root, "cp/data/jianmanager.db-journal"))
	restored, err := register.LoadIdentity(etc)
	require.NoError(t, err)
	require.Equal(t, &id, restored)
}

func TestBackupRefusesUnsafeTargetsAndContent(t *testing.T) {
	b := newBackupFixture(t)
	args := []string{"--dir", b.root}
	require.ErrorIs(t, runBackup("restore", args), errUsage)
	require.ErrorIs(t, runBackup("backup", append(args, "--output", filepath.Join(b.root, "cp", "data", "copy"))), errRefused)
	require.ErrorIs(t, runBackup("backup", append(args, "--output", t.TempDir())), errRefused)
	require.ErrorIs(t, runBackup("backup", append(args, "--output", "https://example.invalid/test")), errRefused)
	unlock, err := lockDeployment(b.root)
	require.NoError(t, err)
	require.ErrorIs(t, runBackup("backup", args), errRefused)
	unlock()
	stopped := inspectRepairService
	inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
		return registrationState{}, nil
	}
	require.ErrorIs(t, runBackup("backup", args), errRefused)
	inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
		return registrationState{}, ErrServicePermission
	}
	require.ErrorIs(t, runBackup("backup", args), errRefused)
	inspectRepairService = stopped
	token := "workers/lobby/data/etc/jmctl-enroll.token"
	writeBackupFixture(t, b.root, token, "secret")
	require.ErrorIs(t, runBackup("backup", args), errRefused)
	require.NoError(t, os.Remove(filepath.Join(b.root, token)))
	outside := filepath.Join(t.TempDir(), "secret")
	writeBackupFixture(t, filepath.Dir(outside), "secret", "external")
	db := filepath.Join(b.root, "cp/data/jianmanager.db")
	require.NoError(t, os.Link(outside, db))
	require.ErrorContains(t, runBackup("backup", args), "硬链接")
	require.NoError(t, os.Remove(db))
	if os.Symlink(outside, db) == nil {
		require.ErrorContains(t, runBackup("backup", args), "链接")
		require.NoError(t, os.Remove(db))
	}
	writeBackupFixture(t, b.root, "cp/data/jianmanager.db", "initial")
	f, err := os.OpenFile(db, os.O_RDWR, 0)
	require.NoError(t, err)
	require.NoError(t, lockFile(f))
	require.ErrorContains(t, runBackup("backup", args), "占用")
	require.NoError(t, f.Close())
	writeBackupFixture(t, b.root, "cp/control-plane.yml", "database:\n  driver: mysql\n  dsn: secret-external\n")
	err = runBackup("backup", args)
	require.ErrorContains(t, err, "SQLite")
	require.NotContains(t, err.Error(), "secret-external")
	records, err := b.list()
	require.NoError(t, err)
	require.Empty(t, records)
}

func TestBackupRestoreRefusesDigestVersionAndCrossDeployment(t *testing.T) {
	b := newBackupFixture(t)
	writeBackupFixture(t, b.root, "cp/data/jianmanager.db", "initial")
	require.NoError(t, runBackup("backup", []string{"--dir", b.root}))
	records, err := b.list()
	require.NoError(t, err)
	require.Len(t, records, 1)
	src := records[0].Directory
	foreign := newBackupFixture(t)
	require.ErrorContains(t, runBackup("restore", []string{"--dir", foreign.root, "--from", src, "--yes"}), "部署")
	args := []string{"--dir", b.root, "--from", src, "--yes"}
	writeBackupFixture(t, b.root, "cp/data/jianmanager.db", "new-value")
	writeBackupFixture(t, src, "cp/data/jianmanager.db", "tampered")
	require.ErrorContains(t, runBackup("restore", args), "摘要")
	writeBackupFixture(t, src, "cp/data/jianmanager.db", "initial")
	raw, err := os.ReadFile(filepath.Join(src, "manifest.json"))
	require.NoError(t, err)
	var m backupManifest
	require.NoError(t, json.Unmarshal(raw, &m))
	m.Version = "v2"
	modified, err := json.Marshal(m)
	require.NoError(t, err)
	writeBackupFixture(t, src, "manifest.json", string(modified))
	require.ErrorContains(t, runBackup("restore", args), "版本")
	writeBackupFixture(t, src, "manifest.json", string(raw)+" ")
	require.ErrorContains(t, runBackup("restore", args), "登记")
	checkRepairBytes(t, filepath.Join(b.root, "cp/data/jianmanager.db"), "new-value")
}

func TestBackupFailedPublishRollsBackOriginals(t *testing.T) {
	b := newBackupFixture(t)
	writeBackupFixture(t, b.root, "cp/data/jianmanager.db", "original")
	before, err := b.capture("", "backup")
	require.NoError(t, err)
	stage := filepath.Join(b.index, "staged")
	require.NoError(t, makeInstallPrivateDir(stage))
	writeBackupFixture(t, stage, "cp/control-plane.yml", "temporary")
	next := maps.Clone(before.Files)
	next["cp/control-plane.yml"] = testJmctlSHA([]byte("temporary"))
	next["cp/data/jianmanager.db"] = testJmctlSHA([]byte("missing"))
	require.Error(t, b.publishRestore(stage, before, next))
	require.NoError(t, b.verifyFiles(b.root, before))
}
