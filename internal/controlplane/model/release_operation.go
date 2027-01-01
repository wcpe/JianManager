package model

import "time"

// ReleaseOperation freezes both sides of a reviewed, single-instance change.
// Content, including restoration data, is never returned by list endpoints.
type ReleaseOperation struct {
	WindowID     uint       `json:"windowId,omitempty"`
	RecoveryID   uint       `json:"recoveryId,omitempty"`
	WaveID       uint       `gorm:"index;not null;default:0" json:"waveId,omitempty"`
	Sequence     int        `gorm:"not null;default:0" json:"sequence,omitempty"`
	ID           uint       `gorm:"primaryKey" json:"id"`
	OwnerID      uint       `gorm:"index;not null" json:"ownerId"`
	ReviewerID   uint       `json:"reviewerId,omitempty"`
	InstanceID   uint       `gorm:"index;not null" json:"instanceId"`
	InstanceName string     `gorm:"size:128" json:"instanceName"`
	Environment  string     `gorm:"size:16" json:"environment"`
	Kind         string     `gorm:"size:24" json:"kind"`
	Reason       string     `gorm:"size:256" json:"reason"`
	State        string     `gorm:"size:24;index" json:"state"`
	Commit       string     `gorm:"size:40" json:"commit,omitempty"`
	ParentID     uint       `json:"parentId,omitempty"`
	Digest       string     `gorm:"size:64;not null" json:"digest"`
	Plan         string     `gorm:"type:longtext;not null" json:"-"`
	VerifiedAt   *time.Time `json:"verifiedAt,omitempty"`
	Receipt      string     `gorm:"type:text" json:"receipt,omitempty"`
	Failure      string     `gorm:"size:64" json:"failure,omitempty"`
	NeedsSync    bool       `json:"needsSync"`
	CreatedAt    time.Time  `json:"createdAt"`
	ExpiresAt    time.Time  `json:"expiresAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}
