package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

type deliveryFakeFiles struct {
	content   map[string][]byte
	writes    int
	reads     int
	activates int
}

func (f *deliveryFakeFiles) CheckPath(context.Context, uint, string) (PathAccess, error) {
	return PathAccess{Exists: true, Writable: true}, nil
}
func (f *deliveryFakeFiles) ReadFile(context.Context, uint, string) ([]byte, error) {
	f.reads++
	return f.content["server.properties"], nil
}
func (f *deliveryFakeFiles) HashFile(_ context.Context, _ uint, path string) (string, error) {
	b := f.content[path]
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
func (f *deliveryFakeFiles) WriteFile(_ context.Context, _ uint, path string, b []byte) error {
	f.writes++
	f.content[path] = append([]byte(nil), b...)
	return nil
}
func (f *deliveryFakeFiles) DeleteFile(_ context.Context, _ uint, path string) error {
	delete(f.content, path)
	return nil
}
func (f *deliveryFakeFiles) Activate(context.Context, uint, string) error { f.activates++; return nil }

func TestDeliveryServiceExecutesRealFileAdapter(t *testing.T) {
	db := newDeliverySliceDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{}, &model.DeliveryEvent{}))
	body := []byte("motd=stable")
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	require.NoError(t, db.Create(&model.ReleaseManifest{ID: 9, Digest: "manifest-digest", State: "verified", CreatedBy: 1}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestItem{ManifestID: 9, TargetID: 31, Kind: "config", Path: "server.properties", Digest: digest, Source: "test"}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: 9, TargetID: 31, SnapshotDigest: "snapshot", Authorized: true, Online: true, Status: "running", DriftState: "clean"}).Error)
	files := &deliveryFakeFiles{content: map[string][]byte{"server.properties": []byte("motd=old")}}
	svc := NewDeliveryService(db, nil, nil)
	svc.SetDevMode(true)
	svc.SetFileAdapter(files)
	svc.SetContentResolver(func(context.Context, string, uint, string) ([]byte, error) { return body, nil })
	batch, _, err := svc.Create(DeliveryInput{ManifestID: "9", TargetIDs: []uint{31}, Mode: "auto", IdempotencyKey: "exec-1"}, 1)
	require.NoError(t, err)
	require.NoError(t, svc.Execute(batch.ID))
	var target model.DeliveryTarget
	require.NoError(t, db.Where("batch_id = ?", batch.ID).First(&target).Error)
	require.Equal(t, model.DeliveryTargetStateActivated, target.State)
	require.Equal(t, 1, files.writes)
	require.Equal(t, 1, files.activates)
	var events int64
	require.NoError(t, db.Model(&model.DeliveryEvent{}).Where("batch_id = ?", batch.ID).Count(&events).Error)
	require.GreaterOrEqual(t, events, int64(2))
}

func TestDeliveryServiceExecutesEveryManifestFileForTarget(t *testing.T) {
	db := newDeliverySliceDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{}, &model.DeliveryEvent{}))
	bodies := map[string][]byte{"server.properties": []byte("motd=stable"), "config/paper-global.yml": []byte("settings:\n  enabled: true\n")}
	hashes := map[string]string{}
	for path, body := range bodies {
		sum := sha256.Sum256(body)
		hashes[path] = hex.EncodeToString(sum[:])
	}
	require.NoError(t, db.Create(&model.ReleaseManifest{ID: 11, Digest: "manifest-multi", State: "verified", CreatedBy: 1}).Error)
	for path, digest := range hashes {
		require.NoError(t, db.Create(&model.ReleaseManifestItem{ManifestID: 11, TargetID: 51, Kind: "config", Path: path, Digest: digest, Source: "test"}).Error)
	}
	require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: 11, TargetID: 51, SnapshotDigest: "snapshot", Authorized: true, Online: true, Status: "running", DriftState: "clean"}).Error)
	files := &deliveryFakeFiles{content: map[string][]byte{"server.properties": []byte("old"), "config/paper-global.yml": []byte("old\n")}}
	svc := NewDeliveryService(db, nil, nil)
	svc.SetDevMode(true)
	svc.SetFileAdapter(files)
	svc.SetContentResolver(func(_ context.Context, _ string, _ uint, path string) ([]byte, error) { return bodies[path], nil })
	batch, _, err := svc.Create(DeliveryInput{ManifestID: "11", TargetIDs: []uint{51}, Mode: "auto", IdempotencyKey: "exec-multi-1"}, 1)
	require.NoError(t, err)
	require.NoError(t, svc.Execute(batch.ID))
	var target model.DeliveryTarget
	require.NoError(t, db.Where("batch_id = ?", batch.ID).First(&target).Error)
	require.Equal(t, model.DeliveryTargetStateActivated, target.State)
	require.Equal(t, 2, files.writes)
	require.Equal(t, 2, files.activates)
	require.Equal(t, target.ExpectedDigest, target.AppliedDigest)
	next, _, err := svc.Create(DeliveryInput{ManifestID: "11", TargetIDs: []uint{51}, Mode: "auto", IdempotencyKey: "exec-multi-2"}, 1)
	require.NoError(t, err)
	require.NoError(t, svc.Execute(next.ID))
	require.Equal(t, 2, files.writes, "重复下发不能改写同内容文件")
	var events []model.DeliveryEvent
	require.NoError(t, db.Where("batch_id = ? AND kind = ?", next.ID, "delivery.file_readback").Find(&events).Error)
	require.Len(t, events, 2)
	for _, event := range events {
		require.Contains(t, event.Payload, `"written":false`)
	}
	_, _, err = svc.Create(DeliveryInput{ManifestID: "11", TargetIDs: []uint{51}, Mode: "auto", IdempotencyKey: "other-owner"}, 2)
	require.ErrorIs(t, err, ErrDeliveryManifestNotFound)
}

func TestDeliveryServiceApprovalStaleBlocksExecution(t *testing.T) {
	db := newDeliverySliceDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{}))
	require.NoError(t, db.Create(&model.ReleaseManifest{ID: 10, Digest: "digest-a", State: "verified", CreatedBy: 1}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestItem{ManifestID: 10, TargetID: 41, Kind: "config", Path: "server.properties", Digest: "abc", Source: "test"}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: 10, TargetID: 41, SnapshotDigest: "snapshot", Authorized: true, Online: true, Status: "running", DriftState: "clean"}).Error)
	svc := NewDeliveryService(db, nil, nil)
	batch, _, err := svc.Create(DeliveryInput{ManifestID: "10", TargetIDs: []uint{41}, Mode: "approval", IdempotencyKey: "approval-1"}, 1)
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchAwaitingApproval, batch.State)
	require.NoError(t, db.Model(&model.ReleaseManifest{}).Where("id = ?", 10).Update("digest", "digest-b").Error)
	_, err = svc.Approve(batch.ID, 1, "", 2)
	require.ErrorIs(t, err, ErrDeliveryApprovalStale)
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

type deliveryDiskOnly struct{ *deliveryFakeFiles }

func (deliveryDiskOnly) ActivationReceipt() string { return "disk_written_pending_restart" }
func TestDeliveryPushOnlyResamplesWithoutRuntimeClaim(t *testing.T) {
	db := newDeliverySliceDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{}, &model.DeliveryEvent{}, &model.Task{}))
	body := []byte("motd=stable")
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	require.NoError(t, db.Create(&model.ReleaseManifest{ID: 10, Digest: "manifest", State: "verified", CreatedBy: 1}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestItem{ManifestID: 10, TargetID: 31, Kind: "config", Path: "server.properties", Digest: digest, Source: "test"}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: 10, TargetID: 31, Authorized: true, Online: true}).Error)
	files := deliveryDiskOnly{&deliveryFakeFiles{content: map[string][]byte{"server.properties": body}}}
	svc := NewDeliveryService(db, NewTaskService(db), nil)
	svc.SetDevMode(true)
	svc.SetFileAdapter(files)
	svc.SetContentResolver(func(context.Context, string, uint, string) ([]byte, error) { return body, nil })
	sampled := 0
	svc.SetDriftSampler(func(_ context.Context, actor, id uint) (uint, error) {
		require.Equal(t, uint(1), actor)
		require.Equal(t, uint(31), id)
		sampled++
		return id, nil
	})
	batch, _, err := svc.Create(DeliveryInput{ManifestID: "10", TargetIDs: []uint{31}, Mode: "auto", IdempotencyKey: "readback-only"}, 1)
	require.NoError(t, err)
	require.NoError(t, svc.Execute(batch.ID))
	require.Equal(t, 1, sampled)
	require.Zero(t, files.writes)
	current, err := svc.Get(batch.ID)
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchSucceeded, current.State)
	var task model.Task
	require.NoError(t, db.First(&task, "task_id = ?", current.TaskID).Error)
	require.Equal(t, model.TaskStateSucceeded, task.State)
	targets, _, err := svc.Targets(batch.ID, "", 1, 10)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, model.DeliveryTargetStateReadbackOK, targets[0].State)
	steps, err := svc.Steps(batch.ID, targets[0].ID)
	require.NoError(t, err)
	require.Equal(t, model.DeliveryStepSkipped, steps[3].State)
}
