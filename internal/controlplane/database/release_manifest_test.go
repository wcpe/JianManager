package database

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestAutoMigrateReleaseManifestTables(t *testing.T) {
	db, err := New(config.DatabaseConfig{Driver: "sqlite", DSN: "file:release_manifest_migrate?mode=memory&cache=shared"})
	require.NoError(t, err)
	cleanupDB(t, db)
	require.NoError(t, AutoMigrate(db))
	for _, table := range []string{"release_manifests", "release_manifest_items", "release_manifest_target_snapshots", "release_manifest_verifications", "release_manifest_supersessions", "release_artifact_locks"} {
		require.True(t, db.Migrator().HasTable(table), table)
	}
	require.True(t, db.Migrator().HasIndex(&model.ReleaseManifest{}, "uniq_release_manifest_owner_digest"))
}

func TestReleaseManifestDigestUniquenessIsOwnerScoped(t *testing.T) {
	db, err := New(config.DatabaseConfig{Driver: "sqlite", DSN: "file:release_manifest_owner_scope?mode=memory&cache=shared"})
	require.NoError(t, err)
	cleanupDB(t, db)
	require.NoError(t, AutoMigrate(db))
	base := model.ReleaseManifest{Revision: 1, SourceCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SourceTree: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Environment: "prod", ArtifactLockID: "lock", ConfigDigest: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", ArtifactLockDigest: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", TargetSnapshotDigest: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", Digest: "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", State: "candidate"}
	first := base
	first.CreatedBy = 1
	second := base
	second.CreatedBy = 2
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)
	third := base
	third.CreatedBy = 1
	require.Error(t, db.Create(&third).Error)
}
