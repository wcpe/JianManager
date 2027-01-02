package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type jarReplayFixture struct {
	*replayFixture
	lock       ArtifactLockResult
	version    model.ArtifactCatalogVersion
	activation model.JarReceipt
	previous   model.DeliveryBatch
}

func newJarReplayFixture(t *testing.T) *jarReplayFixture {
	t.Helper()
	f := &jarReplayFixture{replayFixture: newReplayFixture(t)}
	require.NoError(t, f.db.AutoMigrate(&model.Asset{}, &model.ArtifactCatalogVersion{}))
	asset := model.Asset{Type: model.AssetTypePlugin, Filename: "ExamplePlugin.jar", Size: 3, RelPath: "fixtures/example.jar", SHA256: ManifestDigest([]byte("jar"))}
	require.NoError(t, f.db.Create(&asset).Error)
	f.version = model.ArtifactCatalogVersion{Type: asset.Type, PackageKey: "example", SourceKey: "catalog", Version: "1.0", VersionDigest: model.IdentityDigest("1.0"), AssetID: asset.ID, SHA256: asset.SHA256, CreatedBy: 7}
	require.NoError(t, f.db.Create(&f.version).Error)
	f.manifests.SetArtifactReader(func(_ context.Context, a model.Asset) error {
		if a.ID != asset.ID || a.Size != asset.Size || a.SHA256 != asset.SHA256 {
			return ErrMissingArtifactDigest
		}
		return nil
	})
	lock, _, err := f.manifests.CreateArtifactLock(f.ctx, 7, ArtifactLockRequest{Entries: []ArtifactLockInput{{TargetID: f.managed.InstanceID, VersionID: f.version.ID}}})
	require.NoError(t, err)
	f.lock = lock
	f.activation = model.JarReceipt{Plugin: "ExamplePlugin", Version: "1.0", SHA256: asset.SHA256, TargetID: f.managed.InstanceID, JarLockID: lock.ID, JarLockDigest: lock.Digest, ConfigDigest: f.managed.ExpectedHash, State: "activated", Generation: importSum("previous")}
	require.NoError(t, f.db.First(&f.previous).Error)
	f.previous.JarLockID = lock.ID
	f.previous.JarLockDigest = lock.Digest
	f.previous.JarVersion = f.activation.Version
	f.previous.JarPlugin = f.activation.Plugin
	f.previous.JarSHA256 = f.activation.SHA256
	f.previous.JarReceipt = string(mustJSON(t, f.activation))
	f.previous.JarBaseline = string(mustJSON(t, map[string]any{"Plan": f.activation, "Process": map[string]string{"Generation": importSum("before")}}))
	require.NoError(t, f.db.Save(&f.previous).Error)
	require.NoError(t, f.db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", f.previous.ID).Update("state", model.DeliveryTargetStateActivated).Error)
	f.input.HistoryDeliveryID = f.previous.ID
	f.svc.WithReplay(f.manifests, f)
	return f
}

func (f *jarReplayFixture) QueueRollback(ctx context.Context, o model.RollbackOrder, targets []uint) (uint, error) {
	f.t.Helper()
	bid, err := f.replayFixture.QueueRollback(ctx, o, targets)
	if err != nil {
		return 0, err
	}
	b := model.DeliveryBatch{JarBaseline: f.previous.JarBaseline, JarLockID: o.JarLockID, JarLockDigest: o.JarLockDigest, JarPlugin: f.previous.JarPlugin, JarVersion: f.previous.JarVersion, JarSHA256: f.previous.JarSHA256}
	require.NoError(f.t, f.db.Model(&model.DeliveryBatch{}).Where("id = ?", bid).Updates(&b).Error)
	return bid, nil
}

func (f *jarReplayFixture) StartRollback(bid uint) error {
	f.t.Helper()
	next := f.activation
	next.Generation = importSum("current")
	require.NoError(f.t, f.db.Model(&model.DeliveryBatch{}).Where("id = ?", bid).Update("jar_receipt", string(mustJSON(f.t, next))).Error)
	f.targetState = model.DeliveryTargetStateActivated
	return f.replayFixture.StartRollback(bid)
}

func TestRollbackJarReplayActivatedTogether(t *testing.T) {
	f := newJarReplayFixture(t)
	candidates, _, err := f.svc.Candidates(f.ctx, 7, "test", 0, 1, 10)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	c := candidates[0]
	require.True(t, c.Available)
	require.Equal(t, f.previous.ID, c.HistoryDeliveryID)
	require.Equal(t, f.lock.ID, c.JarLockID)
	require.Equal(t, f.lock.Digest, c.JarLockDigest)
	o := f.create()
	require.Equal(t, c.HistoryDeliveryID, o.HistoryDeliveryID)
	require.Equal(t, c.JarLockID, o.JarLockID)
	require.Equal(t, c.JarLockDigest, o.JarLockDigest)
	f.approve(o.ID)
	done, err := f.svc.Execute(f.ctx, 8, o.ID, f.allowed)
	require.NoError(t, err)
	require.NotEqual(t, f.previous.ID, done.DeliveryID)
	require.Equal(t, model.RollbackStatusSucceeded, done.State)
	rows, _, err := f.svc.Targets(f.ctx, 7, o.ID, "", 1, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "activated", rows[0].Reason)
	again, err := f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
	require.NoError(t, err)
	require.Equal(t, done.DeliveryID, again.DeliveryID)
	require.Equal(t, 1, f.queued)
	require.Equal(t, 1, f.started)
	f.input.HistoryDeliveryID = 0
	_, _, err = f.svc.Create(f.ctx, 7, f.input, f.allowed)
	require.ErrorIs(t, err, ErrIdempotencyConflict)
}

func TestRollbackJarOptionsAndContent(t *testing.T) {
	f := newJarReplayFixture(t)
	for _, owner := range []uint{7, 8} {
		_, _, err := f.manifests.CreateArtifactLock(f.ctx, owner, ArtifactLockRequest{Entries: []ArtifactLockInput{{TargetID: f.managed.InstanceID + 1, VersionID: f.version.ID}}})
		require.NoError(t, err)
	}
	_, _, err := f.manifests.CreateArtifactLock(f.ctx, 8, ArtifactLockRequest{Entries: []ArtifactLockInput{{TargetID: f.managed.InstanceID, VersionID: f.version.ID}}})
	require.NoError(t, err)
	got, err := f.manifests.JarOptions(f.ctx, 7, f.history.ID)
	require.NoError(t, err)
	require.Equal(t, []JarOption{{JarLockID: f.lock.ID, JarLockDigest: f.lock.Digest, Plugin: f.activation.Plugin, Version: f.activation.Version, SHA256: f.version.SHA256, TargetID: f.managed.InstanceID}}, got)
	_, err = f.manifests.JarOptions(f.ctx, 8, f.history.ID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = f.manifests.JarOptions(WithManifestTargetAccess(f.ctx, func(uint) bool { return false }), 7, f.history.ID)
	require.ErrorIs(t, err, ErrNotFound)
	row, err := f.manifests.VerifyJarLock(f.ctx, 7, f.managed.InstanceID, f.lock.ID, f.lock.Digest)
	require.NoError(t, err)
	require.Equal(t, f.version.ID, row.ID)
	for _, change := range []string{"owner", "lock", "target", "digest", "missing", "drift"} {
		t.Run(change, func(t *testing.T) {
			owner, target, id, digest := uint(7), f.managed.InstanceID, f.lock.ID, f.lock.Digest
			switch change {
			case "owner":
				owner++
			case "lock":
				id = importSum("other")
			case "target":
				target++
			case "digest":
				digest = importSum("different")
			case "missing":
				f.manifests.SetArtifactReader(nil)
			case "drift":
				f.manifests.SetArtifactReader(func(context.Context, model.Asset) error {
					return f.db.Model(&model.ReleaseArtifactLock{}).Where("id = ?", id).Update("available", false).Error
				})
			}
			_, err := f.manifests.VerifyJarLock(f.ctx, owner, target, id, digest)
			require.ErrorIs(t, err, ErrArtifactUnavailable)
		})
	}
	got, err = f.manifests.JarOptions(f.ctx, 7, f.history.ID)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestRollbackJarRejectsDowngrade(t *testing.T) {
	f := newJarReplayFixture(t)
	for _, mode := range []string{"missing", "wrong", "newer"} {
		t.Run(mode, func(t *testing.T) {
			in := f.input
			switch mode {
			case "missing":
				in.HistoryDeliveryID = 0
			case "wrong":
				in.HistoryDeliveryID++
			case "newer":
				b := f.previous
				b.ID, b.UUID, b.IdempotencyKey = 0, "newer", "newer-delivery"
				require.NoError(t, f.db.Create(&b).Error)
				target := model.DeliveryTarget{BatchID: b.ID, TargetID: f.managed.InstanceID, ExpectedDigest: f.managed.ExpectedHash, AppliedDigest: f.managed.ExpectedHash, State: model.DeliveryTargetStateActivated}
				require.NoError(t, f.db.Create(&target).Error)
				c, _, err := f.svc.Candidates(f.ctx, 7, "test", 0, 1, 10)
				require.NoError(t, err)
				require.Equal(t, b.ID, c[0].HistoryDeliveryID)
			}
			_, _, err := f.svc.Create(f.ctx, 7, in, f.allowed)
			require.ErrorIs(t, err, ErrTargetVersionUnavailable)
		})
	}
	require.Zero(t, f.queued)
}

func TestRollbackJarRejectsInvalidHistory(t *testing.T) {
	for _, mode := range []string{"non_test", "extra_target", "changed_owner", "missing_lock", "missing_receipt", "invalid_receipt", "readback", "version", "plugin", "target", "generation", "digest", "config", "hash", "disabled_lock", "unsafe_name"} {
		t.Run(mode, func(t *testing.T) {
			f := newJarReplayFixture(t)
			b := f.previous
			r := f.activation
			switch mode {
			case "non_test":
				require.NoError(t, f.db.Model(&model.ReleaseManifest{}).Where("id = ?", f.history.ID).Update("environment", "dev").Error)
				f.input.Environment = "dev"
			case "extra_target":
				require.NoError(t, f.db.Create(&model.DeliveryTarget{BatchID: b.ID, TargetID: f.managed.InstanceID + 1, State: model.DeliveryTargetStateActivated}).Error)
			case "changed_owner":
				b.CreatedBy++
			case "missing_lock":
				b.JarLockID = ""
			case "missing_receipt":
				b.JarReceipt = ""
			case "invalid_receipt":
				b.JarReceipt = "{}"
			case "readback":
				require.NoError(t, f.db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", b.ID).Update("state", model.DeliveryTargetStateReadbackOK).Error)
			case "version":
				r.Version = "2.0"
				b.JarVersion = r.Version
			case "plugin":
				r.Plugin = "Different"
				b.JarPlugin = r.Plugin
			case "target":
				r.TargetID++
			case "generation":
				r.Generation = ""
			case "digest":
				r.JarLockDigest = importSum("other")
				b.JarLockDigest = r.JarLockDigest
			case "config":
				r.ConfigDigest = importSum("different configuration")
			case "hash":
				r.SHA256 = importSum("other bytes")
				b.JarSHA256 = r.SHA256
			case "disabled_lock":
				require.NoError(t, f.db.Model(&model.ReleaseArtifactLock{}).Where("id = ?", b.JarLockID).Update("available", false).Error)
			case "unsafe_name":
				require.NoError(t, f.db.Model(&model.Asset{}).Where("id = ?", f.version.AssetID).Update("filename", "../example.jar").Error)
			}
			if mode != "missing_receipt" && mode != "invalid_receipt" {
				b.JarReceipt = string(mustJSON(t, r))
			}
			require.NoError(t, f.db.Save(&b).Error)
			rows, _, err := f.svc.Candidates(f.ctx, 7, f.input.Environment, 0, 1, 10)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.False(t, rows[0].Available)
			_, _, err = f.svc.Create(f.ctx, 7, f.input, f.allowed)
			require.Error(t, err)
			require.Zero(t, f.queued)
		})
	}
}

func TestRollbackJarContentRechecked(t *testing.T) {
	for _, mode := range []string{"approval", "execute"} {
		t.Run(mode, func(t *testing.T) {
			f := newJarReplayFixture(t)
			o := f.create()
			if mode == "execute" {
				f.approve(o.ID)
			}
			f.manifests.SetArtifactReader(func(context.Context, model.Asset) error { return errors.New("private detail") })
			var err error
			if mode == "approval" {
				_, err = f.svc.Approve(f.ctx, 8, o.ID, o.TargetRevision, "checked")
			} else {
				_, err = f.svc.Execute(f.ctx, 7, o.ID, f.allowed)
			}
			require.ErrorIs(t, err, ErrArtifactUnavailable)
			require.Zero(t, f.queued)
		})
	}
}

func TestRollbackJarActivationReceiptRequired(t *testing.T) {
	for _, mode := range []string{"lock", "missing", "readback", "digest", "version", "generation"} {
		t.Run(mode, func(t *testing.T) {
			f := newJarReplayFixture(t)
			o := f.create()
			f.approve(o.ID)
			approved, err := f.svc.Get(f.ctx, 7, o.ID)
			require.NoError(t, err)
			bid, err := f.QueueRollback(f.ctx, approved.RollbackOrder, approved.TargetIDs)
			require.NoError(t, err)
			require.NoError(t, f.db.Model(&model.RollbackOrder{}).Where("id = ?", o.ID).Updates(map[string]any{"state": model.RollbackStatusRunning, "delivery_id": bid}).Error)
			require.NoError(t, f.StartRollback(bid))
			var b model.DeliveryBatch
			require.NoError(t, f.db.First(&b, bid).Error)
			var r model.JarReceipt
			require.NoError(t, json.Unmarshal([]byte(b.JarReceipt), &r))
			switch mode {
			case "lock":
				b.JarLockID = importSum("other")
			case "missing":
				b.JarReceipt = ""
			case "readback":
				require.NoError(t, f.db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", bid).Update("state", model.DeliveryTargetStateReadbackOK).Error)
			case "digest":
				r.ConfigDigest = importSum("invalid")
				b.JarReceipt = string(mustJSON(t, r))
			case "version":
				r.Version = "0.0"
				b.JarReceipt = string(mustJSON(t, r))
				b.JarVersion = r.Version
			case "generation":
				b.JarReceipt = f.previous.JarReceipt
			}
			require.NoError(t, f.db.Save(&b).Error)
			require.Error(t, f.svc.SyncDelivery(f.ctx, bid))
			require.NoError(t, f.svc.RecoverInterrupted(f.ctx))
			invalid, err := f.svc.Get(f.ctx, 7, o.ID)
			require.NoError(t, err)
			require.Equal(t, model.RollbackStatusPaused, invalid.State)
			require.Equal(t, "RECEIPT_UNCONFIRMED", invalid.FailureCode)
		})
	}
}
