package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// 同一个版本的快照不能依赖上一次升级来自哪个版本或使用了哪个制品目录。
func TestBackupAfterVersionRecovery(t *testing.T) {
	b := newBackupFixture(t)
	want := b.components
	for _, phase := range []string{"cancelled", "recovered", "complete"} {
		b.manifest.LastOperation = &jmctlManifestOperation{Kind: "upgrade", Phase: phase}
		b.manifest.Components[0].PreviousVersion = &upgradeRevision{Version: "previous"}
		b.manifest.Components[0].SourceType = "offline"
		require.NoError(t, writeJmctlManifest(b.root, b.manifest))
		require.NoError(t, b.prepare())
		require.Equal(t, want, b.components)
	}
	b.manifest.LastOperation.Phase = "switching"
	require.NoError(t, writeJmctlManifest(b.root, b.manifest))
	require.Error(t, b.prepare())
	b.manifest.LastOperation.Phase = "complete"
	b.manifest.PendingUpgrade = &upgradePending{}
	require.True(t, b.manifest.hasPendingOperation())
}

func TestBackupImportedPair(t *testing.T) {
	old, req := legacyFixture(t, InstallAll)
	require.NoError(t, runImport([]string{"--dir", old, "--destination", req.Destination, "--source", req.Source, "--yes"}))
	saved := inspectRepairService
	t.Cleanup(func() { inspectRepairService = saved })
	inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
		return registrationState{Stopped: true}, nil
	}
	out := filepath.Join(t.TempDir(), "snapshot")
	require.NoError(t, runBackup("backup", []string{"--dir", req.Destination, "--output", out, "--json"}))
	require.NoError(t, runBackup("restore", []string{"--dir", req.Destination, "--from", out, "--json"}))
}
