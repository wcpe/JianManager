package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// Checkout 只切换干净的工作区，防止抹掉暂存、未暂存草稿或尚未推送的提交。
func (s *WorkspaceService) Checkout(ctx context.Context, id, ownerID uint, branch, commit string) (*model.GitOpsWorkspace, error) {
	if (branch == "") == (commit == "") {
		return nil, ErrInvalidRequest
	}
	return s.mutate(ctx, id, ownerID, false, func(edit *workspaceChange) error {
		ws := edit.ws
		if edit.files.state() != "ready" || ws.HeadCommit != ws.BaseCommit || ws.BranchPending {
			return ErrWorkspaceBusy
		}
		var head RemoteRevision
		var err error
		if branch != "" {
			head, err = s.remote.RemoteHead(ctx, edit.src, branch)
			ws.Branch = branch
		} else {
			head, err = s.remote.RemoteCommit(ctx, edit.src, commit)
		}
		if err != nil {
			return err
		}
		files, err := s.remote.ReadRemoteFiles(ctx, edit.src, head.Commit, head.Tree, nil)
		if err != nil {
			return err
		}
		edit.files = snapshotFiles(files)
		ws.HeadCommit, ws.HeadTree, ws.BaseCommit, ws.BaseTree = head.Commit, head.Tree, head.Commit, head.Tree
		return nil
	})
}

// Branches 为工作区列出同一绑定仓库的一页分支。
func (s *WorkspaceService) Branches(ctx context.Context, id, ownerID uint, page int) (BranchPage, error) {
	_, src, err := s.boundWorkspace(ctx, id, ownerID)
	if err != nil {
		return BranchPage{}, err
	}
	return s.remote.RemoteBranches(ctx, *src, page)
}

// CreateBranch 以操作员当前提交创建新分支；原有未提交修改原样带入，绝不自动发布。
func (s *WorkspaceService) CreateBranch(ctx context.Context, id, ownerID uint, branch string) (*model.GitOpsWorkspace, error) {
	return s.mutate(ctx, id, ownerID, false, func(edit *workspaceChange) error {
		ws := edit.ws
		if err := s.remote.CreateRemoteBranch(ctx, edit.src, branch, ws.HeadCommit); err != nil {
			return err
		}
		ws.Branch, ws.BranchPending = branch, false
		ws.BaseCommit, ws.BaseTree = ws.HeadCommit, ws.HeadTree
		return nil
	})
}

func (edit *workspaceChange) recordCommit(parent string, v RemoteRevision, message string) *model.GitOpsWorkspaceCommit {
	row := &model.GitOpsWorkspaceCommit{WorkspaceID: edit.ws.ID, AuthorID: edit.ws.OwnerID, Commit: v.Commit, Tree: v.Tree, Parent: parent, Message: message, Revision: edit.ws.Revision + 1}
	edit.commits = append(edit.commits, row)
	return row
}

// Commit 在分支不移动的前提下创建单父对象。相同请求的重试返回上次回执，不把新暂存项误提交。
func (s *WorkspaceService) Commit(ctx context.Context, id, ownerID uint, message, expectedHead string) (*model.GitOpsWorkspaceCommit, error) {
	if strings.TrimSpace(message) == "" || len(message) > 512 || !objectID.MatchString(expectedHead) {
		return nil, ErrInvalidRequest
	}
	if err := ValidateRemoteText(message); err != nil {
		return nil, err
	}
	var out *model.GitOpsWorkspaceCommit
	_, err := s.mutate(ctx, id, ownerID, false, func(edit *workspaceChange) error {
		ws := edit.ws
		if ws.HeadCommit != expectedHead {
			var previous model.GitOpsWorkspaceCommit
			err := s.db.WithContext(ctx).Where("workspace_id = ? AND author_id = ? AND commit_sha = ? AND parent_sha = ?", id, ownerID, ws.HeadCommit, expectedHead).Take(&previous).Error
			if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && previous.Message != message) {
				return ErrRevisionConflict
			}
			if err != nil {
				return err
			}
			edit.unchanged, out = true, &previous
			return nil
		}
		changes := make(map[string]string)
		for name, f := range edit.files {
			if f.Staged && fileChanged(f) {
				changes[name] = f.Content
			}
		}
		if len(changes) == 0 {
			return ErrInvalidRequest
		}
		// 先在操作私有副本上计算提交后基线，不能用未暂存的缩减抵消其大小。
		for name := range changes {
			f := edit.files[name]
			f.BaseContent, f.BaseExists, f.Staged = f.Content, true, false
		}
		if err := edit.files.checkBudget(); err != nil {
			return err
		}
		v, err := s.remote.CreateRemoteCommit(ctx, edit.src, RemoteRevision{Commit: ws.HeadCommit, Tree: ws.HeadTree}, message, changes)
		if err != nil {
			return err
		}
		out = edit.recordCommit(ws.HeadCommit, v, message)
		raw, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		out.ChangedFiles = string(raw)
		out.SnapshotDigest = ManifestDigest(raw)
		ws.HeadCommit, ws.HeadTree = v.Commit, v.Tree
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Push 对导入草稿仅允许首次创建分支；已有分支必须从上次同步头快进，绝不退化为创建或强推。
func (s *WorkspaceService) Push(ctx context.Context, id, ownerID uint, expectedHead string) (*model.GitOpsWorkspace, error) {
	return s.mutate(ctx, id, ownerID, false, func(edit *workspaceChange) error {
		ws := edit.ws
		if ws.HeadCommit != expectedHead {
			return ErrRevisionConflict
		}
		if ws.BranchPending {
			if err := s.remote.CreateRemoteBranch(ctx, edit.src, ws.Branch, ws.HeadCommit); err != nil {
				return err
			}
			ws.BranchPending = false
		} else {
			err := s.remote.UpdateRemoteBranch(ctx, edit.src, ws.Branch, ws.BaseCommit, ws.HeadCommit)
			if errors.Is(err, ErrRevisionConflict) && ws.BaseCommit != ws.HeadCommit {
				// 上个请求可能已移动远端指针但回执丢失。只接受精确等于目标的头，不再次写入。
				err = s.remote.UpdateRemoteBranch(ctx, edit.src, ws.Branch, ws.HeadCommit, ws.HeadCommit)
			}
			if err != nil {
				return err
			}
			if ws.BaseCommit == ws.HeadCommit {
				edit.unchanged = true
				return nil
			}
		}
		ws.BaseCommit, ws.BaseTree = ws.HeadCommit, ws.HeadTree
		return nil
	})
}

// History 以实际提交为起点，按单父链读取有界历史；本地账本不充当仓库历史。
func (s *WorkspaceService) History(ctx context.Context, id, ownerID uint, commit string, limit int) ([]RemoteCommitInfo, error) {
	ws, src, err := s.boundWorkspace(ctx, id, ownerID)
	if err != nil {
		return nil, err
	}
	if commit == "" {
		commit = ws.HeadCommit
	}
	return s.remote.RemoteHistory(ctx, *src, commit, limit)
}
