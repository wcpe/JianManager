package model

import "time"

// FileTrashEntry 记录实例文件移入回收站前后的路径。
// 文件本体仍由 Worker 保存，Control Plane 只保存可恢复的元数据。
type FileTrashEntry struct {
	ID             uint       `gorm:"primaryKey" json:"id"`
	InstanceID     uint       `gorm:"not null;index" json:"instanceId"`
	OriginalPath   string     `gorm:"type:varchar(512);not null;index" json:"originalPath"`
	TrashPath      string     `gorm:"type:varchar(640);not null;uniqueIndex" json:"trashPath"`
	Name           string     `gorm:"type:varchar(255);not null" json:"name"`
	IsDir          bool       `gorm:"not null;default:false" json:"isDir"`
	Size           int64      `gorm:"not null;default:0" json:"size"`
	AuthorID       uint       `gorm:"index" json:"authorId"`
	DeletedAt      time.Time  `json:"deletedAt"`
	PurgeStartedAt *time.Time `gorm:"index" json:"-"`
	RestoredAt     *time.Time `gorm:"index" json:"restoredAt,omitempty"`
	PurgedAt       *time.Time `gorm:"index" json:"purgedAt,omitempty"`
}
