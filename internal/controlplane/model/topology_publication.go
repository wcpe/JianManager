package model

import "time"

// TopologyPublication 只记录已从 Beacon 回读并核对的版本。回滚引用已验证的原清单。
type TopologyPublication struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	EndpointDigest string    `gorm:"type:char(64);not null;uniqueIndex:uniq_topology_revision" json:"endpointDigest"`
	NamespaceID    uint      `gorm:"not null;uniqueIndex:uniq_topology_revision" json:"namespaceId"`
	Namespace      string    `gorm:"size:64;not null" json:"namespace"`
	Revision       uint64    `gorm:"not null;uniqueIndex:uniq_topology_revision" json:"revision"`
	ManifestID     uint      `gorm:"not null;index" json:"manifestId"`
	ApprovalID     uint      `gorm:"not null;uniqueIndex" json:"approvalId"`
	Operation      string    `gorm:"size:16;not null" json:"operation"`
	SourceCommit   string    `gorm:"size:64;not null" json:"sourceCommit"`
	ManifestDigest string    `gorm:"type:char(64);not null" json:"manifestDigest"`
	CreatedAt      time.Time `json:"createdAt"`
}

const (
	TopologyApplyAction    = "gitops.topology.apply"
	TopologyRollbackAction = "gitops.topology.rollback"
)
