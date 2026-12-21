package gitops

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 旧模型把类型直接当作文件名，缺少独立路径时按原文件名读取。
func baselinePath(b model.GitOpsBaseline) string {
	if b.Path != "" {
		return b.Path
	}
	if ValidRemotePath(b.Type) {
		return b.Type
	}
	return "server.properties"
}

func validateBaseline(b model.GitOpsBaseline) error {
	if b.SourceID != singletonID || b.OwnerID == 0 || b.Type == "" || b.Environment == "" || len(b.Environment) > 128 || len(b.Type) > 128 || strings.ContainsAny(b.Environment+b.Type, `/\`) {
		return ErrInvalidRequest
	}
	if !ValidRemotePath("environments/" + b.Environment + "/types/" + b.Type + "/" + baselinePath(b)) {
		return ErrInvalidPath
	}
	return ValidateRemoteText(b.Content)
}

// Baselines 返回个人环境下的基线，旧记录也须经过相同的受管内容校验。
func (s *WorkspaceService) Baselines(ctx context.Context, ownerID uint, environment string) ([]model.GitOpsBaseline, error) {
	return s.BaselinesByType(ctx, ownerID, environment, "")
}

// BaselinesByType 将筛选条件下推到数据库，避免不相关类型占用当前请求预算。
func (s *WorkspaceService) BaselinesByType(ctx context.Context, ownerID uint, environment, kind string) ([]model.GitOpsBaseline, error) {
	q := s.db.WithContext(ctx).Where("owner_id = ? AND source_id = ?", ownerID, singletonID)
	if environment != "" {
		q = q.Where("environment = ?", environment)
	}
	if kind != "" {
		q = q.Where("type = ?", kind)
	}
	var out []model.GitOpsBaseline
	if err := q.Order("environment ASC, type ASC, path ASC").Limit(maxRemoteFiles + 1).Find(&out).Error; err != nil {
		return nil, err
	}
	var total int
	for i := range out {
		b := &out[i]
		total += len(b.Content)
		if len(out) > maxRemoteFiles || total > maxRemoteBytes {
			return nil, ErrPayloadTooLarge
		}
		if err := validateBaseline(*b); err != nil {
			return nil, err
		}
		b.Path = baselinePath(*b)
	}
	return out, nil
}

func ownedBaseline(tx *gorm.DB, ownerID, id uint) (model.GitOpsBaseline, error) {
	var b model.GitOpsBaseline
	err := tx.Where("id = ? AND owner_id = ? AND source_id = ?", id, ownerID, singletonID).Take(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return b, ErrNotFound
	}
	return b, err
}

// SaveBaseline 只更新内容和版本，防止改名或换环境把已有覆盖带到另一条路径。
func (s *WorkspaceService) SaveBaseline(ctx context.Context, input *model.GitOpsBaseline, ownerID uint) (*model.GitOpsBaseline, error) {
	if input == nil {
		return nil, ErrInvalidRequest
	}
	b := *input
	b.OwnerID, b.Path = ownerID, baselinePath(b)
	if err := validateBaseline(b); err != nil {
		return nil, err
	}
	tx := s.db.WithContext(ctx)
	if b.ID == 0 {
		if b.Revision != 0 {
			return nil, ErrRevisionConflict
		}
		// 旧记录以空路径保存，不能借由显式文件名绕过原有逻辑唯一键。
		if b.Path == baselinePath(model.GitOpsBaseline{Type: b.Type}) {
			var legacy int64
			if err := tx.Model(&b).Where("source_id = ? AND owner_id = ? AND environment = ? AND type = ? AND path = ?", b.SourceID, ownerID, b.Environment, b.Type, "").Count(&legacy).Error; err != nil {
				return nil, err
			}
			if legacy > 0 {
				return nil, ErrRevisionConflict
			}
		}
		b.Revision = 1
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&b)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 1 {
			return nil, ErrRevisionConflict
		}
		return &b, nil
	}
	old, err := ownedBaseline(tx, ownerID, b.ID)
	if err != nil {
		return nil, err
	}
	if b.Revision != old.Revision || b.Environment != old.Environment || b.Type != old.Type || b.Path != baselinePath(old) {
		return nil, ErrRevisionConflict
	}
	old.Content, old.Path, old.Revision = b.Content, b.Path, b.Revision+1
	result := tx.Model(&model.GitOpsBaseline{}).Where("id = ? AND owner_id = ? AND revision = ?", old.ID, ownerID, b.Revision).Select("Content", "Path", "Revision").Updates(&old)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrRevisionConflict
	}
	return &old, nil
}

func (s *WorkspaceService) overrideScope(ctx context.Context, ownerID, baselineID, instanceID uint, name string) (*gorm.DB, error) {
	if ownerID == 0 || baselineID == 0 || instanceID == 0 {
		return nil, ErrInvalidRequest
	}
	tx := s.db.WithContext(ctx)
	b, err := ownedBaseline(tx, ownerID, baselineID)
	if err != nil {
		return nil, err
	}
	if !ValidRemotePath(name) || name != baselinePath(b) {
		return nil, ErrInvalidPath
	}
	return tx.Where("baseline_id = ? AND instance_id = ? AND path = ?", baselineID, instanceID, name), nil
}

// SaveOverride 覆盖只能匹配当前操作员基线的同一路径；绝不使用无条件更新的冲突分支。
func (s *WorkspaceService) SaveOverride(ctx context.Context, ownerID, baselineID, instanceID uint, name, content string, revision uint64) (*model.GitOpsInstanceOverride, error) {
	if err := ValidateRemoteText(content); err != nil {
		return nil, err
	}
	q, err := s.overrideScope(ctx, ownerID, baselineID, instanceID, name)
	if err != nil {
		return nil, err
	}
	var out model.GitOpsInstanceOverride
	var result *gorm.DB
	if revision == 0 {
		out = model.GitOpsInstanceOverride{BaselineID: baselineID, InstanceID: instanceID, Path: name, Content: content, Revision: 1}
		result = s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&out)
	} else {
		if err := q.Session(&gorm.Session{}).Take(&out).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrRevisionConflict
			}
			return nil, err
		}
		out.Content, out.Revision = content, revision+1
		result = q.Model(&model.GitOpsInstanceOverride{}).Where("id = ? AND revision = ?", out.ID, revision).Select("Content", "Revision").Updates(&out)
	}
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrRevisionConflict
	}
	return &out, nil
}

// DeleteOverride 只移除草稿覆盖，不触碰实例文件，后续预览自动回到基线。
func (s *WorkspaceService) DeleteOverride(ctx context.Context, ownerID, baselineID, instanceID uint, name string, revision uint64) error {
	if revision == 0 {
		return ErrInvalidRequest
	}
	q, err := s.overrideScope(ctx, ownerID, baselineID, instanceID, name)
	if err != nil {
		return err
	}
	result := q.Where("revision = ?", revision).Delete(&model.GitOpsInstanceOverride{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRevisionConflict
	}
	return nil
}

// EffectiveConfig 保持原调用方式，未指定类型时返回环境中所有类型。
func (s *WorkspaceService) EffectiveConfig(ctx context.Context, ownerID uint, environment string, instanceID uint, name string) (EffectiveConfigPreview, error) {
	return s.EffectiveConfigByType(ctx, ownerID, environment, "", instanceID, name)
}

// EffectiveConfigByType 只读请求目标的覆盖，不枚举其他实例，也不展开密钥值。
func (s *WorkspaceService) EffectiveConfigByType(ctx context.Context, ownerID uint, environment, kind string, instanceID uint, name string) (EffectiveConfigPreview, error) {
	if environment == "" {
		return EffectiveConfigPreview{}, ErrInvalidRequest
	}
	if name != "" && !ValidRemotePath(name) {
		return EffectiveConfigPreview{}, ErrInvalidPath
	}
	bases, err := s.BaselinesByType(ctx, ownerID, environment, kind)
	if err != nil {
		return EffectiveConfigPreview{}, err
	}
	out := EffectiveConfigPreview{Environment: environment, Type: kind, InstanceID: instanceID, Path: name, Items: []EffectiveConfigItem{}}
	index := make(map[uint]int)
	ids := make([]uint, 0, len(bases))
	for _, b := range bases {
		if name != "" && b.Path != name {
			continue
		}
		item := EffectiveConfigItem{BaselineID: b.ID, Revision: b.Revision, Type: b.Type, Path: b.Path, ValueMasked: remoteValueReference.ReplaceAllString(b.Content, "***"), Source: "baseline", AffectedInstances: []uint{}}
		if instanceID != 0 {
			item.AffectedInstances = []uint{instanceID}
		}
		index[b.ID] = len(out.Items)
		ids = append(ids, b.ID)
		out.Items = append(out.Items, item)
	}
	if instanceID == 0 || len(ids) == 0 {
		return out, nil
	}
	var overrides []model.GitOpsInstanceOverride
	if err := s.db.WithContext(ctx).Where("baseline_id IN ? AND instance_id = ?", ids, instanceID).Limit(maxRemoteFiles + 1).Find(&overrides).Error; err != nil {
		return EffectiveConfigPreview{}, err
	}
	if len(overrides) > maxRemoteFiles {
		return EffectiveConfigPreview{}, ErrPayloadTooLarge
	}
	var total int
	for _, override := range overrides {
		item := &out.Items[index[override.BaselineID]]
		if item.Path != override.Path {
			continue
		}
		total += len(override.Content)
		if total > maxRemoteBytes {
			return EffectiveConfigPreview{}, ErrPayloadTooLarge
		}
		if err := ValidateRemoteText(override.Content); err != nil {
			return EffectiveConfigPreview{}, err
		}
		item.ValueMasked = remoteValueReference.ReplaceAllString(override.Content, "***")
		item.Source, item.OverrideRevision = "instance_override", override.Revision
	}
	return out, nil
}
