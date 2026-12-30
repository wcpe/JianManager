package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func testJmctlSHA(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

func TestJmctlManifestWriteLoadAndRejectTraversal(t *testing.T) {
	root := t.TempDir()
	m := &jmctlManifest{SchemaVersion: 1, DeploymentID: "dep-test", InstallRoot: root, Components: []jmctlManifestComponent{{Role: "worker", NodeName: "lobby", Managed: true, ProgramPath: "workers/lobby/versions/v1/worker.exe", ConfigPath: "workers/lobby/worker.yml", DataPath: "workers/lobby/data", SHA256: testJmctlSHA([]byte("worker"))}}}
	require.NoError(t, writeJmctlManifest(root, m))
	got, err := loadJmctlManifest(root)
	require.NoError(t, err)
	require.Equal(t, "dep-test", got.DeploymentID)
	bad := *m
	bad.Components = []jmctlManifestComponent{{Role: "worker", Managed: true, ProgramPath: "../outside/worker.exe", SHA256: testJmctlSHA([]byte("worker"))}}
	require.Error(t, writeJmctlManifest(root, &bad))
}

func TestDiscoverJmctlManagedAndLegacy(t *testing.T) {
	managed := t.TempDir()
	require.NoError(t, writeJmctlManifest(managed, &jmctlManifest{SchemaVersion: 1, DeploymentID: "managed", InstallRoot: managed, Components: []jmctlManifestComponent{{Role: "control-plane", Managed: true, ProgramPath: "cp/control-plane.exe"}}}))
	legacy := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(legacy, "workers", "lobby"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "workers", "lobby", "worker.yml"), []byte("control_plane: localhost:9100\n"), 0o644))
	result := discoverJmctlDeployments([]string{managed, legacy})
	require.Len(t, result.Candidates, 2)
	kinds := map[string]bool{}
	for _, c := range result.Candidates {
		kinds[c.Kind] = true
	}
	require.True(t, kinds["managed"])
	require.True(t, kinds["legacy"])
}

func TestRepairJmctlComponentUsesVerifiedSameVersionArtifact(t *testing.T) {
	root := t.TempDir()
	versionDir := filepath.Join(root, "versions", "v1")
	require.NoError(t, os.MkdirAll(versionDir, 0o755))
	source := filepath.Join(versionDir, "worker.exe")
	payload := []byte("verified worker binary")
	require.NoError(t, os.WriteFile(source, payload, 0o755))
	target := filepath.Join(root, "workers", "lobby", "worker.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
	require.NoError(t, os.WriteFile(target, []byte("damaged"), 0o755))
	result, err := repairJmctlComponent(root, jmctlManifestComponent{Role: "worker", NodeName: "lobby", Managed: true, ProgramPath: "workers/lobby/worker.exe", Version: "v1", SHA256: testJmctlSHA(payload)}, "")
	require.NoError(t, err)
	require.True(t, result.Changed)
	got, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, payload, got)
	result, err = repairJmctlComponent(root, jmctlManifestComponent{Role: "worker", NodeName: "lobby", Managed: true, ProgramPath: "workers/lobby/worker.exe", Version: "v1", SHA256: testJmctlSHA(payload)}, "")
	require.NoError(t, err)
	require.False(t, result.Changed)
}

func TestRepairJmctlComponentRejectsUnmanagedRunningAndWrongDigest(t *testing.T) {
	root := t.TempDir()
	_, err := repairJmctlComponent(root, jmctlManifestComponent{Role: "worker", Managed: false, ProgramPath: "worker.exe", SHA256: testJmctlSHA([]byte("x"))}, "")
	require.Error(t, err)
	_, err = repairJmctlComponent(root, jmctlManifestComponent{Role: "worker", Managed: true, Running: true, ProgramPath: "worker.exe", SHA256: testJmctlSHA([]byte("x"))}, "")
	require.Error(t, err)
	_, err = repairJmctlComponent(root, jmctlManifestComponent{Role: "worker", Managed: true, ProgramPath: "worker.exe", SHA256: testJmctlSHA([]byte("x"))}, "")
	require.Error(t, err)
}
