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

// digestOf 与写入路径使用同一规范化口径：原文即规范化形，直接取 SHA256 小写十六进制。
func digestOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// TestObservationDigestUniqueness 验证数值形分支名在联合唯一键下互不碰撞且原文无损。
// 修复前 varbinary 在 SQLite 落 NUMERIC 亲和：001/1、1e3/1000 互相碰撞，且纯数字分支被转 INTEGER 有损存储。
// 用 map 写入而非模型结构体：迁移测试要能在旧 schema 上表达「期望的终态行为」，红灯必须是运行期断言失败。
func TestObservationDigestUniqueness(t *testing.T) {
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "control.db")}
	for boot := 1; boot <= 3; boot++ {
		db, err := New(cfg)
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, AutoMigrate(db))
		require.True(t, db.Migrator().HasColumn(&model.GitOpsObservation{}, "BranchDigest"))
		if boot == 1 {
			// 同 owner/repo 下数值形分支两两组合：旧 NUMERIC 亲和唯一索引下它们互相碰撞；
			// Beta/beta 验证大小写差异必须保留。
			for _, pair := range [][2]string{{"001", "1"}, {"1e3", "1000"}, {"Beta", "beta"}} {
				for i, branch := range pair {
					commit := fmt.Sprintf("%040x", len(branch)*16+i)
					row := map[string]any{
						"owner": "team", "repo": "config", "branch": branch, "branch_digest": digestOf(branch),
						"commit_sha": commit, "tree_sha": commit, "observed_at": "2026-01-01 00:00:00",
					}
					require.NoError(t, db.Table("gitops_observations").Create(row).Error, "分支 %q 必须能独立入库", branch)
				}
			}
		}
		// 六个分支必须各自独立存在（修复前：001/1 与 1e3/1000 碰撞）。
		var count int64
		require.NoError(t, db.Table("gitops_observations").Count(&count).Error)
		require.EqualValues(t, 6, count)
		// 原文无损读回：纯数字分支不得被转为整数形态。
		for _, branch := range []string{"001", "1e3"} {
			var got []string
			require.NoError(t, db.Table("gitops_observations").Where("branch_digest = ?", digestOf(branch)).Pluck("branch", &got).Error)
			require.Equal(t, []string{branch}, got, "分支 %q 的原文必须无损保留", branch)
		}
		// 同 digest 同 commit 重复写入必须被唯一索引拒绝（OnConflict DoNothing 的底层保障）。
		// 提交值与 001 种子行一致（len*16+i = 48），仅变更 owner 大小写不影响小写化前的直接写入。
		dup := map[string]any{
			"owner": "team", "repo": "config", "branch": "001", "branch_digest": digestOf("001"),
			"commit_sha": fmt.Sprintf("%040x", 3*16), "tree_sha": fmt.Sprintf("%040x", 3*16), "observed_at": "2026-01-01 00:00:00",
		}
		require.Error(t, db.Table("gitops_observations").Create(dup).Error, "同坐标同摘要必须触发唯一约束")
		// 同分支但不同 commit 是合法的新观测，不得被误拒。
		fresh := map[string]any{
			"owner": "team", "repo": "config", "branch": "001", "branch_digest": digestOf("001"),
			"commit_sha": fmt.Sprintf("%040x", 999), "tree_sha": fmt.Sprintf("%040x", 999), "observed_at": "2026-01-01 00:00:00",
		}
		require.NoError(t, db.Table("gitops_observations").Create(fresh).Error, "同分支新提交必须允许入库")
		require.NoError(t, db.Table("gitops_observations").Where("commit_sha = ?", fmt.Sprintf("%040x", 999)).Delete(&model.GitOpsObservation{}).Error)
		t.Logf("启动 %d，观测 %d 条，数值形分支互不碰撞且原文无损", boot, count)
		require.NoError(t, sqlDB.Close())
	}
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
				row := map[string]any{
					"type": string(model.AssetTypeCore), "package_key": "paper", "source_key": "local",
					"version": version, "version_digest": digestOf(version),
					"sha256": fmt.Sprintf("%064x", i+2), "asset_id": asset.ID, "registration": "manual", "created_by": 1,
					"created_at": "2026-01-01 00:00:00",
				}
				require.NoError(t, db.Table("artifact_catalog_versions").Create(row).Error, "版本 %q 必须能独立入库", version)
			}
		}
		var count int64
		require.NoError(t, db.Table("artifact_catalog_versions").Count(&count).Error)
		require.EqualValues(t, 5, count)
		for _, version := range []string{"001", "1"} {
			var got []string
			require.NoError(t, db.Table("artifact_catalog_versions").Where("version_digest = ?", digestOf(version)).Pluck("version", &got).Error)
			require.Equal(t, []string{version}, got, "版本 %q 的原文必须无损保留", version)
		}
		t.Logf("启动 %d，目录版本 %d 条，数值形版本互不碰撞且原文无损", boot, count)
		require.NoError(t, sqlDB.Close())
	}
}

// TestDigestLegacyUpgrade 验证旧 schema 库存量升级：varbinary 分支列与原文唯一索引的表
// 经 AutoMigrate 后摘要列正确回填、联合唯一索引按摘要重建、原文保留、重复执行幂等。
func TestDigestLegacyUpgrade(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "control.db")
	open := func() (*gorm.DB, func()) {
		db, err := New(config.DatabaseConfig{Driver: "sqlite", DSN: dsn})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		return db, func() { require.NoError(t, sqlDB.Close()) }
	}

	// 第一阶段：手工还原修复前 schema（旧唯一索引按原文列组成、无摘要列）。
	db, closeDB := open()
	require.NoError(t, db.Exec(`CREATE TABLE gitops_observations (
		id INTEGER PRIMARY KEY AUTOINCREMENT, owner VARCHAR(39) NOT NULL, repo VARCHAR(100) NOT NULL,
		branch varbinary(255) NOT NULL, commit_sha VARCHAR(40) NOT NULL, tree_sha VARCHAR(40) NOT NULL,
		observed_at DATETIME NOT NULL)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX uniq_gitops_observation ON gitops_observations (owner, repo, branch, commit_sha)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE artifact_catalog_versions (
		id INTEGER PRIMARY KEY AUTOINCREMENT, type VARCHAR(16) NOT NULL, package_key VARCHAR(64) NOT NULL,
		source_key VARCHAR(64) NOT NULL, version text NOT NULL, sha256 char(64) NOT NULL, asset_id INTEGER NOT NULL,
		registration VARCHAR(16) NOT NULL, created_by INTEGER NOT NULL, created_at DATETIME)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_catalog_identity ON artifact_catalog_versions (type, package_key, source_key, version)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO gitops_observations (owner,repo,branch,commit_sha,tree_sha,observed_at) VALUES
		('team','config','Release','c1','t1',CURRENT_TIMESTAMP),('team','config','release','c2','t2',CURRENT_TIMESTAMP)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO artifact_catalog_versions (type,package_key,source_key,version,sha256,asset_id,registration,created_by,created_at) VALUES
		('core','paper','local','Beta','aaaa',1,'manual',1,CURRENT_TIMESTAMP),('core','paper','local','beta','bbbb',2,'manual',1,CURRENT_TIMESTAMP),
		('core','paper','local','001','cccc',3,'manual',1,CURRENT_TIMESTAMP)`).Error)
	closeDB()

	// 第二、三阶段：两次完整迁移验证幂等（含表重建、回填、索引归正）。
	for boot := 1; boot <= 2; boot++ {
		db, closeDB = open()
		require.NoError(t, AutoMigrate(db))
		require.True(t, db.Migrator().HasColumn(&model.GitOpsObservation{}, "BranchDigest"))
		require.True(t, db.Migrator().HasColumn(&model.ArtifactCatalogVersion{}, "VersionDigest"))

		// 存量行摘要必须按原文正确回填，大小写差异保留。
		type obs struct{ Branch, BranchDigest, Cmt string }
		var observations []obs
		require.NoError(t, db.Table("gitops_observations").Select("branch, branch_digest, commit_sha AS cmt").Order("commit_sha").Scan(&observations).Error)
		require.Len(t, observations, 2)
		require.Equal(t, obs{Branch: "Release", BranchDigest: digestOf("Release"), Cmt: "c1"}, observations[0])
		require.Equal(t, obs{Branch: "release", BranchDigest: digestOf("release"), Cmt: "c2"}, observations[1])

		type cat struct{ Version, VersionDigest string }
		var versions []cat
		require.NoError(t, db.Table("artifact_catalog_versions").Select("version, version_digest").Order("sha256").Scan(&versions).Error)
		require.Len(t, versions, 3)
		require.Equal(t, cat{Version: "Beta", VersionDigest: digestOf("Beta")}, versions[0])
		require.Equal(t, cat{Version: "beta", VersionDigest: digestOf("beta")}, versions[1])
		require.Equal(t, cat{Version: "001", VersionDigest: digestOf("001")}, versions[2])

		// 联合唯一索引必须已按摘要列重建。
		for _, check := range []struct {
			m any
			i string
			c []string
		}{
			{&model.GitOpsObservation{}, "uniq_gitops_observation", []string{"owner", "repo", "branch_digest", "commit_sha"}},
			{&model.ArtifactCatalogVersion{}, "idx_catalog_identity", []string{"type", "package_key", "source_key", "version_digest"}},
		} {
			correct, err := identityDigestIndexIsCorrect(db, check.m, check.i, check.c)
			require.NoError(t, err)
			require.True(t, correct, "%s 必须按摘要列组成", check.i)
		}

		// 升级后同 commit 的大小写分支新观测按摘要去重语义入库：Release 新提交允许，
		// release 同 commit 同 digest 重复拒绝。
		require.NoError(t, db.Table("gitops_observations").Create(map[string]any{
			"owner": "team", "repo": "config", "branch": "Release", "branch_digest": digestOf("Release"),
			"commit_sha": "c9", "tree_sha": "t9", "observed_at": "2026-01-01 00:00:00",
		}).Error)
		require.Error(t, db.Table("gitops_observations").Create(map[string]any{
			"owner": "team", "repo": "config", "branch": "release", "branch_digest": digestOf("release"),
			"commit_sha": "c2", "tree_sha": "t2", "observed_at": "2026-01-01 00:00:00",
		}).Error)
		require.NoError(t, db.Table("gitops_observations").Where("commit_sha = ?", "c9").Delete(&model.GitOpsObservation{}).Error)
		t.Logf("升级第 %d 轮：摘要回填正确、索引按摘要重建、大小写身份保留", boot)
		closeDB()
	}
}
