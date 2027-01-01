package model

import "time"

// ArchiveJob keeps the original retirement receipt immutable. Copy and
// removal records are append-only so a removed replica cannot be reused.
type ArchiveJob struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	ArchiveID   uint      `gorm:"index;not null" json:"archiveId"`
	OwnerID     uint      `gorm:"index;not null" json:"ownerId"`
	ReviewerID  uint      `json:"reviewerId,omitempty"`
	TokenID     uint      `json:"-"`
	Kind        string    `gorm:"size:16" json:"kind"`
	State       string    `gorm:"size:24;index" json:"state"`
	Source      uint      `json:"source"`
	Destination uint      `json:"destination"`
	Name        string    `gorm:"size:64" json:"name"`
	JDKID       uint      `json:"jdkId,omitempty"`
	GroupID     uint      `json:"groupId"`
	Reason      string    `gorm:"size:180" json:"reason"`
	Digest      string    `gorm:"size:64" json:"digest"`
	Revision    uint64    `json:"revision"`
	InstanceID  uint      `json:"instanceId,omitempty"`
	Files       int64     `json:"files,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}
