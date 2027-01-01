package gitops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const githubTimeout = 15 * time.Second

var objectID = regexp.MustCompile(`^[0-9a-f]{40}$`)

type githubClient struct {
	client func() *http.Client
	mirror *localMirror
}

type revision struct{ commit, tree string }

// BranchPage 返回分支名称及是否还有下一页，不向浏览器转交上游链接。
type BranchPage struct {
	Branches []string `json:"branches"`
	HasMore  bool     `json:"hasMore"`
}

type rateLimited struct{ until time.Time }

func (e rateLimited) Error() string { return errRateLimited.Error() }
func (e rateLimited) Unwrap() error { return errRateLimited }

func rateLimitDeadline(h http.Header, now time.Time) time.Time {
	var until time.Time
	raw := h.Get("Retry-After")
	if seconds, err := strconv.ParseInt(raw, 10, 32); err == nil && seconds > 0 {
		until = now.Add(time.Duration(seconds) * time.Second)
	} else if deadline, err := http.ParseTime(raw); err == nil {
		until = deadline
	}
	if h.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && reset > until.Unix() && reset <= 253402300799 {
			until = time.Unix(reset, 0).UTC()
		}
	}
	if !until.After(now) {
		return now.Add(time.Minute)
	}
	return until.UTC()
}

func transportError(err error) error {
	var network net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()) {
		return errTimeout
	}
	return errUnavailable
}

func (g githubClient) get(ctx context.Context, owner, repo, tokenEnv, suffix string, dest any) (http.Header, error) {
	return g.request(ctx, owner, repo, tokenEnv, http.MethodGet, "/branches"+suffix, nil, dest)
}

// 请求路径只由本包构造。按方法隔离授权用途，观测接口不能使用专用写授权，反向也不能复用。
func (g githubClient) request(ctx context.Context, owner, repo, tokenEnv, method, suffix string, payload, dest any) (http.Header, error) {
	if g.mirror != nil {
		return nil, ErrForbidden
	}
	if !validRepo(owner, repo) {
		return nil, ErrInvalidRequest
	}
	pattern, success := tokenPattern, http.StatusOK
	var body io.Reader
	if method != http.MethodGet {
		if (method != http.MethodPost && method != http.MethodPatch) || !strings.HasPrefix(suffix, "/git/") || tokenEnv == "" || payload == nil {
			return nil, ErrInvalidRequest
		}
		pattern = writeTokenPattern
		if method == http.MethodPost {
			success = http.StatusCreated
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, ErrInvalidRequest
		}
		body = bytes.NewReader(data)
	}
	token, err := resolve(tokenEnv, pattern)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, githubTimeout)
	defer cancel()
	endpoint := "https://api.github.com/repos/" + owner + "/" + repo + suffix
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, ErrInvalidRequest
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "JianManager-Config-Source")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	// 仅复用当前代理和连接池。仓库改名时也不能把授权头随重定向发往其他目标。
	client := *g.client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return nil, transportError(err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case success:
	case http.StatusUnauthorized:
		return nil, errAuth
	case http.StatusForbidden, http.StatusTooManyRequests:
		if res.StatusCode == http.StatusForbidden && res.Header.Get("X-RateLimit-Remaining") != "0" && res.Header.Get("Retry-After") == "" {
			return nil, errAuth
		}
		return nil, rateLimited{rateLimitDeadline(res.Header, time.Now().UTC())}
	case http.StatusNotFound:
		if strings.HasPrefix(suffix, "/git/") {
			return nil, ErrNotFound
		}
		return nil, errNotFound
	case http.StatusConflict, http.StatusUnprocessableEntity:
		if method != http.MethodGet {
			return nil, ErrRevisionConflict
		}
		return nil, errUnavailable
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return nil, errTimeout
	default:
		return nil, errUnavailable
	}
	const maxResponse = 2 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return nil, transportError(err)
	}
	if len(data) > maxResponse && strings.HasPrefix(suffix, "/git/") {
		return nil, ErrPayloadTooLarge
	}
	if len(data) > maxResponse || json.Unmarshal(data, dest) != nil {
		return nil, errInvalidResponse
	}
	return res.Header, nil
}

func (g githubClient) head(ctx context.Context, b model.GitOpsBinding) (revision, error) {
	v, _, err := g.branch(ctx, b)
	return v, err
}

// 观测只需版本，推送还必须能区分未受保护与缺少保护状态。
func (g githubClient) branch(ctx context.Context, b model.GitOpsBinding) (revision, *bool, error) {
	if g.mirror != nil {
		return g.mirror.head(ctx, b)
	}
	if !validBranch(b.Branch) {
		return revision{}, nil, ErrInvalidRequest
	}
	var branch struct {
		Name      string `json:"name"`
		Protected *bool  `json:"protected"`
		Commit    struct {
			SHA    string `json:"sha"`
			Commit struct {
				Tree struct {
					SHA string `json:"sha"`
				} `json:"tree"`
			} `json:"commit"`
		} `json:"commit"`
	}
	_, err := g.get(ctx, b.Owner, b.Repo, b.TokenEnv, "/"+url.PathEscape(b.Branch), &branch)
	if err != nil {
		return revision{}, nil, err
	}
	v := revision{branch.Commit.SHA, branch.Commit.Commit.Tree.SHA}
	if branch.Name != b.Branch || !objectID.MatchString(v.commit) || !objectID.MatchString(v.tree) {
		return revision{}, nil, errInvalidResponse
	}
	return v, branch.Protected, nil
}

// Branches 每次只读指定的一页，下一页重新构造同域请求。
func (s *Service) Branches(ctx context.Context, owner, repo, tokenEnv string, page int) (BranchPage, error) {
	if m := s.github.mirror; m != nil {
		if owner+"/"+repo != m.repo || tokenEnv != "" || page != 1 {
			return BranchPage{}, ErrForbidden
		}
		return BranchPage{Branches: []string{"main"}}, nil
	}
	if page < 1 {
		return BranchPage{}, ErrInvalidRequest
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	var rows []struct {
		Name string `json:"name"`
	}
	h, err := s.github.get(ctx, owner, repo, tokenEnv, "?per_page=50&page="+strconv.Itoa(page), &rows)
	if err != nil {
		return BranchPage{}, err
	}
	if rows == nil || len(rows) > 50 {
		return BranchPage{}, errInvalidResponse
	}
	result := BranchPage{Branches: make([]string, 0, len(rows)), HasMore: strings.Contains(h.Get("Link"), `rel="next"`)}
	for _, row := range rows {
		if !validBranch(row.Name) {
			return BranchPage{}, errInvalidResponse
		}
		result.Branches = append(result.Branches, row.Name)
	}
	return result, nil
}
