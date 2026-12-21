package gitops

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func (s *WorkspaceService) Rebase(ctx context.Context, id, ownerID uint, onto string) (*model.GitOpsWorkspace, error) {
	ws, err := s.workspace(ctx, id, ownerID)
	if err != nil {
		return nil, err
	}
	if onto == "" {
		return ws, nil
	}
	var unresolved int64
	if err := s.db.WithContext(ctx).Model(&model.GitOpsWorkspaceConflict{}).Where("workspace_id = ? AND resolved = ?", id, false).Count(&unresolved).Error; err != nil {
		return nil, err
	}
	if unresolved > 0 {
		return nil, ErrMergeConflict
	}
	if err := s.db.WithContext(ctx).Model(ws).Updates(map[string]any{"head_commit": onto, "revision": ws.Revision + 1, "state": "ready"}).Error; err != nil {
		return nil, err
	}
	ws.HeadCommit, ws.Revision = onto, ws.Revision+1
	return ws, nil
}

func (s *WorkspaceService) Conflicts(ctx context.Context, id, ownerID uint) ([]model.GitOpsWorkspaceConflict, error) {
	if _, err := s.workspace(ctx, id, ownerID); err != nil {
		return nil, err
	}
	var out []model.GitOpsWorkspaceConflict
	err := s.db.WithContext(ctx).Where("workspace_id = ? AND resolved = ?", id, false).Order("path ASC").Find(&out).Error
	return out, err
}

func (s *WorkspaceService) ResolveConflict(ctx context.Context, id, ownerID uint, path, content string, revision uint64) (*model.GitOpsWorkspaceConflict, error) {
	if !validateWorkspacePath(path) {
		return nil, ErrInvalidPath
	}
	if strings.Contains(content, "<<<<<<<") || strings.Contains(content, ">>>>>>>") {
		return nil, ErrMergeConflict
	}
	if _, err := s.workspace(ctx, id, ownerID); err != nil {
		return nil, err
	}
	var conflict model.GitOpsWorkspaceConflict
	q := s.db.WithContext(ctx).Where("workspace_id = ? AND path = ?", id, path).First(&conflict)
	if errors.Is(q.Error, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if q.Error != nil {
		return nil, q.Error
	}
	if revision != conflict.Revision {
		return nil, ErrRevisionConflict
	}
	conflict.Content, conflict.Resolved, conflict.Revision = content, true, conflict.Revision+1
	if err := s.db.WithContext(ctx).Save(&conflict).Error; err != nil {
		return nil, err
	}
	return &conflict, nil
}
