package model

import "time"

// TopologyPublication 只记录已从 Beacon 回读并核对的版本。回滚引用已验证的原清单。
type TopologyPublication struct {
	ID             uint   `gorm:"primaryKey" json:"id"`
	EndpointDigest string `gorm:"type:char(64);not null;uniqueIndex:uniq_topology_revision" json:"endpointDigest"`
	NamespaceID    uint   `gorm:"not null;uniqueIndex:uniq_topology_revision" json:"namespaceId"`
	Namespace      string `gorm:"size:64;not null" json:"namespace"`
	Revision       uint64 `gorm:"not null;uniqueIndex:uniq_topology_revision" json:"revision"`
	ManifestID     uint   `gorm:"not null;index" json:"manifestId"`
	// 人工发布与开发环境 MCP 发布分别记录真实的审批单和调用令牌，二者互斥。
	ApprovalID     *uint     `gorm:"uniqueIndex" json:"approvalId,omitempty"`
	AgentTokenID   *uint     `gorm:"index" json:"-"`
	Operation      string    `gorm:"size:16;not null" json:"operation"`
	SourcePath     string    `gorm:"size:256;not null;default:''" json:"sourcePath"`
	SourceCommit   string    `gorm:"size:64;not null" json:"sourceCommit"`
	ManifestDigest string    `gorm:"type:char(64);not null" json:"manifestDigest"`
	CreatedAt      time.Time `json:"createdAt"`
}

const (
	TopologyApplyAction    = "gitops.topology.apply"
	TopologyRollbackAction = "gitops.topology.rollback"
)
