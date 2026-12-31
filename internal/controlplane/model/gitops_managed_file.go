package model

import "time"

// GitOpsManagedFile 记录实例路径与已提交 Git 文件之间的唯一受管关系。
// 该关系不归创建者所有，取消托管只移除策略和漂移投影，不触碰实例现场。
type GitOpsManagedFile struct {
	// 接管时冻结的非敏感规则用于离线漂移采样，发布仍按绑定提交复算。
	PluginPlan      string    `gorm:"type:longtext" json:"-"`
	PluginBaseline  string    `gorm:"type:char(64)" json:"-"`
	ID              uint      `gorm:"primaryKey" json:"id"`
	InstanceID      uint      `gorm:"not null;uniqueIndex:uniq_gitops_managed_file" json:"instanceId"`
	Path            string    `gorm:"type:varbinary(1024);not null;uniqueIndex:uniq_gitops_managed_file" json:"path"`
	Environment     string    `gorm:"size:128;not null" json:"environment"`
	RepoPath        string    `gorm:"size:1024;not null" json:"repoPath"`
	BatchID         uint      `gorm:"not null;index" json:"batchId"`
	EntryID         uint      `gorm:"not null;index" json:"entryId"`
	SourceID        uint      `gorm:"not null;index" json:"sourceId"`
	BindingRevision uint64    `gorm:"not null" json:"bindingRevision"`
	SourceCommit    string    `gorm:"size:64;not null" json:"sourceCommit"`
	SourceTree      string    `gorm:"size:64;not null" json:"sourceTree"`
	ExpectedHash    string    `gorm:"type:char(64);not null" json:"expectedHash"`
	CreatedBy       uint      `gorm:"not null;index" json:"createdBy"`
	CreatedAt       time.Time `json:"createdAt"`
}

// TableName 固定受管文件表名，避免不同数据库命名策略产生漂移。
func (GitOpsManagedFile) TableName() string { return "gitops_managed_files" }
