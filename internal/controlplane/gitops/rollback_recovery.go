package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

const deliveryNotStarted = "DELIVERY_NOT_STARTED"

func rollbackBatchKey(o model.RollbackOrder) string {
	return fmt.Sprintf("rollback-%d-%s", o.ID, o.RequestDigest)
}

func matchesBatch(o model.RollbackOrder, b model.DeliveryBatch) bool {
	if o.HistoryDeliveryID == 0 {
		if o.JarLockID != "" || o.JarLockDigest != "" || b.JarReceipt != "" || b.JarPlugin != "" || b.JarVersion != "" || b.JarSHA256 != "" || b.JarBaseline != "" {
			return false
		}
	} else if o.Environment != "test" || !manifestDigestPattern.MatchString(o.JarLockID) || !manifestDigestPattern.MatchString(o.JarLockDigest) {
		return false
	}
	return b.JarLockID == o.JarLockID && b.JarLockDigest == o.JarLockDigest &&
		b.CreatedBy == o.CreatedBy && b.ManifestID == fmt.Sprint(o.ReplayManifestID) &&
		b.ManifestDigest == o.ReplayDigest && b.IdempotencyKey == rollbackBatchKey(o) && b.Mode == "auto"
}

// ValidateRollbackBatch ensures only an exact batch can be adopted after a crash, including the complete target set.
func ValidateRollbackBatch(db *gorm.DB, o model.RollbackOrder, b model.DeliveryBatch) error {
	if !matchesBatch(o, b) {
		return ErrInputChanged
	}
	var ids []uint
	if json.Unmarshal([]byte(o.TargetIDsJSON), &ids) != nil || len(ids) == 0 {
		return ErrTargetDrifted
	}
	if o.HistoryDeliveryID != 0 {
		if len(ids) != 1 {
			return ErrTargetDrifted
		}
		var m model.ReleaseManifest
		if err := db.First(&m, o.TargetManifestID).Error; err != nil || m.CreatedBy != o.CreatedBy || m.Digest != o.HistoryDigest {
			return ErrInputChanged
		}
		history, err := jarHistory(db, m, ids)
		if err != nil || history.ID != o.HistoryDeliveryID || history.JarLockID != o.JarLockID || history.JarLockDigest != o.JarLockDigest || history.JarPlugin != b.JarPlugin || history.JarVersion != b.JarVersion || history.JarSHA256 != b.JarSHA256 {
			return ErrInputChanged
		}
	}
	expected, err := expectedReceipts(db, o.ReplayManifestID, ids)
	if err != nil {
		return err
	}
	var rows []model.DeliveryTarget
	if err = db.Where("batch_id = ?", b.ID).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		if expected[row.TargetID] == "" || expected[row.TargetID] != row.ExpectedDigest {
			return ErrTargetDrifted
		}
		if b.State == model.DeliveryBatchPending && (row.State != model.DeliveryTargetStatePending || row.CurrentStep != "" || row.AppliedDigest != "") {
			return ErrInputChanged
		}
		delete(expected, row.TargetID)
	}
	if len(expected) != 0 {
		return ErrTargetDrifted
	}
	return nil
}

func pauseReplay(db *gorm.DB, id uint, code string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		update := map[string]any{"state": model.RollbackStatusPaused, "failure_code": code}
		result := tx.Model(&model.RollbackOrder{}).Where("id = ? AND state IN ?", id, []model.RollbackOrderStatus{model.RollbackStatusRunning, model.RollbackStatusPaused}).Updates(update)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		return tx.Model(&model.RollbackTarget{}).Where("order_id = ? AND state NOT IN ?", id, []model.RollbackOrderStatus{model.RollbackStatusSucceeded, model.RollbackStatusFailed}).Updates(update).Error
	})
}

// RecoverInterrupted runs before HTTP is served. Never initiate a deployment on startup.
// Only an explicitly resumed, provably untouched batch can subsequently be started.
func (s *RollbackService) RecoverInterrupted(ctx context.Context) error {
	db := s.db.WithContext(ctx)
	var orders []model.RollbackOrder
	if err := db.Where("replay_manifest_id <> 0 AND approval_state = ? AND state IN ?", model.RollbackApprovalApproved, []model.RollbackOrderStatus{model.RollbackStatusRunning, model.RollbackStatusPaused}).Find(&orders).Error; err != nil {
		return err
	}
	for _, o := range orders {
		var b model.DeliveryBatch
		err := db.Where("idempotency_key = ?", rollbackBatchKey(o)).First(&b).Error
		if errors.Is(err, gorm.ErrRecordNotFound) && o.DeliveryID == 0 {
			if err = pauseReplay(db, o.ID, "DISPATCH_UNCONFIRMED"); err != nil {
				return err
			}
			continue
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err != nil || (o.DeliveryID != 0 && o.DeliveryID != b.ID) || ValidateRollbackBatch(db, o, b) != nil {
			if err = pauseReplay(db, o.ID, "RECEIPT_UNCONFIRMED"); err != nil {
				return err
			}
			continue
		}
		if o.DeliveryID == 0 {
			if err = db.Model(&o).Where("delivery_id = 0").Update("delivery_id", b.ID).Error; err != nil {
				return err
			}
		}
		if err = s.syncDelivery(ctx, b.ID, true); err != nil {
			if err = pauseReplay(db, o.ID, "RECEIPT_UNCONFIRMED"); err != nil {
				return err
			}
			continue
		}
		switch b.State {
		case model.DeliveryBatchApplying, model.DeliveryBatchPreparing, model.DeliveryBatchApproved:
			if err = pauseReplay(db, o.ID, "DELIVERY_INTERRUPTED"); err != nil {
				return err
			}
		}
	}
	return nil
}
