package model

import "time"

// SidebarFreeLayout 用户侧边栏自由布局持久化（个人偏好，按 user_id 隔离）。
// Payload 保存规范化后的完整布局 JSON（version + root），每个用户最多一行。
type SidebarFreeLayout struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"uniqueIndex;not null" json:"userId"`
	Payload   string    `gorm:"type:text;not null" json:"payload"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// TableName 指定表名。
func (SidebarFreeLayout) TableName() string {
	return "sidebar_free_layouts"
}
