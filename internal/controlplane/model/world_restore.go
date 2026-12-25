package model

import "time"

// WorldRestorePreflight 保存隔离恢复预检结果。目标路径仅在控制面内部保存，响应只返回掩码。
type WorldRestorePreflight struct {
	ID               uint       `gorm:"primaryKey" json:"-"`
	PreflightID      string     `gorm:"type:char(36);uniqueIndex;not null" json:"preflightId"`
	InstanceID       uint       `gorm:"not null;index" json:"-"`
	SnapshotID       string     `gorm:"type:char(64);not null;index" json:"snapshotId"`
	TargetKind       string     `gorm:"type:varchar(32);not null" json:"targetKind"`
	TargetID         string     `gorm:"type:char(36);not null" json:"targetId"`
	TargetPath       string     `gorm:"type:text;not null" json:"-"`
	TargetPathMasked string     `gorm:"type:varchar(255);not null" json:"targetPathMasked"`
	WorldDirs        []string   `gorm:"serializer:json;type:text;not null" json:"worldDirs"`
	PluginDirs       []string   `gorm:"serializer:json;type:text;not null" json:"pluginDirs"`
	Items            int        `gorm:"not null;default:0" json:"items"`
	EstimatedBytes   int64      `gorm:"not null;default:0" json:"estimatedBytes"`
	IntegrityState   string     `gorm:"type:varchar(24);not null" json:"integrityState"`
	ExpiresAt        time.Time  `gorm:"index;not null" json:"expiresAt"`
	UsedAt           *time.Time `json:"-"`
	CreatedAt        time.Time  `json:"-"`
}

// WorldRestoreRun 保存隔离恢复任务事实。目标路径不对外返回。
type WorldRestoreRun struct {
	ID             uint       `gorm:"primaryKey" json:"-"`
	RunID          string     `gorm:"type:char(36);uniqueIndex;not null" json:"runId"`
	TaskID         string     `gorm:"type:char(36);uniqueIndex;not null" json:"taskId"`
	InstanceID     uint       `gorm:"not null;index" json:"-"`
	PreflightID    string     `gorm:"type:char(36);not null;index" json:"preflightId"`
	SnapshotID     string     `gorm:"type:char(64);not null" json:"snapshotId"`
	IdempotencyKey string     `gorm:"type:varchar(128);uniqueIndex;not null" json:"-"`
	TargetKind     string     `gorm:"type:varchar(32);not null" json:"targetKind"`
	TargetID       string     `gorm:"type:char(36);not null" json:"targetId"`
	TargetPath     string     `gorm:"type:text;not null" json:"-"`
	State          string     `gorm:"type:varchar(24);not null;index" json:"state"`
	IntegrityState string     `gorm:"type:varchar(24);not null" json:"integrityState"`
	TrialState     string     `gorm:"type:varchar(24);not null" json:"trialState"`
	FileCount      int64      `gorm:"not null;default:0" json:"fileCount"`
	TotalBytes     int64      `gorm:"not null;default:0" json:"totalBytes"`
	ErrorCode      string     `gorm:"type:varchar(64)" json:"errorCode,omitempty"`
	StartedAt      *time.Time `json:"startedAt,omitempty"`
	FinishedAt     *time.Time `json:"finishedAt,omitempty"`
	CreatedAt      time.Time  `json:"-"`
}
