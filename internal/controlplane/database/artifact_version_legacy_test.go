package database

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/memdb"
)

func TestAutoMigrateLegacyArtifactVersionDigest(t *testing.T) {
	for _, key := range []string{"version", "version_digest"} {
		t.Run(key, func(t *testing.T) {
			db := memdb.Open(t)
			require.NoError(t, db.AutoMigrate(&model.ArtifactVersion{}))
			require.NoError(t, db.Exec("ALTER TABLE artifact_versions ADD COLUMN version_digest char(64) NOT NULL").Error)
			if key == "version_digest" {
				require.NoError(t, db.Migrator().DropIndex(&model.ArtifactVersion{}, artifactVersionSourceVersionIndexName))
				require.NoError(t, db.Exec("CREATE UNIQUE INDEX idx_artifact_versions_source_version ON artifact_versions (source_id,version_digest)").Error)
			}
			require.NoError(t, db.Exec(`INSERT INTO artifact_versions
				(id,package_id,source_id,version,release_ref,asset_name,expected_sha256,source_url,version_digest)
				VALUES (1,1,2,'1.0','local-upload','probe.jar','fixture','local://upload/1','legacy')`).Error)
			newVersion := model.ArtifactVersion{PackageID: 1, SourceID: 2, Version: "1.1",
				ReleaseRef: "local-upload", AssetName: "next.jar", ExpectedSHA256: "next", SourceURL: "local://upload/2"}
			require.ErrorContains(t, db.Create(&newVersion).Error, "version_digest")
			for range 2 {
				require.NoError(t, AutoMigrate(db))
				require.False(t, db.Migrator().HasColumn("artifact_versions", "version_digest"))
				require.True(t, db.Migrator().HasColumn("artifact_catalog_versions", "version_digest"))
				ok, err := artifactVersionSourceVersionIndexIsCorrect(db)
				require.NoError(t, err)
				require.True(t, ok)
			}
			var existing model.ArtifactVersion
			require.NoError(t, db.First(&existing, 1).Error)
			require.Equal(t, "1.0", existing.Version)
			require.Equal(t, "fixture", existing.ExpectedSHA256)
			require.NoError(t, db.Create(&newVersion).Error)
			newVersion.ID = 0
			require.Error(t, db.Create(&newVersion).Error)
			newVersion.SourceID = 3
			require.NoError(t, db.Create(&newVersion).Error)
		})
	}
}
