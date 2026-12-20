package model

import "time"

// WorldBackupPolicy 每实例一条。定位信息在管理员保存时冻结，防止渠道变更将定时任务引向另一仓库。
type WorldBackupPolicy struct {
	InstanceID      uint       `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Revision        int        `gorm:"not null" json:"revision"`
	Enabled         bool       `gorm:"not null;index:idx_world_backup_due,priority:1" json:"enabled"`
	StorageID       uint       `gorm:"not null;index" json:"storageId"`
	WorldDirs       []string   `gorm:"serializer:json;type:text;not null" json:"worldDirs"`
	PluginDirs      []string   `gorm:"serializer:json;type:text;not null" json:"pluginDirs"`
	PasswordEnv     string     `gorm:"type:varchar(255);not null" json:"passwordEnv"`
	IntervalMinutes int        `gorm:"not null" json:"intervalMinutes"`
	KeepLast        int        `gorm:"not null" json:"keepLast"`
	NextRunAt       *time.Time `gorm:"index:idx_world_backup_due,priority:2" json:"nextRunAt"`
	LastSuccessAt   *time.Time `json:"lastSuccessAt"`
	Location        string     `gorm:"type:text;not null" json:"-"`
}

// WorldBackupRun 保存执行事实。仅在途任务持有非空唯一键，释放键不删除历史。
type WorldBackupRun struct {
	ID               uint       `gorm:"primaryKey" json:"-"`
	InstanceID       uint       `gorm:"not null;index:idx_world_backup_instance_time,priority:1" json:"-"`
	ActiveInstanceID *uint      `gorm:"uniqueIndex" json:"-"`
	InstanceUUID     string     `gorm:"type:varchar(64);not null" json:"-"`
	StorageID        uint       `gorm:"not null;index" json:"-"`
	Location         string     `gorm:"type:text;not null" json:"-"`
	RepositoryID     string     `gorm:"type:char(64)" json:"-"`
	RemovedAt        *time.Time `json:"-"`
	CreatedAt        time.Time  `gorm:"index:idx_world_backup_instance_time,priority:2" json:"-"`
	RunID            string     `gorm:"type:char(36);not null;uniqueIndex" json:"runId"`
	TaskID           string     `gorm:"type:char(36);not null;uniqueIndex" json:"taskId"`
	Revision         int        `gorm:"not null" json:"revision"`
	Trigger          string     `gorm:"type:varchar(16);not null" json:"trigger"`
	State            string     `gorm:"type:varchar(16);not null;index" json:"state"`
	SnapshotID       string     `gorm:"type:char(64)" json:"snapshotId"`
	FileCount        int64      `json:"fileCount"`
	TotalBytes       int64      `json:"totalBytes"`
	AddedBytes       int64      `json:"addedBytes"`
	Retention        string     `gorm:"type:varchar(16);not null;default:skipped" json:"retention"`
	ErrorCode        string     `gorm:"type:varchar(48)" json:"errorCode"`
	StartedAt        *time.Time `json:"startedAt"`
	FinishedAt       *time.Time `json:"finishedAt"`
}
