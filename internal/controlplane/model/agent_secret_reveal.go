package model

import "time"

// AgentSecretRevealGrant 只保存一次性揭示凭据的哈希与消费状态，不保存密钥明文。
type AgentSecretRevealGrant struct {
	GrantHash      string     `gorm:"primaryKey;type:char(64)"`
	TokenID        uint       `gorm:"index;not null"`
	InstanceID     uint       `gorm:"index;not null"`
	ChannelID      string     `gorm:"type:varchar(64);not null"`
	KeyID          uint       `gorm:"not null"`
	KeyHash        string     `gorm:"column:key_hash;type:char(64);not null"`
	IdempotencyKey string     `gorm:"column:idempotency_key;type:varchar(128);index"`
	SecretRef      string     `gorm:"type:varchar(255);not null"`
	ExpiresAt      time.Time  `gorm:"not null;index"`
	ConsumedAt     *time.Time `gorm:"index"`
	CreatedAt      time.Time
}
