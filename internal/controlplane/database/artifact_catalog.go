package database

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// IsCatalogIdentityConflict 仅识别数据库明确报告的唯一键冲突，普通建表或列名错误不能吞掉。
func IsCatalogIdentityConflict(err error) bool {
	return uniqueConstraintError(err, "artifact_catalog_versions.version_digest", "idx_catalog_identity")
}

// IsAssetDigestConflict 只把类型和摘要的唯一冲突视为并发入库。
func IsAssetDigestConflict(err error) bool {
	return uniqueConstraintError(err, "assets.sha256", "idx_assets_type_sha256")
}

func uniqueConstraintError(err error, column, index string) bool {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	// 当前 SQLite 驱动提供扩展错误码。主键冲突与逻辑版本冲突需要分开处理。
	var sqliteErr sqliteErrorCoder
	if errors.As(err, &sqliteErr) {
		const sqliteConstraintUnique = 2067
		return sqliteErr.Code() == sqliteConstraintUnique && strings.Contains(err.Error(), column)
	}
	// 主模块未引入 MySQL 驱动，兼容未开启 GORM 错误翻译的独立验证环境。
	for ; err != nil; err = errors.Unwrap(err) {
		msg := err.Error()
		if strings.HasPrefix(msg, "Error 1062 ") && strings.Contains(msg, index) {
			return true
		}
	}
	return false
}

// WithLockedAsset 让版本登记与删除在相同的资产行上串行裁决。
// 锁序为资产行、目录索引。临界区仅复核单个资产并写一行，文件校验和清理均在事务外。
func WithLockedAsset(db *gorm.DB, id uint, apply func(*gorm.DB, *model.Asset) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		// SQLite 不支持行锁。先用无变化更新获取写资格，避免读快照升级为写事务失败。
		if tx.Dialector.Name() == "sqlite" {
			if err := tx.Model(&model.Asset{}).Where("id = ?", id).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
				return err
			}
		}
		var asset model.Asset
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&asset, id).Error; err != nil {
			return err
		}
		return apply(tx, &asset)
	})
}

// CatalogFilter 按资产和逻辑版本筛选，页码从一开始。
type CatalogFilter struct {
	Type     model.AssetType `form:"type"`
	Keyword  string          `form:"keyword"`
	State    string          `form:"state"`
	Page     int             `form:"page" binding:"omitempty,min=1"`
	PageSize int             `form:"pageSize" binding:"omitempty,min=1"`
}

// CatalogRow 仅投影可公开的列，保留两个时间列以便驱动按原始日期类型读取。
type CatalogRow struct {
	ID               *uint
	AssetID          uint
	Type             model.AssetType
	AssetName        string
	Filename         string
	Size             int64
	SHA256           string
	Version          string
	PackageKey       string
	SourceKey        string
	AssetCreatedAt   time.Time
	VersionCreatedAt time.Time
	State            string
	RefCount         int
}

// CatalogRows 以资产为起点，无版本关联时自然保留一条待整理记录。
// 传资产 ID 时取该资产的全部版本，传版本 ID 时只取登记结果。
func CatalogRows(db *gorm.DB, f CatalogFilter, assetID, versionID uint, missing []uint) ([]CatalogRow, int64, error) {
	query := db.Table("assets AS a").Joins("LEFT JOIN artifact_catalog_versions AS v ON v.asset_id = a.id").
		Where("a.type IN ?", []model.AssetType{model.AssetTypeCore, model.AssetTypePlugin})
	if assetID != 0 {
		query = query.Where("a.id = ?", assetID)
	}
	if versionID != 0 {
		query = query.Where("v.id = ?", versionID)
	}
	if f.Type != "" {
		query = query.Where("a.type = ?", f.Type)
	}
	if keyword := strings.ToLower(strings.TrimSpace(f.Keyword)); keyword != "" {
		// INSTR 采用字面包含，包键中的下划线不被当作通配符。版本两列均为文本列，直接折叠大小写。
		query = query.Where(`INSTR(LOWER(a.name), ?) > 0 OR
			INSTR(LOWER(v.package_key), ?) > 0 OR INSTR(LOWER(v.source_key), ?) > 0 OR
			INSTR(LOWER(COALESCE(v.version, a.version)), ?) > 0`, keyword, keyword, keyword, keyword)
	}
	state := `CASE WHEN a.storage_backend <> ? OR a.storage_state <> ? OR a.size <= 0 OR COALESCE(a.rel_path,'') = ''
		OR LENGTH(a.sha256) <> 64 OR (v.id IS NOT NULL AND (v.sha256 <> a.sha256 OR v.type <> a.type))`
	args := []any{model.AssetBackendLocal, model.AssetStorageHot}
	if len(missing) > 0 {
		state += " OR a.id IN ?"
		args = append(args, missing)
	}
	state += " THEN 'unavailable' WHEN v.id IS NULL THEN 'pending' ELSE 'registered' END"
	if f.State != "" {
		query = query.Where("("+state+") = ?", append(args, f.State)...)
	}
	var total int64
	if assetID == 0 {
		if err := query.Count(&total).Error; err != nil {
			return nil, 0, err
		}
		query = query.Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize)
	}
	var rows []CatalogRow
	err := query.Select(`v.id, a.id AS asset_id, a.type, a.name AS asset_name, a.filename, a.size, a.ref_count,
		COALESCE(v.sha256, a.sha256) AS sha256, COALESCE(v.version, a.version) AS version,
		v.package_key, v.source_key, a.created_at AS asset_created_at, v.created_at AS version_created_at, `+state+" AS state", args...).
		Order("a.id DESC, v.id DESC").Scan(&rows).Error
	return rows, total, err
}

// CatalogBindingCounts 分开汇总当前版本和回滚点，查询次数不随页内资产数增长。
func CatalogBindingCounts(db *gorm.DB, ids []uint) (map[uint]int64, map[uint]int64, error) {
	counts := []map[uint]int64{{}, {}}
	if len(ids) > 0 {
		for i, column := range []string{"current_asset_id", "previous_asset_id"} {
			var rows []struct {
				AssetID uint
				Total   int64
			}
			err := db.Model(&model.InstanceBinaryBinding{}).Select(column+" AS asset_id, COUNT(*) AS total").Where(column+" IN ?", ids).Group(column).Scan(&rows).Error
			if err != nil {
				return nil, nil, err
			}
			for _, row := range rows {
				counts[i][row.AssetID] = row.Total
			}
		}
	}
	return counts[0], counts[1], nil
}
