package model

import "time"

// RollbackOrderStatus 是回退意图的生命周期。
type RollbackOrderStatus string

const (
	RollbackStatusDraft            RollbackOrderStatus = "draft"
	RollbackStatusAwaitingApproval RollbackOrderStatus = "awaiting_approval"
	RollbackStatusApproved         RollbackOrderStatus = "approved"
	RollbackStatusRunning          RollbackOrderStatus = "running"
	RollbackStatusPaused           RollbackOrderStatus = "paused"
	RollbackStatusSucceeded        RollbackOrderStatus = "succeeded"
	RollbackStatusFailed           RollbackOrderStatus = "failed"
	RollbackStatusCancelled        RollbackOrderStatus = "cancelled"
)

// RollbackApprovalState 是回退意图的审批状态。
type RollbackApprovalState string

const (
	RollbackApprovalPending   RollbackApprovalState = "pending"
	RollbackApprovalApproved  RollbackApprovalState = "approved"
	RollbackApprovalRejected  RollbackApprovalState = "rejected"
	RollbackApprovalCancelled RollbackApprovalState = "cancelled"
)

// RollbackOrder 只记录配置与制品回退的意图，不保存世界、玩家或备份内容。
type RollbackOrder struct {
	HistoryDeliveryID uint                  `gorm:"not null;default:0" json:"historyDeliveryId,omitempty"`
	JarLockID         string                `gorm:"size:128" json:"jarLockId,omitempty"`
	JarLockDigest     string                `gorm:"size:64" json:"jarLockDigest,omitempty"`
	ID                uint                  `gorm:"primaryKey" json:"id"`
	ReplayManifestID  uint                  `gorm:"index;not null;default:0" json:"replayManifestId,omitempty"`
	DeliveryID        uint                  `gorm:"index;not null;default:0" json:"deliveryId,omitempty"`
	HistoryDigest     string                `gorm:"size:64" json:"-"`
	ReplayDigest      string                `gorm:"size:64" json:"-"`
	FailureCode       string                `gorm:"size:64" json:"failureCode,omitempty"`
	SourceManifestID  uint                  `gorm:"not null;index" json:"sourceManifestId"`
	TargetManifestID  uint                  `gorm:"not null;index" json:"targetManifestId"`
	GitCommit         string                `gorm:"type:char(40);not null" json:"gitCommit"`
	Environment       string                `gorm:"size:128;not null;index" json:"environment"`
	TargetIDsJSON     string                `gorm:"type:text;not null" json:"-"`
	RequestDigest     string                `gorm:"type:char(64);not null" json:"-"`
	IdempotencyKey    string                `gorm:"size:128;not null;uniqueIndex:uniq_rollback_owner_idem" json:"-"`
	CreatedBy         uint                  `gorm:"not null;uniqueIndex:uniq_rollback_owner_idem;index" json:"createdBy"`
	State             RollbackOrderStatus   `gorm:"size:24;not null;index" json:"state"`
	ApprovalState     RollbackApprovalState `gorm:"size:16;not null;index" json:"approvalState"`
	ApprovalRevision  uint64                `json:"approvalRevision,omitempty"`
	ApprovalComment   string                `gorm:"size:512" json:"approvalComment,omitempty"`
	ApprovedBy        uint                  `json:"approvedBy,omitempty"`
	ApprovedAt        *time.Time            `json:"approvedAt,omitempty"`
	CancelReason      string                `gorm:"size:512" json:"cancelReason,omitempty"`
	CreatedAt         time.Time             `json:"createdAt"`
	UpdatedAt         time.Time             `json:"updatedAt"`
}

func (RollbackOrder) TableName() string { return "gitops_rollback_orders" }

// RollbackTarget 是回退单的目标级状态。
type RollbackTarget struct {
	ID          uint                `gorm:"primaryKey" json:"id"`
	OrderID     uint                `gorm:"not null;uniqueIndex:uniq_rollback_target" json:"orderId"`
	InstanceID  uint                `gorm:"not null;uniqueIndex:uniq_rollback_target" json:"instanceId"`
	State       RollbackOrderStatus `gorm:"size:24;not null;index" json:"state"`
	Reason      string              `gorm:"size:512" json:"reason,omitempty"`
	FailureCode string              `gorm:"size:64" json:"failureCode,omitempty"`
	UpdatedAt   time.Time           `json:"updatedAt"`
}

func (RollbackTarget) TableName() string { return "gitops_rollback_targets" }
