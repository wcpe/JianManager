package model

import "time"

// DeploymentPin binds this database to one installation, independent of node IDs.
type DeploymentPin struct {
	ID        uint   `gorm:"primaryKey;autoIncrement:false"`
	Role      string `gorm:"size:16;not null"`
	Identity  string `gorm:"size:64;not null"`
	CreatedAt time.Time
}

type ReleaseWave struct {
	Spread      bool       `gorm:"default:false" json:"spread"`
	RunAt       *time.Time `json:"runAt,omitempty"`
	ID          uint       `gorm:"primaryKey" json:"id"`
	OwnerID     uint       `gorm:"index;not null" json:"ownerId"`
	Environment string     `gorm:"size:16" json:"environment"`
	Kind        string     `gorm:"size:20" json:"kind"`
	ParentID    uint       `json:"parentId,omitempty"`
	Digest      string     `gorm:"size:64;not null" json:"digest"`
	State       string     `gorm:"size:24;index;not null" json:"state"`
	Size        int        `json:"size"`
	Position    int        `json:"position"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}
