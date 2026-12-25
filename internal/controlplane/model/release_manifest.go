package model

import "time"

// ReleaseManifest 是不可变发布清单的元数据与稳定摘要。
// 内容字段仅保存摘要和引用，不保存配置正文、制品字节或密钥值。
type ReleaseManifest struct {
	ID                   uint      `gorm:"primaryKey" json:"id"`
	Revision             uint64    `gorm:"not null;index" json:"revision"`
	SourceCommit         string    `gorm:"type:char(40);not null;index" json:"sourceCommit"`
	SourceTree           string    `gorm:"type:char(40);not null" json:"sourceTree"`
	Environment          string    `gorm:"size:128;not null;index" json:"environment"`
	ArtifactLockID       string    `gorm:"size:128;not null" json:"artifactLockId"`
	ConfigDigest         string    `gorm:"type:char(64);not null" json:"configDigest"`
	ArtifactLockDigest   string    `gorm:"type:char(64);not null" json:"artifactLockDigest"`
	TargetSnapshotDigest string    `gorm:"type:char(64);not null" json:"targetSnapshotDigest"`
	Digest               string    `gorm:"type:char(64);not null;uniqueIndex:uniq_release_manifest_owner_digest" json:"digest"`
	State                string    `gorm:"size:16;not null;index" json:"state"`
	CreatedBy            uint      `gorm:"not null;index;uniqueIndex:uniq_release_manifest_owner_digest" json:"createdBy"`
	CreatedAt            time.Time `json:"createdAt"`
	SupersedesID         uint      `gorm:"index" json:"supersedesId,omitempty"`
}

func (ReleaseManifest) TableName() string { return "release_manifests" }

// ReleaseManifestItem 是清单内单个配置或制品条目，只保存摘要与安全引用。
type ReleaseManifestItem struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	ManifestID      uint      `gorm:"not null;index;uniqueIndex:uniq_release_manifest_item" json:"manifestId"`
	TargetID        uint      `gorm:"not null;index;uniqueIndex:uniq_release_manifest_item" json:"targetId"`
	Kind            string    `gorm:"size:32;not null;uniqueIndex:uniq_release_manifest_item" json:"kind"`
	Path            string    `gorm:"type:varbinary(1024);not null;uniqueIndex:uniq_release_manifest_item" json:"path"`
	Version         string    `gorm:"size:128" json:"version,omitempty"`
	Digest          string    `gorm:"type:char(64);not null" json:"digest"`
	SecretReference string    `gorm:"size:255" json:"secretReference,omitempty"`
	Source          string    `gorm:"size:64;not null" json:"source"`
	CreatedAt       time.Time `json:"createdAt"`
}

func (ReleaseManifestItem) TableName() string { return "release_manifest_items" }

// ManifestItem 是契约中的简短类型名。
type ManifestItem = ReleaseManifestItem

// ReleaseManifestTargetSnapshot 冻结生成时的目标授权、在线、能力和漂移摘要。
type ReleaseManifestTargetSnapshot struct {
	ID                 uint      `gorm:"primaryKey" json:"id"`
	ManifestID         uint      `gorm:"not null;index;uniqueIndex:uniq_release_manifest_target" json:"manifestId"`
	TargetID           uint      `gorm:"not null;index;uniqueIndex:uniq_release_manifest_target" json:"targetId"`
	InstanceRevision   uint64    `gorm:"not null" json:"instanceRevision"`
	Status             string    `gorm:"size:32;not null" json:"status"`
	Online             bool      `gorm:"not null" json:"online"`
	Authorized         bool      `gorm:"not null" json:"authorized"`
	CapabilitiesDigest string    `gorm:"type:char(64);not null" json:"capabilitiesDigest"`
	SnapshotDigest     string    `gorm:"type:char(64);not null" json:"snapshotDigest"`
	DriftState         string    `gorm:"size:24;not null" json:"driftState"`
	CreatedAt          time.Time `json:"createdAt"`
}

func (ReleaseManifestTargetSnapshot) TableName() string { return "release_manifest_target_snapshots" }

// ManifestTargetSnapshot 是契约中的简短类型名。
type ManifestTargetSnapshot = ReleaseManifestTargetSnapshot

// ReleaseManifestVerification 保存验证结论与逐项原因，不修改清单内容。
type ReleaseManifestVerification struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	ManifestID uint      `gorm:"not null;index" json:"manifestId"`
	State      string    `gorm:"size:16;not null" json:"state"`
	Reasons    string    `gorm:"type:text;not null" json:"reasons"`
	VerifiedBy uint      `gorm:"not null;index" json:"verifiedBy"`
	VerifiedAt time.Time `json:"verifiedAt"`
}

func (ReleaseManifestVerification) TableName() string { return "release_manifest_verifications" }

// ManifestVerification 是契约中的简短类型名。
type ManifestVerification = ReleaseManifestVerification

// ReleaseManifestSupersession 记录不可变清单之间的替代关系。
type ReleaseManifestSupersession struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	ManifestID   uint      `gorm:"not null;uniqueIndex" json:"manifestId"`
	SupersedesID uint      `gorm:"not null;index" json:"supersedesId"`
	Reason       string    `gorm:"size:512;not null" json:"reason"`
	CreatedBy    uint      `gorm:"not null" json:"createdBy"`
	CreatedAt    time.Time `json:"createdAt"`
}

func (ReleaseManifestSupersession) TableName() string { return "release_manifest_supersessions" }

// ManifestSupersession 是契约中的简短类型名。
type ManifestSupersession = ReleaseManifestSupersession

// ReleaseArtifactLock 是发布请求引用的制品锁。锁内容为摘要条目，不保存制品正文。
type ReleaseArtifactLock struct {
	ID        string    `gorm:"primaryKey;size:128" json:"id"`
	Digest    string    `gorm:"type:char(64);not null" json:"digest"`
	Entries   string    `gorm:"type:text;not null" json:"entries"`
	Available bool      `gorm:"not null" json:"available"`
	CreatedAt time.Time `json:"createdAt"`
}

func (ReleaseArtifactLock) TableName() string { return "release_artifact_locks" }

// ArtifactLock 是制品锁的简短类型名。
type ArtifactLock = ReleaseArtifactLock
