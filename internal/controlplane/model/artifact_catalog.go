package model

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// CatalogVersionText 原样区分大小写，也保留纯数字版本的前导零。
type CatalogVersionText string

// GormDBDataType 避免版本的唯一性受 MySQL 默认的不区分大小写排序规则影响。
func (CatalogVersionText) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == "mysql" {
		return "varbinary(128)"
	}
	return "text"
}

// ArtifactCatalogVersion 将管理员确认的服务端版本身份绑定到已校验的本地资产。
// 待整理项直接投影自资产，避免给没有明确来源的历史记录生成新引用。
type ArtifactCatalogVersion struct {
	ID           uint               `gorm:"primaryKey"`
	Type         AssetType          `gorm:"type:varchar(16);not null;uniqueIndex:idx_catalog_identity"`
	PackageKey   string             `gorm:"type:varchar(64);not null;uniqueIndex:idx_catalog_identity"`
	SourceKey    string             `gorm:"type:varchar(64);not null;uniqueIndex:idx_catalog_identity"`
	Version      CatalogVersionText `gorm:"not null;uniqueIndex:idx_catalog_identity"`
	SHA256       string             `gorm:"type:char(64);not null"`
	AssetID      uint               `gorm:"not null;index"`
	Registration string             `gorm:"type:varchar(16);not null"`
	CreatedBy    uint               `gorm:"not null"`
	CreatedAt    time.Time
}

// IsCatalogAssetType 统一限定服务端目录、登记和删除保护的资产范围。
func IsCatalogAssetType(kind AssetType) bool {
	return kind == AssetTypeCore || kind == AssetTypePlugin
}
