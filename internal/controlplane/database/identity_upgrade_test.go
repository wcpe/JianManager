package database

import (
	"bytes"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// openIdentityDB 复用同一测试库文件，以真实关闭、重开验证迁移能否接着上轮完成。
func openIdentityDB(t *testing.T, dsn string) (*gorm.DB, func()) {
	t.Helper()
	db, err := New(config.DatabaseConfig{Driver: "sqlite", DSN: dsn})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	return db, func() { require.NoError(t, pool.Close()) }
}

// TestArtifactVersionLegacyIdentity 验证旧版误建的单列索引升级时不改变选版与资产引用。
func TestArtifactVersionLegacyIdentity(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "identity.db")
	db, closeDB := openIdentityDB(t, dsn)
	require.NoError(t, db.AutoMigrate(&model.Asset{}, &model.ArtifactPackage{}, &model.ArtifactSource{}, &model.Node{}, &model.Instance{}))
	require.NoError(t, db.Exec(`CREATE TABLE artifact_versions (
		id INTEGER PRIMARY KEY AUTOINCREMENT, package_id INTEGER NOT NULL, source_id INTEGER NOT NULL,
		version VARCHAR(128) NOT NULL, release_ref VARCHAR(255) NOT NULL, asset_name VARCHAR(255) NOT NULL,
		expected_sha256 CHAR(64) NOT NULL, source_url VARCHAR(1024) NOT NULL, asset_id INTEGER DEFAULT 0,
		cached_at DATETIME, last_error VARCHAR(512), created_at DATETIME, updated_at DATETIME)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_artifact_versions_source_version ON artifact_versions(source_id)`).Error)
	pkg := model.ArtifactPackage{ID: 11, Key: model.ServerProbePackageKey, Name: "ServerProbe", AssetType: model.AssetTypeServerProbe, DefaultVersionID: 51}
	source := model.ArtifactSource{ID: 21, PackageID: pkg.ID, Provider: model.ArtifactProviderLocalUpload, Name: "本地上传", Config: "{}", Enabled: true}
	asset := model.Asset{ID: 31, Type: pkg.AssetType, Name: "probe", Filename: "probe.jar", SHA256: digestOf("jar"), Size: 3}
	node := model.Node{ID: 41, Name: "node", ProbeVersionID: 51}
	inst := model.Instance{ID: 61, Name: "paper", NodeID: node.ID, ProbeVersionID: 51, ProcessType: model.ProcessTypeDirect, StartCommand: "java"}
	for _, row := range []any{&pkg, &source, &asset, &node, &inst} {
		require.NoError(t, db.Create(row).Error)
	}
	require.NoError(t, db.Exec(`INSERT INTO artifact_versions
		(id, package_id, source_id, version, release_ref, asset_name, expected_sha256, source_url, asset_id, cached_at)
		VALUES (51, 11, 21, '001', 'local-upload', 'probe.jar', ?, 'local://upload/31', 31, CURRENT_TIMESTAMP)`, asset.SHA256).Error)
	closeDB()

	for boot := 1; boot <= 3; boot++ {
		db, closeDB = openIdentityDB(t, dsn)
		require.NoError(t, AutoMigrate(db))
		correct, err := identityDigestIndexIsCorrect(db, &model.ArtifactVersion{}, artifactVersionSourceVersionIndexName, []string{"source_id", "version_digest"})
		require.NoError(t, err)
		require.True(t, correct)
		var entry model.ArtifactVersion
		require.NoError(t, db.Where("source_id = ? AND version_digest = ?", source.ID, digestOf("001")).First(&entry).Error)
		require.Equal(t, uint(51), entry.ID)
		require.Equal(t, pkg.ID, entry.PackageID)
		require.Equal(t, source.ID, entry.SourceID)
		require.Equal(t, "001", entry.Version)
		require.Equal(t, asset.ID, entry.AssetID)
		require.Equal(t, asset.SHA256, entry.ExpectedSHA256)
		require.NotNil(t, entry.CachedAt)
		var defaults []uint
		require.NoError(t, db.Raw(`SELECT default_version_id FROM artifact_packages WHERE id=11
			UNION ALL SELECT probe_version_id FROM nodes WHERE id=41 UNION ALL SELECT probe_version_id FROM instances WHERE id=61`).Scan(&defaults).Error)
		require.Equal(t, []uint{51, 51, 51}, defaults)
		if boot == 1 {
			for _, v := range []string{"1", "Beta", "beta"} {
				require.NoError(t, db.Create(&model.ArtifactVersion{PackageID: pkg.ID, SourceID: source.ID, Version: v, AssetID: asset.ID}).Error)
			}
		}
		require.Error(t, db.Create(&model.ArtifactVersion{PackageID: pkg.ID, SourceID: source.ID, Version: "001", AssetID: asset.ID}).Error)
		var count int64
		require.NoError(t, db.Model(&model.ArtifactVersion{}).Count(&count).Error)
		require.EqualValues(t, 4, count)
		t.Logf("启动 %d，来源 %d，版本 %d 条，原选版 %v，资产 %d", boot, entry.SourceID, count, defaults, entry.AssetID)
		closeDB()
	}
}

// TestDigestUpgradePreservesAmbiguousRows 跨批重复也要中止，不能丢掉任一资产引用或首次观测时间。
func TestDigestUpgradePreservesAmbiguousRows(t *testing.T) {
	for _, tc := range []struct {
		name, table, create, insert, read string
	}{
		{"目录", "artifact_catalog_versions", `CREATE TABLE artifact_catalog_versions (id INTEGER PRIMARY KEY, type TEXT, package_key TEXT, source_key TEXT, version TEXT, asset_id INTEGER)`,
			`INSERT INTO artifact_catalog_versions VALUES (?, 'core', 'paper', 'local', ?, ?)`, `SELECT asset_id FROM artifact_catalog_versions ORDER BY id`},
		{"观测", "gitops_observations", `CREATE TABLE gitops_observations (id INTEGER PRIMARY KEY, owner TEXT, repo TEXT, branch TEXT, commit_sha TEXT, observed_at INTEGER)`,
			`INSERT INTO gitops_observations VALUES (?, 'team', 'repo', ?, 'c', ?)`, `SELECT observed_at FROM gitops_observations ORDER BY id`},
		{"通用版本", "artifact_versions", `CREATE TABLE artifact_versions (id INTEGER PRIMARY KEY, source_id INTEGER, version TEXT, asset_id INTEGER)`,
			`INSERT INTO artifact_versions VALUES (?, 5, ?, ?)`, `SELECT asset_id FROM artifact_versions ORDER BY id`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, closeDB := openIdentityDB(t, filepath.Join(t.TempDir(), "ambiguous.db"))
			defer closeDB()
			require.NoError(t, db.Exec(tc.create).Error)
			var refs []int
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				for id := 1; id <= 301; id++ {
					if err := tx.Exec(tc.insert, id, fmt.Sprintf("v%d", id%300), id+100).Error; err != nil {
						return err
					}
					refs = append(refs, id+100)
				}
				return nil
			}))
			for range 2 {
				err := prepareIdentityDigestColumns(db)
				var got []int
				require.NoError(t, db.Raw(tc.read).Scan(&got).Error)
				require.Len(t, got, len(refs), "重复行包含不同引用，不能直接合并")
				require.Equal(t, refs, got)
				require.ErrorContains(t, err, tc.table)
				require.ErrorContains(t, err, "301")
			}
		})
	}
}

// TestDigestUpgradeRejectsLostNumericText 旧数值亲和列只剩数值时不能推断前导零。
func TestDigestUpgradeRejectsLostNumericText(t *testing.T) {
	db, closeDB := openIdentityDB(t, filepath.Join(t.TempDir(), "numeric.db"))
	defer closeDB()
	require.NoError(t, db.Exec(`CREATE TABLE gitops_observations (id INTEGER PRIMARY KEY, owner TEXT, repo TEXT, branch VARBINARY(255), commit_sha TEXT)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO gitops_observations VALUES (71, 'team', 'config', '001', 'same')`).Error)
	for range 2 {
		err := prepareIdentityDigestColumns(db)
		require.ErrorContains(t, err, "gitops_observations")
		require.ErrorContains(t, err, "71")
		var storage string
		require.NoError(t, db.Raw(`SELECT typeof(branch) FROM gitops_observations WHERE id=71`).Scan(&storage).Error)
		require.Equal(t, "integer", storage)
	}
}

// TestDigestUpgradeRepairsIncompleteRows 校验已存在正确索引但摘要错误、互换及中断后残留空值的库。
func TestDigestUpgradeRepairsIncompleteRows(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "partial.db")
	db, closeDB := openIdentityDB(t, dsn)
	require.NoError(t, db.AutoMigrate(&model.ArtifactCatalogVersion{}))
	require.NoError(t, db.Exec(`INSERT INTO artifact_catalog_versions
		(id,type,package_key,source_key,version,version_digest,sha256,asset_id,registration,created_by) VALUES
		(41,'core','paper','local','Beta',?,'a',91,'manual',1),(43,'core','paper','local','beta',?,'b',92,'manual',1)`, digestOf("beta"), digestOf("Beta")).Error)
	require.NoError(t, db.Exec(`CREATE TABLE gitops_observations (
		id INTEGER PRIMARY KEY AUTOINCREMENT, owner VARCHAR(39) NOT NULL, repo VARCHAR(100) NOT NULL,
		branch TEXT NOT NULL, branch_digest CHAR(64), commit_sha VARCHAR(40) NOT NULL, tree_sha VARCHAR(40) NOT NULL,
		observed_at DATETIME NOT NULL)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO gitops_observations (owner,repo,branch,branch_digest,commit_sha,tree_sha,observed_at) VALUES
		('org','repo','001',NULL,'same','t',CURRENT_TIMESTAMP),('org','repo','1','','same','t',CURRENT_TIMESTAMP),
		('org','repo','Beta','wrong','same','t',CURRENT_TIMESTAMP),('org','repo','beta',?,'same','t',CURRENT_TIMESTAMP)`, digestOf("beta")).Error)
	require.NoError(t, db.Exec(`CREATE INDEX uniq_gitops_observation ON gitops_observations (branch_digest)`).Error)
	closeDB()
	for boot := 1; boot <= 3; boot++ {
		db, closeDB = openIdentityDB(t, dsn)
		require.NoError(t, AutoMigrate(db))
		var catalog []model.ArtifactCatalogVersion
		require.NoError(t, db.Order("id").Find(&catalog).Error)
		require.Len(t, catalog, 2)
		for i, v := range []string{"Beta", "beta"} {
			require.Equal(t, uint(41+i*2), catalog[i].ID)
			require.Equal(t, uint(91+i), catalog[i].AssetID)
			require.Equal(t, v, string(catalog[i].Version))
			require.Equal(t, digestOf(v), catalog[i].VersionDigest)
		}
		var observations []model.GitOpsObservation
		require.NoError(t, db.Order("id").Find(&observations).Error)
		require.Len(t, observations, 4)
		for i, v := range []string{"001", "1", "Beta", "beta"} {
			require.Equal(t, v, observations[i].Branch)
			require.Equal(t, digestOf(v), observations[i].BranchDigest)
		}
		require.Error(t, db.Exec(`UPDATE gitops_observations SET branch_digest=NULL WHERE id=1`).Error)
		t.Logf("启动 %d，已核实 %d 个目录引用和 %d 个观测摘要", boot, len(catalog), len(observations))
		closeDB()
	}
}

// TestDigestUpgradeResumesInterruptedBatch 验证前批提交、后批回滚、重新打开后续写及完成后不再扫描。
func TestDigestUpgradeResumesInterruptedBatch(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "resume.db")
	db, closeDB := openIdentityDB(t, dsn)
	require.NoError(t, db.Exec(`CREATE TABLE gitops_observations (
		id INTEGER PRIMARY KEY AUTOINCREMENT, owner TEXT NOT NULL, repo TEXT NOT NULL, branch TEXT NOT NULL,
		branch_digest CHAR(64), commit_sha TEXT NOT NULL, tree_sha TEXT NOT NULL, observed_at DATETIME NOT NULL)`).Error)
	require.NoError(t, db.Exec(`WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i < ?)
		INSERT INTO gitops_observations (id,owner,repo,branch,commit_sha,tree_sha,observed_at)
		SELECT i,'org','repo','b'||i,'commit','tree',CURRENT_TIMESTAMP FROM seq`, identityDigestBatchSize+2).Error)
	require.NoError(t, db.Exec(fmt.Sprintf(`CREATE TRIGGER fail_second_batch BEFORE UPDATE OF branch_digest ON gitops_observations
		WHEN OLD.id = %d BEGIN SELECT RAISE(ABORT, '模拟迁移中断'); END`, identityDigestBatchSize+2)).Error)
	require.ErrorContains(t, prepareIdentityDigestColumns(db), "模拟迁移中断")
	var populated int64
	require.NoError(t, db.Table("gitops_observations").Where("branch_digest IS NOT NULL").Count(&populated).Error)
	require.EqualValues(t, identityDigestBatchSize, populated)
	marked, err := identityDigestMigrationMarked(db, "gitops_observations")
	require.NoError(t, err)
	require.False(t, marked)
	require.NoError(t, db.Exec("DROP TRIGGER fail_second_batch").Error)
	closeDB()

	for boot := 1; boot <= 3; boot++ {
		db, closeDB = openIdentityDB(t, dsn)
		var trace bytes.Buffer
		db = db.Session(&gorm.Session{Logger: logger.New(log.New(&trace, "", 0), logger.Config{LogLevel: logger.Info})})
		require.NoError(t, prepareIdentityDigestColumns(db))
		require.NoError(t, db.AutoMigrate(&model.GitOpsObservation{}))
		require.NoError(t, migrateIdentityDigestIndexes(db))
		statements := trace.String()
		if boot == 1 {
			require.Contains(t, statements, "branch AS original")
			require.Equal(t, 2, strings.Count(statements, "WHERE id = "))
		}
		// 完成标记写入后重启不再读原文做分组，恢复首轮只补齐中断时留下的空摘要。
		if boot == 1 {
			require.Contains(t, statements, "INSERT INTO identity_digest_migrations")
		}
		if boot > 1 {
			require.NotContains(t, statements, "branch AS original")
			require.NotContains(t, statements, "GROUP BY")
		} else {
			require.Contains(t, statements, "branch AS original")
			require.Equal(t, 2, strings.Count(statements, "UPDATE `gitops_observations` SET `branch_digest`"))
		}
		var observations []model.GitOpsObservation
		require.NoError(t, db.Order("id").Find(&observations).Error)
		require.Len(t, observations, identityDigestBatchSize+2)
		for i, row := range observations {
			require.Equal(t, uint64(i+1), row.ID)
			require.Equal(t, digestOf(fmt.Sprintf("b%d", i+1)), row.BranchDigest)
		}
		t.Logf("恢复启动 %d，观测 %d 条，前批已持久化 %d 条", boot, len(observations), populated)
		closeDB()
	}
}
