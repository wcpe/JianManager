package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 进度只保存下一个待重放位置及已创建的中间提交，不另复制正文或密钥。
type rebaseProgress struct {
	Next int            `json:"next"`
	Head RemoteRevision `json:"head"`
}

func (s *WorkspaceService) localChain(ctx context.Context, ws *model.GitOpsWorkspace) ([]model.GitOpsWorkspaceCommit, error) {
	var chain []model.GitOpsWorkspaceCommit
	for sha := ws.HeadCommit; sha != ws.BaseCommit; {
		if len(chain) >= maxRemoteHistory {
			return nil, ErrPayloadTooLarge
		}
		var row model.GitOpsWorkspaceCommit
		err := s.db.WithContext(ctx).Where("workspace_id = ? AND author_id = ? AND commit_sha = ?", ws.ID, ws.OwnerID, sha).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRevisionConflict
		}
		if err != nil {
			return nil, err
		}
		if !objectID.MatchString(row.Parent) || !objectID.MatchString(row.Tree) {
			return nil, ErrRevisionConflict
		}
		chain = append(chain, row)
		sha = row.Parent
	}
	slices.Reverse(chain)
	return chain, nil
}

// 只重放本地本次修改的路径，未选择项一律继承目标树。相同修改自动合并，双边不同修改必须裁决。
func mergeWorkspaceFiles(ws *model.GitOpsWorkspace, base, ours, theirs map[string]string, resolved map[string]model.GitOpsWorkspaceConflict) (map[string]string, []model.GitOpsWorkspaceConflict, error) {
	changes := make(map[string]string)
	var conflicts []model.GitOpsWorkspaceConflict
	for _, name := range slices.Sorted(maps.Keys(ours)) {
		local := ours[name]
		before, hadBase := base[name]
		remote, exists := theirs[name]
		if (hadBase && before == local) || (exists && local == remote) {
			continue
		}
		if hadBase == exists && before == remote {
			changes[name] = local
			continue
		}
		if choice, ok := resolved[name]; ok {
			if choice.BaseContent != before || choice.Ours != local || choice.Theirs != remote || !choice.Resolved {
				return nil, nil, ErrRevisionConflict
			}
			if !exists || choice.Content != remote {
				changes[name] = choice.Content
			}
			delete(resolved, name)
			continue
		}
		conflicts = append(conflicts, model.GitOpsWorkspaceConflict{WorkspaceID: ws.ID, Path: name, BaseContent: before, Ours: local, Theirs: remote, Revision: ws.Revision + 1})
	}
	if len(resolved) > 0 {
		return nil, nil, ErrRevisionConflict
	}
	return changes, conflicts, nil
}

func (edit *workspaceChange) clearRebase() {
	edit.ws.RebaseCommit, edit.ws.RebaseTree, edit.ws.RebaseProgress = "", "", ""
	edit.conflicts = []model.GitOpsWorkspaceConflict{}
}

func (edit *workspaceChange) pauseRebase(target RemoteRevision, progress rebaseProgress, conflicts []model.GitOpsWorkspaceConflict) error {
	encoded, err := json.Marshal(progress)
	if err != nil {
		return ErrInternal
	}
	edit.ws.RebaseCommit, edit.ws.RebaseTree, edit.ws.RebaseProgress = target.Commit, target.Tree, string(encoded)
	edit.conflicts = conflicts
	return nil
}

// Rebase 以本次远端头为不动基线逐个重放尚未推送的提交，最后才合入草稿。任何失败都保留上一轮可恢复状态。
func (s *WorkspaceService) Rebase(ctx context.Context, id, ownerID uint, onto string) (*model.GitOpsWorkspace, error) {
	if onto != "" && !objectID.MatchString(onto) {
		return nil, ErrInvalidRequest
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return s.mutate(ctx, id, ownerID, true, func(edit *workspaceChange) error {
		ws := edit.ws
		if ws.BranchPending {
			return ErrWorkspaceBusy
		}
		target, err := s.remote.RemoteHead(ctx, edit.src, ws.Branch)
		if err != nil {
			return err
		}
		if onto != "" && onto != target.Commit {
			return ErrRevisionConflict
		}
		progress := rebaseProgress{Head: target}
		resolved := make(map[string]model.GitOpsWorkspaceConflict)
		if ws.State == "conflict" {
			if ws.RebaseCommit != target.Commit || ws.RebaseTree != target.Tree {
				return ErrRevisionConflict
			}
			if json.Unmarshal([]byte(ws.RebaseProgress), &progress) != nil || progress.Next < 0 {
				return ErrInternal
			}
			rows, err := s.Conflicts(ctx, id, ownerID)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return ErrRevisionConflict
			}
			for _, row := range rows {
				if !row.Resolved {
					return ErrMergeConflict
				}
				resolved[row.Path] = row
			}
		} else if target.Commit == ws.BaseCommit {
			if target.Tree != ws.BaseTree {
				return ErrSourceChanged
			}
			edit.unchanged = true
			return nil
		}
		chain, err := s.localChain(ctx, ws)
		if err != nil {
			return err
		}
		if progress.Next > len(chain) {
			return ErrRevisionConflict
		}
		read := func(v RemoteRevision) (map[string]string, error) {
			return s.remote.ReadRemoteFiles(ctx, edit.src, v.Commit, v.Tree, nil)
		}
		current, err := read(progress.Head)
		if err != nil {
			return err
		}
		// 基线保持为原父提交，目标保持为已重放链头；不能把前一步的远端结果当作下一次本地修改的原文。
		if progress.Next < len(chain) {
			baseRef := RemoteRevision{Commit: ws.BaseCommit, Tree: ws.BaseTree}
			if progress.Next > 0 {
				prev := chain[progress.Next-1]
				baseRef = RemoteRevision{Commit: prev.Commit, Tree: prev.Tree}
			}
			base, err := read(baseRef)
			if err != nil {
				return err
			}
			for progress.Next < len(chain) {
				old := chain[progress.Next]
				local, err := read(RemoteRevision{Commit: old.Commit, Tree: old.Tree})
				if err != nil {
					return err
				}
				changes, conflicts, err := mergeWorkspaceFiles(ws, base, local, current, resolved)
				if err != nil {
					return err
				}
				if len(conflicts) > 0 {
					return edit.pauseRebase(target, progress, conflicts)
				}
				if len(changes) > 0 {
					maps.Copy(current, changes)
					if err := snapshotFiles(current).checkBudget(); err != nil {
						return err
					}
					created, err := s.remote.CreateRemoteCommit(ctx, edit.src, progress.Head, old.Message, changes)
					if err != nil {
						return err
					}
					edit.recordCommit(progress.Head.Commit, created, old.Message)
					progress.Head = created
				}
				base = local
				progress.Next++
			}
		}
		base, drafts := make(map[string]string), make(map[string]string)
		for name, file := range edit.files {
			if !fileChanged(file) {
				continue
			}
			if file.BaseExists {
				base[name] = file.BaseContent
			}
			drafts[name] = file.Content
		}
		changes, conflicts, err := mergeWorkspaceFiles(ws, base, drafts, current, resolved)
		if err != nil {
			return err
		}
		if len(conflicts) > 0 {
			return edit.pauseRebase(target, progress, conflicts)
		}
		merged := snapshotFiles(current)
		for name, text := range changes {
			if merged[name] == nil {
				merged[name] = &model.GitOpsWorkspaceFile{Path: name}
			}
			merged[name].Content, merged[name].Staged = text, edit.files[name].Staged
		}
		latest, err := s.remote.RemoteHead(ctx, edit.src, ws.Branch)
		if err != nil {
			return err
		}
		if latest != target {
			return ErrRevisionConflict
		}
		edit.files = merged
		ws.HeadCommit, ws.HeadTree = progress.Head.Commit, progress.Head.Tree
		ws.BaseCommit, ws.BaseTree = target.Commit, target.Tree
		edit.clearRebase()
		return nil
	})
}

// CancelRebase 丢弃当前重放进度和裁决，不移动远端分支，也不改动原草稿或原提交链。
func (s *WorkspaceService) CancelRebase(ctx context.Context, id, ownerID uint) (*model.GitOpsWorkspace, error) {
	return s.mutate(ctx, id, ownerID, true, func(edit *workspaceChange) error {
		if edit.ws.State != "conflict" {
			edit.unchanged = true
			return nil
		}
		edit.clearRebase()
		return nil
	})
}

// Conflicts 仅暴露本人的受管文本，旧库中的敏感内容不作为例外。
func (s *WorkspaceService) Conflicts(ctx context.Context, id, ownerID uint) ([]model.GitOpsWorkspaceConflict, error) {
	if _, err := s.workspace(ctx, id, ownerID); err != nil {
		return nil, err
	}
	var out []model.GitOpsWorkspaceConflict
	if err := s.db.WithContext(ctx).Where("workspace_id = ?", id).Order("path ASC").Limit(maxRemoteFiles + 1).Find(&out).Error; err != nil {
		return nil, err
	}
	if len(out) > maxRemoteFiles {
		return nil, ErrPayloadTooLarge
	}
	var total int
	for _, c := range out {
		if !ValidRemotePath(c.Path) {
			return nil, ErrInvalidPath
		}
		for _, value := range []string{c.BaseContent, c.Ours, c.Theirs, c.Content} {
			total += len(value)
			if total > 4*maxRemoteBytes {
				return nil, ErrPayloadTooLarge
			}
			if err := ValidateRemoteText(value); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// ResolveConflict 仅保存裁决，不自动继续重放，允许操作员在所有冲突处理完后统一确认。
func (s *WorkspaceService) ResolveConflict(ctx context.Context, id, ownerID uint, name, content string, revision uint64) (*model.GitOpsWorkspaceConflict, error) {
	if !ValidRemotePath(name) {
		return nil, ErrInvalidPath
	}
	if err := ValidateRemoteText(content); err != nil {
		return nil, err
	}
	if strings.Contains(content, "<<<<<<<") || strings.Contains(content, ">>>>>>>") || strings.Contains(content, "=======") {
		return nil, ErrMergeConflict
	}
	var out *model.GitOpsWorkspaceConflict
	_, err := s.mutate(ctx, id, ownerID, true, func(edit *workspaceChange) error {
		if edit.ws.State != "conflict" {
			return ErrNotFound
		}
		rows, err := s.Conflicts(ctx, id, ownerID)
		if err != nil {
			return err
		}
		var total int
		for i := range rows {
			if rows[i].Path == name {
				out = &rows[i]
				if out.Revision != revision {
					return ErrRevisionConflict
				}
				out.Content, out.Resolved, out.Revision, out.UpdatedAt = content, true, edit.ws.Revision+1, time.Now().UTC()
			}
			total += len(rows[i].Content)
		}
		if out == nil {
			return ErrNotFound
		}
		if total > maxRemoteBytes {
			return ErrPayloadTooLarge
		}
		edit.conflicts = rows
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
