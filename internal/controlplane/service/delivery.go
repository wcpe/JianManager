package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const TaskKindGitOpsDelivery = "gitops_delivery"

var (
	ErrDeliveryBatchNotFound      = errors.New("交付批次不存在")
	ErrDeliveryBatchInvalid       = errors.New("交付批次参数非法")
	ErrDeliveryBatchState         = errors.New("交付批次状态不允许该操作")
	ErrDeliveryReclaimNotEligible = errors.New("交付目标不满足撤管条件")
)

// DeliveryInput 创建交付批次的输入。服务只登记目标与步骤，不直接写实例文件。
type DeliveryInput struct {
	ManifestID     string `json:"manifestId"`
	TargetIDs      []uint `json:"targetIds"`
	Mode           string `json:"mode"`
	IdempotencyKey string `json:"idempotencyKey"`
}

type DeliveryService struct {
	db        *gorm.DB
	tasks     *TaskService
	approvals *ApprovalService
}

func NewDeliveryService(db *gorm.DB, tasks *TaskService, approvals *ApprovalService) *DeliveryService {
	return &DeliveryService{db: db, tasks: tasks, approvals: approvals}
}

func (s *DeliveryService) Create(in DeliveryInput, userID uint) (*model.DeliveryBatch, bool, error) {
	in.ManifestID = strings.TrimSpace(in.ManifestID)
	in.Mode = strings.TrimSpace(in.Mode)
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	seenTargets := make(map[uint]struct{}, len(in.TargetIDs))
	targetIDs := make([]uint, 0, len(in.TargetIDs))
	for _, targetID := range in.TargetIDs {
		if targetID == 0 {
			return nil, false, ErrDeliveryBatchInvalid
		}
		if _, ok := seenTargets[targetID]; ok {
			continue
		}
		seenTargets[targetID] = struct{}{}
		targetIDs = append(targetIDs, targetID)
	}
	in.TargetIDs = targetIDs
	if in.ManifestID == "" || in.IdempotencyKey == "" || len(in.TargetIDs) == 0 || (in.Mode != "auto" && in.Mode != "approval") {
		return nil, false, ErrDeliveryBatchInvalid
	}
	var existing model.DeliveryBatch
	if err := s.db.Where("idempotency_key = ?", in.IdempotencyKey).First(&existing).Error; err == nil {
		return &existing, true, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	state := model.DeliveryBatchPending
	if in.Mode == "approval" {
		state = model.DeliveryBatchAwaitingApproval
	}
	batch := &model.DeliveryBatch{
		UUID: uuid.New().String(), ManifestID: in.ManifestID, Mode: in.Mode,
		State: state, IdempotencyKey: in.IdempotencyKey, CreatedBy: userID,
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(batch).Error; err != nil {
			return err
		}
		for _, targetID := range in.TargetIDs {
			target := &model.DeliveryTarget{BatchID: batch.ID, TargetID: targetID, State: model.DeliveryTargetStatePending}
			if err := tx.Create(target).Error; err != nil {
				return err
			}
			for _, name := range []string{"prepare", "apply", "readback", "activate"} {
				if err := tx.Create(&model.DeliveryStep{TargetID: target.ID, Name: name, State: model.DeliveryStepPending}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		if isUniqueViolation(err) {
			if getErr := s.db.Where("idempotency_key = ?", in.IdempotencyKey).First(&existing).Error; getErr == nil {
				return &existing, true, nil
			}
		}
		return nil, false, fmt.Errorf("创建交付批次失败: %w", err)
	}
	if in.Mode == "approval" && s.approvals != nil {
		ticket, _, approvalErr := s.approvals.SubmitApproval(SubmitApprovalParams{
			ApplicantUserID: userID, ApplicantKind: model.ApprovalApplicantHuman,
			Action: "gitops.delivery.apply", TargetType: "delivery_batch",
			TargetID: fmt.Sprint(batch.ID), Payload: map[string]any{"manifestId": in.ManifestID, "targetIds": in.TargetIDs, "mode": in.Mode},
			Evidence: map[string]any{"batchId": batch.ID}, Reason: "GitOps 交付审批",
		})
		if approvalErr != nil {
			return nil, false, approvalErr
		}
		batch.ApprovalID = &ticket.ID
		if err := s.db.Model(batch).Update("approval_id", ticket.ID).Error; err != nil {
			return nil, false, err
		}
	}
	if s.tasks != nil {
		task, taskErr := s.tasks.CreateTask(uuid.New().String(), 0, TaskKindGitOpsDelivery, "GitOps 交付", in.ManifestID, userID)
		if taskErr == nil {
			batch.TaskID = task.TaskID
			_ = s.db.Model(batch).Update("task_id", task.TaskID).Error
		}
	}
	return batch, false, nil
}

func (s *DeliveryService) List(state, manifestID string, page, pageSize int) ([]model.DeliveryBatch, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	q := s.db.Model(&model.DeliveryBatch{})
	if strings.TrimSpace(state) != "" {
		q = q.Where("state = ?", strings.TrimSpace(state))
	}
	if strings.TrimSpace(manifestID) != "" {
		q = q.Where("manifest_id = ?", strings.TrimSpace(manifestID))
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.DeliveryBatch
	if err := q.Order("id desc").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func (s *DeliveryService) Get(id uint) (*model.DeliveryBatch, error) {
	var row model.DeliveryBatch
	if err := s.db.First(&row, id).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrDeliveryBatchNotFound
	} else if err != nil {
		return nil, err
	}
	return &row, nil
}

func (s *DeliveryService) Targets(id uint, state string, page, pageSize int) ([]model.DeliveryTarget, int64, error) {
	if _, err := s.Get(id); err != nil {
		return nil, 0, err
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 500 {
		pageSize = 50
	}
	q := s.db.Where("batch_id = ?", id)
	if strings.TrimSpace(state) != "" {
		q = q.Where("state = ?", strings.TrimSpace(state))
	}
	var total int64
	if err := q.Model(&model.DeliveryTarget{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.DeliveryTarget
	if err := q.Order("id asc").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func (s *DeliveryService) Steps(id uint, targetID uint) ([]model.DeliveryStep, error) {
	if _, err := s.Get(id); err != nil {
		return nil, err
	}
	q := s.db.Joins("JOIN delivery_targets ON delivery_targets.id = delivery_steps.target_id").Where("delivery_targets.batch_id = ?", id)
	if targetID > 0 {
		q = q.Where("delivery_steps.target_id = ?", targetID)
	}
	var rows []model.DeliveryStep
	if err := q.Order("delivery_steps.target_id asc, delivery_steps.id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *DeliveryService) Pause(id uint, reason string) (*model.DeliveryBatch, error) {
	batch, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if batch.State != model.DeliveryBatchPending && batch.State != model.DeliveryBatchApproved && batch.State != model.DeliveryBatchPreparing && batch.State != model.DeliveryBatchApplying {
		return nil, ErrDeliveryBatchState
	}
	batch.State = model.DeliveryBatchPaused
	batch.PauseReason = strings.TrimSpace(reason)
	if err := s.db.Save(batch).Error; err != nil {
		return nil, err
	}
	return batch, nil
}

func (s *DeliveryService) Resume(id uint, mode string) (*model.DeliveryBatch, error) {
	batch, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if batch.State != model.DeliveryBatchPaused {
		return nil, ErrDeliveryBatchState
	}
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "retry_failed"
	}
	if mode != "retry_failed" && mode != "skip_failed" {
		return nil, ErrDeliveryBatchInvalid
	}
	batch.State = model.DeliveryBatchApplying
	batch.ResumeMode = mode
	if mode == "skip_failed" {
		_ = s.db.Model(&model.DeliveryTarget{}).Where("batch_id = ? AND state = ?", id, model.DeliveryTargetStateFailed).Update("state", model.DeliveryTargetStateSkipped).Error
	}
	if err := s.db.Save(batch).Error; err != nil {
		return nil, err
	}
	return batch, nil
}

type ReclaimPreview struct {
	PreviewID  string `json:"previewId"`
	ManifestID string `json:"manifestId"`
	TargetID   uint   `json:"targetId"`
	Eligible   bool   `json:"eligible"`
	Reason     string `json:"reason,omitempty"`
}

func (s *DeliveryService) ReclaimPreview(manifestID string, targetID uint) (*ReclaimPreview, error) {
	manifestID = strings.TrimSpace(manifestID)
	if manifestID == "" || targetID == 0 {
		return nil, ErrDeliveryBatchInvalid
	}
	var target model.DeliveryTarget
	err := s.db.Joins("JOIN delivery_batches ON delivery_batches.id = delivery_targets.batch_id").Where("delivery_batches.manifest_id = ? AND delivery_targets.target_id = ?", manifestID, targetID).Order("delivery_targets.id desc").First(&target).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &ReclaimPreview{PreviewID: uuid.New().String(), ManifestID: manifestID, TargetID: targetID, Eligible: false, Reason: ErrDeliveryReclaimNotEligible.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	eligible := target.State == model.DeliveryTargetStateActivated || target.State == model.DeliveryTargetStateReadbackOK
	preview := &ReclaimPreview{PreviewID: uuid.New().String(), ManifestID: manifestID, TargetID: targetID, Eligible: eligible}
	if !eligible {
		preview.Reason = ErrDeliveryReclaimNotEligible.Error()
	}
	return preview, nil
}

func (s *DeliveryService) ConfirmReclaim(previewID, confirm, idempotencyKey string, userID uint) (map[string]any, error) {
	if strings.TrimSpace(previewID) == "" || strings.TrimSpace(confirm) != "confirm" || strings.TrimSpace(idempotencyKey) == "" {
		return nil, ErrDeliveryReclaimNotEligible
	}
	return map[string]any{"previewId": previewID, "confirmed": true, "idempotencyKey": idempotencyKey, "createdBy": userID, "status": "accepted", "acceptedAt": time.Now()}, nil
}
