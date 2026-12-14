package model

import (
	"time"
)

// CatalogVersionText 原样区分大小写，也保留纯数字版本的前导零。
type CatalogVersionText string

// ArtifactCatalogVersion 将管理员确认的服务端版本身份绑定到已校验的本地资产。
// 待整理项直接投影自资产，避免给没有明确来源的历史记录生成新引用。
// 版本原文只作可读存储不进唯一键：MySQL 的 varbinary 写法在 SQLite 无对应二进制文本语义，
// 而 varchar 原文在 MySQL 默认排序规则下大小写混同。跨库唯一性由应用层计算的摘要列承担，
// 定长小列同时消除了键长与排序规则分歧。
type ArtifactCatalogVersion struct {
	ID            uint               `gorm:"primaryKey"`
	Type          AssetType          `gorm:"type:varchar(16);not null;uniqueIndex:idx_catalog_identity"`
	PackageKey    string             `gorm:"type:varchar(64);not null;uniqueIndex:idx_catalog_identity"`
	SourceKey     string             `gorm:"type:varchar(64);not null;uniqueIndex:idx_catalog_identity"`
	Version       CatalogVersionText `gorm:"type:varchar(128);not null"`
	VersionDigest string             `gorm:"type:char(64);not null;uniqueIndex:idx_catalog_identity"`
	SHA256        string             `gorm:"type:char(64);not null"`
	AssetID       uint               `gorm:"not null;index"`
	Registration  string             `gorm:"type:varchar(16);not null"`
	CreatedBy     uint               `gorm:"not null"`
	CreatedAt     time.Time
}

// IsCatalogAssetType 统一限定服务端目录、登记和删除保护的资产范围。
func IsCatalogAssetType(kind AssetType) bool {
	return kind == AssetTypeCore || kind == AssetTypePlugin
}
