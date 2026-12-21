package gitops

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 用受控传输保存不可变对象与可移动的分支，测试必须同时经过工作区、真实提供器和数据库。
type workspaceGit struct {
	heads         map[string]string
	parents       map[string]string
	trees         map[string]string
	files         map[string]map[string]string
	posts, pushes int
	fail          string
}

func (g *workspaceGit) advance(branch string, changes map[string]string) string {
	parent := g.heads[branch]
	files := maps.Clone(g.files[g.trees[parent]])
	maps.Copy(files, changes)
	tree := fmt.Sprintf("%040x", len(g.files)+100)
	commit := fmt.Sprintf("%040x", len(g.trees)+200)
	g.files[tree], g.trees[commit], g.parents[commit], g.heads[branch] = files, tree, parent, commit
	return commit
}

func workspaceProvider(t *testing.T) (*WorkspaceService, *workspaceGit) {
	t.Helper()
	g := &workspaceGit{
		heads:   map[string]string{"main": remoteBase, "dev": remoteBase},
		parents: map[string]string{}, trees: map[string]string{remoteBase: remoteTree},
		files: map[string]map[string]string{remoteTree: {"server.properties": "motd=old", "extra.yml": "value: old"}},
	}
	s, _ := remoteFixture(t, func(req *http.Request, route string) *http.Response {
		if g.fail != "" && strings.HasPrefix(route, g.fail) {
			return response(503, "不能泄露上游正文")
		}
		switch {
		case strings.HasPrefix(route, "branches?"):
			return response(200, `[{"name":"main"},{"name":"dev"}]`)
		case strings.HasPrefix(route, "branches/"):
			branch, err := url.PathUnescape(strings.TrimPrefix(route, "branches/"))
			require.NoError(t, err)
			sha := g.heads[branch]
			if sha == "" {
				return response(404, "missing")
			}
			return response(200, fmt.Sprintf(`{"name":%q,"protected":false,"commit":{"sha":%q,"commit":{"tree":{"sha":%q}}}}`, branch, sha, g.trees[sha]))
		case strings.HasPrefix(route, "git/commits/"):
			sha := strings.TrimPrefix(route, "git/commits/")
			if g.trees[sha] == "" {
				return response(404, "missing")
			}
			if g.parents[sha] == "" {
				return response(200, remoteObject(sha, g.trees[sha]))
			}
			return response(200, remoteObject(sha, g.trees[sha], g.parents[sha]))
		case strings.HasPrefix(route, "git/trees/"):
			tree := strings.TrimSuffix(strings.TrimPrefix(route, "git/trees/"), "?recursive=1")
			files, ok := g.files[tree]
			require.True(t, ok)
			var entries []string
			for p, text := range files {
				entries = append(entries, fixtureEntry(p, "100644", text))
			}
			return remoteListing(tree, entries...)
		case strings.HasPrefix(route, "git/blobs/"):
			for _, files := range g.files {
				for _, text := range files {
					if route == "git/blobs/"+fixtureBlobSHA(text) {
						return fixtureBlob(text)
					}
				}
			}
		case route == "git/trees" && req.Method == "POST":
			var body struct {
				Base string                           `json:"base_tree"`
				Tree []struct{ Path, Content string } `json:"tree"`
			}
			require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			files := maps.Clone(g.files[body.Base])
			require.NotNil(t, files)
			for _, change := range body.Tree {
				files[change.Path] = change.Content
			}
			tree := fmt.Sprintf("%040x", len(g.files)+100)
			g.files[tree] = files
			return response(201, fmt.Sprintf(`{"sha":%q}`, tree))
		case route == "git/commits" && req.Method == "POST":
			var body struct {
				Parents []string
				Tree    string
			}
			require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			require.Len(t, body.Parents, 1)
			sha := fmt.Sprintf("%040x", len(g.trees)+200)
			g.trees[sha], g.parents[sha] = body.Tree, body.Parents[0]
			g.posts++
			return response(201, remoteObject(sha, body.Tree, body.Parents[0]))
		case route == "git/refs" && req.Method == "POST":
			var body struct{ Ref, SHA string }
			require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			branch := strings.TrimPrefix(body.Ref, "refs/heads/")
			if g.heads[branch] != "" {
				return response(422, "already exists")
			}
			g.heads[branch] = body.SHA
			g.pushes++
			return remoteRef(201, branch, body.SHA)
		case strings.HasPrefix(route, "git/refs/heads/") && req.Method == "PATCH":
			branch, err := url.PathUnescape(strings.TrimPrefix(route, "git/refs/heads/"))
			require.NoError(t, err)
			var body struct {
				SHA   string
				Force *bool
			}
			require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
			require.NotNil(t, body.Force)
			require.False(t, *body.Force)
			g.heads[branch] = body.SHA
			g.pushes++
			return remoteRef(200, branch, body.SHA)
		}
		t.Fatalf("意外调用 %s %s", req.Method, route)
		return nil
	})
	t.Setenv(remoteWriter, "write-fixture")
	db := s.store.db
	require.NoError(t, db.AutoMigrate(&model.GitOpsWorkspace{}, &model.GitOpsWorkspaceFile{}, &model.GitOpsWorkspaceCommit{}, &model.GitOpsWorkspaceConflict{}))
	return NewWorkspaceService(db).WithRemote(s), g
}

func workspaceEdit(t *testing.T, s *WorkspaceService, id uint, name, text string, stage bool) {
	t.Helper()
	files, err := s.Files(t.Context(), id, 7, name)
	require.NoError(t, err)
	var rev uint64
	if len(files) > 0 {
		rev = files[0].Revision
	}
	_, err = s.WriteFile(t.Context(), id, 7, name, text, rev)
	require.NoError(t, err)
	if stage {
		require.NoError(t, s.Stage(t.Context(), id, 7, []string{name}))
	}
}

// TestWorkspaceFileBudget 暂存一部分文件时，未暂存的缩减不能给待提交基线腾出空间。
func TestWorkspaceFileBudget(t *testing.T) {
	files := make(workspaceFiles)
	block := strings.Repeat("a", maxRemoteFileSize)
	for i := range 9 {
		name := fmt.Sprintf("config/%d.yml", i)
		files[name] = &model.GitOpsWorkspaceFile{Path: name, BaseExists: i < 8, BaseContent: block}
	}
	files["config/8.yml"].BaseContent = ""
	files["config/8.yml"].Content = block
	files["config/8.yml"].Staged = true
	require.NoError(t, files.checkBudget())
	files["config/8.yml"].BaseContent = block
	files["config/8.yml"].BaseExists = true
	require.ErrorIs(t, files.checkBudget(), ErrPayloadTooLarge)
}

// TestWorkspaceMutationIsolation 同一工作区在途时快速拒绝并发写，独立工作区不受阻，也不持有数据库事务。
func TestWorkspaceMutationIsolation(t *testing.T) {
	s, _ := workspaceProvider(t)
	ctx := t.Context()
	one, err := s.CreateWorkspace(ctx, 7, 1, "dev")
	require.NoError(t, err)
	two, err := s.CreateWorkspace(ctx, 8, 1, "dev")
	require.NoError(t, err)
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := s.mutate(ctx, one.ID, 7, false, func(edit *workspaceChange) error {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			edit.unchanged = true
			return nil
		})
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("未能取得工作区操作权: %v", err)
	}
	_, err = s.WriteFile(ctx, one.ID, 7, "a.yml", "a: 1", 0)
	require.ErrorIs(t, err, ErrWorkspaceBusy)
	_, err = s.WriteFile(ctx, one.ID, 8, "a.yml", "a: 1", 0)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.WriteFile(ctx, two.ID, 8, "a.yml", "a: 2", 0)
	require.NoError(t, err)
	close(release)
	require.NoError(t, <-done)
	_, err = s.WriteFile(ctx, one.ID, 7, "a.yml", "a: 1", 0)
	require.NoError(t, err)
	require.ErrorIs(t, s.Stage(ctx, one.ID, 7, []string{"a.yml", "missing.yml"}), ErrNotFound)
	files, err := s.Files(ctx, one.ID, 7, "a.yml")
	require.NoError(t, err)
	require.False(t, files[0].Staged)
}

// TestWorkspacePendingBranch 导入工作区仅创建新分支，若同名分支已存在不得快进或覆盖。
func TestWorkspacePendingBranch(t *testing.T) {
	s, g := workspaceProvider(t)
	ctx := t.Context()
	ws, err := s.CreateWorkspace(ctx, 7, 1, "dev")
	require.NoError(t, err)
	require.NoError(t, s.db.Model(ws).Updates(map[string]any{"branch_pending": true, "branch": "import/1"}).Error)
	workspaceEdit(t, s, ws.ID, "environments/default/types/arena/server.properties", "motd=new", true)
	commit, err := s.Commit(ctx, ws.ID, 7, "导入配置", ws.HeadCommit)
	require.NoError(t, err)
	g.heads["import/1"] = remoteBase
	_, err = s.Push(ctx, ws.ID, 7, commit.Commit)
	require.ErrorIs(t, err, ErrRevisionConflict)
	require.Equal(t, remoteBase, g.heads["import/1"])
	delete(g.heads, "import/1")
	ws, err = s.Push(ctx, ws.ID, 7, commit.Commit)
	require.NoError(t, err)
	require.False(t, ws.BranchPending)
	require.Equal(t, commit.Commit, g.heads["import/1"])
}

// TestWorkspaceRemoteFlow 真实提交只带暂存项，提交重试与推送重试均不多写远程对象。
func TestWorkspaceRemoteFlow(t *testing.T) {
	s, g := workspaceProvider(t)
	ctx := t.Context()
	ws, err := s.CreateWorkspace(ctx, 7, 1, "dev")
	require.NoError(t, err)
	require.EqualValues(t, 7, ws.SourceRevision)
	require.Equal(t, remoteTree, ws.HeadTree)
	require.Equal(t, remoteBase, ws.BaseCommit)
	files, err := s.Files(ctx, ws.ID, 7, "")
	require.NoError(t, err)
	require.Len(t, files, 2)
	_, err = s.Files(ctx, ws.ID, 8, "")
	require.ErrorIs(t, err, ErrNotFound)
	workspaceEdit(t, s, ws.ID, "server.properties", "motd=mine", true)
	workspaceEdit(t, s, ws.ID, "note.txt", "仍是草稿", false)
	_, err = s.Checkout(ctx, ws.ID, 7, "main", "")
	require.ErrorIs(t, err, ErrWorkspaceBusy)
	g.fail = "git/commits"
	_, err = s.Commit(ctx, ws.ID, 7, "更新欢迎语", remoteBase)
	require.ErrorIs(t, err, errUnavailable)
	g.fail = ""
	out, err := s.Commit(ctx, ws.ID, 7, "更新欢迎语", remoteBase)
	require.NoError(t, err)
	require.Equal(t, remoteBase, out.Parent)
	require.Equal(t, g.trees[out.Commit], out.Tree)
	require.Equal(t, remoteBase, g.heads["dev"])
	require.Equal(t, "motd=mine", g.files[out.Tree]["server.properties"])
	require.NotContains(t, g.files[out.Tree], "note.txt")
	again, err := s.Commit(ctx, ws.ID, 7, "更新欢迎语", remoteBase)
	require.NoError(t, err)
	require.Equal(t, out.Commit, again.Commit)
	require.Equal(t, 1, g.posts)
	_, err = s.Commit(ctx, ws.ID, 7, "不同内容", remoteBase)
	require.ErrorIs(t, err, ErrRevisionConflict)
	diff, err := s.Diff(ctx, ws.ID, 7, "", "", "")
	require.NoError(t, err)
	require.EqualValues(t, 1, diff.Unstaged)
	require.Equal(t, "note.txt", diff.Items[0].Path)
	diff, err = s.Diff(ctx, ws.ID, 7, remoteBase, out.Commit, "")
	require.NoError(t, err)
	require.Len(t, diff.Items, 1)
	require.Equal(t, "motd=old", diff.Items[0].Before)
	require.Equal(t, "motd=mine", diff.Items[0].After)
	history, err := s.History(ctx, ws.ID, 7, "", 10)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, out.Commit, history[0].Commit)
	_, err = s.Push(ctx, ws.ID, 7, out.Commit)
	require.NoError(t, err)
	ws, err = s.Push(ctx, ws.ID, 7, out.Commit)
	require.NoError(t, err)
	require.Equal(t, "dirty", ws.State)
	require.Equal(t, 1, g.pushes)
	require.Equal(t, out.Commit, g.heads["dev"])
	require.NoError(t, s.Discard(ctx, ws.ID, 7, []string{"note.txt"}, true))
	ws, err = s.Checkout(ctx, ws.ID, 7, "main", "")
	require.NoError(t, err)
	require.Equal(t, remoteBase, ws.HeadCommit)
	ws, err = s.CreateBranch(ctx, ws.ID, 7, "work/one")
	require.NoError(t, err)
	require.Equal(t, "work/one", ws.Branch)
	require.Equal(t, remoteBase, g.heads[ws.Branch])
	_, err = s.Checkout(ctx, ws.ID, 7, "", strings.Repeat("f", 40))
	require.ErrorIs(t, err, ErrNotFound)
	ws, err = s.Checkout(ctx, ws.ID, 7, "", out.Commit)
	require.NoError(t, err)
	require.Equal(t, out.Tree, ws.HeadTree)
}

// TestWorkspaceRebaseReplay 冲突草稿跨服务重建保留，先逐提交重放，再叠加未提交草稿。
func TestWorkspaceRebaseReplay(t *testing.T) {
	s, g := workspaceProvider(t)
	ctx := t.Context()
	ws, err := s.CreateWorkspace(ctx, 7, 1, "dev")
	require.NoError(t, err)
	workspaceEdit(t, s, ws.ID, "note.txt", "第一项", true)
	one, err := s.Commit(ctx, ws.ID, 7, "本地一", remoteBase)
	require.NoError(t, err)
	workspaceEdit(t, s, ws.ID, "server.properties", "motd=mine", true)
	two, err := s.Commit(ctx, ws.ID, 7, "本地二", one.Commit)
	require.NoError(t, err)
	workspaceEdit(t, s, ws.ID, "draft.yml", "local: yes", false)
	newHead := g.advance("dev", map[string]string{"server.properties": "motd=theirs", "extra.yml": "value: new"})
	_, err = s.Push(ctx, ws.ID, 7, two.Commit)
	require.ErrorIs(t, err, ErrRevisionConflict)
	ws, err = s.Rebase(ctx, ws.ID, 7, newHead)
	require.NoError(t, err)
	require.Equal(t, "conflict", ws.State)
	require.Equal(t, two.Commit, ws.HeadCommit)
	require.Zero(t, g.pushes)
	require.Equal(t, 3, g.posts)
	_, err = s.Push(ctx, ws.ID, 7, two.Commit)
	require.ErrorIs(t, err, ErrMergeConflict)
	s = NewWorkspaceService(s.db).WithRemote(s.remote)
	conflicts, err := s.Conflicts(ctx, ws.ID, 7)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	c := conflicts[0]
	require.Equal(t, "motd=old", c.BaseContent)
	require.Equal(t, "motd=mine", c.Ours)
	require.Equal(t, "motd=theirs", c.Theirs)
	_, err = s.ResolveConflict(ctx, ws.ID, 7, c.Path, "motd=both", c.Revision+1)
	require.ErrorIs(t, err, ErrRevisionConflict)
	_, err = s.ResolveConflict(ctx, ws.ID, 7, c.Path, "motd=both", c.Revision)
	require.NoError(t, err)
	g.fail = "git/trees/"
	_, err = s.Rebase(ctx, ws.ID, 7, "")
	require.ErrorIs(t, err, errUnavailable)
	g.fail = ""
	ws, err = s.Rebase(ctx, ws.ID, 7, "")
	require.NoError(t, err)
	require.Equal(t, "dirty", ws.State)
	require.Equal(t, newHead, ws.BaseCommit)
	require.Equal(t, 4, g.posts)
	require.Equal(t, newHead, g.parents[g.parents[ws.HeadCommit]])
	result := g.files[ws.HeadTree]
	require.Equal(t, "motd=both", result["server.properties"])
	require.Equal(t, "value: new", result["extra.yml"])
	require.Equal(t, "第一项", result["note.txt"])
	require.NotContains(t, result, "draft.yml")
	files, err := s.Files(ctx, ws.ID, 7, "draft.yml")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.False(t, files[0].Staged)
	ws, err = s.Push(ctx, ws.ID, 7, ws.HeadCommit)
	require.NoError(t, err)
	require.Equal(t, ws.HeadCommit, g.heads["dev"])
}

// TestWorkspaceRebaseCancelAndBinding 取消冲突恢复原草稿；重绑后不得将旧仓草稿导向新绑定。
func TestWorkspaceRebaseCancelAndBinding(t *testing.T) {
	s, g := workspaceProvider(t)
	ctx := t.Context()
	ws, err := s.CreateWorkspace(ctx, 7, 1, "dev")
	require.NoError(t, err)
	workspaceEdit(t, s, ws.ID, "server.properties", "motd=draft", true)
	g.advance("dev", map[string]string{"server.properties": "motd=other"})
	ws, err = s.Rebase(ctx, ws.ID, 7, "")
	require.NoError(t, err)
	require.Equal(t, "conflict", ws.State)
	_, err = s.CancelRebase(ctx, ws.ID, 8)
	require.ErrorIs(t, err, ErrNotFound)
	ws, err = s.CancelRebase(ctx, ws.ID, 7)
	require.NoError(t, err)
	require.Equal(t, "dirty", ws.State)
	files, err := s.Files(ctx, ws.ID, 7, "server.properties")
	require.NoError(t, err)
	require.Equal(t, "motd=draft", files[0].Content)
	require.True(t, files[0].Staged)
	conflicts, err := s.Conflicts(ctx, ws.ID, 7)
	require.NoError(t, err)
	require.Empty(t, conflicts)
	require.NoError(t, s.db.Model(&model.GitOpsSource{}).Where("id=1").Update("revision", 8).Error)
	_, err = s.Files(ctx, ws.ID, 7, "")
	require.ErrorIs(t, err, ErrSourceChanged)
	_, err = s.Push(ctx, ws.ID, 7, ws.HeadCommit)
	require.ErrorIs(t, err, ErrSourceChanged)
	require.Zero(t, g.pushes)
}
