package model

import "time"

// TestLeaseNamespace 为跨分区与共享入口操作提供统一的事务锁。
type TestLeaseNamespace struct {
	Namespace       string `gorm:"size:32;primaryKey"`
	EndpointDigest  string `gorm:"size:64"`
	ScopeJSON       string `gorm:"type:text"`
	PublishingID    string `gorm:"size:36"`
	PublishingUntil *time.Time
}

// TestZoneLease 每个测试范围只有一个槽位。换手生成新的租约编号，旧凭证不能续租。
type TestZoneLease struct {
	ID           uint       `gorm:"primaryKey"`
	Namespace    string     `gorm:"size:32;not null;uniqueIndex:uq_test_zone"`
	Zone         string     `gorm:"size:128;not null;uniqueIndex:uq_test_zone"`
	LeaseID      string     `gorm:"size:36;not null;uniqueIndex"`
	RecoveryHash string     `gorm:"size:64" json:"-"`
	KeyHash      string     `gorm:"size:64;not null" json:"-"`
	TokenID      uint       `gorm:"not null" json:"-"`
	ExpiresAt    time.Time  `gorm:"not null;index"`
	Released     bool       `gorm:"not null"`
	InFlight     string     `gorm:"size:36" json:"-"`
	BusyUntil    *time.Time `json:"-"`
	UpdatedAt    time.Time
}

// TestLeaseEvent 留存换手与操作记录，不记录原始凭证、文件内容或指令参数。
type TestLeaseEvent struct {
	ID        uint   `gorm:"primaryKey"`
	Namespace string `gorm:"size:32;not null;index"`
	Zone      string `gorm:"size:128;not null"`
	LeaseID   string `gorm:"size:36;not null;index"`
	Action    string `gorm:"size:80;not null"`
	ActorID   uint   `gorm:"not null"`
	TokenID   uint   `gorm:"not null"`
	CreatedAt time.Time
}
