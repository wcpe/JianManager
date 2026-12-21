package gitops

import (
	"context"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// DiffSummary 是工作区文件变更的安全摘要，不携带仓库文件之外的敏感值。
type DiffSummary struct {
	Changed  int64 `json:"changed"`
	Staged   int64 `json:"staged"`
	Unstaged int64 `json:"unstaged"`
}

func (s *WorkspaceService) DiffSummary(ctx context.Context, id, ownerID uint) (DiffSummary, error) {
	if _, err := s.workspace(ctx, id, ownerID); err != nil {
		return DiffSummary{}, err
	}
	var files []model.GitOpsWorkspaceFile
	if err := s.db.WithContext(ctx).Where("workspace_id = ?", id).Find(&files).Error; err != nil {
		return DiffSummary{}, err
	}
	var out DiffSummary
	for _, file := range files {
		if file.Content == file.BaseContent {
			continue
		}
		out.Changed++
		if file.Staged {
			out.Staged++
		} else {
			out.Unstaged++
		}
	}
	return out, nil
}
