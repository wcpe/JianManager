package model

import "time"

// InboxMark belongs to one viewer. A new revision of an event reopens it.
type InboxMark struct {
	UserID    uint   `gorm:"primaryKey;autoIncrement:false"`
	ItemKey   string `gorm:"primaryKey;size:100"`
	Version   string `gorm:"size:64"`
	Archived  bool
	UpdatedAt time.Time
}
type InboxPreference struct {
	UserID      uint       `gorm:"primaryKey;autoIncrement:false" json:"-"`
	QuietUntil  *time.Time `json:"quietUntil"`
	MuteSuccess bool       `json:"muteSuccess"`
	MuteTasks   bool       `json:"muteTasks"`
	MuteAlerts  bool       `json:"muteAlerts"`
}
type AlertReader struct {
	UserID  uint `gorm:"primaryKey;autoIncrement:false"`
	EventID uint `gorm:"primaryKey;autoIncrement:false"`
	ReadAt  time.Time
}
