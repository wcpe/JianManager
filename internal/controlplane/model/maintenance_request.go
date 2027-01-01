package model

import "time"

// MaintenanceRequest is an intent, never authority to operate. Only a human
// session may turn it into a frozen order under its own permissions.
type MaintenanceRequest struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	InstanceID  uint      `gorm:"index;not null" json:"instanceId"`
	OwnerID     uint      `json:"-"`
	AgentID     uint      `json:"-"`
	Identity    string    `gorm:"size:64" json:"-"`
	Dedup       string    `gorm:"size:64;not null;uniqueIndex" json:"-"`
	Binding     string    `gorm:"size:64;not null" json:"-"`
	Kind        string    `gorm:"size:16;not null" json:"kind"`
	State       string    `gorm:"size:16;not null" json:"state"`
	WorkspaceID uint      `json:"workspaceId,omitempty"`
	Commit      string    `gorm:"size:40" json:"commit,omitempty"`
	ParentID    uint      `json:"parentId,omitempty"`
	InputDigest string    `gorm:"size:64" json:"-"`
	OrderID     uint      `json:"orderId,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
}
