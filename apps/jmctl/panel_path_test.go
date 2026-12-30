package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPanelAmbiguousDatabaseRejectedBeforePublication(t *testing.T) {
	for _, bad := range []string{"panel#1", "panel?mode=ro"} {
		t.Run(bad, func(t *testing.T) {
			root, r := legacyFixture(t, InstallCP)
			r.Destination = filepath.Join(t.TempDir(), bad)
			_, err := PlanLocalInstall(r)
			require.Error(t, err)
			_, err = planLegacyImport(root, r.Destination, r.Source, false)
			require.Error(t, err)
			require.NoDirExists(t, r.Destination)
			require.NoFileExists(t, filepath.Join(root, legacyMarker))
			m := &jmctlManifest{Components: []jmctlManifestComponent{{Role: "control-plane", Managed: true}}}
			_, _, err = upgradeSelection(r.Destination, m, "control-plane", "")
			require.ErrorIs(t, err, errRefused)
		})
	}
}
