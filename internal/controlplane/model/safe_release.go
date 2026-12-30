package model

import "time"

// SafeRelease 在首次审批执行时创建，活动实例列在完成或取消后释放。
type SafeRelease struct {
	Recovered        uint64    `gorm:"not null;default:0" json:"recovered"`
	DispatchUntilMs  int64     `gorm:"not null;default:0" json:"dispatchUntilMs"`
	ID               uint      `gorm:"primaryKey;autoIncrement:false" json:"id"`
	OperationID      string    `gorm:"size:36;not null;uniqueIndex" json:"operationId"`
	InstanceID       uint      `gorm:"not null;index" json:"instanceId"`
	ActiveInstanceID *uint     `gorm:"uniqueIndex" json:"-"`
	Actor            uint      `gorm:"not null;index" json:"actor"`
	ApprovalID       uint      `gorm:"not null" json:"approvalId"`
	PlanJSON         string    `gorm:"type:text;not null" json:"-"`
	Phase            string    `gorm:"size:32;not null" json:"phase"`
	State            string    `gorm:"size:16;not null;index" json:"state"`
	Version          uint64    `gorm:"not null" json:"version"`
	PauseRequested   bool      `json:"pauseRequested"`
	LastError        string    `gorm:"size:128" json:"lastError,omitempty"`
	NewProcessID     string    `gorm:"size:36" json:"newProcessId,omitempty"`
	NewRunID         string    `gorm:"size:36" json:"newRunId,omitempty"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

func (SafeRelease) TableName() string { return "safe_releases" }
