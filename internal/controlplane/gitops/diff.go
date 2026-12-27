package gitops

import (
	"context"
	"sort"
)

// DiffSummary 是经过受管文本校验的差异，按文件路径稳定排序。
type DiffSummary struct {
	Changed  int64      `json:"changed"`
	Staged   int64      `json:"staged"`
	Unstaged int64      `json:"unstaged"`
	Items    []DiffItem `json:"items"`
}

// DiffItem 用变更类型区分空文件与未创建的路径。
type DiffItem struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Before string `json:"before"`
	After  string `json:"after"`
	Staged bool   `json:"staged"`
}

// DiffSummary 供暂存、取消暂存及丢弃操作返回最新工作区差异。
func (s *WorkspaceService) DiffSummary(ctx context.Context, id, ownerID uint) (DiffSummary, error) {
	return s.Diff(ctx, id, ownerID, "", "", "")
}

// Diff 不传提交时查看草稿，传入一对完整提交标识时从同一绑定仓库读取两个不可变快照。
func (s *WorkspaceService) Diff(ctx context.Context, id, ownerID uint, base, target, name string) (DiffSummary, error) {
	if name != "" && !ValidRemotePath(name) {
		return DiffSummary{}, ErrInvalidPath
	}
	if (base == "") != (target == "") {
		return DiffSummary{}, ErrInvalidRequest
	}
	_, src, err := s.boundWorkspace(ctx, id, ownerID)
	if err != nil {
		return DiffSummary{}, err
	}
	out := DiffSummary{Items: make([]DiffItem, 0)}
	if base == "" {
		files, err := s.fileRows(ctx, id, name)
		if err != nil {
			return DiffSummary{}, err
		}
		for _, file := range files {
			if !fileChanged(&file) {
				continue
			}
			kind := "modified"
			if !file.BaseExists {
				kind = "added"
			}
			out.Items = append(out.Items, DiffItem{Path: file.Path, Before: file.BaseContent, After: file.Content, Staged: file.Staged, Kind: kind})
			if file.Staged {
				out.Staged++
			} else {
				out.Unstaged++
			}
		}
	} else {
		var selectPath func(string) bool
		if name != "" {
			selectPath = func(p string) bool { return name == p }
		}
		read := func(commit string) (map[string]string, error) {
			v, err := s.remote.RemoteCommit(ctx, *src, commit)
			if err != nil {
				return nil, err
			}
			return s.remote.ReadRemoteFiles(ctx, *src, v.Commit, v.Tree, selectPath)
		}
		before, err := read(base)
		if err != nil {
			return DiffSummary{}, err
		}
		after, err := read(target)
		if err != nil {
			return DiffSummary{}, err
		}
		for p, text := range before {
			newText, exists := after[p]
			if exists && newText == text {
				continue
			}
			kind := "modified"
			if !exists {
				kind = "deleted"
			}
			out.Items = append(out.Items, DiffItem{Path: p, Kind: kind, Before: text, After: newText})
		}
		for p, text := range after {
			if _, exists := before[p]; !exists {
				out.Items = append(out.Items, DiffItem{Path: p, Kind: "added", After: text})
			}
		}
		sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].Path < out.Items[j].Path })
	}
	out.Changed = int64(len(out.Items))
	return out, nil
}
