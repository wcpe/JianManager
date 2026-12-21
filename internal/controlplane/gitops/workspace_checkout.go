package gitops

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func (s *WorkspaceService) Checkout(ctx context.Context, id, ownerID uint, branch, commit string) (*model.GitOpsWorkspace, error) {
	ws, err := s.workspace(ctx, id, ownerID)
	if err != nil {
		return nil, err
	}
	if branch == "" && commit == "" {
		return nil, ErrInvalidRequest
	}
	if branch != "" && !validBranch(branch) {
		return nil, ErrInvalidRequest
	}
	if branch != "" {
		var source model.GitOpsSource
		if err := s.db.WithContext(ctx).First(&source, ws.SourceID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		ws.Branch = branch
	}
	if commit != "" {
		ws.HeadCommit = commit
	}
	ws.Revision++
	ws.State = "ready"
	if err := s.db.WithContext(ctx).Model(&model.GitOpsWorkspace{}).Where("id = ? AND owner_id = ?", id, ownerID).Updates(map[string]any{"branch": ws.Branch, "head_commit": ws.HeadCommit, "revision": ws.Revision, "state": ws.State}).Error; err != nil {
		return nil, err
	}
	return ws, nil
}
