package database

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

func digestOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// TestCatalogDigestUniqueness 验证数值形版本号在目录联合唯一键下互不碰撞且原文无损。
func TestCatalogDigestUniqueness(t *testing.T) {
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "control.db")}
	for boot := 1; boot <= 3; boot++ {
		db, err := New(cfg)
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, AutoMigrate(db))
		require.True(t, db.Migrator().HasColumn(&model.ArtifactCatalogVersion{}, "VersionDigest"))
		if boot == 1 {
			asset := model.Asset{Type: model.AssetTypeCore, Name: "core", Filename: "core.jar", Size: 1, SHA256: fmt.Sprintf("%064x", 1), StorageBackend: model.AssetBackendLocal, StorageState: model.AssetStorageHot, RelPath: "core.jar"}
			require.NoError(t, db.Create(&asset).Error)
			for i, version := range []string{"001", "1", "Beta", "beta", "2 +rc1"} {
				row := map[string]any{"type": string(model.AssetTypeCore), "package_key": "paper", "source_key": "local", "version": version, "version_digest": digestOf(version), "sha256": fmt.Sprintf("%064x", i+2), "asset_id": asset.ID, "registration": "manual", "created_by": 1, "created_at": "2026-01-01 00:00:00"}
				require.NoError(t, db.Table("artifact_catalog_versions").Create(row).Error)
			}
		}
		var count int64
		require.NoError(t, db.Table("artifact_catalog_versions").Count(&count).Error)
		require.EqualValues(t, 5, count)
		for _, version := range []string{"001", "1"} {
			var got []string
			require.NoError(t, db.Table("artifact_catalog_versions").Where("version_digest = ?", digestOf(version)).Pluck("version", &got).Error)
			require.Equal(t, []string{version}, got)
		}
		require.NoError(t, sqlDB.Close())
	}
}

// TestCatalogDigestLegacyUpgrade 验证旧目录表升级时摘要回填、唯一索引归正和重复启动幂等。
func TestCatalogDigestLegacyUpgrade(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "control.db")
	open := func() (*gorm.DB, func()) {
		db, err := New(config.DatabaseConfig{Driver: "sqlite", DSN: dsn})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		return db, func() { require.NoError(t, sqlDB.Close()) }
	}
	db, closeDB := open()
	require.NoError(t, db.Exec(`CREATE TABLE artifact_catalog_versions (
		id INTEGER PRIMARY KEY AUTOINCREMENT, type VARCHAR(16) NOT NULL, package_key VARCHAR(64) NOT NULL,
		source_key VARCHAR(64) NOT NULL, version text NOT NULL, sha256 char(64) NOT NULL, asset_id INTEGER NOT NULL,
		registration VARCHAR(16) NOT NULL, created_by INTEGER NOT NULL, created_at DATETIME)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_catalog_identity ON artifact_catalog_versions (type, package_key, source_key, version)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO artifact_catalog_versions (type,package_key,source_key,version,sha256,asset_id,registration,created_by,created_at) VALUES
		('core','paper','local','Beta','aaaa',1,'manual',1,CURRENT_TIMESTAMP),('core','paper','local','beta','bbbb',2,'manual',1,CURRENT_TIMESTAMP),
		('core','paper','local','001','cccc',3,'manual',1,CURRENT_TIMESTAMP)`).Error)
	closeDB()
	for boot := 1; boot <= 2; boot++ {
		db, closeDB = open()
		require.NoError(t, AutoMigrate(db))
		type row struct{ Version, VersionDigest string }
		var rows []row
		require.NoError(t, db.Table("artifact_catalog_versions").Select("version, version_digest").Order("sha256").Scan(&rows).Error)
		require.Equal(t, []row{{"Beta", digestOf("Beta")}, {"beta", digestOf("beta")}, {"001", digestOf("001")}}, rows)
		correct, err := artifactCatalogDigestIndexIsCorrect(db)
		require.NoError(t, err)
		require.True(t, correct)
		closeDB()
	}
}
