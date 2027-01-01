package model

import "time"

// OperationHold serializes work across gateways, backends and transfer destinations.
type OperationHold struct {
	InstanceID  uint `gorm:"primaryKey;autoIncrement:false"`
	OperationID uint `gorm:"index;not null"`
}

// OperationPlan contains references and receipts only. Never expose host
// addresses or admission owner markers through the operations API.
type OperationPlan struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	Delegated  bool      `json:"delegated"`
	AgentToken uint      `json:"-"`
	OwnerID    uint      `json:"ownerId"`
	ReviewerID uint      `json:"reviewerId,omitempty"`
	TargetID   uint      `gorm:"index" json:"targetId"`
	Kind       string    `gorm:"size:20" json:"kind"`
	Reason     string    `gorm:"size:180" json:"reason"`
	Scope      string    `gorm:"type:text" json:"-"`
	Digest     string    `gorm:"size:64" json:"digest"`
	State      string    `gorm:"size:32" json:"state"`
	Revision   uint64    `json:"revision"`
	Busy       string    `gorm:"size:32" json:"busy,omitempty"`
	Failure    string    `gorm:"size:64" json:"failure,omitempty"`
	Receipts   string    `gorm:"type:text" json:"-"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}
