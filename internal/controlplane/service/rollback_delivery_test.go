package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/memdb"
)

// 真实文件读写限定在用例目录，设为仅落盘的激活策略。
type rollbackDisk struct {
	root    *os.Root
	writes  []string
	corrupt bool
}

func (d *rollbackDisk) CheckPath(_ context.Context, _ uint, path string) (PathAccess, error) {
	info, err := d.root.Stat(path)
	if err != nil {
		return PathAccess{}, err
	}
	return PathAccess{Exists: true, Writable: true, IsDir: info.IsDir()}, nil
}
func (d *rollbackDisk) ReadFile(_ context.Context, _ uint, path string) ([]byte, error) {
	return d.root.ReadFile(path)
}
func (d *rollbackDisk) HashFile(ctx context.Context, id uint, path string) (string, error) {
	body, err := d.ReadFile(ctx, id, path)
	if err != nil {
		return "", err
	}
	return gitops.ManifestDigest(body), nil
}
func (d *rollbackDisk) WriteFile(_ context.Context, _ uint, path string, body []byte) error {
	d.writes = append(d.writes, path)
	if d.corrupt {
		body = []byte("motd=unexpected")
	}
	return d.root.WriteFile(path, body, 0600)
}
func (d *rollbackDisk) DeleteFile(context.Context, uint, string) error { return os.ErrPermission }
func (d *rollbackDisk) Activate(context.Context, uint, string) error   { return nil }
func (d *rollbackDisk) ActivationReceipt() string                      { return "disk_written_pending_restart" }

type rollbackDeliveryFixture struct {
	service *DeliveryService
	disk    *rollbackDisk
	order   model.RollbackOrder
	target  uint
	digest  string
}

func newRollbackDeliveryFixture(t *testing.T) *rollbackDeliveryFixture {
	t.Helper()
	db := memdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{},
		&model.RollbackOrder{}, &model.RollbackTarget{}, &model.DeliveryBatch{}, &model.DeliveryTarget{}, &model.DeliveryStep{}, &model.DeliveryEvent{}))
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })
	require.NoError(t, root.Mkdir("config", 0700))
	files := &rollbackDisk{root: root}
	const target = uint(15)
	const properties = "server.properties"
	const defaults = "config/paper-world-defaults.yml"
	desired := map[string]string{properties: "motd=example\n", defaults: "example: true\n"}
	require.NoError(t, root.WriteFile(properties, []byte("motd=previous\n"), 0600))
	require.NoError(t, root.WriteFile(defaults, []byte(desired[defaults]), 0600))
	manifest := model.ReleaseManifest{CreatedBy: 7, Environment: "test", Revision: 1, State: gitops.ManifestStateVerified,
		Digest: gitops.ManifestDigest([]byte("example replay")), ArtifactLockID: "instance-config-example"}
	require.NoError(t, db.Create(&manifest).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: manifest.ID, TargetID: target, Authorized: true, Online: true}).Error)
	digests := map[string]string{}
	for _, path := range []string{properties, defaults} {
		digests[path] = gitops.ManifestDigest([]byte(desired[path]))
		require.NoError(t, db.Create(&model.ReleaseManifestItem{ManifestID: manifest.ID, TargetID: target, Kind: "config", Path: path, Digest: digests[path], Source: "git"}).Error)
	}
	aggregate, err := json.Marshal(digests)
	require.NoError(t, err)
	order := model.RollbackOrder{CreatedBy: 7, ApprovedBy: 8, ApprovalState: model.RollbackApprovalApproved, ApprovalRevision: 1, Environment: "test",
		State: model.RollbackStatusApproved, ReplayManifestID: manifest.ID, ReplayDigest: manifest.Digest, TargetIDsJSON: fmt.Sprintf("[%d]", target),
		RequestDigest: gitops.ManifestDigest([]byte("example request")), IdempotencyKey: "rollback-request"}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, db.Create(&model.RollbackTarget{OrderID: order.ID, InstanceID: target, State: model.RollbackStatusAwaitingApproval}).Error)
	svc := NewDeliveryService(db, nil, nil)
	svc.SetDevMode(true)
	svc.SetRollbackAuthorizer(func(creator, approver uint, ids []uint) bool {
		return creator == 7 && approver == 8 && len(ids) == 1 && ids[0] == target
	})
	svc.SetFileAdapter(files)
	svc.SetContentResolver(func(_ context.Context, mid string, id uint, path string) ([]byte, error) {
		require.Equal(t, fmt.Sprint(manifest.ID), mid)
		require.Equal(t, target, id)
		require.Contains(t, desired, path)
		return []byte(desired[path]), nil
	})
	rollback := gitops.NewRollbackService(db)
	svc.SetRollbackObserver(rollback.SyncDelivery)
	return &rollbackDeliveryFixture{service: svc, disk: files, order: order, target: target, digest: gitops.ManifestDigest(aggregate)}
}

func (f *rollbackDeliveryFixture) queue(t *testing.T) uint {
	t.Helper()
	id, err := f.service.QueueRollback(t.Context(), f.order, []uint{f.target})
	require.NoError(t, err)
	require.Positive(t, id)
	require.NoError(t, f.service.db.Model(&f.order).Updates(map[string]any{"delivery_id": id, "state": model.RollbackStatusRunning}).Error)
	return id
}

func TestRollbackDeliveryWritesAndReadsBackFiles(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	id := f.queue(t)
	svc := f.service
	require.Empty(t, f.disk.writes)
	batch, err := svc.Get(id)
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchPending, batch.State)
	require.Equal(t, f.order.ReplayDigest, batch.ManifestDigest)
	require.Equal(t, f.order.CreatedBy, batch.CreatedBy)
	require.NoError(t, svc.StartRollback(id))
	require.Equal(t, []string{"server.properties"}, f.disk.writes)
	raw, err := f.disk.root.ReadFile("server.properties")
	require.NoError(t, err)
	require.Equal(t, "motd=example\n", string(raw))
	batch, err = svc.Get(id)
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchSucceeded, batch.State)
	targets, _, err := svc.Targets(id, "", 1, 10)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, f.digest, targets[0].ExpectedDigest)
	require.Equal(t, f.digest, targets[0].AppliedDigest)
	require.Equal(t, model.DeliveryTargetStateReadbackOK, targets[0].State)
	steps, err := svc.Steps(id, targets[0].ID)
	require.NoError(t, err)
	require.Len(t, steps, 4)
	require.Equal(t, "written:1,unchanged:1", steps[1].Receipt)
	require.Equal(t, f.digest, steps[2].Receipt)
	require.Equal(t, model.DeliveryStepSkipped, steps[3].State)
	var receipts []model.DeliveryEvent
	require.NoError(t, svc.db.Where("batch_id = ? AND kind = ?", id, "delivery.file_readback").Find(&receipts).Error)
	require.Len(t, receipts, 2)
	for _, e := range receipts {
		var item struct {
			Path, Digest string
			Written      bool
		}
		require.NoError(t, json.Unmarshal([]byte(e.Payload), &item))
		bytes, err := f.disk.root.ReadFile(item.Path)
		require.NoError(t, err)
		require.Equal(t, gitops.ManifestDigest(bytes), item.Digest)
		require.Equal(t, item.Path == "server.properties", item.Written)
	}
	order, err := gitops.NewRollbackService(svc.db).Get(t.Context(), 7, f.order.ID)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusSucceeded, order.State)
	var target model.RollbackTarget
	require.NoError(t, svc.db.Where("order_id = ?", f.order.ID).First(&target).Error)
	require.Equal(t, "disk_written_pending_restart", target.Reason)
	again, err := svc.QueueRollback(t.Context(), f.order, []uint{f.target})
	require.NoError(t, err)
	require.Equal(t, id, again)
	require.NoError(t, svc.StartRollback(again))
	require.Len(t, f.disk.writes, 1)
}

func TestRollbackDeliveryRejectsBadReadback(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	f.disk.corrupt = true
	id := f.queue(t)
	require.Error(t, f.service.StartRollback(id))
	b, err := f.service.Get(id)
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchFailed, b.State)
	rows, _, err := f.service.Targets(id, "", 1, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, model.DeliveryTargetStateFailed, rows[0].State)
	require.Empty(t, rows[0].AppliedDigest)
	steps, err := f.service.Steps(id, rows[0].ID)
	require.NoError(t, err)
	require.Equal(t, "READBACK_FAILED", steps[2].ErrorCode)
	order, err := gitops.NewRollbackService(f.service.db).Get(t.Context(), 7, f.order.ID)
	require.NoError(t, err)
	require.Equal(t, model.RollbackStatusFailed, order.State)
	require.Equal(t, "DELIVERY_FAILED", order.FailureCode)
}

func TestRollbackDeliveryApprovalAndConflict(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	self := f.order
	self.ApprovedBy = self.CreatedBy
	_, err := f.service.QueueRollback(t.Context(), self, []uint{f.target})
	require.ErrorIs(t, err, ErrDeliveryApprovalRequired)
	f.service.SetDevMode(false)
	id := f.queue(t)
	require.NoError(t, f.service.StartRollback(id))
	b, err := f.service.Get(id)
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchAwaitingApproval, b.State)
	other := f.order
	other.ReplayDigest = gitops.ManifestDigest([]byte("another manifest"))
	_, err = f.service.QueueRollback(t.Context(), other, []uint{f.target})
	require.ErrorIs(t, err, ErrDeliveryManifestChanged)
	require.Empty(t, f.disk.writes)
}

func TestRollbackDeliveryPreflightLeavesNoPendingBatch(t *testing.T) {
	for _, kind := range []string{"digest", "owner", "empty", "duplicate", "unsorted", "malformed_set", "different_set", "missing_snapshot", "unverified"} {
		t.Run(kind, func(t *testing.T) {
			f := newRollbackDeliveryFixture(t)
			order := f.order
			targets := []uint{f.target}
			switch kind {
			case "digest":
				order.ReplayDigest = gitops.ManifestDigest([]byte("different revision"))
			case "owner":
				order.CreatedBy++
				order.ApprovedBy++
			case "empty":
				targets = nil
			case "duplicate":
				targets = append(targets, f.target)
			case "unsorted":
				targets = append(targets, f.target-1)
				order.TargetIDsJSON = fmt.Sprintf("[%d,%d]", f.target-1, f.target)
			case "malformed_set":
				order.TargetIDsJSON = "invalid"
			case "different_set":
				order.TargetIDsJSON = fmt.Sprintf("[%d,%d]", f.target, f.target+1)
			case "missing_snapshot":
				require.NoError(t, f.service.db.Where("manifest_id = ?", order.ReplayManifestID).Delete(&model.ReleaseManifestTargetSnapshot{}).Error)
			case "unverified":
				require.NoError(t, f.service.db.Model(&model.ReleaseManifest{}).Where("id = ?", order.ReplayManifestID).
					Update("state", gitops.ManifestStateCandidate).Error)
			}
			id, err := f.service.QueueRollback(t.Context(), order, targets)
			require.Error(t, err)
			require.Zero(t, id)
			for _, table := range []any{&model.DeliveryBatch{}, &model.DeliveryTarget{}, &model.DeliveryStep{}, &model.DeliveryEvent{}} {
				var count int64
				require.NoError(t, f.service.db.Model(table).Count(&count).Error)
				require.Zero(t, count)
			}
			require.Empty(t, f.disk.writes)
		})
	}
}

func (f *rollbackDeliveryFixture) approvalCenter(t *testing.T) {
	t.Helper()
	db := f.service.db
	require.NoError(t, db.AutoMigrate(&model.ApprovalTicket{}, &model.ApprovalReceipt{}))
	f.service.approvals = NewApprovalService(db)
	f.service.SetDevMode(false)
	f.service.RegisterApproval(nil, func(owner, reviewer uint, ids []uint) bool {
		return owner == f.order.CreatedBy && reviewer == 12 && len(ids) == 1 && ids[0] == f.target
	})
}

func TestRollbackDeliveryTicketCreationAtomic(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	f.approvalCenter(t)
	db := f.service.db
	require.NoError(t, db.Exec("CREATE TRIGGER deny_link BEFORE UPDATE OF approval_id ON delivery_batches BEGIN SELECT RAISE(ABORT, 'mock persistence error'); END").Error)
	_, err := f.service.QueueRollback(t.Context(), f.order, []uint{f.target})
	require.Error(t, err)
	for _, row := range []any{&model.DeliveryBatch{}, &model.DeliveryTarget{}, &model.DeliveryStep{}, &model.ApprovalTicket{}} {
		var n int64
		require.NoError(t, db.Model(row).Count(&n).Error)
		require.Zero(t, n)
	}
	require.NoError(t, db.Exec("DROP TRIGGER deny_link").Error)
	id := f.queue(t)
	b, err := f.service.Get(id)
	require.NoError(t, err)
	require.NotNil(t, b.ApprovalID)
	again, err := f.service.QueueRollback(t.Context(), f.order, []uint{f.target})
	require.NoError(t, err)
	require.Equal(t, id, again)
	var n int64
	require.NoError(t, db.Model(&model.ApprovalTicket{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
}

func TestRollbackDeliveryMissingTicketNeverApproved(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	f.approvalCenter(t)
	id := f.queue(t)
	db := f.service.db
	require.NoError(t, db.Model(&model.DeliveryBatch{}).Where("id = ?", id).Update("approval_id", nil).Error)
	_, err := f.service.QueueRollback(t.Context(), f.order, []uint{f.target})
	require.ErrorIs(t, err, ErrDeliveryApprovalRequired)
	_, err = f.service.Approve(id, 1, "复核", 12)
	require.ErrorIs(t, err, ErrDeliveryApprovalRequired)
	require.NoError(t, db.Model(&model.DeliveryBatch{}).Where("id = ?", id).Update("state", model.DeliveryBatchApproved).Error)
	require.ErrorIs(t, f.service.Execute(id), ErrDeliveryApprovalRequired)
	require.Empty(t, f.disk.writes)
}

func TestRollbackDeliveryUnboundAndReservedKey(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	in := DeliveryInput{ManifestID: fmt.Sprint(f.order.ReplayManifestID), TargetIDs: []uint{f.target}, Mode: "auto",
		IdempotencyKey: fmt.Sprintf("rollback-%d-%s", f.order.ID, f.order.RequestDigest)}
	_, _, err := f.service.Create(in, f.order.CreatedBy)
	require.ErrorIs(t, err, ErrDeliveryBatchInvalid)
	id, err := f.service.QueueRollback(t.Context(), f.order, in.TargetIDs)
	require.NoError(t, err)
	require.Error(t, f.service.Execute(id))
	require.Empty(t, f.disk.writes)
}

func TestRollbackDeliveryApprovedExecutionHasOneReceipt(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	f.approvalCenter(t)
	id := f.queue(t)
	s := f.service
	b, err := s.Get(id)
	require.NoError(t, err)
	require.NotNil(t, b.ApprovalID)
	_, err = s.Approve(id, 1, "本人", f.order.CreatedBy)
	require.ErrorIs(t, err, ErrApprovalSelfDecision)
	approved, err := s.Approve(id, 1, "复核", 12)
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchApproved, approved.State)
	require.Empty(t, f.disk.writes)
	require.NoError(t, s.Execute(id))
	require.ErrorIs(t, s.Execute(id), ErrDeliveryBatchState)
	require.Equal(t, []string{"server.properties"}, f.disk.writes)
	ticket, err := s.approvals.GetApproval(*b.ApprovalID, nil)
	require.NoError(t, err)
	require.Equal(t, model.ApprovalStatusSucceeded, ticket.Status)
	var receipts []model.ApprovalReceipt
	require.NoError(t, s.db.Where("ticket_id = ?", ticket.ID).Find(&receipts).Error)
	require.Len(t, receipts, 1)
	require.Equal(t, model.ApprovalReceiptOK, receipts[0].Outcome)
}

func TestRollbackDeliveryApprovalRevalidatesOrder(t *testing.T) {
	for _, tc := range []string{"orphan", "cancelled", "owner", "approval", "target", "digest", "key", "access", "ticket", "payload", "revoked_after_approval", "revoked_before_resume"} {
		t.Run(tc, func(t *testing.T) {
			f := newRollbackDeliveryFixture(t)
			f.approvalCenter(t)
			s := f.service
			id := f.queue(t)
			b, err := s.Get(id)
			require.NoError(t, err)
			order := s.db.Model(&f.order)
			switch tc {
			case "orphan":
				require.NoError(t, order.Update("delivery_id", 0).Error)
			case "cancelled":
				require.NoError(t, order.Update("state", model.RollbackStatusCancelled).Error)
			case "owner":
				require.NoError(t, order.Update("created_by", 20).Error)
			case "approval":
				require.NoError(t, order.Update("approval_state", model.RollbackApprovalCancelled).Error)
			case "target":
				require.NoError(t, order.Update("target_ids_json", "[12]").Error)
			case "digest":
				require.NoError(t, order.Update("replay_digest", gitops.ManifestDigest([]byte("different"))).Error)
			case "key":
				require.NoError(t, order.Update("request_digest", gitops.ManifestDigest([]byte("different"))).Error)
			case "access":
				s.SetRollbackAuthorizer(nil)
			case "ticket":
				require.NoError(t, s.db.Model(&model.ApprovalTicket{}).Where("id = ?", *b.ApprovalID).Update("target_id", "other").Error)
			case "payload":
				require.NoError(t, s.db.Model(&model.ApprovalTicket{}).Where("id = ?", *b.ApprovalID).Update("payload_frozen", "{}").Error)
			}
			_, err = s.Approve(id, 1, "复核", 12)
			if tc == "revoked_after_approval" || tc == "revoked_before_resume" {
				require.NoError(t, err)
				s.SetRollbackAuthorizer(func(uint, uint, []uint) bool { return false })
				if tc == "revoked_before_resume" {
					_, err = s.Pause(id, "等待")
					require.NoError(t, err)
					_, err = s.Resume(id, "retry_failed")
				} else {
					err = s.Execute(id)
				}
			}
			require.Error(t, err)
			require.Empty(t, f.disk.writes)
		})
	}
}

func TestRollbackDeliveryNeverClaimsUnconfirmedBatch(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	id := f.queue(t)
	b := f.service.db.Model(&model.DeliveryBatch{}).Where("id = ?", id)
	require.NoError(t, b.Update("approval_id", 0).Error)
	require.ErrorIs(t, f.service.StartRollback(id), ErrDeliveryApprovalRequired)
	require.NoError(t, b.Updates(map[string]any{"approval_id": nil, "state": model.DeliveryBatchApplying}).Error)
	require.ErrorIs(t, f.service.Execute(id), ErrDeliveryBatchState)
	require.Empty(t, f.disk.writes)
}

func TestRollbackDeliveryTicketClaimFailureLeavesBatchUntouched(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	f.approvalCenter(t)
	id := f.queue(t)
	s := f.service
	b, err := s.Approve(id, 1, "复核", 12)
	require.NoError(t, err)
	require.NoError(t, s.db.Exec("CREATE TRIGGER deny_receipt BEFORE INSERT ON approval_receipts BEGIN SELECT RAISE(ABORT, 'mock receipt error'); END").Error)
	require.Error(t, s.Execute(id))
	stillApproved, err := s.Get(id)
	require.NoError(t, err)
	require.Equal(t, model.DeliveryBatchApproved, stillApproved.State)
	ticket, err := s.approvals.GetApproval(*b.ApprovalID, nil)
	require.NoError(t, err)
	require.Nil(t, ticket.ConsumedAt)
	require.Empty(t, f.disk.writes)
	require.NoError(t, s.db.Exec("DROP TRIGGER deny_receipt").Error)
	require.NoError(t, s.Execute(id))
	require.Len(t, f.disk.writes, 1)
}

func TestRollbackDeliveryApprovalExecutor(t *testing.T) {
	for _, tc := range []string{"success", "authorization_missing", "revoked", "rebound", "forged_ticket", "changed_targets", "payload_drift", "cancelled", "missing_receipt", "timeout", "bad_readback"} {
		t.Run(tc, func(t *testing.T) {
			f := newRollbackDeliveryFixture(t)
			f.approvalCenter(t)
			s := f.service
			exec := NewApprovalExecutor(s.db, s.approvals, nil)
			revoked := false
			allow := func(owner, reviewer uint, ids []uint) bool {
				return !revoked && owner == f.order.CreatedBy && reviewer == 12 && len(ids) == 1 && ids[0] == f.target
			}
			if tc == "authorization_missing" {
				allow = nil
			}
			s.RegisterApproval(exec, allow)
			id := f.queue(t)
			b, err := s.Get(id)
			require.NoError(t, err)
			ticket, err := s.approvals.Decide(t.Context(), DecideApprovalParams{TicketID: *b.ApprovalID, ActorUserID: 12, Approve: true})
			if tc == "authorization_missing" {
				require.ErrorIs(t, err, ErrApprovalNotFound)
				require.Empty(t, f.disk.writes)
				return
			}
			require.NoError(t, err)
			revoked = tc == "revoked"
			var payload map[string]any
			require.NoError(t, json.Unmarshal([]byte(ticket.PayloadFrozen), &payload))
			adapter := exec.adapters[deliveryApprovalAction]
			require.NotNil(t, adapter)
			// 尚未认领，不能代替通用执行器直接派发。
			require.Error(t, adapter(t.Context(), ticket, payload))
			require.Empty(t, f.disk.writes)
			switch tc {
			case "rebound":
				require.NoError(t, s.db.Model(b).Update("approval_id", ticket.ID+1).Error)
			case "forged_ticket":
				copy := *ticket
				copy.ID = 0
				copy.UUID = ""
				require.NoError(t, s.db.Create(&copy).Error)
				ticket = &copy
			case "changed_targets":
				require.NoError(t, s.db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", id).Update("target_id", f.target+1).Error)
			case "payload_drift":
				payload["manifestId"] = "another"
				hash, err := hashApprovalPayload(payload)
				require.NoError(t, err)
				raw, err := json.Marshal(payload)
				require.NoError(t, err)
				require.NoError(t, s.db.Model(ticket).Updates(map[string]any{"payload_hash": hash, "payload_frozen": string(raw)}).Error)
			case "cancelled":
				require.NoError(t, s.db.Model(&f.order).Update("state", model.RollbackStatusCancelled).Error)
			case "missing_receipt":
				require.NoError(t, s.db.Model(ticket).Update("consumed_at", s.now()).Error)
				require.Error(t, adapter(t.Context(), ticket, payload))
				require.Empty(t, f.disk.writes)
				return
			case "bad_readback":
				f.disk.corrupt = true
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc == "timeout" {
				resolve := s.resolve
				s.SetContentResolver(func(ctx context.Context, mid string, id uint, path string) ([]byte, error) {
					cancel()
					return resolve(ctx, mid, id, path)
				})
			}
			err = exec.Execute(ctx, ticket.ID)
			outcome, status := model.ApprovalReceiptFailed, model.ApprovalStatusFailed
			if tc == "success" {
				require.NoError(t, err)
				outcome, status = model.ApprovalReceiptOK, model.ApprovalStatusSucceeded
				require.Equal(t, []string{"server.properties"}, f.disk.writes)
			} else {
				require.Error(t, err)
				if tc == "bad_readback" {
					require.Len(t, f.disk.writes, 1)
				} else {
					require.Empty(t, f.disk.writes)
				}
			}
			require.Error(t, exec.Execute(t.Context(), ticket.ID))
			latest, err := s.approvals.GetApproval(ticket.ID, nil)
			require.NoError(t, err)
			require.Equal(t, status, latest.Status)
			var receipts []model.ApprovalReceipt
			require.NoError(t, s.db.Where("ticket_id = ?", ticket.ID).Find(&receipts).Error)
			require.Len(t, receipts, 1)
			require.Equal(t, outcome, receipts[0].Outcome)
			if tc == "success" || tc == "timeout" || tc == "bad_readback" {
				batch, err := s.Get(id)
				require.NoError(t, err)
				if tc == "success" {
					require.Equal(t, model.DeliveryBatchSucceeded, batch.State)
				} else {
					require.Equal(t, model.DeliveryBatchFailed, batch.State)
				}
			}
		})
	}
}

func TestRollbackDeliveryDirectApprovalRefreshesActors(t *testing.T) {
	f := newRollbackDeliveryFixture(t)
	f.approvalCenter(t)
	s := f.service
	authorized := false
	s.RegisterApproval(NewApprovalExecutor(s.db, s.approvals, nil), func(owner, reviewer uint, ids []uint) bool {
		return authorized && owner == f.order.CreatedBy && reviewer == 12 && len(ids) == 1 && ids[0] == f.target
	})
	id := f.queue(t)
	_, err := s.Approve(id, 1, "复核", 12)
	require.ErrorIs(t, err, ErrDeliveryApprovalRequired)
	authorized = true
	_, err = s.Approve(id, 1, "复核", 12)
	require.NoError(t, err)
	authorized = false
	require.ErrorIs(t, s.Execute(id), ErrDeliveryApprovalRequired)
	require.Empty(t, f.disk.writes)
}

func TestRollbackReferenceReadback(t *testing.T) {
	const path = "config/paper-world-defaults.yml"
	const body = "label: '${JM_GITOPS_VALUE_SAMPLE}'\n"
	for _, match := range []bool{true, false} {
		f := newRollbackDeliveryFixture(t)
		expected := gitops.ManifestDigest([]byte(body))
		require.NoError(t, f.service.db.Model(&model.ReleaseManifestItem{}).Where("path = ?", path).Update("digest", expected).Error)
		old := f.service.resolve
		f.service.SetContentResolver(func(ctx context.Context, mid string, id uint, name string) ([]byte, error) {
			if name == path {
				return []byte(body), nil
			}
			return old(ctx, mid, id, name)
		})
		live := "# local\n" + body
		if match {
			require.NoError(t, f.disk.root.WriteFile(path, []byte(live), 0600))
		}
		id := f.queue(t)
		err := f.service.StartRollback(id)
		batch, e := f.service.Get(id)
		require.NoError(t, e)
		if !match {
			require.NotEqual(t, model.DeliveryBatchSucceeded, batch.State)
			require.Empty(t, f.disk.writes)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, model.DeliveryBatchSucceeded, batch.State)
		require.Equal(t, []string{"server.properties"}, f.disk.writes)
		targets, _, e := f.service.Targets(id, "", 1, 10)
		require.NoError(t, e)
		target := targets[0]
		r := deliveryRecord{job: model.Task{State: model.TaskStateSucceeded}, files: map[uint][]model.ReleaseManifestItem{}, steps: map[uint]map[string]model.DeliveryStep{target.ID: {}}}
		var items []model.ReleaseManifestItem
		require.NoError(t, f.service.db.Find(&items).Error)
		r.files[f.target] = items
		steps, e := f.service.Steps(id, target.ID)
		require.NoError(t, e)
		for _, s := range steps {
			r.steps[target.ID][s.Name] = s
		}
		require.NoError(t, f.service.db.Where("batch_id=?", id).Find(&r.events).Error)
		for _, ev := range r.events {
			require.NotContains(t, ev.Payload, "JM_GITOPS_VALUE")
			if ev.Kind == "delivery.file_readback" {
				var record struct {
					Path, Digest, ExpectedDigest string
					Written                      bool
				}
				require.NoError(t, json.Unmarshal([]byte(ev.Payload), &record))
				if record.Path == path {
					require.False(t, record.Written)
					require.Equal(t, gitops.ManifestDigest([]byte(live)), record.Digest)
					require.Equal(t, expected, record.ExpectedDigest)
				}
			}
		}
		require.Nil(t, r.readbacks(target))
		require.Equal(t, expected, r.checkedReadbacks(target, true)[path])
	}
}
