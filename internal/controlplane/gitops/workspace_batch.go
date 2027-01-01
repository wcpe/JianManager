package gitops

import (
	"context"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// WriteDraftSet saves a reviewed set as a single workspace revision. No
// absent name means deletion, and a local edit never inherits the old stage.
func (s *WorkspaceService) WriteDraftSet(ctx context.Context, id, owner uint, revision uint64, changes map[string]string) (*model.GitOpsWorkspace, error) {
	if len(changes) == 0 || len(changes) > maxRemoteFiles || revision == 0 {
		return nil, ErrInvalidRequest
	}
	return s.mutate(ctx, id, owner, false, func(e *workspaceChange) error {
		if e.ws.Revision != revision {
			return ErrRevisionConflict
		}
		names := map[string]string{}
		for p := range e.files {
			names[strings.ToLower(p)] = p
		}
		count := 0
		for p, value := range changes {
			key := strings.ToLower(p)
			if !ValidRemotePath(p) || names[key] != "" && names[key] != p {
				return ErrInvalidPath
			}
			names[key] = p
			if err := ValidateRemoteText(value); err != nil {
				return err
			}
			f := e.files[p]
			if f == nil {
				f = &model.GitOpsWorkspaceFile{Path: p}
				e.files[p] = f
			} else if f.Content == value {
				continue
			}
			f.Content = value
			f.Staged = false
			count++
		}
		if count == 0 {
			e.unchanged = true
		}
		return nil
	})
}
