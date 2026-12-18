package gitops

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/httpclient"
)

// TestGitOpsClient 限定官方域名、单段编码、按用途解析环境变量和实际分页。
func TestGitOpsClient(t *testing.T) {
	t.Setenv("JM_GITOPS_TOKEN_READER", "fixture-value")
	db := testDB(t)
	var calls int
	s := start(db, func(r *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, "https", r.URL.Scheme)
		require.Equal(t, "api.github.com", r.URL.Host)
		require.Equal(t, "GET", r.Method)
		switch calls {
		case 1:
			require.Equal(t, "Bearer fixture-value", r.Header.Get("Authorization"))
			require.Equal(t, "/repos/team/config/branches", r.URL.EscapedPath())
			require.Equal(t, "50", r.URL.Query().Get("per_page"))
			require.Equal(t, "2", r.URL.Query().Get("page"))
			res := response(200, `[{"name":"release/one"}]`)
			res.Header.Set("Link", `<https://api.github.com/example?page=3>; rel="next", <https://api.github.com/example?page=4>; rel="last"`)
			return res, nil
		case 2:
			require.Empty(t, r.Header.Get("Authorization"))
			require.Equal(t, "/repos/team/config/branches/release%2Fone", r.URL.EscapedPath())
			return version("release/one", "b"), nil
		default:
			res := response(302, "重定向")
			res.Header.Set("Location", "https://example.invalid/redirect")
			return res, nil
		}
	})
	defer s.Close()
	page, err := s.Branches(t.Context(), "team", "config", "JM_GITOPS_TOKEN_READER", 2)
	require.NoError(t, err)
	require.Equal(t, []string{"release/one"}, page.Branches)
	require.True(t, page.HasMore)
	v, err := s.github.head(t.Context(), binding())
	require.NoError(t, err)
	require.Equal(t, strings.Repeat("b", 40), v.commit)
	_, err = s.Branches(t.Context(), "team", "config", "", 1)
	require.Error(t, err)
	require.Equal(t, 3, calls)
}

// TestGitOpsUpstreamErrors 验证错误分类与固定摘要，禁止透出上游错误正文。
func TestGitOpsUpstreamErrors(t *testing.T) {
	for _, tc := range []struct {
		status                            int
		body, remaining, retryAfter, code string
	}{
		{401, "fixture-value", "", "", "GITHUB_AUTH"}, {403, "fixture-value", "", "", "GITHUB_AUTH"},
		{403, "fixture-value", "0", "", "GITHUB_RATE_LIMITED"}, {429, "fixture-value", "", "", "GITHUB_RATE_LIMITED"},
		{403, `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`, "", "", "GITHUB_RATE_LIMITED"},
		{403, `{"message":"API rate limit exceeded for installation ID 42."}`, "", "", "GITHUB_RATE_LIMITED"},
		{403, `{"message":"RATE LIMIT hit"}`, "", "", "GITHUB_RATE_LIMITED"},
		{403, `{"message":"Bad credentials"}`, "", "", "GITHUB_AUTH"},
		{403, `{"message":"Resource not accessible by integration"}`, "", "", "GITHUB_AUTH"},
		{403, "fixture-value", "", "60", "GITHUB_RATE_LIMITED"},
		{404, "fixture-value", "", "", "BRANCH_NOT_FOUND"}, {500, "fixture-value", "", "", "GITHUB_UNAVAILABLE"},
		{200, "null", "", "", "GITHUB_INVALID_RESPONSE"}, {200, `{"name":"release/one","commit":{"sha":"fixture-value"}}`, "", "", "GITHUB_INVALID_RESPONSE"},
		{200, "not-json", "", "", "GITHUB_INVALID_RESPONSE"}, {200, "different", "", "", "GITHUB_INVALID_RESPONSE"},
		{0, "timeout", "", "", "GITHUB_TIMEOUT"},
	} {
		t.Run(fmt.Sprint(tc.status, "-", tc.code, "-", tc.body[:min(len(tc.body), 24)]), func(t *testing.T) {
			s := start(testDB(t), func(*http.Request) (*http.Response, error) {
				if tc.status == 0 {
					return nil, context.DeadlineExceeded
				}
				if tc.body == "different" {
					return version("other", "d"), nil
				}
				res := response(tc.status, tc.body)
				if tc.remaining != "" {
					res.Header.Set("X-RateLimit-Remaining", tc.remaining)
					res.Header.Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(3*time.Minute).Unix(), 10))
				}
				if tc.retryAfter != "" {
					res.Header.Set("Retry-After", tc.retryAfter)
				}
				return res, nil
			})
			defer s.Close()
			_, err := s.Save(t.Context(), binding())
			require.NoError(t, err)
			src := assertState(t, s, "error")
			require.Equal(t, tc.code, src.LastErrorCode)
			require.Empty(t, src.Commit)
			require.Nil(t, src.LastSuccessAt)
			if tc.remaining == "0" {
				require.NotNil(t, src.RetryAt)
				require.True(t, src.RetryAt.After(time.Now().Add(2*time.Minute)))
			}
		})
	}
}

// TestGitOpsBindingValidation 检查名称、完整分支、引用及范围校验，测试只使用合成环境变量。
func TestGitOpsBindingValidation(t *testing.T) {
	t.Setenv("JM_GITOPS_TOKEN_TEST", "")
	t.Setenv("JM_GITOPS_WEBHOOK_TEST", "")
	s := start(testDB(t), func(*http.Request) (*http.Response, error) {
		t.Error("不应发起请求")
		return nil, context.Canceled
	})
	defer s.Close()
	require.True(t, validBranch(strings.Repeat("支", 85)))
	for _, bad := range []string{"", "/main", "a//b", "refs/../b", "feature/.hidden", "feature/one.lock", "-x", "feature/test.", "bad ref", "@{index}", "branch?x", "branch:tag", "bad\\ref", "a#\n", "a\x01b", "a\x7fb", strings.Repeat("支", 85) + "a"} {
		b := binding()
		b.Branch = bad
		_, err := s.Save(t.Context(), b)
		require.ErrorIs(t, err, ErrInvalidRequest, bad)
	}
	for _, bad := range []string{"secret", "JM_GITOPS_TOKEN_", "JM_GITOPS_TOKEN_lower", "JM_GITOPS_WEBHOOK_TEST"} {
		b := binding()
		b.TokenEnv = bad
		_, err := s.Save(t.Context(), b)
		require.ErrorIs(t, err, ErrInvalidRequest, bad)
	}
	b := binding()
	b.WebhookEnv = "JM_GITOPS_WEBHOOK_TEST"
	_, err := s.Save(t.Context(), b)
	require.ErrorIs(t, err, ErrReferenceUnavailable)
	b.Enabled = false
	_, err = s.Save(t.Context(), b)
	require.NoError(t, err)
	_, err = s.Branches(t.Context(), "team", "config", "JM_GITOPS_TOKEN_TEST", 1)
	require.ErrorIs(t, err, ErrReferenceUnavailable)
}

// TestGitOpsPublicGitHub 仅在显式启用时匿名读取官方公开示例，既不读取授权变量也不写远端。
func TestGitOpsPublicGitHub(t *testing.T) {
	if os.Getenv("JM_GITOPS_PUBLIC_TEST") != "1" {
		t.Skip("设置 JM_GITOPS_PUBLIC_TEST=1 后读取公开示例")
	}
	provider, err := httpclient.NewProvider(httpclient.Config{})
	require.NoError(t, err)
	db := testDB(t)
	s := New(db, provider.Client)
	defer s.Close()
	b := binding()
	b.Owner = "octocat"
	b.Repo = "Hello-World"
	b.Branch = "master"
	page, err := s.Branches(t.Context(), b.Owner, b.Repo, "", 1)
	require.NoError(t, err)
	require.Contains(t, page.Branches, b.Branch)
	_, err = s.Save(t.Context(), b)
	require.NoError(t, err)
	var state, code string
	require.Eventually(t, func() bool {
		src, err := s.Source(t.Context())
		if err != nil || src == nil {
			return false
		}
		state, code = src.State, src.LastErrorCode
		return state == "ready" || state == "error"
	}, 25*time.Second, 50*time.Millisecond)
	require.Equal(t, "ready", state, code)
	src := assertState(t, s, "ready")
	require.Len(t, src.Commit, 40)
	require.Len(t, src.Tree, 40)
	observations(t, db, 1)
	t.Logf("匿名分支查询返回 %d 个分支，已确认 %s，提交和树标识均为 40 位", len(page.Branches), src.Branch)
}
