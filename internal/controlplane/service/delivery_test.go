package service

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newDeliverySliceDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:delivery_slice?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.DeliveryBatch{}, &model.DeliveryTarget{}, &model.DeliveryStep{}))
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	return db
}

func TestDeliveryServiceCreateAndIdempotency(t *testing.T) {
	db := newDeliverySliceDB(t)
	svc := NewDeliveryService(db, nil, nil)
	first, reused, err := svc.Create(DeliveryInput{
		ManifestID: "manifest-1", TargetIDs: []uint{11, 12}, Mode: "auto", IdempotencyKey: "idem-1",
	}, 7)
	require.NoError(t, err)
	require.False(t, reused)
	require.Equal(t, model.DeliveryBatchPending, first.State)
	var targets int64
	require.NoError(t, db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", first.ID).Count(&targets).Error)
	require.Equal(t, int64(2), targets)
	var steps int64
	require.NoError(t, db.Model(&model.DeliveryStep{}).Count(&steps).Error)
	require.Equal(t, int64(8), steps)

	second, reused, err := svc.Create(DeliveryInput{
		ManifestID: "manifest-1", TargetIDs: []uint{99}, Mode: "auto", IdempotencyKey: "idem-1",
	}, 7)
	require.NoError(t, err)
	require.True(t, reused)
	require.Equal(t, first.ID, second.ID)
}

func TestDeliveryServicePauseResumeAndQueries(t *testing.T) {
	db := newDeliverySliceDB(t)
	svc := NewDeliveryService(db, nil, nil)
	batch, _, err := svc.Create(DeliveryInput{ManifestID: "manifest-2", TargetIDs: []uint{21}, Mode: "auto", IdempotencyKey: "idem-2"}, 1)
	require.NoError(t, err)
	paused, err := svc.Pause(batch.ID, "人工检查")
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchPaused, paused.State)
	resumed, err := svc.Resume(batch.ID, "skip_failed")
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchApplying, resumed.State)
	targets, total, err := svc.Targets(batch.ID, "", 1, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, targets, 1)
	steps, err := svc.Steps(batch.ID, targets[0].ID)
	require.NoError(t, err)
	require.Len(t, steps, 4)
}

func TestDeliveryServiceReclaimPreviewRequiresDeliveredTarget(t *testing.T) {
	db := newDeliverySliceDB(t)
	svc := NewDeliveryService(db, nil, nil)
	batch, _, err := svc.Create(DeliveryInput{ManifestID: "manifest-3", TargetIDs: []uint{31}, Mode: "auto", IdempotencyKey: "idem-3"}, 1)
	require.NoError(t, err)
	preview, err := svc.ReclaimPreview(batch.ManifestID, 31)
	require.NoError(t, err)
	require.False(t, preview.Eligible)

	require.NoError(t, db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", batch.ID).Update("state", model.DeliveryTargetStateActivated).Error)
	preview, err = svc.ReclaimPreview(batch.ManifestID, 31)
	require.NoError(t, err)
	require.True(t, preview.Eligible)
	_, err = svc.ConfirmReclaim(preview.PreviewID, "confirm", "reclaim-idem", 1)
	require.NoError(t, err)
}
