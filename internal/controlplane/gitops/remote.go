package gitops

import (
	"context"
	"net/http"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const maxRemoteHistory = 100

// RemoteRevision 将提交与根树成对传递，避免读取期间重新解析浮动分支。
type RemoteRevision struct {
	Commit string `json:"commit"`
	Tree   string `json:"tree"`
}

// RemoteCommitInfo 只返回定位线性历史所需的信息，不透传上游提交说明、邮箱或签名。
type RemoteCommitInfo struct {
	RemoteRevision
	Parent      string    `json:"parent"`
	CommittedAt time.Time `json:"committedAt"`
}

type remoteSession struct {
	svc              *Service
	ctx              context.Context
	src              model.GitOpsSource
	trackObservation bool
}

// 网络等待不占用数据库事务；返回数据前再次验证绑定，迟到的旧源结果整批作废。
func withRemote[T any](ctx context.Context, svc *Service, source model.GitOpsSource, action func(*remoteSession) (T, error)) (T, error) {
	var zero T
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	stop := context.AfterFunc(svc.ctx, cancel)
	defer stop()
	r := &remoteSession{svc: svc, ctx: ctx, src: source}
	if err := r.checkSource(); err != nil {
		return zero, err
	}
	out, err := action(r)
	if err != nil {
		return zero, err
	}
	if err := r.checkSource(); err != nil {
		return zero, err
	}
	return out, nil
}

func (r *remoteSession) checkSource() error {
	if r.svc.ctx.Err() != nil {
		return errUnavailable
	}
	if err := r.ctx.Err(); err != nil {
		return transportError(err)
	}
	current, err := r.svc.Source(r.ctx)
	if err != nil {
		return ErrInternal
	}
	if current == nil {
		return ErrNotFound
	}
	if !current.Enabled {
		return ErrSourceDisabled
	}
	if current.ID != r.src.ID || current.Revision == 0 || current.Revision != r.src.Revision ||
		current.Owner != r.src.Owner || current.Repo != r.src.Repo || current.Branch != r.src.Branch {
		return ErrSourceChanged
	}
	if r.trackObservation && (current.Commit != r.src.Commit || current.Tree != r.src.Tree) {
		return ErrSourceChanged
	}
	if current.RetryAt != nil && current.RetryAt.After(time.Now()) {
		return rateLimited{*current.RetryAt}
	}
	// 调用方只提供期望身份；请求的授权引用必须来自数据库。
	r.src = *current
	return nil
}

func (r *remoteSession) read(path string, dest any) error {
	if m := r.svc.github.mirror; m != nil {
		return m.read(r.ctx, r.src, path, dest)
	}
	_, err := r.svc.github.request(r.ctx, r.src.Owner, r.src.Repo, r.src.TokenEnv, http.MethodGet, "/git/"+path, nil, dest)
	return err
}

// RemoteBranches 只列当前绑定仓库的一页，不接受用户提供的仓库位置或授权引用。
func (s *Service) RemoteBranches(ctx context.Context, source model.GitOpsSource, page int) (BranchPage, error) {
	return withRemote(ctx, s, source, func(r *remoteSession) (BranchPage, error) {
		return s.Branches(r.ctx, r.src.Owner, r.src.Repo, r.src.TokenEnv, page)
	})
}

func (r *remoteSession) branch(name string) (RemoteRevision, *bool, error) {
	b := r.src.GitOpsBinding
	b.Branch = name
	v, protected, err := r.svc.github.branch(r.ctx, b)
	return RemoteRevision{Commit: v.commit, Tree: v.tree}, protected, err
}

// RemoteHead 查询指定完整分支名的即时版本，不以后台观测值替代。
func (s *Service) RemoteHead(ctx context.Context, source model.GitOpsSource, branch string) (RemoteRevision, error) {
	return withRemote(ctx, s, source, func(r *remoteSession) (RemoteRevision, error) {
		v, _, err := r.branch(branch)
		return v, err
	})
}

type gitObject struct {
	SHA string `json:"sha"`
}

type gitCommit struct {
	gitObject
	Tree      gitObject   `json:"tree"`
	Parents   []gitObject `json:"parents"`
	Committer struct {
		Date time.Time `json:"date"`
	} `json:"committer"`
}

func (c gitCommit) revision() RemoteRevision {
	return RemoteRevision{Commit: c.SHA, Tree: c.Tree.SHA}
}

func (r *remoteSession) commit(sha string) (gitCommit, error) {
	var c gitCommit
	if !objectID.MatchString(sha) {
		return c, ErrInvalidRequest
	}
	if err := r.read("commits/"+sha, &c); err != nil {
		return gitCommit{}, err
	}
	if c.SHA != sha || !objectID.MatchString(c.Tree.SHA) || c.Parents == nil {
		return gitCommit{}, errInvalidResponse
	}
	for _, p := range c.Parents {
		if !objectID.MatchString(p.SHA) || p.SHA == sha {
			return gitCommit{}, errInvalidResponse
		}
	}
	return c, nil
}

// RemoteCommit 按完整提交标识读取并核验根树，可用于检出历史版本。
func (s *Service) RemoteCommit(ctx context.Context, source model.GitOpsSource, commit string) (RemoteRevision, error) {
	return withRemote(ctx, s, source, func(r *remoteSession) (RemoteRevision, error) {
		c, err := r.commit(commit)
		return c.revision(), err
	})
}

// 沿唯一父链逆向读取，推送时必须在上限内到达期望头，不能用提交时间或列表顺序猜测祖先。
func (r *remoteSession) history(commit, until string, limit int) ([]RemoteCommitInfo, error) {
	if limit < 1 || limit > maxRemoteHistory || !objectID.MatchString(commit) {
		return nil, ErrInvalidRequest
	}
	rows := make([]RemoteCommitInfo, 0, limit)
	seen := make(map[string]bool, limit)
	for commit != until && commit != "" && len(rows) < limit {
		c, err := r.commit(commit)
		if err != nil {
			return nil, err
		}
		if len(c.Parents) > 1 {
			return nil, ErrMergeConflict
		}
		if c.Committer.Date.IsZero() {
			return nil, errInvalidResponse
		}
		seen[commit] = true
		row := RemoteCommitInfo{RemoteRevision: c.revision(), CommittedAt: c.Committer.Date.UTC()}
		if len(c.Parents) == 1 {
			row.Parent = c.Parents[0].SHA
			if seen[row.Parent] {
				return nil, errInvalidResponse
			}
		}
		rows = append(rows, row)
		commit = row.Parent
	}
	if until != "" && commit != until {
		return nil, ErrRevisionConflict
	}
	return rows, nil
}

// RemoteHistory 从给定提交开始按新到旧列出最多一百个单父提交，遇到合并即停止并返回冲突。
func (s *Service) RemoteHistory(ctx context.Context, source model.GitOpsSource, commit string, limit int) ([]RemoteCommitInfo, error) {
	return withRemote(ctx, s, source, func(r *remoteSession) ([]RemoteCommitInfo, error) {
		return r.history(commit, "", limit)
	})
}
