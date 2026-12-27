package gitops

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func rollbackTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:rollback_test?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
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
