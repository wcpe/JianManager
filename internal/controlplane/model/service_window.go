package model

import "time"

// ServiceWindow owns a single dedicated edge and backend. Nullable ownership
// columns release both unique constraints when a completed window is archived.
type ServiceWindow struct {
	ID            uint       `gorm:"primaryKey" json:"id"`
	InstanceID    uint       `gorm:"index;not null" json:"instanceId"`
	GatewayID     uint       `json:"gatewayId"`
	HeldTarget    *uint      `gorm:"uniqueIndex" json:"-"`
	HeldGateway   *uint      `gorm:"uniqueIndex" json:"-"`
	TargetBinding string     `gorm:"size:64" json:"-"`
	GateBinding   string     `gorm:"size:64" json:"-"`
	OwnerID       uint       `json:"ownerId"`
	ReviewerID    uint       `json:"reviewerId,omitempty"`
	Revision      uint64     `json:"revision"`
	State         string     `gorm:"size:32" json:"state"`
	Busy          string     `gorm:"size:32" json:"busy,omitempty"`
	Reason        string     `gorm:"size:256" json:"reason"`
	Failure       string     `gorm:"size:64" json:"failure,omitempty"`
	SnapshotID    uint       `json:"snapshotId,omitempty"`
	RestorePoint  uint       `json:"restorePoint,omitempty"`
	OrderID       uint       `json:"orderId,omitempty"`
	Restored      bool       `json:"restored"`
	BeforeRun     string     `gorm:"size:64" json:"-"`
	VerifiedRun   string     `gorm:"size:64" json:"-"`
	ReadyAt       *time.Time `json:"readyAt,omitempty"`
	ClosedAt      *time.Time `json:"closedAt,omitempty"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
}
