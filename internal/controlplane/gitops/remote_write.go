package gitops

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var writeTokenPattern = regexp.MustCompile(`^JM_GITOPS_WRITE_TOKEN_[1-9][0-9]*$`)

// 单例源每次重绑都会增加修订号。写授权由部署方按修订独立提供，不能由浏览器传入或沿用旧版本。
func (r *remoteSession) writeEnv() string {
	return "JM_GITOPS_WRITE_TOKEN_" + strconv.FormatUint(r.src.Revision, 10)
}

func (r *remoteSession) write(method, endpoint string, payload, dest any) error {
	if err := r.checkSource(); err != nil {
		return err
	}
	_, err := r.svc.github.request(r.ctx, r.src.Owner, r.src.Repo, r.writeEnv(), method, "/git/"+endpoint, payload, dest)
	return err
}

type gitTreeChange struct {
	Path    string `json:"path"`
	Mode    string `json:"mode"`
	Type    string `json:"type"`
	Content string `json:"content"`
}

func remoteChanges(changes map[string]string) ([]gitTreeChange, error) {
	if len(changes) == 0 {
		return nil, ErrInvalidRequest
	}
	if len(changes) > maxRemoteFiles {
		return nil, ErrPayloadTooLarge
	}
	var total int
	entries := make([]gitTreeChange, 0, len(changes))
	for name, text := range changes {
		if !ValidRemotePath(name) {
			return nil, ErrInvalidPath
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, overlap := changes[dir]; overlap {
				return nil, ErrInvalidPath
			}
		}
		if err := ValidateRemoteText(text); err != nil {
			return nil, err
		}
		total += len(text)
		if total > maxRemoteBytes {
			return nil, ErrPayloadTooLarge
		}
		entries = append(entries, gitTreeChange{Path: name, Mode: "100644", Type: "blob", Content: text})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

// 递归树包含目录本身，子文件变更会使目录标识变化，所以只逐项核对叶子对象及其模式。
func verifyRemoteChanges(base, result gitTreeIndex, changes map[string]string) error {
	for name, text := range changes {
		item, ok := result[name]
		if !ok || !result.regularPath(name) || item.SHA != gitBlobID(text) || item.Size == nil || *item.Size != int64(len(text)) {
			return errInvalidResponse
		}
	}
	for name, before := range base {
		if _, modified := changes[name]; modified {
			continue
		}
		after, exists := result[name]
		if !exists || after.Mode != before.Mode || (before.Type != "tree" && before.SHA != after.SHA) {
			return errInvalidResponse
		}
	}
	for name, item := range result {
		_, old := base[name]
		_, added := changes[name]
		if !old && !added && item.Type != "tree" {
			return errInvalidResponse
		}
	}
	return nil
}

func (r *remoteSession) createTree(parent RemoteRevision, changes map[string]string, entries []gitTreeChange) (string, error) {
	c, err := r.commit(parent.Commit)
	if err != nil {
		return "", err
	}
	if c.Tree.SHA != parent.Tree {
		return "", ErrSourceChanged
	}
	base, err := r.tree(parent.Tree)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if !base.regularPath(entry.Path) {
			return "", ErrInvalidPath
		}
	}
	var tree struct {
		gitObject
		Truncated bool `json:"truncated"`
	}
	// 只向基树提交增量，未管理的文件（包括二进制文件）不下载、不重建。
	payload := map[string]any{"base_tree": parent.Tree, "tree": entries}
	if err := r.write(http.MethodPost, "trees", payload, &tree); err != nil {
		return "", err
	}
	if tree.Truncated {
		return "", ErrPayloadTooLarge
	}
	if !objectID.MatchString(tree.SHA) || tree.SHA == parent.Tree {
		return "", errInvalidResponse
	}
	if err := r.checkSource(); err != nil {
		return "", err
	}
	result, err := r.tree(tree.SHA)
	if err != nil {
		return "", err
	}
	return tree.SHA, verifyRemoteChanges(base, result, changes)
}

// CreateRemoteCommit 创建真实单父提交对象，但不移动分支；只有后续显式推送才能对外发布。
func (s *Service) CreateRemoteCommit(ctx context.Context, source model.GitOpsSource, parent RemoteRevision, message string, changes map[string]string) (RemoteRevision, error) {
	if strings.TrimSpace(message) == "" || len(message) > 512 || !objectID.MatchString(parent.Tree) || !objectID.MatchString(parent.Commit) {
		return RemoteRevision{}, ErrInvalidRequest
	}
	if err := ValidateRemoteText(message); err != nil {
		return RemoteRevision{}, err
	}
	entries, err := remoteChanges(changes)
	if err != nil {
		return RemoteRevision{}, err
	}
	return withRemote(ctx, s, source, func(r *remoteSession) (RemoteRevision, error) {
		if _, err := resolve(r.writeEnv(), writeTokenPattern); err != nil {
			return RemoteRevision{}, err
		}
		tree, err := r.createTree(parent, changes, entries)
		if err != nil {
			return RemoteRevision{}, err
		}
		var created gitCommit
		payload := map[string]any{"message": message, "tree": tree, "parents": []string{parent.Commit}}
		if err := r.write(http.MethodPost, "commits", payload, &created); err != nil {
			return RemoteRevision{}, err
		}
		if !objectID.MatchString(created.SHA) || created.SHA == parent.Commit || created.Tree.SHA != tree ||
			len(created.Parents) != 1 || created.Parents[0].SHA != parent.Commit {
			return RemoteRevision{}, errInvalidResponse
		}
		return created.revision(), nil
	})
}

// CreateRemoteBranch 只创建新分支，引用已存在时绝不回退到更新操作。
func (s *Service) CreateRemoteBranch(ctx context.Context, source model.GitOpsSource, branch, commit string) error {
	return s.changeRemoteBranch(ctx, source, branch, "", commit)
}

// UpdateRemoteBranch 仅允许从已知分支头快进，禁止空期望头降级为创建分支。
func (s *Service) UpdateRemoteBranch(ctx context.Context, source model.GitOpsSource, branch, expectedHead, commit string) error {
	if !objectID.MatchString(expectedHead) {
		return ErrInvalidRequest
	}
	return s.changeRemoteBranch(ctx, source, branch, expectedHead, commit)
}

func (s *Service) changeRemoteBranch(ctx context.Context, source model.GitOpsSource, branch, expectedHead, commit string) error {
	if !validBranch(branch) || !objectID.MatchString(commit) {
		return ErrInvalidRequest
	}
	if strings.EqualFold(branch, "main") || strings.EqualFold(branch, "master") {
		return ErrBranchProtected
	}
	_, err := withRemote(ctx, s, source, func(r *remoteSession) (struct{}, error) {
		if _, err := resolve(r.writeEnv(), writeTokenPattern); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, r.changeRef(branch, expectedHead, commit)
	})
	return err
}

func (r *remoteSession) changeRef(branch, expectedHead, commit string) error {
	ref := "refs/heads/" + branch
	method, endpoint := http.MethodPost, "refs"
	payload := map[string]any{"ref": ref, "sha": commit}
	if expectedHead == "" {
		c, err := r.commit(commit)
		if err != nil {
			return err
		}
		if len(c.Parents) > 1 {
			return ErrMergeConflict
		}
	} else {
		if _, err := r.history(commit, expectedHead, maxRemoteHistory); err != nil {
			return err
		}
		// 尽量贴近写入时刻复核远端头；其后的并发竞争仍由上游非强制更新兜底。
		head, protected, err := r.branch(branch)
		if err != nil {
			return err
		}
		if protected == nil {
			return errInvalidResponse
		}
		if *protected {
			return ErrBranchProtected
		}
		if head.Commit != expectedHead {
			return ErrRevisionConflict
		}
		if commit == expectedHead {
			return nil
		}
		method, endpoint = http.MethodPatch, "refs/heads/"+url.PathEscape(branch)
		payload = map[string]any{"sha": commit, "force": false}
	}
	var result struct {
		Ref    string `json:"ref"`
		Object struct {
			gitObject
			Type string `json:"type"`
		} `json:"object"`
	}
	if err := r.write(method, endpoint, payload, &result); err != nil {
		return err
	}
	if result.Ref != ref || result.Object.Type != "commit" || result.Object.SHA != commit {
		return errInvalidResponse
	}
	return nil
}
