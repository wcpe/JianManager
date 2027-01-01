package model

import "time"

// GitOpsWorkspace 是操作员私有的编辑空间元数据；文件内容不写入实例运行目录。
type GitOpsWorkspace struct {
	ID       uint   `gorm:"primaryKey" json:"id"`
	SourceID uint   `gorm:"not null;index" json:"sourceId"`
	OwnerID  uint   `gorm:"not null;index" json:"ownerId"`
	Branch   string `gorm:"size:255;not null" json:"branch"`
	// 旧工作区没有来源修订，升级后必须重新检出，不能把历史草稿绑定到当前仓库。
	SourceRevision uint64 `gorm:"not null;default:0" json:"sourceRevision"`
	BranchPending  bool   `gorm:"not null;default:false" json:"branchPending"`
	HeadCommit     string `gorm:"column:head_commit;size:40;not null" json:"headCommit"`
	HeadTree       string `gorm:"size:40;not null;default:''" json:"headTree"`
	BaseCommit     string `gorm:"size:40;not null;default:''" json:"baseCommit"`
	BaseTree       string `gorm:"size:40;not null;default:''" json:"baseTree"`
	// 变基完成前不动原始头和草稿，重启后按进度继续，取消时只需清除进度与冲突。
	RebaseCommit   string    `gorm:"size:40;not null;default:''" json:"rebaseCommit,omitempty"`
	RebaseTree     string    `gorm:"size:40;not null;default:''" json:"-"`
	RebaseProgress string    `gorm:"type:longtext" json:"-"`
	State          string    `gorm:"size:24;not null;index" json:"state"`
	Revision       uint64    `gorm:"not null" json:"revision"`
	RootPath       string    `gorm:"size:512;not null;uniqueIndex" json:"rootPath"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func (GitOpsWorkspace) TableName() string { return "gitops_workspaces" }

// GitOpsWorkspaceFile 保存编辑草稿和基线内容，按工作区隔离。
type GitOpsWorkspaceFile struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	WorkspaceID uint      `gorm:"not null;uniqueIndex:uniq_gitops_workspace_file" json:"workspaceId"`
	Path        string    `gorm:"type:varbinary(1024);not null;uniqueIndex:uniq_gitops_workspace_file" json:"path"`
	Content     string    `gorm:"type:longtext;not null" json:"content"`
	BaseContent string    `gorm:"column:base_content;type:longtext;not null" json:"-"`
	BaseExists  bool      `gorm:"not null;default:false" json:"baseExists"`
	Revision    uint64    `gorm:"not null" json:"revision"`
	Staged      bool      `gorm:"not null;index" json:"staged"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func (GitOpsWorkspaceFile) TableName() string { return "gitops_workspace_files" }

// GitOpsWorkspaceCommit 记录工作区提交链，便于审计提交者、父提交和工作区修订。
type GitOpsWorkspaceCommit struct {
	// ChangedFiles is the exact staged set, never a later workspace projection.
	ChangedFiles   string    `gorm:"type:longtext" json:"-"`
	SnapshotDigest string    `gorm:"size:64" json:"snapshotDigest,omitempty"`
	ID             uint      `gorm:"primaryKey" json:"id"`
	WorkspaceID    uint      `gorm:"not null;uniqueIndex:uniq_gitops_commit_in_workspace" json:"workspaceId"`
	Commit         string    `gorm:"column:commit_sha;size:40;not null;uniqueIndex:uniq_gitops_commit_in_workspace" json:"commit"`
	Parent         string    `gorm:"column:parent_sha;size:40" json:"parent"`
	Tree           string    `gorm:"column:tree_sha;size:40;not null;default:''" json:"tree"`
	AuthorID       uint      `gorm:"not null;index" json:"authorId"`
	Message        string    `gorm:"size:512;not null" json:"message"`
	Revision       uint64    `gorm:"not null" json:"revision"`
	CreatedAt      time.Time `json:"createdAt"`
}

func (GitOpsWorkspaceCommit) TableName() string { return "gitops_workspace_commits" }

// GitOpsWorkspaceConflict 保存变基期间的冲突草稿。
type GitOpsWorkspaceConflict struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	WorkspaceID uint      `gorm:"not null;uniqueIndex:uniq_gitops_conflict_in_workspace" json:"workspaceId"`
	Path        string    `gorm:"type:varbinary(1024);not null;uniqueIndex:uniq_gitops_conflict_in_workspace" json:"path"`
	BaseContent string    `gorm:"column:base_content;type:longtext;not null" json:"baseContent"`
	Ours        string    `gorm:"type:longtext;not null" json:"ours"`
	Theirs      string    `gorm:"type:longtext;not null" json:"theirs"`
	Content     string    `gorm:"type:longtext;not null" json:"content"`
	Resolved    bool      `gorm:"not null" json:"resolved"`
	Revision    uint64    `gorm:"not null" json:"revision"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func (GitOpsWorkspaceConflict) TableName() string { return "gitops_workspace_conflicts" }

// GitOpsBaseline 是环境级类型基线；仅保存配置文本和元数据，不保存密钥明文。
type GitOpsBaseline struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	SourceID    uint      `gorm:"not null;index;uniqueIndex:uniq_gitops_owner_baseline" json:"sourceId"`
	OwnerID     uint      `gorm:"not null;index;uniqueIndex:uniq_gitops_owner_baseline" json:"ownerId"`
	Environment string    `gorm:"size:128;not null;uniqueIndex:uniq_gitops_owner_baseline" json:"environment"`
	Type        string    `gorm:"size:128;not null;uniqueIndex:uniq_gitops_owner_baseline" json:"type"`
	Path        string    `gorm:"type:varbinary(1024);not null;default:'';uniqueIndex:uniq_gitops_owner_baseline" json:"path"`
	Content     string    `gorm:"type:longtext;not null" json:"content"`
	Revision    uint64    `gorm:"not null" json:"revision"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func (GitOpsBaseline) TableName() string { return "gitops_baselines" }

// GitOpsInstanceOverride 保存实例覆盖内容，缺失时继承类型基线。
type GitOpsInstanceOverride struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	BaselineID uint      `gorm:"not null;uniqueIndex:uniq_gitops_override_in_baseline" json:"baselineId"`
	InstanceID uint      `gorm:"not null;uniqueIndex:uniq_gitops_override_in_baseline" json:"instanceId"`
	Path       string    `gorm:"type:varbinary(1024);not null;uniqueIndex:uniq_gitops_override_in_baseline" json:"path"`
	Content    string    `gorm:"type:longtext;not null" json:"content"`
	Revision   uint64    `gorm:"not null" json:"revision"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

func (GitOpsInstanceOverride) TableName() string { return "gitops_instance_overrides" }

// GitOpsSecretReference 仅保存环境变量引用，严禁写入 Value 字段。
type GitOpsSecretReference struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	Environment string    `gorm:"size:128;not null;index" json:"environment"`
	Name        string    `gorm:"size:255;not null;uniqueIndex" json:"name"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func (GitOpsSecretReference) TableName() string { return "gitops_secret_references" }
