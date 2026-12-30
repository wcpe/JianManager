package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLegacyReleaseProcessNames(t *testing.T) {
	for _, name := range []string{"jianmanager-worker.exe", "worker-linux-amd64", "worker-windows-amd64.exe", "jianmanager-worker"} {
		require.Equal(t, "worker", binaryBase(name))
	}
	for _, name := range []string{"jianmanager-cp", "control-plane-linux-amd64", "control-plane-slim-linux-amd64", "control-plane-windows-amd64.exe", "control-plane-slim-windows-amd64.exe"} {
		require.Equal(t, "control-plane", binaryBase(name))
	}
	require.NotEqual(t, "worker", binaryBase("worker-helper.exe"))
}

func TestLegacyExplicitUnknownDirectoryIgnoresManagedCWD(t *testing.T) {
	root, _ := opsTestManifest(t, "lobby")
	t.Chdir(root)
	for _, dir := range []string{t.TempDir(), filepath.Join(root, "legacy", "data")} {
		results := detectServicesForRoot(dir)
		require.Len(t, results, 2)
		for _, status := range results {
			require.Equal(t, "unknown", status.Source)
			require.Empty(t, status.Unit)
			require.False(t, status.Running)
		}
	}
}
