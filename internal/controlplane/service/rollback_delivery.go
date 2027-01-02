package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func (s *DeliveryService) SetRollbackObserver(observer func(context.Context, uint) error) {
	s.rollbackObserver = observer
}

// SetRollbackAuthorizer 在审批和交付之间重新确认申请、审批双方的账号与目标范围。
func (s *DeliveryService) SetRollbackAuthorizer(check func(creator, approver uint, ids []uint) bool) {
	s.rollbackAuthorizer = check
}

func isRollbackDelivery(key string) bool {
	return strings.HasPrefix(strings.ToLower(key), "rollback-")
}

// checkRollbackBinding 防止绕过回退单，直接审批、恢复或执行尚未绑定、已取消或已漂移的交付。
func (s *DeliveryService) checkRollbackBinding(b *model.DeliveryBatch) error {
	if !isRollbackDelivery(b.IdempotencyKey) {
		return nil
	}
	var o model.RollbackOrder
	if err := s.db.Where("delivery_id = ?", b.ID).First(&o).Error; err != nil {
		return ErrDeliveryApprovalRequired
	}
	if b.JarLockID != o.JarLockID || b.JarLockDigest != o.JarLockDigest || o.CreatedBy == 0 || o.ApprovedBy == 0 || o.ApprovalState != model.RollbackApprovalApproved ||
		(o.State != model.RollbackStatusRunning && !(o.State == model.RollbackStatusPaused &&
			(o.FailureCode == "DELIVERY_APPROVAL_REQUIRED" || o.FailureCode == "DELIVERY_PAUSED"))) {
		return ErrDeliveryApprovalRequired
	}
	var ids []uint
	if json.Unmarshal([]byte(o.TargetIDsJSON), &ids) != nil || len(ids) == 0 || !slices.IsSorted(ids) ||
		b.PolicyDigest != deliveryPolicyDigest(b.ManifestID, ids, b.Mode) {
		return ErrDeliveryManifestChanged
	}
	if err := gitops.ValidateRollbackBatch(s.db, o, *b); err != nil {
		return ErrDeliveryManifestChanged
	}
	digest, _, err := s.validateManifest(b.ManifestID, ids, o.CreatedBy)
	if err != nil || digest == "" || digest != o.ReplayDigest {
		return ErrDeliveryManifestChanged
	}
	if (o.CreatedBy == o.ApprovedBy && (!s.canReviewOwn(o.CreatedBy, ids) || o.Environment != "test" && o.Environment != "dev")) || s.rollbackAuthorizer == nil || !s.rollbackAuthorizer(o.CreatedBy, o.ApprovedBy, ids) {
		return ErrDeliveryApprovalRequired
	}
	return nil
}

func (s *DeliveryService) QueueRollback(ctx context.Context, o model.RollbackOrder, targets []uint) (uint, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if o.CreatedBy == 0 || o.ApprovedBy == 0 || o.ApprovalState != model.RollbackApprovalApproved || o.ReplayManifestID == 0 {
		return 0, ErrDeliveryApprovalRequired
	}
	in := DeliveryInput{JarLockID: o.JarLockID, JarLockDigest: o.JarLockDigest, ManifestID: fmt.Sprint(o.ReplayManifestID), TargetIDs: targets, Mode: "auto", IdempotencyKey: fmt.Sprintf("rollback-%d-%s", o.ID, o.RequestDigest)}
	var frozen []uint
	ids, err := normalizeTargetIDs(targets)
	if err != nil || len(ids) == 0 || !slices.IsSorted(targets) || !slices.Equal(ids, targets) || json.Unmarshal([]byte(o.TargetIDsJSON), &frozen) != nil || !slices.Equal(frozen, targets) {
		return 0, ErrDeliveryManifestChanged
	}
	expected, _, err := s.validateManifest(in.ManifestID, ids, o.CreatedBy)
	if err != nil {
		return 0, err
	}
	if expected == "" || expected != o.ReplayDigest {
		return 0, ErrDeliveryManifestChanged
	}
	if (o.CreatedBy == o.ApprovedBy && (!s.canReviewOwn(o.CreatedBy, ids) || o.Environment != "test" && o.Environment != "dev")) || s.rollbackAuthorizer == nil || !s.rollbackAuthorizer(o.CreatedBy, o.ApprovedBy, ids) {
		return 0, ErrDeliveryApprovalRequired
	}
	batch, _, err := s.createDelivery(in, o.CreatedBy)
	if err != nil {
		return 0, err
	}
	if batch.CreatedBy != o.CreatedBy || batch.ManifestID != in.ManifestID || batch.ManifestDigest != o.ReplayDigest || batch.PolicyDigest != deliveryPolicyDigest(in.ManifestID, targets, in.Mode) {
		return 0, ErrDeliveryManifestChanged
	}
	var actual []uint
	if err = s.db.Model(&model.DeliveryTarget{}).Where("batch_id = ?", batch.ID).Order("target_id").Pluck("target_id", &actual).Error; err != nil {
		return 0, err
	}
	if !slices.Equal(actual, targets) {
		return 0, ErrDeliveryManifestChanged
	}
	return batch.ID, nil
}

func (s *DeliveryService) StartRollback(id uint) error {
	b, err := s.Get(id)
	if err != nil {
		return err
	}
	if !isRollbackDelivery(b.IdempotencyKey) {
		return ErrDeliveryBatchInvalid
	}
	if b.State == model.DeliveryBatchPending {
		return s.Execute(id)
	}
	return nil
}
