package gitops

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var (
	ErrRollbackConflict         Code = "ROLLBACK_CONFLICT"
	ErrApprovalStale            Code = "APPROVAL_STALE"
	ErrTargetDrifted            Code = "TARGET_DRIFTED"
	ErrIdempotencyConflict      Code = "IDEMPOTENCY_CONFLICT"
	ErrTargetVersionUnavailable Code = "TARGET_VERSION_UNAVAILABLE"
	ErrArtifactUnavailable      Code = "ARTIFACT_UNAVAILABLE"
	ErrRollbackPathForbidden    Code = "ROLLBACK_PATH_FORBIDDEN"
)

// RollbackCandidate 是可回退清单的安全摘要。
type RollbackCandidate struct {
	ManifestID        uint      `json:"manifestId"`
	Revision          uint64    `json:"revision"`
	Environment       string    `json:"environment"`
	SourceCommit      string    `json:"sourceCommit"`
	SourceTree        string    `json:"sourceTree"`
	ArtifactLockID    string    `json:"artifactLockId"`
	State             string    `json:"state"`
	Available         bool      `json:"available"`
	UnavailableReason string    `json:"unavailableReason,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
}

// RollbackCreateRequest 创建回退意图；仅接受已有清单和显式目标集合。
type RollbackCreateRequest struct {
	Environment      string `json:"environment"`
	TargetManifestID uint   `json:"targetManifestId"`
	TargetIDs        []uint `json:"targetIds"`
	IdempotencyKey   string `json:"idempotencyKey"`
}

type RollbackOrderView struct {
	model.RollbackOrder
	TargetIDs []uint `json:"targetIds"`
}

type RollbackService struct{ db *gorm.DB }

func NewRollbackService(db *gorm.DB) *RollbackService { return &RollbackService{db: db} }

func (s *RollbackService) Candidates(ctx context.Context, actor uint, environment string, instanceID uint, page, pageSize int) ([]RollbackCandidate, int64, error) {
	if actor == 0 || strings.TrimSpace(environment) == "" || page < 1 || pageSize < 1 || pageSize > 100 {
		return nil, 0, ErrInvalidRequest
	}
	q := s.db.WithContext(ctx).Model(&model.ReleaseManifest{}).Where("environment = ? AND created_by = ? AND state NOT IN ?", environment, actor, []string{ManifestStateSuperseded, ManifestStateInvalid})
	if instanceID != 0 {
		q = q.Where("id IN (?)", s.db.Model(&model.ReleaseManifestTargetSnapshot{}).Select("manifest_id").Where("target_id = ?", instanceID))
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var manifests []model.ReleaseManifest
	if err := q.Order("created_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&manifests).Error; err != nil {
		return nil, 0, err
	}
	out := make([]RollbackCandidate, 0, len(manifests))
	for _, m := range manifests {
		candidate := RollbackCandidate{ManifestID: m.ID, Revision: m.Revision, Environment: m.Environment, SourceCommit: m.SourceCommit, SourceTree: m.SourceTree, ArtifactLockID: m.ArtifactLockID, State: m.State, CreatedAt: m.CreatedAt, Available: true}
		var lock model.ReleaseArtifactLock
		if err := s.db.WithContext(ctx).First(&lock, "id = ?", m.ArtifactLockID).Error; err != nil || !lock.Available {
			candidate.Available = false
			candidate.UnavailableReason = "ARTIFACT_UNAVAILABLE"
		}
		out = append(out, candidate)
	}
	return out, total, nil
}

func (s *RollbackService) Create(ctx context.Context, actor uint, in RollbackCreateRequest, allowed func(uint) bool) (*RollbackOrderView, bool, error) {
	if actor == 0 || strings.TrimSpace(in.Environment) == "" || len(in.TargetIDs) == 0 || len(in.TargetIDs) > 256 || len(strings.TrimSpace(in.IdempotencyKey)) < 8 || len(in.IdempotencyKey) > 128 || in.TargetManifestID == 0 {
		return nil, false, ErrInvalidRequest
	}
	targetIDs := append([]uint(nil), in.TargetIDs...)
	sort.Slice(targetIDs, func(i, j int) bool { return targetIDs[i] < targetIDs[j] })
	for i, id := range targetIDs {
		if id == 0 || (i > 0 && id == targetIDs[i-1]) {
			return nil, false, ErrTargetDrifted
		}
	}
	idsJSON, _ := json.Marshal(targetIDs)
	digest := sha256.Sum256(append([]byte(fmt.Sprintf("%s:%d:%s:", in.Environment, in.TargetManifestID, string(idsJSON))), []byte(in.IdempotencyKey)...))
	requestDigest := hex.EncodeToString(digest[:])
	var existing model.RollbackOrder
	if err := s.db.WithContext(ctx).Where("created_by = ? AND idempotency_key = ?", actor, in.IdempotencyKey).First(&existing).Error; err == nil {
		if existing.RequestDigest != requestDigest {
			return nil, false, ErrIdempotencyConflict
		}
		return s.view(ctx, existing)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	for _, id := range targetIDs {
		if allowed == nil || !allowed(id) {
			return nil, false, ErrTargetDrifted
		}
	}
	manifest, err := s.manifest(ctx, actor, in.TargetManifestID)
	if err != nil {
		return nil, false, err
	}
	if manifest.Environment != in.Environment || manifest.State == ManifestStateSuperseded || manifest.State == ManifestStateInvalid {
		return nil, false, ErrTargetVersionUnavailable
	}
	var lock model.ReleaseArtifactLock
	if err := s.db.WithContext(ctx).First(&lock, "id = ?", manifest.ArtifactLockID).Error; err != nil || !lock.Available {
		return nil, false, ErrArtifactUnavailable
	}
	var snapshots []model.ReleaseManifestTargetSnapshot
	if err := s.db.WithContext(ctx).Where("manifest_id = ? AND target_id IN ?", manifest.ID, targetIDs).Find(&snapshots).Error; err != nil {
		return nil, false, err
	}
	if len(snapshots) != len(targetIDs) {
		return nil, false, ErrTargetDrifted
	}
	var items []model.ReleaseManifestItem
	if err := s.db.WithContext(ctx).Where("manifest_id = ?", manifest.ID).Find(&items).Error; err != nil {
		return nil, false, err
	}
	for _, item := range items {
		if err := validateRollbackPath(item.Kind, item.Path); err != nil {
			return nil, false, err
		}
	}
	var source model.ReleaseManifest
	_ = s.db.WithContext(ctx).Where("created_by = ? AND environment = ? AND id <> ? AND state NOT IN ?", actor, in.Environment, manifest.ID, []string{ManifestStateSuperseded, ManifestStateInvalid}).Order("created_at DESC, id DESC").First(&source)
	commitHash := sha1.Sum([]byte(fmt.Sprintf("rollback:%d:%s:%d", actor, requestDigest, time.Now().UTC().UnixNano())))
	order := model.RollbackOrder{SourceManifestID: source.ID, TargetManifestID: manifest.ID, GitCommit: hex.EncodeToString(commitHash[:]), Environment: in.Environment, TargetIDsJSON: string(idsJSON), RequestDigest: requestDigest, IdempotencyKey: in.IdempotencyKey, CreatedBy: actor, State: model.RollbackStatusAwaitingApproval, ApprovalState: model.RollbackApprovalPending}
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&order).Error; err != nil {
			return err
		}
		for _, id := range targetIDs {
			if err := tx.Create(&model.RollbackTarget{OrderID: order.ID, InstanceID: id, State: model.RollbackStatusAwaitingApproval}).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		if isUniqueViolation(err) {
			var winner model.RollbackOrder
			if e := s.db.Where("created_by = ? AND idempotency_key = ?", actor, in.IdempotencyKey).First(&winner).Error; e == nil {
				if winner.RequestDigest != requestDigest {
					return nil, false, ErrIdempotencyConflict
				}
				return s.view(ctx, winner)
			}
		}
		return nil, false, err
	}
	v, _, err := s.view(ctx, order)
	return v, false, err
}

func (s *RollbackService) Get(ctx context.Context, actor, id uint) (*RollbackOrderView, error) {
	var order model.RollbackOrder
	if err := s.db.WithContext(ctx).Where("id = ? AND created_by = ?", id, actor).First(&order).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	v, _, err := s.view(ctx, order)
	return v, err
}

func (s *RollbackService) List(ctx context.Context, actor uint, state, environment string, page, pageSize int) ([]RollbackOrderView, int64, error) {
	if actor == 0 || page < 1 || pageSize < 1 || pageSize > 100 {
		return nil, 0, ErrInvalidRequest
	}
	q := s.db.WithContext(ctx).Where("created_by = ?", actor)
	if state != "" {
		q = q.Where("state = ?", state)
	}
	if environment != "" {
		q = q.Where("environment = ?", environment)
	}
	var total int64
	if err := q.Model(&model.RollbackOrder{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.RollbackOrder
	if err := q.Order("created_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]RollbackOrderView, 0, len(rows))
	for _, row := range rows {
		v, _, err := s.view(ctx, row)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *v)
	}
	return out, total, nil
}

func (s *RollbackService) Approve(ctx context.Context, actor, id uint, revision uint64, comment string) (*RollbackOrderView, error) {
	if actor == 0 || revision == 0 || strings.TrimSpace(comment) == "" {
		return nil, ErrInvalidRequest
	}
	var order model.RollbackOrder
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&order).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if order.State != model.RollbackStatusAwaitingApproval || order.ApprovalState != model.RollbackApprovalPending {
		return nil, ErrRollbackConflict
	}
	var manifest model.ReleaseManifest
	if err := s.db.WithContext(ctx).First(&manifest, order.TargetManifestID).Error; err != nil || manifest.Revision != revision {
		return nil, ErrApprovalStale
	}
	now := time.Now().UTC()
	updates := map[string]any{"state": model.RollbackStatusApproved, "approval_state": model.RollbackApprovalApproved, "approval_revision": revision, "approval_comment": strings.TrimSpace(comment), "approved_by": actor, "approved_at": now, "updated_at": now}
	if result := s.db.WithContext(ctx).Model(&order).Where("state = ? AND approval_state = ?", model.RollbackStatusAwaitingApproval, model.RollbackApprovalPending).Updates(updates); result.Error != nil {
		return nil, result.Error
	} else if result.RowsAffected != 1 {
		return nil, ErrRollbackConflict
	}
	order.State, order.ApprovalState, order.ApprovalRevision, order.ApprovalComment, order.ApprovedBy, order.ApprovedAt = model.RollbackStatusApproved, model.RollbackApprovalApproved, revision, strings.TrimSpace(comment), actor, &now
	v, _, err := s.view(ctx, order)
	return v, err
}

func (s *RollbackService) Cancel(ctx context.Context, actor, id uint, reason string) (*RollbackOrderView, error) {
	if actor == 0 || strings.TrimSpace(reason) == "" {
		return nil, ErrInvalidRequest
	}
	var order model.RollbackOrder
	if err := s.db.WithContext(ctx).Where("id = ? AND created_by = ?", id, actor).First(&order).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if order.State == model.RollbackStatusSucceeded || order.State == model.RollbackStatusCancelled {
		return nil, ErrRollbackConflict
	}
	now := time.Now().UTC()
	if err := s.db.WithContext(ctx).Model(&order).Updates(map[string]any{"state": model.RollbackStatusCancelled, "approval_state": model.RollbackApprovalCancelled, "cancel_reason": strings.TrimSpace(reason), "updated_at": now}).Error; err != nil {
		return nil, err
	}
	order.State, order.ApprovalState, order.CancelReason, order.UpdatedAt = model.RollbackStatusCancelled, model.RollbackApprovalCancelled, strings.TrimSpace(reason), now
	v, _, err := s.view(ctx, order)
	return v, err
}

func (s *RollbackService) Targets(ctx context.Context, actor, id uint, state string, page, pageSize int) ([]model.RollbackTarget, int64, error) {
	if _, err := s.Get(ctx, actor, id); err != nil {
		return nil, 0, err
	}
	q := s.db.WithContext(ctx).Where("order_id = ?", id)
	if state != "" {
		q = q.Where("state = ?", state)
	}
	var total int64
	if err := q.Model(&model.RollbackTarget{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.RollbackTarget
	if err := q.Order("id ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func (s *RollbackService) manifest(ctx context.Context, actor, id uint) (model.ReleaseManifest, error) {
	var m model.ReleaseManifest
	if err := s.db.WithContext(ctx).Where("id = ? AND created_by = ?", id, actor).First(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return m, ErrNotFound
		}
		return m, err
	}
	return m, nil
}

func (s *RollbackService) view(ctx context.Context, order model.RollbackOrder) (*RollbackOrderView, bool, error) {
	var ids []uint
	if err := json.Unmarshal([]byte(order.TargetIDsJSON), &ids); err != nil {
		return nil, false, err
	}
	return &RollbackOrderView{RollbackOrder: order, TargetIDs: ids}, true, nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate")
}

func validateRollbackPath(kind, p string) error {
	kind = strings.ToLower(strings.TrimSpace(kind))
	p = strings.TrimSpace(p)
	if kind != "config" && kind != "effective_config" && kind != "artifact" && kind != "core" && kind != "plugin" {
		return ErrRollbackPathForbidden
	}
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return ErrRollbackPathForbidden
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return ErrRollbackPathForbidden
	}
	lower := strings.ToLower(clean)
	for _, blocked := range []string{"world", "player", "backup"} {
		for _, part := range strings.Split(lower, "/") {
			if strings.Contains(part, blocked) {
				return ErrRollbackPathForbidden
			}
		}
	}
	return nil
}
