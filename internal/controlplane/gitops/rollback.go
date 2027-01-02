package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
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
	HistoryDeliveryID uint      `json:"historyDeliveryId,omitempty"`
	JarLockID         string    `json:"jarLockId,omitempty"`
	JarLockDigest     string    `json:"jarLockDigest,omitempty"`
	TargetIDs         []uint    `json:"targetIds"`
	Digest            string    `json:"digest"`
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
	HistoryDeliveryID uint   `json:"historyDeliveryId,omitempty"`
	Environment       string `json:"environment"`
	TargetManifestID  uint   `json:"targetManifestId"`
	TargetIDs         []uint `json:"targetIds"`
	IdempotencyKey    string `json:"idempotencyKey"`
}

type RollbackOrderView struct {
	CanSelfReview  bool   `json:"canSelfReview,omitempty"`
	TargetRevision uint64 `json:"targetRevision"`
	model.RollbackOrder
	TargetIDs []uint `json:"targetIds"`
}

type RollbackService struct {
	db        *gorm.DB
	manifests *ManifestService
	delivery  RollbackDelivery
}

func NewRollbackService(db *gorm.DB) *RollbackService { return &RollbackService{db: db} }

func (s *RollbackService) Candidates(ctx context.Context, actor uint, environment string, instanceID uint, page, pageSize int) ([]RollbackCandidate, int64, error) {
	if actor == 0 || strings.TrimSpace(environment) == "" || page < 1 || pageSize < 1 || pageSize > 100 {
		return nil, 0, ErrInvalidRequest
	}
	q := s.db.WithContext(ctx).Model(&model.ReleaseManifest{}).Where("environment = ? AND created_by = ? AND state NOT IN ?", environment, actor, []string{ManifestStateSuperseded, ManifestStateInvalid})
	if instanceID != 0 {
		q = q.Where("id IN (?)", s.db.Model(&model.ReleaseManifestTargetSnapshot{}).Select("manifest_id").Where("target_id = ?", instanceID))
	}
	// Filter the entire frozen target set before counting and paginating.
	var snaps []model.ReleaseManifestTargetSnapshot
	if err := s.db.WithContext(ctx).Select("manifest_id,target_id").Where("manifest_id IN (?)", q.Session(&gorm.Session{}).Select("id")).Order("target_id").Find(&snaps).Error; err != nil {
		return nil, 0, err
	}
	sets := make(map[uint][]uint)
	for _, snap := range snaps {
		sets[snap.ManifestID] = append(sets[snap.ManifestID], snap.TargetID)
	}
	var visible []uint
	denied := map[uint]bool{}
	for mid, ids := range sets {
		if s.manifests != nil && slices.ContainsFunc(ids, func(id uint) bool {
			flag, found := denied[id]
			if !found {
				flag = !manifestTargetAllowed(ctx, id)
				denied[id] = flag
			}
			return flag
		}) {
			continue
		}
		visible = append(visible, mid)
	}
	total := int64(len(visible))
	if page-1 > len(visible)/pageSize || len(visible) == 0 {
		return []RollbackCandidate{}, total, nil
	}
	var manifests []model.ReleaseManifest
	if err := q.Where("id IN ?", visible).Order("created_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&manifests).Error; err != nil {
		return nil, 0, err
	}
	out := make([]RollbackCandidate, 0, len(manifests))
	for _, m := range manifests {
		candidate := RollbackCandidate{ManifestID: m.ID, Revision: m.Revision, Environment: m.Environment, SourceCommit: m.SourceCommit, SourceTree: m.SourceTree, ArtifactLockID: m.ArtifactLockID, State: m.State, CreatedAt: m.CreatedAt, Available: true, Digest: m.Digest}
		var lock model.ReleaseArtifactLock
		if err := s.db.WithContext(ctx).First(&lock, "id = ?", m.ArtifactLockID).Error; err != nil || !lock.Available {
			candidate.Available = false
			candidate.UnavailableReason = "ARTIFACT_UNAVAILABLE"
		}
		ids := sets[m.ID]
		candidate.TargetIDs = ids
		if s.manifests != nil && candidate.Available {
			_, e := s.manifests.replaySelection(ctx, m, ids)
			if e == nil {
				var history model.DeliveryBatch
				history, e = s.history(ctx, m, ids)
				if e == nil {
					candidate.HistoryDeliveryID = history.ID
					candidate.JarLockID = history.JarLockID
					candidate.JarLockDigest = history.JarLockDigest
				}
			}
			if e != nil {
				candidate.Available = false
				candidate.UnavailableReason = string(ErrorCode(e))
			}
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
	if in.HistoryDeliveryID != 0 && s.manifests == nil {
		return nil, false, ErrTargetVersionUnavailable
	}
	idsJSON, _ := json.Marshal(targetIDs)
	// 配置单保留原摘要。联合回退另外固定历史批次，不能用旧键切换制品。
	identity := fmt.Sprintf("%s:%d:%s:", in.Environment, in.TargetManifestID, string(idsJSON))
	if in.HistoryDeliveryID != 0 {
		identity += fmt.Sprintf("delivery:%d:", in.HistoryDeliveryID)
	}
	digest := sha256.Sum256([]byte(identity + in.IdempotencyKey))
	requestDigest := hex.EncodeToString(digest[:])
	var existing model.RollbackOrder
	if err := s.db.WithContext(ctx).Where("created_by = ? AND idempotency_key = ?", actor, in.IdempotencyKey).First(&existing).Error; err == nil {
		if existing.RequestDigest != requestDigest {
			return nil, false, ErrIdempotencyConflict
		}
		for _, id := range targetIDs {
			if allowed == nil || !allowed(id) {
				return nil, false, ErrForbidden
			}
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
	if manifest.Environment != in.Environment || manifest.State != ManifestStateVerified {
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
	order := model.RollbackOrder{HistoryDeliveryID: in.HistoryDeliveryID, TargetManifestID: manifest.ID, GitCommit: manifest.SourceCommit, Environment: in.Environment, TargetIDsJSON: string(idsJSON), RequestDigest: requestDigest, IdempotencyKey: in.IdempotencyKey, CreatedBy: actor, State: model.RollbackStatusAwaitingApproval, ApprovalState: model.RollbackApprovalPending}
	if s.manifests != nil {
		if err = s.planReplay(ctx, manifest, targetIDs, &order); err != nil {
			return nil, false, err
		}
	}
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

type reviewAccessKey struct{}
type rollbackAuthorizationKey struct{}

// WithRollbackAuthorization rechecks both actors at each write boundary.
func WithRollbackAuthorization(ctx context.Context, check func(creator, approver uint, ids []uint) bool) context.Context {
	return context.WithValue(ctx, rollbackAuthorizationKey{}, check)
}

func rollbackAuthorized(ctx context.Context, creator, approver uint, ids []uint) bool {
	check, provided := ctx.Value(rollbackAuthorizationKey{}).(func(uint, uint, []uint) bool)
	return (!provided && creator != approver) || (check != nil && check(creator, approver, ids))
}

// WithRollbackReviewer authorizes review of the order, not the requester's private manifest.
func WithRollbackReviewer(ctx context.Context, allowed func(uint) bool) context.Context {
	return context.WithValue(ctx, reviewAccessKey{}, allowed)
}
func orderVisible(ctx context.Context, actor uint, o model.RollbackOrder) bool {
	if actor == 0 {
		return false
	}
	check, _ := ctx.Value(reviewAccessKey{}).(func(uint) bool)
	if check == nil {
		return o.CreatedBy == actor
	}
	var ids []uint
	if json.Unmarshal([]byte(o.TargetIDsJSON), &ids) != nil || len(ids) == 0 {
		return false
	}
	for _, id := range ids {
		if !check(id) {
			return false
		}
	}
	return true
}
func (s *RollbackService) Get(ctx context.Context, actor, id uint) (*RollbackOrderView, error) {
	var order model.RollbackOrder
	if actor == 0 || id == 0 {
		return nil, ErrNotFound
	}
	if err := s.db.WithContext(ctx).First(&order, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !orderVisible(ctx, actor, order) {
		return nil, ErrNotFound
	}
	v, _, err := s.view(ctx, order)
	return v, err
}

func (s *RollbackService) List(ctx context.Context, actor uint, state, environment string, page, pageSize int) ([]RollbackOrderView, int64, error) {
	if actor == 0 || page < 1 || pageSize < 1 || pageSize > 100 {
		return nil, 0, ErrInvalidRequest
	}
	q := s.db.WithContext(ctx).Model(&model.RollbackOrder{})
	if ctx.Value(reviewAccessKey{}) == nil {
		q = q.Where("created_by = ?", actor)
	}
	if state != "" {
		q = q.Where("state = ?", state)
	}
	if environment != "" {
		q = q.Where("environment = ?", environment)
	}
	var ids []model.RollbackOrder
	if err := q.Select("id,created_by,target_ids_json").Order("created_at DESC, id DESC").Find(&ids).Error; err != nil {
		return nil, 0, err
	}
	var visible []uint
	for _, v := range ids {
		if orderVisible(ctx, actor, v) {
			visible = append(visible, v.ID)
		}
	}
	total := len(visible)
	if page-1 > total/pageSize {
		return []RollbackOrderView{}, int64(total), nil
	}
	start := (page - 1) * pageSize
	out := make([]RollbackOrderView, 0, pageSize)
	for _, id := range visible[start:min(total, start+pageSize)] {
		view, err := s.Get(ctx, actor, id)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *view)
	}
	return out, int64(total), nil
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
	if ctx.Value(reviewAccessKey{}) != nil && !orderVisible(ctx, actor, order) {
		return nil, ErrForbidden
	}
	if actor == order.CreatedBy {
		var targets []uint
		if (order.Environment != "test" && order.Environment != "dev") || json.Unmarshal([]byte(order.TargetIDsJSON), &targets) != nil || len(targets) == 0 || !rollbackAuthorized(ctx, actor, actor, targets) {
			return nil, ErrForbidden
		}
	}
	if order.State != model.RollbackStatusAwaitingApproval || order.ApprovalState != model.RollbackApprovalPending {
		return nil, ErrRollbackConflict
	}
	var manifest model.ReleaseManifest
	if err := s.db.WithContext(ctx).First(&manifest, order.TargetManifestID).Error; err != nil || manifest.Revision != revision {
		return nil, ErrApprovalStale
	}
	var ids []uint
	if json.Unmarshal([]byte(order.TargetIDsJSON), &ids) != nil || len(ids) == 0 {
		return nil, ErrTargetDrifted
	}
	if s.manifests != nil {
		if err := s.checkReplay(ctx, order, ids); err != nil {
			return nil, err
		}
	}
	if !rollbackAuthorized(ctx, order.CreatedBy, actor, ids) {
		return nil, ErrForbidden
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
	if order.DeliveryID != 0 || (order.State != model.RollbackStatusAwaitingApproval && order.State != model.RollbackStatusApproved && order.State != model.RollbackStatusPaused) {
		return nil, ErrRollbackConflict
	}
	now := time.Now().UTC()
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&order).Where("state = ? AND delivery_id = 0", order.State).Updates(map[string]any{"state": model.RollbackStatusCancelled, "approval_state": model.RollbackApprovalCancelled, "cancel_reason": strings.TrimSpace(reason), "updated_at": now})
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return ErrRollbackConflict
		}
		return tx.Model(&model.RollbackTarget{}).Where("order_id = ?", id).Update("state", model.RollbackStatusCancelled).Error
	}); err != nil {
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
	var manifest model.ReleaseManifest
	if err := s.db.WithContext(ctx).Select("revision").Where("id = ? AND created_by = ?", order.TargetManifestID, order.CreatedBy).First(&manifest).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	return &RollbackOrderView{RollbackOrder: order, TargetIDs: ids, TargetRevision: manifest.Revision}, true, nil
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
	if p != strings.TrimSpace(p) || p != path.Clean(p) {
		return ErrRollbackPathForbidden
	}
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
	if (kind == "config" || kind == "effective_config") && (gitopsconfig.SamplePath(clean) || pluginconfig.ValidPath(clean)) {
		return nil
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
