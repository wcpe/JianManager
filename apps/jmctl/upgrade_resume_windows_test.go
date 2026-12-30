package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpgradeImportsPreviousWorkerImage(t *testing.T) {
	for _, valid := range []bool{true, false} {
		t.Run(map[bool]string{true: "trusted", false: "changed"}[valid], func(t *testing.T) {
			f, src := offlineUpgradeFixture(t)
			m, e := loadJmctlManifest(f.root)
			require.NoError(t, e)
			old := filepath.Join(f.root, "workers", "lobby", "versions", "v0", "worker.exe")
			require.NoError(t, os.MkdirAll(filepath.Dir(old), 0700))
			require.NoError(t, os.WriteFile(old, []byte("worker-v0"), 0700))
			for i, c := range m.Components {
				if c.Role == "worker" && c.NodeName == "lobby" {
					m.Components[i].PreviousVersion = &upgradeRevision{Version: "v0", SHA256: testJmctlSHA([]byte("worker-v0")), EmergencySHA256: testJmctlSHA([]byte("tool-v0"))}
				}
			}
			require.NoError(t, writeJmctlManifest(f.root, m))
			if !valid {
				require.NoError(t, os.WriteFile(old, []byte("changed"), 0700))
			}
			_, err := executeUpgrade("worker", "upgrade", []string{"--dir", f.root, "--source", src, "--name", "lobby"})
			m, e = loadJmctlManifest(f.root)
			require.NoError(t, e)
			c, ok := findManifestServiceComponent(m, "worker", "lobby")
			require.True(t, ok)
			if !valid {
				require.Error(t, err)
				require.NotContains(t, m.RetainedWorkerImages, workerImageKey("lobby", "v0"))
				require.Error(t, verifyEmergencyWorkerImage(m, c, old))
				return
			}
			require.NoError(t, err)
			require.Equal(t, "v1", c.PreviousVersion.Version)
			require.NoError(t, verifyEmergencyWorkerImage(m, c, old))
			require.Error(t, verifyEmergencyWorkerImage(m, c, filepath.Join(f.root, "workers", "other", "versions", "v0", "worker.exe")))
		})
	}
}
