package model

import "time"

// GitOpsImportBatch 冻结操作员选择的输入和目标绑定；旧配置文件编号不能当作目标仓库编号。
type GitOpsImportBatch struct {
	ID               uint      `gorm:"primaryKey" json:"id"`
	OwnerID          uint      `gorm:"not null;index" json:"ownerId"`
	SourceType       string    `gorm:"size:16;not null;index" json:"sourceType"`
	SourceID         uint      `gorm:"not null;index" json:"sourceId"`
	SourceRevision   string    `gorm:"size:128;not null;index" json:"sourceRevision"`
	SourceCommit     string    `gorm:"column:source_commit;size:64" json:"sourceCommit,omitempty"`
	SourceTree       string    `gorm:"column:source_tree;size:64" json:"sourceTree,omitempty"`
	BindingRevision  uint64    `json:"bindingRevision"`
	CollectionID     string    `gorm:"size:64;index" json:"collectionId,omitempty"`
	InstanceID       uint      `gorm:"index" json:"instanceId,omitempty"`
	LegacyVersionIDs string    `gorm:"type:text" json:"-"`
	Type             string    `gorm:"size:128" json:"type,omitempty"`
	Environment      string    `gorm:"size:128" json:"environment,omitempty"`
	State            string    `gorm:"size:24;not null;index" json:"state"`
	Revision         uint64    `gorm:"not null" json:"revision"`
	WorkspaceID      uint      `gorm:"index" json:"workspaceId,omitempty"`
	IdempotencyKey   string    `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	ErrorCode        string    `gorm:"size:64" json:"errorCode,omitempty"`
	CreatedBy        uint      `gorm:"not null;index" json:"createdBy"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// TableName 固定批次表名。
func (GitOpsImportBatch) TableName() string { return "gitops_import_batches" }

// GitOpsImportEntry 只存各来源摘要和作用域，确认时从真实来源重读，预览不复制正文。
type GitOpsImportEntry struct {
	// 持久化字段名与来源，确认时重新计算，不缓存运行值。
	PluginReview    string           `gorm:"type:text" json:"-"`
	ID              uint             `gorm:"primaryKey" json:"id"`
	BatchID         uint             `gorm:"not null;index;uniqueIndex:uniq_gitops_import_path" json:"batchId"`
	InstanceID      uint             `gorm:"index" json:"instanceId,omitempty"`
	RepoPath        string           `gorm:"size:1024;not null" json:"repoPath"`
	TargetPath      string           `gorm:"type:varbinary(1024);not null;uniqueIndex:uniq_gitops_import_path" json:"targetPath"`
	TargetKind      string           `gorm:"size:32" json:"targetKind"`
	Environment     string           `gorm:"size:128" json:"environment,omitempty"`
	SourceKind      string           `gorm:"size:16;not null" json:"sourceKind"`
	SourceHash      string           `gorm:"type:char(64);index" json:"sourceHash"`
	GitHash         string           `gorm:"type:char(64)" json:"gitHash,omitempty"`
	TargetHash      string           `gorm:"type:char(64)" json:"targetHash,omitempty"`
	LegacyHash      string           `gorm:"type:char(64)" json:"legacyHash,omitempty"`
	LegacyVersionID uint             `gorm:"index" json:"legacyVersionId,omitempty"`
	ScopeLevel      ConfigScopeLevel `gorm:"size:16" json:"scopeLevel,omitempty"`
	ScopeRefID      uint             `json:"scopeRefId,omitempty"`
	InstanceHash    string           `gorm:"type:char(64)" json:"instanceHash,omitempty"`
	SizeBytes       int64            `gorm:"not null" json:"sizeBytes"`
	Selected        bool             `gorm:"not null;index" json:"selected"`
	State           string           `gorm:"size:24;not null;index" json:"state"`
	ConflictID      uint             `gorm:"index" json:"conflictId,omitempty"`
	ErrorCode       string           `gorm:"size:64" json:"errorCode,omitempty"`
	CreatedAt       time.Time        `json:"createdAt"`
	UpdatedAt       time.Time        `json:"updatedAt"`
}

// TableName 固定条目表名。
func (GitOpsImportEntry) TableName() string { return "gitops_import_entries" }

// GitOpsSourceMapping 只为选中项记录实际写入的来源；原始输入仍可通过条目和批次追溯。
type GitOpsSourceMapping struct {
	ID             uint      `gorm:"primaryKey" json:"id"`
	BatchID        uint      `gorm:"not null;index;uniqueIndex:uniq_gitops_source_mapping" json:"batchId"`
	EntryID        uint      `gorm:"not null;uniqueIndex:uniq_gitops_source_mapping" json:"entryId"`
	WorkspaceID    uint      `gorm:"not null;index" json:"workspaceId"`
	OwnerID        uint      `gorm:"not null;index" json:"ownerId"`
	InstanceID     uint      `gorm:"index" json:"instanceId,omitempty"`
	RepoPath       string    `gorm:"size:1024;not null" json:"repoPath"`
	TargetPath     string    `gorm:"size:1024;not null" json:"targetPath"`
	TargetKind     string    `gorm:"size:32" json:"targetKind"`
	Environment    string    `gorm:"size:128" json:"environment,omitempty"`
	SourceType     string    `gorm:"size:16;not null" json:"sourceType"`
	SourceRevision string    `gorm:"size:128;not null" json:"sourceRevision"`
	SourceHash     string    `gorm:"type:char(64);not null" json:"sourceHash"`
	CreatedAt      time.Time `json:"createdAt"`
}

// TableName 固定导入来源映射表名。
func (GitOpsSourceMapping) TableName() string { return "gitops_source_mappings" }

// GitOpsCollection 记录一次只读采集，未关联真实异步任务时不返回任务编号。
type GitOpsCollection struct {
	ID                string     `gorm:"primaryKey;size:64" json:"id"`
	OwnerID           uint       `gorm:"not null;index" json:"ownerId"`
	AllowlistRevision uint64     `gorm:"not null" json:"allowlistRevision"`
	InstanceIDs       string     `gorm:"type:text;not null" json:"-"`
	State             string     `gorm:"size:24;not null;index" json:"state"`
	TaskID            string     `gorm:"size:128" json:"taskId,omitempty"`
	ErrorCode         string     `gorm:"size:64" json:"errorCode,omitempty"`
	StartedAt         time.Time  `json:"startedAt"`
	FinishedAt        *time.Time `json:"finishedAt,omitempty"`
}

// TableName 固定采集表名。
func (GitOpsCollection) TableName() string { return "gitops_collections" }

// GitOpsCollectionTarget 将批次与实例拆开，失败或未返回快照的目标也参与授权。
type GitOpsCollectionTarget struct {
	ID           uint   `gorm:"primaryKey" json:"id"`
	CollectionID string `gorm:"size:64;not null;uniqueIndex:uniq_gitops_collection_target" json:"collectionId"`
	InstanceID   uint   `gorm:"not null;uniqueIndex:uniq_gitops_collection_target;index" json:"instanceId"`
}

// TableName 固定采集目标表名。
func (GitOpsCollectionTarget) TableName() string { return "gitops_collection_targets" }

// GitOpsCollectionSnapshot 只存采集摘要；路径按字节建唯一索引，避免字符集扩展和大小写折叠。
type GitOpsCollectionSnapshot struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	CollectionID string    `gorm:"size:64;not null;index;uniqueIndex:uniq_gitops_collection_snapshot" json:"collectionId"`
	InstanceID   uint      `gorm:"not null;index;uniqueIndex:uniq_gitops_collection_snapshot" json:"instanceId"`
	Path         string    `gorm:"type:varbinary(1024);not null;uniqueIndex:uniq_gitops_collection_snapshot" json:"path"`
	SHA256       string    `gorm:"column:sha256;type:char(64)" json:"sha256,omitempty"`
	SizeBytes    int64     `gorm:"not null" json:"sizeBytes"`
	ModTime      int64     `json:"modTime,omitempty"`
	Status       string    `gorm:"size:24;not null;index" json:"status"`
	ErrorCode    string    `gorm:"size:64" json:"errorCode,omitempty"`
	Source       string    `gorm:"size:32;not null" json:"source"`
	SampledAt    time.Time `json:"sampledAt"`
}

// TableName 固定快照表名。
func (GitOpsCollectionSnapshot) TableName() string { return "gitops_collection_snapshots" }

// GitOpsImportConflict 通过条目关联输入修订，保留逐项裁决人和时间。
type GitOpsImportConflict struct {
	ID            uint       `gorm:"primaryKey" json:"id"`
	BatchID       uint       `gorm:"not null;index" json:"batchId"`
	EntryID       uint       `gorm:"not null;uniqueIndex" json:"entryId"`
	OwnerID       uint       `gorm:"not null;index" json:"ownerId"`
	Path          string     `gorm:"size:1024;not null" json:"path"`
	GitHash       string     `gorm:"type:char(64)" json:"gitHash,omitempty"`
	TargetHash    string     `gorm:"type:char(64)" json:"targetHash,omitempty"`
	LegacyHash    string     `gorm:"type:char(64)" json:"legacyHash,omitempty"`
	InstanceHash  string     `gorm:"type:char(64)" json:"instanceHash,omitempty"`
	State         string     `gorm:"size:24;not null;index" json:"state"`
	Decision      string     `gorm:"size:16" json:"decision,omitempty"`
	ManualContent string     `gorm:"type:longtext" json:"-"`
	Revision      uint64     `gorm:"not null" json:"revision"`
	ResolvedBy    uint       `gorm:"index" json:"resolvedBy,omitempty"`
	ResolvedAt    *time.Time `json:"resolvedAt,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
}

// TableName 固定导入冲突表名。
func (GitOpsImportConflict) TableName() string { return "gitops_import_conflicts" }

// GitOpsDrift 的期望值归属操作员、实例、路径和环境，尚未采样时不能判定一致。
type GitOpsDrift struct {
	ExpectedSemanticHash string     `gorm:"type:char(64)" json:"-"`
	ActualSemanticHash   string     `gorm:"type:char(64)" json:"-"`
	ID                   uint       `gorm:"primaryKey" json:"id"`
	OwnerID              uint       `gorm:"not null;index;uniqueIndex:uniq_gitops_drift" json:"ownerId"`
	InstanceID           uint       `gorm:"not null;index;uniqueIndex:uniq_gitops_drift" json:"instanceId"`
	Path                 string     `gorm:"type:varbinary(1024);not null;uniqueIndex:uniq_gitops_drift" json:"path"`
	Environment          string     `gorm:"size:128;not null;uniqueIndex:uniq_gitops_drift" json:"environment,omitempty"`
	ExpectedHash         string     `gorm:"type:char(64);index" json:"expectedHash,omitempty"`
	ActualHash           string     `gorm:"type:char(64);index" json:"actualHash,omitempty"`
	State                string     `gorm:"size:24;not null;index" json:"state"`
	Reason               string     `gorm:"size:64" json:"reason,omitempty"`
	SourceType           string     `gorm:"size:16" json:"sourceType,omitempty"`
	SourceRevision       string     `gorm:"size:128" json:"sourceRevision,omitempty"`
	CollectionID         string     `gorm:"size:64;index" json:"collectionId,omitempty"`
	SampleGeneration     string     `gorm:"type:char(64)" json:"-"`
	SampledAt            *time.Time `json:"sampledAt,omitempty"`
	UpdatedAt            time.Time  `json:"updatedAt"`
}

// TableName 固定漂移状态表名。
func (GitOpsDrift) TableName() string { return "gitops_drift" }
