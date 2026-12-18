package gitops

import (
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

type githubClient struct{ client func() *http.Client }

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

// secondaryRateLimitedProbeMaxBytes 次级限流正文探针的读取上限。
// GitHub 错误响应正文通常不足 1 KiB；超限截断后即使仍是合法 JSON 前缀，
// Unmarshal 也会失败并按非限流处理——这是保守方向（不误判授权失败为限流）。
const secondaryRateLimitedProbeMaxBytes = 64 << 10

// secondaryRateLimited 判定 403 响应正文是否属于 GitHub 次级限流。
// 次级限流的 message 形如 "You have exceeded a secondary rate limit"，
// 且无任何限流响应头；只读取 message 字段做不区分大小写的子串匹配。
// 正文不入库不写日志，读取失败或 JSON 无法解析一律按非限流处理。
func secondaryRateLimited(body io.Reader) bool {
	data, err := io.ReadAll(io.LimitReader(body, secondaryRateLimitedProbeMaxBytes+1))
	if err != nil || len(data) > secondaryRateLimitedProbeMaxBytes {
		return false
	}
	var payload struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return false
	}
	return strings.Contains(strings.ToLower(payload.Message), "rate limit")
}

func (g githubClient) get(ctx context.Context, owner, repo, tokenEnv, suffix string, dest any) (http.Header, error) {
	if !validRepo(owner, repo) {
		return nil, ErrInvalidRequest
	}
	token, err := resolve(tokenEnv, tokenPattern)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, githubTimeout)
	defer cancel()
	endpoint := "https://api.github.com/repos/" + owner + "/" + repo + "/branches" + suffix
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, ErrInvalidRequest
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
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, errAuth
	case http.StatusForbidden, http.StatusTooManyRequests:
		if res.StatusCode == http.StatusForbidden && res.Header.Get("X-RateLimit-Remaining") != "0" && res.Header.Get("Retry-After") == "" {
			// 次级限流没有任何限流响应头，只能靠正文 message 与真正的授权失败区分：
			// 误归入授权类会让运维去排查凭据而不是等待退避，方向完全相反。
			// 正文只在本分支读取、只用于分类，不落库不入日志（行级脱敏约束不变）。
			if !secondaryRateLimited(res.Body) {
				return nil, errAuth
			}
		}
		return nil, rateLimited{rateLimitDeadline(res.Header, time.Now().UTC())}
	case http.StatusNotFound:
		return nil, errNotFound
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
	if len(data) > maxResponse || json.Unmarshal(data, dest) != nil {
		return nil, errInvalidResponse
	}
	return res.Header, nil
}

func (g githubClient) head(ctx context.Context, b model.GitOpsBinding) (revision, error) {
	if !validBranch(b.Branch) {
		return revision{}, ErrInvalidRequest
	}
	var branch struct {
		Name   string `json:"name"`
		Commit struct {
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
		return revision{}, err
	}
	v := revision{branch.Commit.SHA, branch.Commit.Commit.Tree.SHA}
	if branch.Name != b.Branch || !objectID.MatchString(v.commit) || !objectID.MatchString(v.tree) {
		return revision{}, errInvalidResponse
	}
	return v, nil
}

// Branches 每次只读指定的一页，下一页重新构造同域请求。
func (s *Service) Branches(ctx context.Context, owner, repo, tokenEnv string, page int) (BranchPage, error) {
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
