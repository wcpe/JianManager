package model

import "time"

// GitOpsBinding 只接受环境变量名，控制面不会持久化令牌或签名密钥。
type GitOpsBinding struct {
	Revision    uint64 `gorm:"not null" json:"revision"`
	Owner       string `gorm:"size:39;not null" json:"owner"`
	Repo        string `gorm:"size:100;not null" json:"repo"`
	Branch      string `gorm:"size:255;not null" json:"branch"`
	Enabled     bool   `gorm:"not null" json:"enabled"`
	PollSeconds int    `gorm:"not null" json:"pollSeconds"`
	TokenEnv    string `gorm:"size:255" json:"tokenEnv"`
	WebhookEnv  string `gorm:"size:255" json:"webhookEnv"`
}

// GitOpsSource 的固定主键代表平台唯一配置源。限流截止时间跨重启保留，供调度和管理页共用。
type GitOpsSource struct {
	ID            uint `gorm:"primaryKey;autoIncrement:false" json:"-"`
	GitOpsBinding `gorm:"embedded"`
	State         string     `gorm:"size:16;not null" json:"state"`
	Trigger       string     `gorm:"column:sync_trigger;size:16" json:"trigger"`
	LastAttemptAt *time.Time `json:"lastAttemptAt"`
	LastSuccessAt *time.Time `json:"lastSuccessAt"`
	Commit        string     `gorm:"column:commit_sha;size:40" json:"commit"`
	Tree          string     `gorm:"column:tree_sha;size:40" json:"tree"`
	LastErrorCode string     `gorm:"size:48" json:"lastErrorCode"`
	RetryAt       *time.Time `json:"retryAt"`
}

// TableName 固定表名，避免缩写在不同命名策略下被拆分。
func (GitOpsSource) TableName() string { return "gitops_sources" }

// GitOpsObservation 记录首次看到的版本。仓库名统一小写，分支按字节比较以保留大小写差异。
// 分支原文只作可读存储不进唯一键：varbinary 在 SQLite 落 NUMERIC 亲和，数值形分支互相碰撞
// 且有损；varchar 在 MySQL 默认排序规则下大小写混同。跨库唯一性由应用层计算的摘要列承担。
type GitOpsObservation struct {
	ID           uint64    `gorm:"primaryKey"`
	Owner        string    `gorm:"size:39;not null;uniqueIndex:uniq_gitops_observation"`
	Repo         string    `gorm:"size:100;not null;uniqueIndex:uniq_gitops_observation"`
	Branch       string    `gorm:"size:255;not null"`
	BranchDigest string    `gorm:"type:char(64);not null;uniqueIndex:uniq_gitops_observation"`
	Commit       string    `gorm:"column:commit_sha;size:40;not null;uniqueIndex:uniq_gitops_observation"`
	Tree         string    `gorm:"column:tree_sha;size:40;not null"`
	ObservedAt   time.Time `gorm:"not null"`
}

// TableName 固定观测的持久化表名。
func (GitOpsObservation) TableName() string { return "gitops_observations" }
