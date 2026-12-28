package database

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestGitOpsMigration 验证旧库升级及三次打开对绑定与唯一观测的保留。
func TestGitOpsMigration(t *testing.T) {
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "control.db")}
	for boot := 1; boot <= 3; boot++ {
		db, err := New(cfg)
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		if boot == 1 {
			require.NoError(t, db.AutoMigrate(&model.User{}))
			require.False(t, db.Migrator().HasTable("gitops_sources"))
		}
		require.NoError(t, AutoMigrate(db))
		m := db.Migrator()
		require.True(t, m.HasTable("gitops_sources"))
		require.True(t, m.HasTable("gitops_observations"))
		require.True(t, m.HasTable("gitops_workspaces"))
		require.True(t, m.HasTable("gitops_workspace_files"))
		require.True(t, m.HasTable("gitops_workspace_commits"))
		require.True(t, m.HasTable("gitops_workspace_conflicts"))
		require.True(t, m.HasTable("gitops_baselines"))
		require.True(t, m.HasTable("gitops_instance_overrides"))
		require.True(t, m.HasTable("gitops_secret_references"))
		require.True(t, m.HasIndex("gitops_observations", "uniq_gitops_observation"))
		if boot == 1 {
			require.NoError(t, db.Exec(`INSERT INTO gitops_sources (id,revision,owner,repo,branch,enabled,poll_seconds,state) VALUES (1,7,'team','config','Release',true,30,'syncing')`).Error)
			require.NoError(t, db.Exec(`INSERT INTO gitops_observations (owner,repo,branch,commit_sha,tree_sha,observed_at) VALUES ('team','config','Release','c','t',CURRENT_TIMESTAMP)`).Error)
		}
		var source struct {
			Revision      int
			Branch, State string
		}
		require.NoError(t, db.Table("gitops_sources").Take(&source).Error)
		require.Equal(t, 7, source.Revision)
		require.Equal(t, "Release", source.Branch)
		require.Equal(t, "syncing", source.State)
		var count int64
		require.NoError(t, db.Table("gitops_observations").Count(&count).Error)
		require.EqualValues(t, 1, count)
		t.Logf("启动 %d，修订 %d，分支 %s，状态 %s，观测 %d，唯一索引存在", boot, source.Revision, source.Branch, source.State, count)
		require.NoError(t, sqlDB.Close())
	}
}

// TestGitOpsMigrationRemovesLegacyBranchDigest 验证旧摘要列不会再次阻断观测写入。
func TestGitOpsMigrationRemovesLegacyBranchDigest(t *testing.T) {
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "legacy.db")}
	db, err := New(cfg)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })

	require.NoError(t, db.Exec(`CREATE TABLE gitops_observations (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		branch VARBINARY(255) NOT NULL,
		branch_digest CHAR(64) NOT NULL,
		commit_sha TEXT NOT NULL,
		tree_sha TEXT NOT NULL,
		observed_at DATETIME NOT NULL
	)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX uniq_gitops_observation
		ON gitops_observations(owner, repo, branch_digest, commit_sha)`).Error)

	require.NoError(t, AutoMigrate(db))
	require.False(t, db.Migrator().HasColumn("gitops_observations", "branch_digest"))

	indexes, err := db.Migrator().GetIndexes(&model.GitOpsObservation{})
	require.NoError(t, err)
	var found bool
	for _, index := range indexes {
		if index.Name() != "uniq_gitops_observation" {
			continue
		}
		found = true
		unique, known := index.Unique()
		require.True(t, known)
		require.True(t, unique)
		require.Equal(t, []string{"owner", "repo", "branch", "commit_sha"}, index.Columns())
	}
	require.True(t, found)

	require.NoError(t, db.Create(&model.GitOpsObservation{
		Owner: "team", Repo: "config", Branch: "Release", Commit: "commit", Tree: "tree",
	}).Error)
	// 第二次启动迁移必须保持幂等，且观测记录仍可写入。
	require.NoError(t, AutoMigrate(db))
	var count int64
	require.NoError(t, db.Model(&model.GitOpsObservation{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

// 两个操作员可在相同路径处理同一上游提交；同一实例的不同环境也不能互相覆盖。
func TestGitOpsWorkspaceScopedKeys(t *testing.T) {
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "scope.db")}
	db, err := New(cfg)
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, AutoMigrate(db))
	for _, ddl := range []string{
		"CREATE UNIQUE INDEX IF NOT EXISTS uniq_gitops_workspace_conflict ON gitops_workspace_conflicts (path)",
		"CREATE UNIQUE INDEX IF NOT EXISTS idx_gitops_workspace_commits_commit ON gitops_workspace_commits (commit_sha)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uniq_gitops_baseline ON gitops_baselines (environment, type)",
		"CREATE UNIQUE INDEX IF NOT EXISTS uniq_gitops_instance_override ON gitops_instance_overrides (instance_id, path)",
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}
	const name = "config/server.yml"
	for _, id := range []uint{1, 2} {
		require.NoError(t, db.Create(&model.GitOpsWorkspaceConflict{WorkspaceID: id, Path: name, Ours: "本地", Theirs: "远端"}).Error)
		require.NoError(t, db.Create(&model.GitOpsWorkspaceCommit{WorkspaceID: id, Commit: "same", AuthorID: id}).Error)
		require.NoError(t, db.Create(&model.GitOpsBaseline{SourceID: 1, OwnerID: id, Environment: "dev", Type: name}).Error)
		require.NoError(t, db.Create(&model.GitOpsInstanceOverride{BaselineID: id, InstanceID: 9, Path: name}).Error)
		require.NoError(t, AutoMigrate(db))
	}
	require.Error(t, db.Create(&model.GitOpsWorkspaceConflict{WorkspaceID: 2, Path: name}).Error)
	require.Error(t, db.Create(&model.GitOpsWorkspaceCommit{WorkspaceID: 2, Commit: "same"}).Error)
	require.Error(t, db.Create(&model.GitOpsBaseline{SourceID: 1, OwnerID: 2, Environment: "dev", Type: name}).Error)
	require.Error(t, db.Create(&model.GitOpsInstanceOverride{BaselineID: 2, InstanceID: 9, Path: name}).Error)
	var rows []model.GitOpsWorkspaceConflict
	require.NoError(t, db.Order("workspace_id").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, "本地", rows[0].Ours)
}
