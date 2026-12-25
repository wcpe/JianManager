package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
	ErrDeliveryManifestNotFound   = errors.New("发布清单不存在")
	ErrDeliveryManifestChanged    = errors.New("发布清单已变化")
	ErrDeliveryApprovalRequired   = errors.New("生产环境必须先审批")
	ErrDeliveryApprovalStale      = errors.New("审批已失效，需要重新审批")
	ErrDeliveryExecutionMissing   = errors.New("交付执行器未装配")
	ErrDeliveryActivationMissing  = errors.New("实例未提供生效确认能力")
)

// DeliveryInput 创建交付批次的输入。
type DeliveryInput struct {
	ManifestID     string `json:"manifestId"`
	TargetIDs      []uint `json:"targetIds"`
	Mode           string `json:"mode"`
	IdempotencyKey string `json:"idempotencyKey"`
}

// DeliveryFileAdapter 是交付执行依赖的实例文件抽象。
// 没有真实适配器时，服务只能登记批次，不能伪造执行成功。
type DeliveryFileAdapter interface {
	CheckPath(context.Context, uint, string) (PathAccess, error)
	ReadFile(context.Context, uint, string) ([]byte, error)
	HashFile(context.Context, uint, string) (string, error)
	WriteFile(context.Context, uint, string, []byte) error
	DeleteFile(context.Context, uint, string) error
	Activate(context.Context, uint, string) error
}

// DeliveryContentResolver 从清单来源解析实际文件正文。
// 清单只保存摘要，执行器必须由来源服务提供正文，禁止用摘要伪造正文。
type DeliveryContentResolver func(context.Context, string, uint, string) ([]byte, error)

// FileServiceDeliveryAdapter 把现有 FileService 接入交付执行。
type FileServiceDeliveryAdapter struct{ files *FileService }

func NewFileServiceDeliveryAdapter(files *FileService) *FileServiceDeliveryAdapter {
	return &FileServiceDeliveryAdapter{files: files}
}
func (a *FileServiceDeliveryAdapter) CheckPath(_ context.Context, id uint, path string) (PathAccess, error) {
	if a == nil || a.files == nil {
		return PathAccess{}, ErrDeliveryExecutionMissing
	}
	v, err := a.files.CheckPathAccess(id, path)
	if err != nil {
		return PathAccess{}, err
	}
	return *v, nil
}
func (a *FileServiceDeliveryAdapter) ReadFile(_ context.Context, id uint, path string) ([]byte, error) {
	if a == nil || a.files == nil {
		return nil, ErrDeliveryExecutionMissing
	}
	return a.files.ReadFile(id, path)
}
func (a *FileServiceDeliveryAdapter) HashFile(_ context.Context, id uint, path string) (string, error) {
	if a == nil || a.files == nil {
		return "", ErrDeliveryExecutionMissing
	}
	return a.files.HashFile(id, path)
}
func (a *FileServiceDeliveryAdapter) WriteFile(_ context.Context, id uint, path string, content []byte) error {
	if a == nil || a.files == nil {
		return ErrDeliveryExecutionMissing
	}
	return a.files.WriteFile(id, path, content)
}
func (a *FileServiceDeliveryAdapter) DeleteFile(_ context.Context, id uint, path string) error {
	if a == nil || a.files == nil {
		return ErrDeliveryExecutionMissing
	}
	return a.files.DeleteFile(id, path)
}
func (a *FileServiceDeliveryAdapter) Activate(context.Context, uint, string) error {
	return ErrDeliveryActivationMissing
}

// ReclaimFile 只有具备可恢复暂存能力的适配器才能实现，普通 FileService 刻意拒绝直接删除。
func (a *FileServiceDeliveryAdapter) ReclaimFile(context.Context, uint, string) (string, error) {
	return "", ErrDeliveryExecutionMissing
}

type DeliveryService struct {
	db        *gorm.DB
	tasks     *TaskService
	approvals *ApprovalService
	audit     *AuditService
	files     DeliveryFileAdapter
	resolve   DeliveryContentResolver
	devMode   bool
	now       func() time.Time
}

func NewDeliveryService(db *gorm.DB, tasks *TaskService, approvals *ApprovalService) *DeliveryService {
	return &DeliveryService{db: db, tasks: tasks, approvals: approvals, now: time.Now}
}

func (s *DeliveryService) SetDevMode(v bool)                            { s.devMode = v }
func (s *DeliveryService) SetAudit(v *AuditService)                     { s.audit = v }
func (s *DeliveryService) SetFileAdapter(v DeliveryFileAdapter)         { s.files = v }
func (s *DeliveryService) SetContentResolver(v DeliveryContentResolver) { s.resolve = v }

func (s *DeliveryService) hasTable(model any) bool {
	return s.db != nil && s.db.Migrator().HasTable(model)
}

func normalizeTargetIDs(ids []uint) ([]uint, error) {
	seen := make(map[uint]struct{}, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			return nil, ErrDeliveryBatchInvalid
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, ErrDeliveryBatchInvalid
	}
	return out, nil
}

func deliveryPolicyDigest(manifest string, targets []uint, mode string) string {
	b, _ := json.Marshal(struct {
		Manifest string `json:"manifest"`
		Targets  []uint `json:"targets"`
		Mode     string `json:"mode"`
	}{manifest, targets, mode})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// validateManifest 校验清单存在、状态和目标条目，并返回冻结摘要和路径条目。
func (s *DeliveryService) validateManifest(manifestID string, targets []uint) (string, map[uint]model.ReleaseManifestItem, error) {
	if !s.hasTable(&model.ReleaseManifest{}) {
		return "", nil, nil
	}
	id, err := strconv.ParseUint(strings.TrimSpace(manifestID), 10, 64)
	if err != nil || id == 0 {
		return "", nil, ErrDeliveryManifestNotFound
	}
	var manifest model.ReleaseManifest
	if err := s.db.First(&manifest, uint(id)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil, ErrDeliveryManifestNotFound
		}
		return "", nil, err
	}
	if manifest.State != "verified" {
		return "", nil, fmt.Errorf("%w：清单状态为 %s", ErrDeliveryManifestChanged, manifest.State)
	}
	var rows []model.ReleaseManifestItem
	if err := s.db.Where("manifest_id = ? AND target_id IN ? AND kind IN ?", manifest.ID, targets, []string{"config", "effective_config"}).Order("id asc").Find(&rows).Error; err != nil {
		return "", nil, err
	}
	items := make(map[uint]model.ReleaseManifestItem, len(targets))
	for _, row := range rows {
		if _, ok := items[row.TargetID]; !ok && row.Path != "" {
			items[row.TargetID] = row
		}
	}
	for _, target := range targets {
		if _, ok := items[target]; !ok {
			return "", nil, fmt.Errorf("%w：目标 %d 缺少清单条目", ErrDeliveryManifestChanged, target)
		}
	}
	if s.hasTable(&model.ReleaseManifestTargetSnapshot{}) {
		var snapshots []model.ReleaseManifestTargetSnapshot
		if err := s.db.Where("manifest_id = ? AND target_id IN ?", manifest.ID, targets).Find(&snapshots).Error; err != nil {
			return "", nil, err
		}
		if len(snapshots) != len(targets) {
			return "", nil, fmt.Errorf("%w：目标快照不完整", ErrDeliveryManifestChanged)
		}
	}
	return manifest.Digest, items, nil
}

func (s *DeliveryService) Create(in DeliveryInput, userID uint) (*model.DeliveryBatch, bool, error) {
	in.ManifestID = strings.TrimSpace(in.ManifestID)
	in.Mode = strings.TrimSpace(in.Mode)
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	if in.Mode != "auto" && in.Mode != "approval" {
		return nil, false, ErrDeliveryBatchInvalid
	}
	if in.ManifestID == "" || in.IdempotencyKey == "" {
		return nil, false, ErrDeliveryBatchInvalid
	}
	targets, err := normalizeTargetIDs(in.TargetIDs)
	if err != nil {
		return nil, false, err
	}
	var existing model.DeliveryBatch
	if err := s.db.Where("idempotency_key = ?", in.IdempotencyKey).First(&existing).Error; err == nil {
		return &existing, true, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	manifestDigest, items, err := s.validateManifest(in.ManifestID, targets)
	if err != nil {
		return nil, false, err
	}
	policyDigest := deliveryPolicyDigest(in.ManifestID, targets, in.Mode)
	state := model.DeliveryBatchPending
	// 仅在已装配审批中心或清单模型时启用生产门禁；保留旧的纯登记测试/剪裁部署兼容性。
	requiresApproval := in.Mode == "approval" || (!s.devMode && (s.approvals != nil || s.hasTable(&model.ReleaseManifest{})))
	if requiresApproval {
		state = model.DeliveryBatchAwaitingApproval
	}
	batch := &model.DeliveryBatch{UUID: uuid.New().String(), ManifestID: in.ManifestID, ManifestDigest: manifestDigest, PolicyDigest: policyDigest, Mode: in.Mode, State: state, IdempotencyKey: in.IdempotencyKey, CreatedBy: userID}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(batch).Error; err != nil {
			return err
		}
		for _, targetID := range targets {
			target := &model.DeliveryTarget{BatchID: batch.ID, TargetID: targetID, State: model.DeliveryTargetStatePending}
			if item, ok := items[targetID]; ok {
				target.ExpectedDigest = item.Digest
			}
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
		if isUniqueViolation(err) && s.db.Where("idempotency_key = ?", in.IdempotencyKey).First(&existing).Error == nil {
			return &existing, true, nil
		}
		return nil, false, fmt.Errorf("创建交付批次失败: %w", err)
	}
	if state == model.DeliveryBatchAwaitingApproval && s.approvals != nil {
		ticket, _, approvalErr := s.approvals.SubmitApproval(SubmitApprovalParams{ApplicantUserID: userID, ApplicantKind: model.ApprovalApplicantHuman, Action: "gitops.delivery.apply", TargetType: "delivery_batch", TargetID: fmt.Sprint(batch.ID), Payload: map[string]any{"manifestId": in.ManifestID, "manifestDigest": manifestDigest, "policyDigest": policyDigest, "targetIds": targets, "mode": in.Mode}, Evidence: map[string]any{"batchId": batch.ID}, Reason: "GitOps 交付审批"})
		if approvalErr != nil {
			return nil, false, approvalErr
		}
		batch.ApprovalID = &ticket.ID
		if err := s.db.Model(batch).Update("approval_id", ticket.ID).Error; err != nil {
			return nil, false, err
		}
	}
	if s.tasks != nil {
		if task, taskErr := s.tasks.CreateTask(uuid.New().String(), 0, TaskKindGitOpsDelivery, "GitOps 交付", in.ManifestID, userID); taskErr == nil {
			batch.TaskID = task.TaskID
			_ = s.db.Model(batch).Update("task_id", task.TaskID).Error
		}
	}
	s.event(batch.ID, nil, "delivery.created", map[string]any{"state": batch.State, "manifestId": in.ManifestID}, userID)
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
	s.event(id, nil, "delivery.paused", map[string]any{"reason": batch.PauseReason}, batch.CreatedBy)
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
	if mode == "skip_failed" {
		if err := s.db.Model(&model.DeliveryTarget{}).Where("batch_id = ? AND state = ?", id, model.DeliveryTargetStateFailed).Update("state", model.DeliveryTargetStateSkipped).Error; err != nil {
			return nil, err
		}
	} else if err := s.db.Model(&model.DeliveryTarget{}).Where("batch_id = ? AND state = ?", id, model.DeliveryTargetStateFailed).Updates(map[string]any{"state": model.DeliveryTargetStatePending, "last_error": "", "current_step": "", "retry_count": gorm.Expr("retry_count + 1")}).Error; err != nil {
		return nil, err
	}
	batch.State = model.DeliveryBatchApplying
	batch.ResumeMode = mode
	if err := s.db.Save(batch).Error; err != nil {
		return nil, err
	}
	s.event(id, nil, "delivery.resumed", map[string]any{"mode": mode}, batch.CreatedBy)
	return batch, nil
}

// Approve 校验审批票据冻结内容后推进到 approved。
func (s *DeliveryService) Approve(id uint, revision uint64, comment string, actor uint) (*model.DeliveryBatch, error) {
	batch, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if batch.State != model.DeliveryBatchAwaitingApproval {
		return nil, ErrDeliveryBatchState
	}
	if s.hasTable(&model.ReleaseManifest{}) {
		var manifest model.ReleaseManifest
		mid, parseErr := strconv.ParseUint(batch.ManifestID, 10, 64)
		if parseErr != nil || s.db.First(&manifest, uint(mid)).Error != nil || manifest.Digest != batch.ManifestDigest {
			return nil, ErrDeliveryApprovalStale
		}
	}
	if s.approvals != nil && batch.ApprovalID != nil {
		ticket, decideErr := s.approvals.Decide(context.Background(), DecideApprovalParams{TicketID: *batch.ApprovalID, ActorUserID: actor, Approve: true, Note: comment})
		if decideErr != nil {
			return nil, decideErr
		}
		if ticket.Status != model.ApprovalStatusExecuting {
			return nil, ErrDeliveryApprovalStale
		}
	}
	batch.State = model.DeliveryBatchApproved
	if err := s.db.Save(batch).Error; err != nil {
		return nil, err
	}
	s.event(id, nil, "delivery.approved", map[string]any{"revision": revision, "comment": comment}, actor)
	return batch, nil
}

func (s *DeliveryService) markStep(targetID uint, name string, state model.DeliveryStepState, code, message, receipt string) {
	now := s.now()
	updates := map[string]any{"state": state, "error_code": code, "error": message, "receipt": receipt}
	if state == model.DeliveryStepRunning {
		updates["started_at"] = &now
		updates["finished_at"] = nil
		updates["attempt"] = gorm.Expr("attempt + 1")
	} else {
		updates["finished_at"] = &now
	}
	_ = s.db.Model(&model.DeliveryStep{}).Where("target_id = ? AND name = ?", targetID, name).Updates(updates).Error
}

func (s *DeliveryService) failTarget(batchID, targetID uint, step, errText string) {
	_ = s.db.Model(&model.DeliveryTarget{}).Where("id = ?", targetID).Updates(map[string]any{"state": model.DeliveryTargetStateFailed, "current_step": step, "last_error": errText}).Error
	s.event(batchID, &targetID, "delivery.target_failed", map[string]any{"step": step, "error": errText}, 0)
}

func (s *DeliveryService) itemForTarget(batchID, targetID uint) (model.ReleaseManifestItem, error) {
	var batch model.DeliveryBatch
	if err := s.db.First(&batch, batchID).Error; err != nil {
		return model.ReleaseManifestItem{}, err
	}
	if !s.hasTable(&model.ReleaseManifestItem{}) {
		return model.ReleaseManifestItem{}, ErrDeliveryExecutionMissing
	}
	mid, err := strconv.ParseUint(batch.ManifestID, 10, 64)
	if err != nil {
		return model.ReleaseManifestItem{}, ErrDeliveryManifestNotFound
	}
	var item model.ReleaseManifestItem
	if err := s.db.Where("manifest_id = ? AND target_id = ? AND kind IN ?", uint(mid), targetID, []string{"config", "effective_config"}).Order("id asc").First(&item).Error; err != nil {
		return item, ErrDeliveryManifestChanged
	}
	return item, nil
}

// Execute 执行未成功目标，已成功目标不会重复写入。
func (s *DeliveryService) Execute(id uint) error {
	batch, err := s.Get(id)
	if err != nil {
		return err
	}
	if batch.State != model.DeliveryBatchPending && batch.State != model.DeliveryBatchApproved && batch.State != model.DeliveryBatchApplying {
		return ErrDeliveryBatchState
	}
	if batch.State == model.DeliveryBatchPending && !s.devMode {
		return ErrDeliveryApprovalRequired
	}
	if batch.State == model.DeliveryBatchPending || batch.State == model.DeliveryBatchApproved || batch.State == model.DeliveryBatchApplying {
		batch.State = model.DeliveryBatchPreparing
		if err := s.db.Save(batch).Error; err != nil {
			return err
		}
	}
	var targets []model.DeliveryTarget
	if err := s.db.Where("batch_id = ?", id).Order("id asc").Find(&targets).Error; err != nil {
		return err
	}
	for _, target := range targets {
		if target.State == model.DeliveryTargetStateActivated || target.State == model.DeliveryTargetStateSkipped {
			continue
		}
		item, itemErr := s.itemForTarget(id, target.TargetID)
		if itemErr != nil && s.files != nil {
			s.failTarget(id, target.ID, "prepare", itemErr.Error())
			continue
		}
		path := item.Path
		if path == "" {
			path = "manifest/" + batch.ManifestID
		}
		if s.files == nil || s.resolve == nil {
			s.failTarget(id, target.ID, "prepare", ErrDeliveryExecutionMissing.Error())
			continue
		}
		s.markStep(target.ID, "prepare", model.DeliveryStepRunning, "", "", "")
		access, stepErr := s.files.CheckPath(context.Background(), target.TargetID, path)
		if stepErr != nil || (access.Exists && !access.Writable) {
			if stepErr == nil {
				stepErr = errors.New("目标文件不可写")
			}
			s.markStep(target.ID, "prepare", model.DeliveryStepFailed, "PREPARE_FAILED", stepErr.Error(), "")
			s.failTarget(id, target.ID, "prepare", stepErr.Error())
			continue
		}
		s.markStep(target.ID, "prepare", model.DeliveryStepSucceeded, "", "", "path_checked")
		_ = s.db.Model(&model.DeliveryTarget{}).Where("id = ?", target.ID).Updates(map[string]any{"state": model.DeliveryTargetStatePrepared, "current_step": "apply"}).Error
		content, resolveErr := s.resolve(context.Background(), batch.ManifestID, target.TargetID, path)
		if resolveErr != nil {
			s.markStep(target.ID, "apply", model.DeliveryStepFailed, "CONTENT_UNAVAILABLE", resolveErr.Error(), "")
			s.failTarget(id, target.ID, "apply", resolveErr.Error())
			continue
		}
		batch.State = model.DeliveryBatchApplying
		_ = s.db.Model(&model.DeliveryBatch{}).Where("id = ?", id).Update("state", batch.State).Error
		s.markStep(target.ID, "apply", model.DeliveryStepRunning, "", "", "")
		if stepErr = s.files.WriteFile(context.Background(), target.TargetID, path, content); stepErr != nil {
			s.markStep(target.ID, "apply", model.DeliveryStepFailed, "APPLY_FAILED", stepErr.Error(), "")
			s.failTarget(id, target.ID, "apply", stepErr.Error())
			continue
		}
		s.markStep(target.ID, "apply", model.DeliveryStepSucceeded, "", "", "written")
		_ = s.db.Model(&model.DeliveryTarget{}).Where("id = ?", target.ID).Updates(map[string]any{"state": model.DeliveryTargetStateApplied, "current_step": "readback"}).Error
		s.markStep(target.ID, "readback", model.DeliveryStepRunning, "", "", "")
		actual, hashErr := s.files.HashFile(context.Background(), target.TargetID, path)
		if hashErr != nil || (target.ExpectedDigest != "" && !strings.EqualFold(actual, target.ExpectedDigest)) {
			if hashErr == nil {
				hashErr = fmt.Errorf("读回摘要不匹配：期望 %s，实际 %s", target.ExpectedDigest, actual)
			}
			s.markStep(target.ID, "readback", model.DeliveryStepFailed, "READBACK_FAILED", hashErr.Error(), actual)
			s.failTarget(id, target.ID, "readback", hashErr.Error())
			continue
		}
		s.markStep(target.ID, "readback", model.DeliveryStepSucceeded, "", "", actual)
		_ = s.db.Model(&model.DeliveryTarget{}).Where("id = ?", target.ID).Updates(map[string]any{"state": model.DeliveryTargetStateReadbackOK, "current_step": "activate", "applied_digest": actual}).Error
		s.markStep(target.ID, "activate", model.DeliveryStepRunning, "", "", "")
		if stepErr = s.files.Activate(context.Background(), target.TargetID, path); stepErr != nil {
			s.markStep(target.ID, "activate", model.DeliveryStepFailed, "ACTIVATE_FAILED", stepErr.Error(), "")
			s.failTarget(id, target.ID, "activate", stepErr.Error())
			continue
		}
		s.markStep(target.ID, "activate", model.DeliveryStepSucceeded, "", "", "activated")
		_ = s.db.Model(&model.DeliveryTarget{}).Where("id = ?", target.ID).Updates(map[string]any{"state": model.DeliveryTargetStateActivated, "current_step": ""}).Error
		s.event(id, &target.ID, "delivery.target_activated", map[string]any{"path": path, "digest": actual}, batch.CreatedBy)
	}
	var failed, pending, skipped int64
	s.db.Model(&model.DeliveryTarget{}).Where("batch_id = ? AND state = ?", id, model.DeliveryTargetStateFailed).Count(&failed)
	s.db.Model(&model.DeliveryTarget{}).Where("batch_id = ? AND state IN ?", id, []model.DeliveryTargetState{model.DeliveryTargetStatePending, model.DeliveryTargetStatePrepared, model.DeliveryTargetStateApplied, model.DeliveryTargetStateReadbackOK}).Count(&pending)
	s.db.Model(&model.DeliveryTarget{}).Where("batch_id = ? AND state = ?", id, model.DeliveryTargetStateSkipped).Count(&skipped)
	final := model.DeliveryBatchSucceeded
	if failed > 0 || skipped > 0 {
		final = model.DeliveryBatchFailed
	}
	if pending > 0 {
		final = model.DeliveryBatchPaused
	}
	if err := s.db.Model(&model.DeliveryBatch{}).Where("id = ?", id).Update("state", final).Error; err != nil {
		return err
	}
	s.event(id, nil, "delivery.finished", map[string]any{"state": final, "failed": failed, "pending": pending, "skipped": skipped}, batch.CreatedBy)
	if final == model.DeliveryBatchFailed {
		return fmt.Errorf("交付存在失败或跳过目标")
	}
	return nil
}

type ReclaimPreview struct {
	PreviewID  string `json:"previewId"`
	ManifestID string `json:"manifestId"`
	TargetID   uint   `json:"targetId"`
	Path       string `json:"path,omitempty"`
	Digest     string `json:"digest,omitempty"`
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
	preview := &ReclaimPreview{PreviewID: uuid.New().String(), ManifestID: manifestID, TargetID: targetID, Eligible: target.State == model.DeliveryTargetStateActivated, Digest: target.AppliedDigest}
	if preview.Eligible {
		if item, itemErr := s.itemForTarget(target.BatchID, targetID); itemErr == nil {
			preview.Path = item.Path
			if preview.Digest == "" {
				preview.Digest = item.Digest
			}
		}
		if s.files != nil && preview.Path != "" {
			actual, hashErr := s.files.HashFile(context.Background(), targetID, preview.Path)
			if hashErr != nil || (preview.Digest != "" && !strings.EqualFold(actual, preview.Digest)) {
				preview.Eligible = false
				preview.Reason = "目标文件已漂移"
			}
		}
	}
	if !preview.Eligible && preview.Reason == "" {
		preview.Reason = ErrDeliveryReclaimNotEligible.Error()
	}
	if preview.Eligible && s.hasTable(&model.DeliveryReclaimPreview{}) {
		batchID := target.BatchID
		s.db.Create(&model.DeliveryReclaimPreview{PreviewID: preview.PreviewID, BatchID: batchID, ManifestID: manifestID, TargetID: targetID, Path: preview.Path, ExpectedDigest: preview.Digest, State: "pending", ExpiresAt: s.now().Add(10 * time.Minute), CreatedBy: target.TargetID})
	}
	return preview, nil
}

func (s *DeliveryService) ConfirmReclaim(previewID, confirm, idempotencyKey string, userID uint) (map[string]any, error) {
	if strings.TrimSpace(previewID) == "" || strings.TrimSpace(confirm) != "confirm" || strings.TrimSpace(idempotencyKey) == "" {
		return nil, ErrDeliveryReclaimNotEligible
	}
	if s.hasTable(&model.DeliveryReclaimPreview{}) {
		var preview model.DeliveryReclaimPreview
		if err := s.db.Where("preview_id = ?", previewID).First(&preview).Error; err != nil || preview.State != "pending" || s.now().After(preview.ExpiresAt) {
			return nil, ErrDeliveryReclaimNotEligible
		}
		if s.files == nil || preview.Path == "" {
			return nil, ErrDeliveryExecutionMissing
		}
		actual, err := s.files.HashFile(context.Background(), preview.TargetID, preview.Path)
		if err != nil || (preview.ExpectedDigest != "" && !strings.EqualFold(actual, preview.ExpectedDigest)) {
			return nil, ErrDeliveryReclaimNotEligible
		}
		reclaimer, ok := s.files.(interface {
			ReclaimFile(context.Context, uint, string) (string, error)
		})
		if !ok {
			return nil, ErrDeliveryExecutionMissing
		}
		var existing model.DeliveryReclaimRun
		if err := s.db.Where("idempotency_key = ?", idempotencyKey).First(&existing).Error; err == nil {
			return map[string]any{"id": existing.ID, "previewId": existing.PreviewID, "status": existing.State, "idempotencyKey": existing.IdempotencyKey, "createdBy": existing.CreatedBy, "acceptedAt": existing.CreatedAt}, nil
		}
		backupRef, err := reclaimer.ReclaimFile(context.Background(), preview.TargetID, preview.Path)
		if err != nil {
			return nil, err
		}
		run := &model.DeliveryReclaimRun{UUID: uuid.New().String(), PreviewID: previewID, IdempotencyKey: idempotencyKey, State: "succeeded", Error: backupRef, CreatedBy: userID}
		if err := s.db.Create(run).Error; err != nil {
			if isUniqueViolation(err) && s.db.Where("idempotency_key = ?", idempotencyKey).First(&existing).Error == nil {
				return map[string]any{"id": existing.ID, "previewId": existing.PreviewID, "status": existing.State, "idempotencyKey": existing.IdempotencyKey, "createdBy": existing.CreatedBy, "acceptedAt": existing.CreatedAt}, nil
			}
			return nil, err
		}
		_ = s.db.Model(&preview).Update("state", "consumed").Error
		return map[string]any{"id": run.ID, "previewId": previewID, "status": run.State, "idempotencyKey": idempotencyKey, "createdBy": userID, "acceptedAt": s.now()}, nil
	}
	return map[string]any{"previewId": previewID, "confirmed": true, "idempotencyKey": idempotencyKey, "createdBy": userID, "status": "accepted", "acceptedAt": s.now()}, nil
}

func (s *DeliveryService) Events(id uint, cursor string, limit int) ([]model.DeliveryEvent, string, error) {
	if _, err := s.Get(id); err != nil {
		return nil, "", err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := s.db.Where("batch_id = ?", id)
	if cursor != "" {
		n, err := strconv.ParseUint(cursor, 10, 64)
		if err != nil {
			return nil, "", ErrDeliveryBatchInvalid
		}
		q = q.Where("id > ?", n)
	}
	var rows []model.DeliveryEvent
	if err := q.Order("id asc").Limit(limit).Find(&rows).Error; err != nil {
		return nil, "", err
	}
	next := ""
	if len(rows) == limit {
		next = strconv.FormatUint(uint64(rows[len(rows)-1].ID), 10)
	}
	return rows, next, nil
}

func (s *DeliveryService) Reclaim(id uint) (*model.DeliveryReclaimRun, error) {
	var run model.DeliveryReclaimRun
	if err := s.db.First(&run, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDeliveryBatchNotFound
		}
		return nil, err
	}
	return &run, nil
}

func (s *DeliveryService) event(batchID uint, targetID *uint, kind string, payload any, userID uint) {
	if !s.hasTable(&model.DeliveryEvent{}) {
		return
	}
	b, _ := json.Marshal(payload)
	_ = s.db.Create(&model.DeliveryEvent{BatchID: batchID, TargetID: targetID, Kind: kind, Payload: string(b), CreatedBy: userID}).Error
	if s.audit != nil {
		s.audit.RecordSafe(userID, kind, "delivery_batch", strconv.FormatUint(uint64(batchID), 10), string(b), "")
	}
}
