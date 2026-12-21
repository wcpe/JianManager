package gitops

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// SaveOverride 保存实例覆盖；基线 owner 不匹配时按未找到处理，防止越权枚举。
func (s *WorkspaceService) SaveOverride(ctx context.Context, ownerID, baselineID, instanceID uint, path, content string, revision uint64) (*model.GitOpsInstanceOverride, error) {
	if ownerID == 0 || baselineID == 0 || instanceID == 0 || !validateWorkspacePath(path) {
		return nil, ErrInvalidRequest
	}
	var baseline model.GitOpsBaseline
	if err := s.db.WithContext(ctx).Where("id = ? AND owner_id = ?", baselineID, ownerID).First(&baseline).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var out model.GitOpsInstanceOverride
	q := s.db.WithContext(ctx).Where("baseline_id = ? AND instance_id = ? AND path = ?", baselineID, instanceID, path).First(&out)
	if q.Error != nil && !errors.Is(q.Error, gorm.ErrRecordNotFound) {
		return nil, q.Error
	}
	if errors.Is(q.Error, gorm.ErrRecordNotFound) {
		if revision != 0 {
			return nil, ErrRevisionConflict
		}
		out = model.GitOpsInstanceOverride{BaselineID: baselineID, InstanceID: instanceID, Path: path, Content: content, Revision: 1}
	} else {
		if out.Revision != revision {
			return nil, ErrRevisionConflict
		}
		out.Content, out.Revision = content, out.Revision+1
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Save(&out).Error; err != nil {
		return nil, err
	}
	return &out, nil
}
