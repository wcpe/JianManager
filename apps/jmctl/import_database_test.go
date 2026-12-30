package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestImportSeparatesDatabaseFromWorker(t *testing.T) {
	for _, tc := range []struct {
		name, location, link string
	}{
		{"database in instance data", "worker/node-data/displaced.db", ""},
		{"database in logs", "worker/logs/displaced.db", ""},
		{"WAL alias in instance data", "cp/db/legacy.db", "-wal"},
		{"SHM alias in logs", "cp/db/legacy.db", "-shm"},
		{"journal alias in instance data", "cp/db/legacy.db", "-journal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, req := legacyFixture(t, InstallAll)
			db := filepath.Join(root, tc.location)
			if tc.link == "" {
				legacyWrite(t, root, tc.location, "panel")
			} else {
				dir := filepath.Join(root, "worker", "node-data")
				if tc.link == "-shm" {
					dir = filepath.Join(root, "worker", "logs")
					require.NoError(t, os.MkdirAll(dir, 0700))
				}
				require.NoError(t, os.Link(db+tc.link, filepath.Join(dir, "other")))
			}
			legacyWrite(t, root, "cp/configs/control-plane.yaml", fmt.Sprintf("database:\n  dsn: %q\n", db))
			_, err := planLegacyImport(root, req.Destination, req.Source, false)
			require.ErrorContains(t, err, "面板数据库")
			require.NoDirExists(t, req.Destination)
			require.NoFileExists(t, filepath.Join(root, "cp", legacyMarker))
			require.NoFileExists(t, filepath.Join(root, "worker", legacyMarker))
		})
	}
}
