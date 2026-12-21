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

func TestWorkspaceDBReleasesSQLiteHandle(t *testing.T) {
	dir := t.TempDir()
	t.Run("数据库关闭后可移除工作区目录", func(t *testing.T) {
		workspaceDBAt(t, dir)
	})
	require.NoError(t, os.RemoveAll(dir))
}

func TestWorkspaceIsolationAndOptimisticFileRevision(t *testing.T) {
	db := workspaceDB(t)
	svc := NewWorkspaceService(db)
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
	files, err := svc.Files(ctx, one.ID, 7, "")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "motd=hello", files[0].Content)
}

func TestWorkspaceCommitAndProtectedPush(t *testing.T) {
	db := workspaceDB(t)
	svc := NewWorkspaceService(db)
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

func TestSecretPreflightNeverReturnsValues(t *testing.T) {
	db := workspaceDB(t)
	svc := NewWorkspaceService(db)
	t.Setenv("JM_GITOPS_TOKEN_TEST", "do-not-return")
	result, err := svc.SecretPreflight(context.Background(), []string{"JM_GITOPS_TOKEN_TEST", "JM_GITOPS_TOKEN_MISSING"}, []uint{1, 2})
	require.NoError(t, err)
	require.Equal(t, []uint{1, 2}, result.TargetIDs)
	require.True(t, result.References[0].Available)
	require.False(t, result.References[1].Available)
	require.NotContains(t, result.String(), "do-not-return")
}
