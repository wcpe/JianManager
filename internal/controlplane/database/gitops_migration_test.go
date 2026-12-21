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
