package service

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newWorldRestoreFixture(t *testing.T) (*WorldRestoreService, *model.Instance, string) {
	t.Helper()
	db := newBackupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Instance{}, &model.WorldBackupRun{}, &model.WorldBackupPolicy{}, &model.WorldRestorePreflight{}, &model.WorldRestoreRun{}, &model.Task{}))
	inst := &model.Instance{UUID: uuid.NewString(), Name: "restore", WorkDir: "instances/restore"}
	require.NoError(t, db.Create(inst).Error)
	snapshotID := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	require.NoError(t, db.Create(&model.WorldBackupRun{InstanceID: inst.ID, InstanceUUID: inst.UUID, RunID: uuid.NewString(), TaskID: uuid.NewString(), SnapshotID: snapshotID, State: "succeeded", FileCount: 3, TotalBytes: 1234, CreatedAt: time.Now().UTC()}).Error)
	return NewWorldRestoreService(db, NewTaskService(db)), inst, snapshotID
}

func TestWorldRestorePreflightRejectsUnsafeDirectories(t *testing.T) {
	svc, inst, snapshotID := newWorldRestoreFixture(t)
	_, err := svc.Preflight(inst.ID, WorldRestorePreflightInput{SnapshotID: snapshotID, TargetKind: "isolated_dir", WorldDirs: []string{"../escape"}})
	require.ErrorIs(t, err, ErrRestoreInvalidPath)
	_, err = svc.Preflight(inst.ID, WorldRestorePreflightInput{SnapshotID: snapshotID, TargetKind: "isolated_dir", PluginDirs: []string{"plugins/../escape"}})
	require.ErrorIs(t, err, ErrRestoreInvalidPath)
}

func TestWorldRestorePreflightAndIdempotentStart(t *testing.T) {
	svc, inst, snapshotID := newWorldRestoreFixture(t)
	pf, err := svc.Preflight(inst.ID, WorldRestorePreflightInput{SnapshotID: snapshotID, TargetKind: "isolated_dir", WorldDirs: []string{"world"}, PluginDirs: []string{"plugins/example/data"}})
	require.NoError(t, err)
	require.NotEmpty(t, pf.PreflightID)
	require.NotContains(t, pf.TargetPathMasked, "instances/restore")
	first, err := svc.Start(inst.ID, 7, WorldRestoreRequest{PreflightID: pf.PreflightID, Confirm: pf.PreflightID, IdempotencyKey: "restore-idem"})
	require.NoError(t, err)
	second, err := svc.Start(inst.ID, 7, WorldRestoreRequest{PreflightID: pf.PreflightID, Confirm: pf.PreflightID, IdempotencyKey: "restore-idem"})
	require.NoError(t, err)
	require.Equal(t, first.RunID, second.RunID)
}
