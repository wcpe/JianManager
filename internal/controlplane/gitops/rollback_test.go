package gitops

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/memdb"
)

func rollbackTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := memdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{}, &model.ReleaseArtifactLock{}, &model.RollbackOrder{}, &model.RollbackTarget{}))
	return db
}

func TestRollbackCreateIdempotentAndPathIsolated(t *testing.T) {
	db := rollbackTestDB(t)
	lock := model.ReleaseArtifactLock{ID: "lock-1", Digest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Entries: `[{"kind":"config","path":"server.properties","digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]`, Available: true}
	require.NoError(t, db.Create(&lock).Error)
	manifest := model.ReleaseManifest{Revision: 7, SourceCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SourceTree: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Environment: "dev", ArtifactLockID: lock.ID, ConfigDigest: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", ArtifactLockDigest: lock.Digest, TargetSnapshotDigest: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", Digest: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", State: ManifestStateVerified, CreatedBy: 9}
	require.NoError(t, db.Create(&manifest).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestItem{ManifestID: manifest.ID, TargetID: 2, Kind: "config", Path: "server.properties", Digest: lock.Digest, Source: "git"}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: manifest.ID, TargetID: 2, InstanceRevision: 1, Status: "RUNNING", Online: true, Authorized: true, CapabilitiesDigest: lock.Digest, SnapshotDigest: lock.Digest, DriftState: "clean"}).Error)
	svc := NewRollbackService(db)
	in := RollbackCreateRequest{Environment: "dev", TargetManifestID: manifest.ID, TargetIDs: []uint{2}, IdempotencyKey: "rollback-key-1"}
	first, reused, err := svc.Create(t.Context(), 9, in, func(uint) bool { return true })
	require.NoError(t, err)
	require.False(t, reused)
	require.Equal(t, model.RollbackStatusAwaitingApproval, first.State)
	approved, err := svc.Approve(t.Context(), 10, first.ID, manifest.Revision, "复核回退")
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusApproved, approved.State)
	second, reused, err := svc.Create(t.Context(), 9, in, func(uint) bool { return true })
	require.NoError(t, err)
	require.True(t, reused)
	require.Equal(t, first.ID, second.ID)
	in.TargetIDs = []uint{3}
	_, _, err = svc.Create(t.Context(), 9, in, func(uint) bool { return true })
	require.ErrorIs(t, err, ErrIdempotencyConflict)
}

func TestValidateRollbackPathRejectsWorldPlayerAndBackup(t *testing.T) {
	for _, p := range []string{"world/level.dat", "plugins/player-data.yml", "backup/config.yml", "../server.properties", "/etc/passwd"} {
		require.ErrorIs(t, validateRollbackPath("config", p), ErrRollbackPathForbidden, p)
	}
	require.NoError(t, validateRollbackPath("artifact", "plugins/core.jar"))
}

func TestRollbackRejectsTraversalButAcceptsPaperConfiguration(t *testing.T) {
	require.NoError(t, validateRollbackPath("config", "config/paper-world-defaults.yml"))
	require.NoError(t, validateRollbackPath("config", "plugins/ExamplePlayer/config.yml"))
	require.ErrorIs(t, validateRollbackPath("config", "plugins/ExamplePlayer/players/record.yml"), ErrRollbackPathForbidden)
	for _, p := range []string{"config/../server.properties", "config/backup/data.yml", "config/world/file.yml", "config/players/a.yml", "config/../config/live.yml"} {
		require.ErrorIs(t, validateRollbackPath("config", p), ErrRollbackPathForbidden)
	}
}

func TestRollbackOrdersNeverInventGitCommits(t *testing.T) {
	db := rollbackTestDB(t)
	lock := model.ReleaseArtifactLock{ID: "l", Available: true}
	require.NoError(t, db.Create(&lock).Error)
	m := model.ReleaseManifest{Environment: "test", CreatedBy: 1, Revision: 1, State: ManifestStateVerified, SourceCommit: "1234567890123456789012345678901234567890", ArtifactLockID: lock.ID}
	require.NoError(t, db.Create(&m).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: m.ID, TargetID: 2}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestItem{ManifestID: m.ID, TargetID: 2, Path: "server.properties", Kind: "config"}).Error)
	s := NewRollbackService(db)
	row, _, err := s.Create(t.Context(), 1, RollbackCreateRequest{Environment: "test", TargetManifestID: m.ID, TargetIDs: []uint{2}, IdempotencyKey: "unique-example"}, func(uint) bool { return true })
	require.NoError(t, err)
	require.Equal(t, m.SourceCommit, row.GitCommit)
	_, err = s.Approve(t.Context(), 1, row.ID, 1, "review")
	require.ErrorIs(t, err, ErrForbidden)
}
