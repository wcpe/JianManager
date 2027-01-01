package service

import (
	"context"
	"fmt"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

// ReconcileDeliveryTickets closes batches whose approval ended before execution.
// Zero selects all waiting batches at startup and during the expiry sweep.
// Never overwrite a started batch or retry any operation against an instance.
func (s *DeliveryService) ReconcileDeliveryTickets(id uint) error {
	type row struct {
		model.DeliveryBatch
		TicketStatus string
		TicketTarget string
	}
	var rows []row
	db := s.db.Table("delivery_batches b").Select("b.*, t.status AS ticket_status, t.target_id AS ticket_target").
		Joins("JOIN approval_tickets t ON t.id = b.approval_id AND t.applicant_user_id = b.created_by").
		Where("b.state IN ? AND t.action = ? AND t.target_type = ?", []model.DeliveryBatchState{model.DeliveryBatchAwaitingApproval, model.DeliveryBatchApproved}, deliveryApprovalAction, "delivery_batch").
		Where("t.status IN ?", []string{model.ApprovalStatusRejected, model.ApprovalStatusWithdrawn, model.ApprovalStatusExpired, model.ApprovalStatusFailed})
	if id != 0 {
		db = db.Where("t.id = ?", id)
	}
	if err := db.Scan(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		if r.TicketTarget != fmt.Sprint(r.ID) {
			continue
		}
		state := model.DeliveryBatchCancelled
		if r.TicketStatus == model.ApprovalStatusFailed {
			state = model.DeliveryBatchFailed
		}
		changed := false
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&model.DeliveryBatch{}).Where("id = ? AND state = ? AND approval_id = ?", r.ID, r.State, r.ApprovalID).Update("state", state)
			if res.Error != nil || res.RowsAffected != 1 {
				return res.Error
			}
			changed = true
			return tx.Model(&model.DeliveryTarget{}).Where("batch_id = ? AND state = ?", r.ID, model.DeliveryTargetStatePending).
				Updates(map[string]any{"state": model.DeliveryTargetStateFailed, "last_error": "APPROVAL_CLOSED"}).Error
		}); err != nil {
			return err
		}
		if !changed {
			continue
		}
		if s.tasks != nil && r.TaskID != "" {
			_ = s.tasks.MarkFailed(r.TaskID, "审批已结束，未交付")
		}
		if s.rollbackObserver != nil {
			if err := s.rollbackObserver(context.Background(), r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
