package gitops

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io/fs"
	"path"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type gitTreeEntry struct {
	gitObject
	Path string `json:"path"`
	Type string `json:"type"`
	Mode string `json:"mode"`
	Size *int64 `json:"size"`
}

type gitTreeIndex map[string]gitTreeEntry

func (r *remoteSession) tree(sha string) (gitTreeIndex, error) {
	var listing struct {
		gitObject
		Truncated *bool          `json:"truncated"`
		Tree      []gitTreeEntry `json:"tree"`
	}
	if err := r.read("trees/"+sha+"?recursive=1", &listing); err != nil {
		return nil, err
	}
	if listing.SHA != sha || listing.Truncated == nil || listing.Tree == nil {
		return nil, errInvalidResponse
	}
	if *listing.Truncated || len(listing.Tree) > 10000 {
		return nil, ErrPayloadTooLarge
	}
	index := make(gitTreeIndex, len(listing.Tree))
	for _, item := range listing.Tree {
		if !fs.ValidPath(item.Path) || item.Path == "." {
			return nil, ErrInvalidPath
		}
		if _, duplicate := index[item.Path]; duplicate || !objectID.MatchString(item.SHA) {
			return nil, errInvalidResponse
		}
		switch item.Type + ":" + item.Mode {
		case "tree:040000", "commit:160000", "blob:120000", "blob:100755", "blob:100644":
		default:
			return nil, errInvalidResponse
		}
		index[item.Path] = item
	}
	return index, nil
}

func (index gitTreeIndex) regularPath(name string) bool {
	if item, exists := index[name]; exists && item.Mode != "100644" {
		return false
	}
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		// 自定义世界名无法单从路径认出，目录内存在世界元数据时同样拒绝。
		if _, world := index[path.Join(dir, "level.dat")]; world {
			return false
		}
		if dir == "." {
			break
		}
		if parent, exists := index[dir]; exists && parent.Type != "tree" {
			return false
		}
	}
	return true
}

// 仅用于核对 Git 对象身份，此处的算法和前缀由 Git 对象格式指定。
func gitBlobID(content string) string {
	return fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(content), content))))
}

func (r *remoteSession) blob(item gitTreeEntry) (string, error) {
	var b struct {
		gitObject
		Size      *int64  `json:"size"`
		Encoding  string  `json:"encoding"`
		Content   *string `json:"content"`
		Truncated bool    `json:"truncated"`
	}
	if err := r.read("blobs/"+item.SHA, &b); err != nil {
		return "", err
	}
	if b.Truncated {
		return "", ErrPayloadTooLarge
	}
	if b.SHA != item.SHA || b.Size == nil || *b.Size != *item.Size || b.Encoding != "base64" || b.Content == nil {
		return "", errInvalidResponse
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(*b.Content)
	if err != nil || int64(len(raw)) != *item.Size {
		return "", errInvalidResponse
	}
	text := string(raw)
	if gitBlobID(text) != item.SHA {
		return "", errInvalidResponse
	}
	if err := ValidateRemoteText(text); err != nil {
		return "", err
	}
	return text, nil
}

func (r *remoteSession) files(want RemoteRevision, selectPath func(string) bool) (map[string]string, error) {
	if !objectID.MatchString(want.Tree) {
		return nil, ErrInvalidRequest
	}
	commit, err := r.commit(want.Commit)
	if err != nil {
		return nil, err
	}
	if commit.Tree.SHA != want.Tree {
		return nil, ErrSourceChanged
	}
	index, err := r.tree(want.Tree)
	if err != nil {
		return nil, err
	}
	// 在首次下载之前完成整批准入和预算检查。业务选择器只能收窄范围，不能授权特殊文件。
	var selected []gitTreeEntry
	var total int64
	for name, item := range index {
		if item.Type == "tree" || (selectPath != nil && !selectPath(name)) {
			continue
		}
		if !ValidRemotePath(name) || !index.regularPath(name) {
			if selectPath != nil {
				return nil, ErrInvalidPath
			}
			continue
		}
		if item.Size == nil || *item.Size < 0 {
			return nil, errInvalidResponse
		}
		if *item.Size > maxRemoteFileSize || total+*item.Size > maxRemoteBytes || len(selected) >= maxRemoteFiles {
			return nil, ErrPayloadTooLarge
		}
		total += *item.Size
		selected = append(selected, item)
	}
	out := make(map[string]string, len(selected))
	for _, item := range selected {
		text, err := r.blob(item)
		if err != nil {
			return nil, err
		}
		out[item.Path] = text
	}
	return out, nil
}

// ReadRemoteFiles 读取给定提交和根树的不可变文本快照；空选择器仅取准入路径上的常规文本。
func (s *Service) ReadRemoteFiles(ctx context.Context, source model.GitOpsSource, commit, tree string, selectPath func(string) bool) (map[string]string, error) {
	return withRemote(ctx, s, source, func(r *remoteSession) (map[string]string, error) {
		return r.files(RemoteRevision{Commit: commit, Tree: tree}, selectPath)
	})
}

// ReadImportFiles 导入要求源仍指向预览版本，不能把最近一次后台观测当作当前分支头。
func (s *Service) ReadImportFiles(ctx context.Context, source model.GitOpsSource, selectPath func(string) bool) (map[string]string, error) {
	return withRemote(ctx, s, source, func(r *remoteSession) (map[string]string, error) {
		r.trackObservation = true
		want := RemoteRevision{Commit: source.Commit, Tree: source.Tree}
		if source.Commit != r.src.Commit || source.Tree != r.src.Tree || !objectID.MatchString(source.Commit) || !objectID.MatchString(source.Tree) {
			return nil, ErrSourceChanged
		}
		verify := func() error {
			head, _, err := r.branch(r.src.Branch)
			if err != nil {
				return err
			}
			if head != want {
				return ErrSourceChanged
			}
			return nil
		}
		if err := verify(); err != nil {
			return nil, err
		}
		files, err := r.files(want, selectPath)
		if err != nil {
			return nil, err
		}
		if err := r.checkSource(); err != nil {
			return nil, err
		}
		return files, verify()
	})
}
