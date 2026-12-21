package database

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/config"
)

func TestAutoMigrateReleaseManifestTables(t *testing.T) {
	db, err := New(config.DatabaseConfig{Driver: "sqlite", DSN: "file:release_manifest_migrate?mode=memory&cache=shared"})
	require.NoError(t, err)
	cleanupDB(t, db)
	require.NoError(t, AutoMigrate(db))
	for _, table := range []string{"release_manifests", "release_manifest_items", "release_manifest_target_snapshots", "release_manifest_verifications", "release_manifest_supersessions", "release_artifact_locks"} {
		require.True(t, db.Migrator().HasTable(table), table)
	}
}
