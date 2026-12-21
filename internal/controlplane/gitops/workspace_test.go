package gitops

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func workspaceDB(t *testing.T) *gorm.DB {
	t.Helper()
	return workspaceDBAt(t, t.TempDir())
}

func workspaceDBAt(t *testing.T, dir string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "workspace.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&model.GitOpsSource{}, &model.GitOpsWorkspace{}, &model.GitOpsWorkspaceFile{}, &model.GitOpsWorkspaceCommit{}, &model.GitOpsBaseline{}, &model.GitOpsInstanceOverride{}, &model.GitOpsSecretReference{}))
	require.NoError(t, db.Create(&model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Owner: "team", Repo: "config", Branch: "main", Enabled: true}, Commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Tree: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}).Error)
	return db
}

// TestWorkspaceLegacyMigration 从不含来源修订及独立基线路径的旧库开始，逐次重开并验证旧内容不会被错误接管。
func TestWorkspaceLegacyMigration(t *testing.T) {
	name := filepath.Join(t.TempDir(), "legacy.db")
	for boot := 1; boot <= 3; boot++ {
		db, err := gorm.Open(sqlite.Open(name), &gorm.Config{})
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		if boot == 1 {
			for _, ddl := range []string{
				`CREATE TABLE gitops_workspaces (id integer primary key, source_id integer not null, owner_id integer not null, branch text not null, head_commit text not null, state text not null, revision integer not null, root_path text not null)`,
				`INSERT INTO gitops_workspaces VALUES (1,1,7,'dev','legacy','dirty',8,'gitops-workspaces/7/legacy')`,
				`CREATE TABLE gitops_baselines (id integer primary key, source_id integer not null, owner_id integer not null, environment text not null, type text not null, content longtext not null, revision integer not null)`,
				`INSERT INTO gitops_baselines VALUES (1,1,7,'prod','server.properties','motd=old',3)`,
			} {
				require.NoError(t, db.Exec(ddl).Error)
			}
		}
		require.NoError(t, db.AutoMigrate(&model.GitOpsSource{}, &model.GitOpsWorkspace{}, &model.GitOpsWorkspaceFile{}, &model.GitOpsWorkspaceCommit{}, &model.GitOpsWorkspaceConflict{}, &model.GitOpsBaseline{}, &model.GitOpsInstanceOverride{}))
		if boot == 1 {
			require.NoError(t, db.Create(&model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Revision: 2, Enabled: true, Owner: "team", Repo: "config", Branch: "dev"}}).Error)
			require.NoError(t, db.Create(&model.GitOpsWorkspace{ID: 2, OwnerID: 7, SourceID: 1, SourceRevision: 2, Branch: "dev", HeadCommit: remoteBase, HeadTree: remoteTree, BaseCommit: remoteBase, BaseTree: remoteTree, Revision: 9, RootPath: "gitops-workspaces/7/current", State: "conflict", RebaseCommit: remoteTip, RebaseTree: remoteNewTree, RebaseProgress: `{"next":1}`}).Error)
			require.NoError(t, db.Create(&model.GitOpsWorkspaceFile{WorkspaceID: 2, Path: "server.properties", Content: "motd=mine", BaseContent: "motd=before", BaseExists: true, Revision: 4, Staged: true}).Error)
		}
		s := NewWorkspaceService(db).WithRemote(&Service{store: repository{db}})
		_, err = s.GetWorkspace(t.Context(), 1, 7)
		require.ErrorIs(t, err, ErrSourceChanged)
		ws, err := s.GetWorkspace(t.Context(), 2, 7)
		require.NoError(t, err)
		require.EqualValues(t, 9, ws.Revision)
		require.Equal(t, remoteTip, ws.RebaseCommit)
		require.Equal(t, `{"next":1}`, ws.RebaseProgress)
		items, n, err := s.ListWorkspaces(t.Context(), 7, 1, 50, "")
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		require.Len(t, items, 1)
		files, err := s.Files(t.Context(), 2, 7, "")
		require.NoError(t, err)
		require.Len(t, files, 1)
		require.True(t, files[0].BaseExists)
		require.True(t, files[0].Staged)
		require.Equal(t, "motd=mine", files[0].Content)
		bases, err := s.Baselines(t.Context(), 7, "prod")
		require.NoError(t, err)
		require.Len(t, bases, 1)
		require.Equal(t, "server.properties", bases[0].Path)
		require.Equal(t, "motd=old", bases[0].Content)
		require.NoError(t, pool.Close())
	}
}

func TestWorkspaceDBReleasesSQLiteHandle(t *testing.T) {
	dir := t.TempDir()
	t.Run("数据库关闭后可移除工作区目录", func(t *testing.T) {
		workspaceDBAt(t, dir)
	})
	require.NoError(t, os.RemoveAll(dir))
}

func TestWorkspaceIsolationAndOptimisticFileRevision(t *testing.T) {
	svc, _ := workspaceProvider(t)
	ctx := context.Background()
	one, err := svc.CreateWorkspace(ctx, 7, 1, "main")
	require.NoError(t, err)
	two, err := svc.CreateWorkspace(ctx, 8, 1, "main")
	require.NoError(t, err)
	require.NotEqual(t, one.RootPath, two.RootPath)
	file, err := svc.WriteFile(ctx, one.ID, 7, "configs/server.properties", "motd=hello", 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, file.Revision)
	_, err = svc.WriteFile(ctx, one.ID, 7, "configs/server.properties", "motd=overwrite", 0)
	require.ErrorIs(t, err, ErrRevisionConflict)
	_, err = svc.WriteFile(ctx, two.ID, 8, "configs/server.properties", "motd=other", 0)
	require.NoError(t, err)
	files, err := svc.Files(ctx, one.ID, 7, "configs/server.properties")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "motd=hello", files[0].Content)
}

func TestWorkspaceCommitAndProtectedPush(t *testing.T) {
	svc, _ := workspaceProvider(t)
	ws, err := svc.CreateWorkspace(context.Background(), 7, 1, "main")
	require.NoError(t, err)
	_, err = svc.WriteFile(context.Background(), ws.ID, 7, "config.yml", "key: value", 0)
	require.NoError(t, err)
	require.NoError(t, svc.Stage(context.Background(), ws.ID, 7, []string{"config.yml"}))
	commit, err := svc.Commit(context.Background(), ws.ID, 7, "更新配置", ws.HeadCommit)
	require.NoError(t, err)
	require.NotEmpty(t, commit.Commit)
	_, err = svc.Push(context.Background(), ws.ID, 7, commit.Commit)
	require.ErrorIs(t, err, ErrBranchProtected)
}

func TestBaselineOverrideEffectiveConfig(t *testing.T) {
	db := workspaceDB(t)
	svc := NewWorkspaceService(db)
	base, err := svc.SaveBaseline(context.Background(), &model.GitOpsBaseline{SourceID: 1, Environment: "prod", Type: "server.yml", Content: "motd: stable"}, 7)
	require.NoError(t, err)
	_, err = svc.SaveOverride(context.Background(), 7, base.ID, 42, "server.yml", "motd: canary", 0)
	require.NoError(t, err)
	preview, err := svc.EffectiveConfig(context.Background(), 7, "prod", 42, "")
	require.NoError(t, err)
	require.Equal(t, "instance_override", preview.Items[0].Source)
	require.Equal(t, "motd: canary", preview.Items[0].ValueMasked)
}

// TestWorkspaceOverrideLifecycle 只修改本人的指定覆盖；删除后恢复继承，过期修订不得覆盖当前值。
func TestWorkspaceOverrideLifecycle(t *testing.T) {
	s := NewWorkspaceService(workspaceDB(t))
	ctx := t.Context()
	base, err := s.SaveBaseline(ctx, &model.GitOpsBaseline{SourceID: 1, Environment: "prod", Type: "paper", Path: "server.properties", Content: "rcon.password=${JM_GITOPS_VALUE_TEST}"}, 7)
	require.NoError(t, err)
	_, err = s.SaveBaseline(ctx, &model.GitOpsBaseline{SourceID: 1, Environment: "prod", Type: "proxy", Path: "server.properties", Content: "motd=proxy"}, 7)
	require.NoError(t, err)
	_, err = s.SaveBaseline(ctx, &model.GitOpsBaseline{SourceID: 1, Environment: "prod", Type: "paper", Path: "config/paper.yml", Content: "title: paper"}, 7)
	require.NoError(t, err)
	all, err := s.EffectiveConfigByType(ctx, 7, "prod", "paper", 42, "")
	require.NoError(t, err)
	require.Len(t, all.Items, 2)
	_, err = s.SaveOverride(ctx, 7, base.ID, 42, "config/paper.yml", "hello: other", 0)
	require.ErrorIs(t, err, ErrInvalidPath)
	_, err = s.SaveOverride(ctx, 8, base.ID, 42, "server.properties", "motd=other", 0)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.SaveOverride(ctx, 7, base.ID, 42, "server.properties", "token: raw", 0)
	require.ErrorIs(t, err, ErrInvalidReference)
	override, err := s.SaveOverride(ctx, 7, base.ID, 42, "server.properties", "motd=mine", 0)
	require.NoError(t, err)
	preview, err := s.EffectiveConfigByType(ctx, 7, "prod", "paper", 42, "server.properties")
	require.NoError(t, err)
	require.Len(t, preview.Items, 1)
	require.Equal(t, "motd=mine", preview.Items[0].ValueMasked)
	require.Equal(t, override.Revision, preview.Items[0].OverrideRevision)
	require.ErrorIs(t, s.DeleteOverride(ctx, 7, base.ID, 42, "server.properties", override.Revision+1), ErrRevisionConflict)
	require.ErrorIs(t, s.DeleteOverride(ctx, 8, base.ID, 42, "server.properties", override.Revision), ErrNotFound)
	require.NoError(t, s.DeleteOverride(ctx, 7, base.ID, 42, "server.properties", override.Revision))
	preview, err = s.EffectiveConfigByType(ctx, 7, "prod", "paper", 42, "server.properties")
	require.NoError(t, err)
	require.Len(t, preview.Items, 1)
	require.Equal(t, "baseline", preview.Items[0].Source)
	require.Equal(t, "rcon.password=***", preview.Items[0].ValueMasked)
	require.Equal(t, []uint{42}, preview.Items[0].AffectedInstances)
	stale := *base
	base.Content = "motd=new"
	_, err = s.SaveBaseline(ctx, base, 7)
	require.NoError(t, err)
	_, err = s.SaveBaseline(ctx, &stale, 7)
	require.ErrorIs(t, err, ErrRevisionConflict)
}

func TestSecretPreflightNeverReturnsValues(t *testing.T) {
	db := workspaceDB(t)
	svc := NewWorkspaceService(db)
	t.Setenv("JM_GITOPS_VALUE_TEST", "do-not-return")
	t.Setenv("JM_GITOPS_VALUE_MISSING", "")
	for _, ref := range []string{"JM_GITOPS_TOKEN_TEST", "JM_GITOPS_WEBHOOK_TEST", "JM_GITOPS_WRITE_TOKEN_7"} {
		_, err := svc.SecretPreflight(t.Context(), []string{ref}, []uint{1})
		require.ErrorIs(t, err, ErrInvalidReference)
	}
	result, err := svc.SecretPreflight(context.Background(), []string{"JM_GITOPS_VALUE_TEST", "JM_GITOPS_VALUE_MISSING"}, []uint{1, 2})
	require.NoError(t, err)
	require.Equal(t, []uint{1, 2}, result.TargetIDs)
	require.True(t, result.References[0].Available)
	require.False(t, result.References[1].Available)
	require.NotContains(t, result.String(), "do-not-return")
}
