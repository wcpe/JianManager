package gitops

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type workspaceFiles map[string]*model.GitOpsWorkspaceFile

type workspaceChange struct {
	ws        *model.GitOpsWorkspace
	src       model.GitOpsSource
	files     workspaceFiles
	commits   []*model.GitOpsWorkspaceCommit
	conflicts []model.GitOpsWorkspaceConflict
	unchanged bool
}

func snapshotFiles(files map[string]string) workspaceFiles {
	out := make(workspaceFiles, len(files))
	for name, text := range files {
		out[name] = &model.GitOpsWorkspaceFile{Path: name, Content: text, BaseContent: text, BaseExists: true}
	}
	return out
}

func fileChanged(f *model.GitOpsWorkspaceFile) bool {
	return !f.BaseExists || f.Content != f.BaseContent
}

func (files workspaceFiles) state() string {
	for _, f := range files {
		if fileChanged(f) {
			return "dirty"
		}
	}
	return "ready"
}

func (files workspaceFiles) checkBudget() error {
	if len(files) > maxRemoteFiles {
		return ErrPayloadTooLarge
	}
	var total, base int
	for _, f := range files {
		total += len(f.Content)
		base += len(f.BaseContent)
		if total > maxRemoteBytes || base > maxRemoteBytes {
			return ErrPayloadTooLarge
		}
	}
	return nil
}

func (s *WorkspaceService) fileRows(ctx context.Context, id uint, name string) ([]model.GitOpsWorkspaceFile, error) {
	q := s.db.WithContext(ctx).Where("workspace_id = ?", id)
	if name != "" {
		q = q.Where("path = ?", name)
	}
	var out []model.GitOpsWorkspaceFile
	if err := q.Order("path ASC").Limit(maxRemoteFiles + 1).Find(&out).Error; err != nil {
		return nil, err
	}
	var total, base int
	for i := range out {
		f := &out[i]
		if !ValidRemotePath(f.Path) {
			return nil, ErrInvalidPath
		}
		total += len(f.Content)
		base += len(f.BaseContent)
		if len(out) > maxRemoteFiles || total > maxRemoteBytes || base > maxRemoteBytes {
			return nil, ErrPayloadTooLarge
		}
		if err := ValidateRemoteText(f.Content); err != nil {
			return nil, err
		}
		if err := ValidateRemoteText(f.BaseContent); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Files 读取操作员自己的草稿，不透传旧库中不符合准入规则的正文。
func (s *WorkspaceService) Files(ctx context.Context, id, ownerID uint, name string) ([]model.GitOpsWorkspaceFile, error) {
	if name != "" && !ValidRemotePath(name) {
		return nil, ErrInvalidPath
	}
	if _, err := s.workspace(ctx, id, ownerID); err != nil {
		return nil, err
	}
	return s.fileRows(ctx, id, name)
}

// 同一操作员的同一工作区只允许一个写操作。原子占位完成后不持共享锁；所有网络调用均在事务外，最终再做修订条件写。
func (s *WorkspaceService) mutate(ctx context.Context, id, ownerID uint, allowConflict bool, action func(*workspaceChange) error) (*model.GitOpsWorkspace, error) {
	key := [2]uint{ownerID, id}
	if _, busy := s.inflight.LoadOrStore(key, struct{}{}); busy {
		return nil, ErrWorkspaceBusy
	}
	defer s.inflight.Delete(key)
	ws, src, err := s.boundWorkspace(ctx, id, ownerID)
	if err != nil {
		return nil, err
	}
	if !allowConflict && ws.State == "conflict" {
		return nil, ErrMergeConflict
	}
	rows, err := s.fileRows(ctx, id, "")
	if err != nil {
		return nil, err
	}
	edit := &workspaceChange{ws: ws, src: *src, files: make(workspaceFiles, len(rows))}
	for _, row := range rows {
		edit.files[row.Path] = &row
	}
	if err := action(edit); err != nil {
		return nil, err
	}
	if edit.unchanged {
		return ws, nil
	}
	if err := edit.files.checkBudget(); err != nil {
		return nil, err
	}
	if ws.RebaseCommit != "" {
		ws.State = "conflict"
	} else {
		ws.State = edit.files.state()
	}
	ws.Revision++
	ws.UpdatedAt = time.Now().UTC()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := checkWorkspaceSource(tx, ws); err != nil {
			return err
		}
		result := tx.Model(&model.GitOpsWorkspace{}).Where("id = ? AND owner_id = ? AND revision = ?", id, ownerID, ws.Revision-1).
			Select("Branch", "BranchPending", "HeadCommit", "HeadTree", "BaseCommit", "BaseTree", "RebaseCommit", "RebaseTree", "RebaseProgress", "State", "Revision", "UpdatedAt").Updates(ws)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrRevisionConflict
		}
		if err := saveWorkspaceFiles(tx, ws, rows, edit.files); err != nil {
			return err
		}
		for _, commit := range edit.commits {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(commit).Error; err != nil {
				return err
			}
		}
		if edit.conflicts != nil {
			if err := tx.Where("workspace_id = ?", id).Delete(&model.GitOpsWorkspaceConflict{}).Error; err != nil {
				return err
			}
			for i := range edit.conflicts {
				if err := tx.Create(&edit.conflicts[i]).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ws, nil
}

// 替换快照时按路径复用已有行，避免旧文件的修订在分支切换后重新从一开始。
func saveWorkspaceFiles(tx *gorm.DB, ws *model.GitOpsWorkspace, old []model.GitOpsWorkspaceFile, files workspaceFiles) error {
	for _, prev := range old {
		next, exists := files[prev.Path]
		if !exists {
			if err := tx.Where("workspace_id = ? AND id = ?", ws.ID, prev.ID).Delete(&model.GitOpsWorkspaceFile{}).Error; err != nil {
				return err
			}
			continue
		}
		next.ID, next.WorkspaceID, next.CreatedAt = prev.ID, ws.ID, prev.CreatedAt
		if next.Revision != 0 && *next == prev {
			continue
		}
		next.Revision = max(prev.Revision+1, ws.Revision)
		res := tx.Model(&model.GitOpsWorkspaceFile{}).Where("workspace_id = ? AND id = ? AND revision = ?", ws.ID, prev.ID, prev.Revision).
			Select("Content", "BaseContent", "BaseExists", "Revision", "Staged").Updates(next)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrRevisionConflict
		}
	}
	for _, next := range files {
		if next.ID != 0 {
			continue
		}
		next.WorkspaceID, next.Revision = ws.ID, max(uint64(1), ws.Revision-1)
		if err := tx.Create(next).Error; err != nil {
			return err
		}
	}
	return nil
}

// WriteFile 只接受当前文件修订；编辑已暂存文件后须重新暂存，防止未确认文本被提交。
func (s *WorkspaceService) WriteFile(ctx context.Context, id, ownerID uint, name, content string, revision uint64) (*model.GitOpsWorkspaceFile, error) {
	if !ValidRemotePath(name) {
		return nil, ErrInvalidPath
	}
	if err := ValidateRemoteText(content); err != nil {
		return nil, err
	}
	var file *model.GitOpsWorkspaceFile
	_, err := s.mutate(ctx, id, ownerID, false, func(edit *workspaceChange) error {
		file = edit.files[name]
		if file == nil {
			file = &model.GitOpsWorkspaceFile{Path: name}
			edit.files[name] = file
		}
		if file.Revision != revision {
			return ErrRevisionConflict
		}
		file.Content, file.Staged = content, false
		return nil
	})
	if err != nil {
		return nil, err
	}
	return file, nil
}

func (s *WorkspaceService) changeSelection(ctx context.Context, id, ownerID uint, paths []string, fn func(workspaceFiles, *model.GitOpsWorkspaceFile)) error {
	if len(paths) == 0 || len(paths) > maxRemoteFiles {
		return ErrInvalidRequest
	}
	_, err := s.mutate(ctx, id, ownerID, false, func(edit *workspaceChange) error {
		seen := make(map[string]bool, len(paths))
		for _, name := range paths {
			if !ValidRemotePath(name) {
				return ErrInvalidPath
			}
			if seen[name] {
				return ErrInvalidRequest
			}
			seen[name] = true
			file := edit.files[name]
			if file == nil {
				return ErrNotFound
			}
			fn(edit.files, file)
		}
		return nil
	})
	return err
}

// Stage 将指定的变更作为下一次提交的候选。
func (s *WorkspaceService) Stage(ctx context.Context, id, ownerID uint, paths []string) error {
	return s.changeSelection(ctx, id, ownerID, paths, func(_ workspaceFiles, f *model.GitOpsWorkspaceFile) { f.Staged = fileChanged(f) })
}

// Unstage 放弃暂存但保留草稿。
func (s *WorkspaceService) Unstage(ctx context.Context, id, ownerID uint, paths []string) error {
	return s.changeSelection(ctx, id, ownerID, paths, func(_ workspaceFiles, f *model.GitOpsWorkspaceFile) { f.Staged = false })
}

// Discard 明确确认后才恢复基线，新建文件和原有空文件分别处理。
func (s *WorkspaceService) Discard(ctx context.Context, id, ownerID uint, paths []string, confirm bool) error {
	if !confirm {
		return ErrInvalidRequest
	}
	return s.changeSelection(ctx, id, ownerID, paths, func(files workspaceFiles, f *model.GitOpsWorkspaceFile) {
		if !f.BaseExists {
			delete(files, f.Path)
			return
		}
		f.Content, f.Staged = f.BaseContent, false
	})
}
