package service

import (
	"context"
	"errors"
	"fmt"
	"gorm.io/gorm/clause"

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
			if state == model.DeliveryBatchCancelled {
				if ok, e := s.closeUnusedDelivery(tx, r.ID, *r.ApprovalID, false); e != nil || !ok {
					return e
				}
			}
			res := tx.Model(&model.DeliveryBatch{}).Where("id = ? AND state = ? AND approval_id = ?", r.ID, r.State, r.ApprovalID).Update("state", state)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				if state == model.DeliveryBatchCancelled {
					return ErrDeliveryBatchState
				}
				return nil
			}
			changed = true
			if state == model.DeliveryBatchCancelled {
				return nil
			}
			return tx.Model(&model.DeliveryTarget{}).Where("batch_id = ? AND state = ?", r.ID, model.DeliveryTargetStatePending).
				Updates(map[string]any{"state": model.DeliveryTargetStateFailed, "last_error": "APPROVAL_CLOSED"}).Error
		}); err != nil {
			return err
		}
		if !changed {
			continue
		}
		if state == model.DeliveryBatchFailed && s.tasks != nil && r.TaskID != "" {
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

// 只处理未执行的票据。已执行的文件操作、真实失败或来源不符的记录一律保留。
func (s *DeliveryService) closeUnusedDelivery(tx *gorm.DB, batchID, approvalID uint, legacy bool) (bool, error) {
	var b model.DeliveryBatch
	lock := clause.Locking{Strength: "UPDATE"}
	if err := tx.Clauses(lock).First(&b, batchID).Error; err != nil {
		return false, err
	}
	if b.ApprovalID == nil || *b.ApprovalID != approvalID {
		return false, nil
	}
	if legacy {
		if b.State != model.DeliveryBatchCancelled || b.TaskID == "" {
			return false, nil
		}
	} else if b.State != model.DeliveryBatchAwaitingApproval && b.State != model.DeliveryBatchApproved {
		return false, nil
	}
	var ticket model.ApprovalTicket
	if err := tx.Clauses(lock).First(&ticket, approvalID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if ticket.Action != deliveryApprovalAction || ticket.TargetType != "delivery_batch" || ticket.TargetID != fmt.Sprint(b.ID) || ticket.ApplicantUserID != b.CreatedBy {
		return false, nil
	}
	switch ticket.Status {
	case model.ApprovalStatusRejected, model.ApprovalStatusExpired, model.ApprovalStatusWithdrawn:
	default:
		return false, nil
	}
	var targets []model.DeliveryTarget
	if err := tx.Clauses(lock).Where("batch_id=?", batchID).Order("id").Find(&targets).Error; err != nil {
		return false, err
	}
	var ids, rows []uint
	for _, t := range targets {
		if t.AppliedDigest != "" || t.CurrentStep != "" || t.RetryCount != 0 {
			return false, nil
		}
		if legacy {
			if t.State != model.DeliveryTargetStateFailed || t.LastError != "APPROVAL_CLOSED" {
				return false, nil
			}
		} else if t.State != model.DeliveryTargetStatePending {
			return false, nil
		}
		rows = append(rows, t.ID)
		ids = append(ids, t.TargetID)
	}
	if len(ids) == 0 || !inboxDeliveryMatches(ticket, b, ids) {
		return false, nil
	}
	var steps []model.DeliveryStep
	if e := tx.Clauses(lock).Where("target_id IN ?", rows).Find(&steps).Error; e != nil {
		return false, e
	}
	if len(steps) != 4*len(rows) {
		return false, nil
	}
	seen := make(map[uint]map[string]bool)
	for _, step := range steps {
		if seen[step.TargetID] == nil {
			seen[step.TargetID] = map[string]bool{}
		}
		switch step.Name {
		case "prepare", "apply", "readback", "activate":
		default:
			return false, nil
		}
		if seen[step.TargetID][step.Name] {
			return false, nil
		}
		seen[step.TargetID][step.Name] = true
		if step.State != model.DeliveryStepPending || step.Attempt != 0 || step.StartedAt != nil || step.FinishedAt != nil || step.Receipt != "" || step.ErrorCode != "" || step.Error != "" {
			return false, nil
		}
	}
	if b.TaskID != "" {
		var job model.Task
		if e := tx.Clauses(lock).Where("task_id=? AND kind=? AND created_by=?", b.TaskID, TaskKindGitOpsDelivery, b.CreatedBy).First(&job).Error; e != nil {
			if errors.Is(e, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, e
		}
		if job.Detail != b.ManifestID || job.Progress != 0 || job.Result != "" || job.CancelRequested || job.ApprovalID != 0 {
			return false, nil
		}
		if legacy {
			if job.State != model.TaskStateFailed || job.Error != "审批已结束，未交付" {
				return false, nil
			}
		} else if job.State != model.TaskStatePending {
			return false, nil
		}
		res := tx.Model(&model.Task{}).Where("id=? AND state=?", job.ID, job.State).Updates(map[string]any{"state": model.TaskStateCanceled, "error": "", "result": "审批已结束，交付未执行"})
		if res.Error != nil {
			return false, res.Error
		}
		if res.RowsAffected != 1 {
			return false, ErrDeliveryBatchState
		}
		if s.tasks != nil && s.tasks.notifications != nil {
			// 原位更正旧站内信，保留用户已读时间。补偿投递使用同一个任务键。
			title, body := "GitOps 交付已取消", "审批已结束，交付未执行"
			if legacy {
				if err := tx.Model(&model.Notification{}).Where("user_id=? AND task_id=? AND level=?", job.CreatedBy, job.TaskID, model.NotificationLevelError).Updates(map[string]any{"level": model.NotificationLevelInfo, "title": title, "body": body}).Error; err != nil {
					return false, err
				}
			}
			if err := NewNotificationService(tx).Create(job.CreatedBy, model.NotificationLevelInfo, title, body, job.TaskID); err != nil {
				return false, err
			}
		}
	}
	if err := tx.Model(&model.DeliveryTarget{}).Where("batch_id=?", b.ID).Updates(map[string]any{"state": model.DeliveryTargetStateSkipped, "last_error": ""}).Error; err != nil {
		return false, err
	}
	if err := tx.Model(&model.DeliveryStep{}).Where("target_id IN ?", rows).Updates(map[string]any{"state": model.DeliveryStepSkipped, "receipt": "approval_closed"}).Error; err != nil {
		return false, err
	}
	return true, nil
}

func (s *DeliveryService) repairClosedTasks(ctx context.Context) error {
	var rows []model.DeliveryBatch
	db := s.db.WithContext(ctx)
	if e := db.Model(&model.DeliveryBatch{}).Joins("JOIN tasks ON tasks.task_id=delivery_batches.task_id AND tasks.created_by=delivery_batches.created_by").
		Where("delivery_batches.state=? AND delivery_batches.approval_id IS NOT NULL AND tasks.kind=? AND tasks.state=? AND tasks.error=?", model.DeliveryBatchCancelled, TaskKindGitOpsDelivery, model.TaskStateFailed, "审批已结束，未交付").Find(&rows).Error; e != nil {
		return e
	}
	for _, b := range rows {
		if e := db.Transaction(func(tx *gorm.DB) error {
			changed, e := s.closeUnusedDelivery(tx, b.ID, *b.ApprovalID, true)
			if e != nil || !changed {
				return e
			}
			return tx.Create(&model.DeliveryEvent{BatchID: b.ID, Kind: "delivery.approval_reconciled", Payload: `{"previousTaskState":"failed","state":"canceled"}`}).Error
		}); e != nil {
			return e
		}
	}
	return nil
}

// RecoverInterruptedPairs 仅在启动时、审批恢复之后调用。进程已丢失原停服凭据，保留文件与步骤的
// 真实记录，将中断批次收口为待核对。绝不重发停服、安装或启动。
func (s *DeliveryService) RecoverInterruptedPairs(ctx context.Context) error {
	db := s.db.WithContext(ctx)
	var candidates []model.DeliveryBatch
	states := []model.DeliveryBatchState{model.DeliveryBatchPreparing, model.DeliveryBatchApplying}
	if err := db.Where("jar_lock_id<>'' AND state IN ?", states).Find(&candidates).Error; err != nil {
		return err
	}
	for _, b := range candidates {
		if b.ApprovalID == nil {
			continue
		}
		// 回退单由后续启动恢复统一处理，激活中的原始步骤不能当成最终回执。
		if err := db.Transaction(func(tx *gorm.DB) error {
			var t model.ApprovalTicket
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&t, *b.ApprovalID).Error; e != nil {
				return e
			}
			if t.Status != model.ApprovalStatusFailed || t.Action != deliveryApprovalAction || t.TargetType != "delivery_batch" || t.TargetID != fmt.Sprint(b.ID) || t.ApplicantUserID != b.CreatedBy {
				return nil
			}
			res := tx.Model(&model.DeliveryBatch{}).Where("id=? AND state=? AND approval_id=? AND jar_lock_id=?", b.ID, b.State, t.ID, b.JarLockID).Update("state", model.DeliveryBatchFailed)
			if res.Error != nil || res.RowsAffected != 1 {
				return res.Error
			}

			if err := tx.Model(&model.DeliveryTarget{}).Where("batch_id=?", b.ID).Update("last_error", "PAIRED_DELIVERY_UNCONFIRMED").Error; err != nil {
				return err
			}
			if b.TaskID != "" {
				if err := tx.Model(&model.Task{}).Where("task_id=? AND kind=? AND created_by=? AND state IN ?", b.TaskID, TaskKindGitOpsDelivery, b.CreatedBy, []model.TaskState{model.TaskStatePending, model.TaskStateRunning}).Updates(map[string]any{"state": model.TaskStateFailed, "error": "联合交付中断，需核对实例和磁盘状态"}).Error; err != nil {
					return err
				}
			}
			return tx.Create(&model.DeliveryEvent{BatchID: b.ID, Kind: "delivery.interrupted", Payload: `{"reason":"PROCESS_RESTART"}`}).Error
		}); err != nil {
			return err
		}

	}
	return nil
}
