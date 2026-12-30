package gitops

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// CheckImportTargets 先核对整批授权，再排除管理员可见范围内已删除或不存在的实例。
// 任何一个目标不可用时都不能先创建批次或向部分实例发起采集。
func (s *ImportDriftService) CheckImportTargets(ctx context.Context, ids []uint, canAccess func(uint) bool) error {
	if len(ids) == 0 || canAccess == nil {
		return ErrNotFound
	}
	for _, id := range ids {
		if id == 0 || !canAccess(id) {
			return ErrNotFound
		}
	}
	var count int64
	if err := s.db.WithContext(ctx).Model(&model.Instance{}).Where("id IN ?", ids).Count(&count).Error; err != nil {
		return err
	}
	if count != int64(len(ids)) {
		return ErrNotFound
	}
	return nil
}

// GetCollectionScoped 按当前授权检查原批次的全部目标，不能把无快照的目标当成不存在。
func (s *ImportDriftService) GetCollectionScoped(ctx context.Context, ownerID uint, id string, canAccess func(uint) bool) (*CollectionResponse, error) {
	var row model.GitOpsCollection
	db := s.db.WithContext(ctx)
	if err := db.Where("owner_id = ? AND id = ?", ownerID, id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var targets []uint
	if err := db.Model(&model.GitOpsCollectionTarget{}).Where("collection_id = ?", row.ID).Pluck("instance_id", &targets).Error; err != nil {
		return nil, err
	}
	if err := s.CheckImportTargets(ctx, targets, canAccess); err != nil {
		return nil, err
	}
	allowed := make(map[uint]bool, len(targets))
	for _, target := range targets {
		allowed[target] = true
	}
	// 旧采集记录分步写入；若目标表未完整落库，不能仅凭剩余目标返回历史。
	if row.InstanceIDs != "" {
		original := strings.Split(row.InstanceIDs, ",")
		if len(original) != len(targets) {
			return nil, ErrNotFound
		}
		for _, raw := range original {
			target, err := strconv.ParseUint(raw, 10, 32)
			if err != nil || !allowed[uint(target)] {
				return nil, ErrNotFound
			}
		}
	}
	out, err := s.collectionProjection(ctx, &row)
	if err != nil {
		return nil, err
	}
	for _, snap := range out.Snapshots {
		if !allowed[snap.InstanceID] {
			return nil, ErrNotFound
		}
	}
	return out, nil
}

// visibleDrift 统一手动采样、列表和发布门禁的可见行，受管文件只看共享读数。
func visibleDrift(db *gorm.DB, ownerID uint) *gorm.DB {
	q := db.Model(&model.GitOpsDrift{})
	if managedFileTableAvailable(db) {
		q = q.Where(`
			(owner_id = ? AND NOT EXISTS (
				SELECT 1 FROM gitops_managed_files mf
				WHERE mf.instance_id = gitops_drift.instance_id
				  AND mf.path = gitops_drift.path
				  AND mf.environment = gitops_drift.environment
			)) OR (owner_id = 0 AND source_type = ?)`, ownerID, managedGitSourceType)
	} else {
		q = q.Where("owner_id = ?", ownerID)
	}
	return q
}

// ListDriftScoped 在分页前同时收敛操作员、当前实例集合和显式筛选。
// 仅不限范围时传 nil；非 nil 空集合必须返回空页，不得省略范围谓词。
func (s *ImportDriftService) ListDriftScoped(ctx context.Context, ownerID, instanceID uint, state, environment, cursor string, scope []uint) ([]DriftResponse, string, error) {
	db := s.db.WithContext(ctx)
	q := visibleDrift(db, ownerID)
	if cursor != "" {
		after, err := strconv.ParseUint(cursor, 10, 63)
		if err != nil || after == 0 || strconv.FormatUint(after, 10) != cursor {
			return nil, "", ErrInvalidRequest
		}
		q = q.Where("id > ?", after)
	}
	if scope != nil {
		if len(scope) == 0 {
			return []DriftResponse{}, "", nil
		}
		q = q.Where("instance_id IN ?", scope)
	}
	q = q.Where("instance_id IN (?)", db.Model(&model.Instance{}).Select("id"))
	if instanceID != 0 {
		q = q.Where("instance_id = ?", instanceID)
	}
	// 离线、过期或换代会使已有结论降为未知，不能在数据库中提前排除这些记录。
	if state == DriftStateChecked || state == DriftStateEquivalent || state == DriftStateMismatch {
		q = q.Where("state = ?", state)
	}
	if environment != "" {
		q = q.Where("environment = ?", environment)
	}
	return s.driftPage(ctx, q, state)
}
