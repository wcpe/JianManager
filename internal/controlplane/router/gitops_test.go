package router

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

const (
	sourcePath     = "/api/v1/gitops/source"
	hookPath       = "/api/v1/gitops/github/webhook"
	fakeReadToken  = "synthetic-read-value"
	fakeHookSecret = "synthetic-hook-value"
)

type sourceTransport struct{ calls atomic.Int32 }

func (g *sourceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	g.calls.Add(1)
	body := fmt.Sprintf(`{"name":"main","commit":{"sha":%q,"commit":{"tree":{"sha":%q}}}}`, strings.Repeat("a", 40), strings.Repeat("f", 40))
	status := 200
	if strings.HasSuffix(r.URL.Path, "/branches") {
		body = `[{"name":"main"},{"name":"feature/demo"}]`
		if strings.Contains(r.URL.Path, "/broken/") {
			status = 503
			body = fakeReadToken
		} else if strings.Contains(r.URL.Path, "/missing/") {
			status = 404
			body = fakeReadToken
		}
	}
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func sourceRouter(t *testing.T) (*gin.Engine, *gorm.DB, *sourceTransport, string, *bytes.Buffer) {
	t.Helper()
	t.Setenv("JM_GITOPS_TOKEN_TEST", fakeReadToken)
	t.Setenv("JM_GITOPS_WEBHOOK_TEST", fakeHookSecret)
	t.Setenv("JM_GITOPS_TOKEN_MISSING", "")
	oldWriter, oldLogger := gin.DefaultWriter, slog.Default()
	var logs bytes.Buffer
	db := setupTestDB(t)
	gin.DefaultWriter = &logs
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { gin.DefaultWriter = oldWriter; slog.SetDefault(oldLogger) })
	transport := &sourceTransport{}
	s := gitops.New(db, func() *http.Client { return &http.Client{Transport: transport} })
	t.Cleanup(s.Close)
	jwtCfg := config.JWTConfig{Secret: "source-test-signing-key", AccessTTL: 15 * time.Minute, RefreshTTL: 24 * time.Hour}
	r := Setup(&Services{Auth: service.NewAuthService(db, jwtCfg), User: service.NewUserService(db), Authz: service.NewAuthzService(db), Audit: service.NewAuditService(db), GitOps: s}, jwtCfg.Secret)
	return r, db, transport, getAdminToken(t, r), &logs
}

func sourceBinding() gin.H {
	return gin.H{"owner": "team", "repo": "config", "branch": "main", "enabled": true, "pollSeconds": 30, "tokenEnv": "JM_GITOPS_TOKEN_TEST", "webhookEnv": "JM_GITOPS_WEBHOOK_TEST", "revision": 0}
}

// TestGitOpsRoutes 使用真实登录、鉴权、审计和配置源路由检查完整管理流程。
func TestGitOpsRoutes(t *testing.T) {
	r, db, transport, admin, logs := sourceRouter(t)
	member := getMemberToken(t, r, "source-member", "test-login-1234")
	branches := sourcePath + "/branches?owner=team&repo=config&page=1&tokenEnv=JM_GITOPS_TOKEN_TEST"
	for _, route := range []struct{ method, path string }{{"GET", sourcePath}, {"PUT", sourcePath}, {"GET", branches}, {"POST", sourcePath + "/sync"}} {
		require.Equal(t, 401, makeRequest(r, route.method, route.path, nil, "").Code)
		require.Equal(t, 403, makeRequest(r, route.method, route.path, nil, member).Code)
	}
	require.Zero(t, transport.calls.Load())
	w := makeRequest(r, "GET", sourcePath, nil, admin)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, "null", w.Body.String())
	w = makeRequest(r, "POST", sourcePath+"/sync", nil, admin)
	require.Equal(t, 404, w.Code)
	w = makeRequest(r, "GET", branches, nil, admin)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"branches":["main","feature/demo"],"hasMore":false}`, w.Body.String())
	w = makeRequest(r, "GET", strings.Replace(branches, "repo=config", "repo=broken", 1), nil, admin)
	require.Equal(t, 502, w.Code)
	require.JSONEq(t, `{"error":"GITHUB_UNAVAILABLE"}`, w.Body.String())
	w = makeRequest(r, "GET", strings.Replace(branches, "repo=config", "repo=missing", 1), nil, admin)
	require.Equal(t, 502, w.Code)
	require.JSONEq(t, `{"error":"BRANCH_NOT_FOUND"}`, w.Body.String())
	b := sourceBinding()
	w = makeRequest(r, "PUT", sourcePath, b, admin)
	require.Equal(t, 200, w.Code, w.Body.String())
	src := parseJSON(t, w)
	require.Len(t, src, 16)
	require.Contains(t, src, "retryAt")
	require.Nil(t, src["retryAt"])
	require.EqualValues(t, 1, src["revision"])
	require.Nil(t, src["lastAttemptAt"])
	require.Nil(t, src["lastSuccessAt"])
	require.Equal(t, "pending", src["state"])
	require.Equal(t, 409, makeRequest(r, "PUT", sourcePath, b, admin).Code)
	w = makeRequest(r, "POST", sourcePath+"/sync", nil, admin)
	require.Equal(t, 202, w.Code)
	require.JSONEq(t, `{"accepted":true}`, w.Body.String())
	require.Eventually(t, func() bool {
		w = makeRequest(r, "GET", sourcePath, nil, admin)
		return strings.Contains(w.Body.String(), `"state":"ready"`) && strings.Contains(w.Body.String(), `"trigger":"manual"`)
	}, time.Second*3, 50*time.Millisecond)
	for _, k := range []string{"lastAttemptAt", "lastSuccessAt"} {
		_, err := time.Parse(time.RFC3339, parseJSON(t, w)[k].(string))
		require.NoError(t, err)
	}
	b["revision"], b["enabled"] = 1, false
	require.Equal(t, 200, makeRequest(r, "PUT", sourcePath, b, admin).Code)
	w = makeRequest(r, "POST", sourcePath+"/sync", nil, admin)
	require.Equal(t, 409, w.Code)
	require.JSONEq(t, `{"error":"SOURCE_DISABLED"}`, w.Body.String())
	var audits []model.AuditLog
	require.NoError(t, db.Where("target_type = ? AND failed = ?", "gitops_source", false).Find(&audits).Error)
	var actions []string
	for _, a := range audits {
		actions = append(actions, a.Action)
		require.NotZero(t, a.UserID)
	}
	require.ElementsMatch(t, []string{"gitops.source.bind", "gitops.source.sync", "gitops.source.disable"}, actions)
	var sources []model.GitOpsSource
	require.NoError(t, db.Find(&sources).Error)
	captured, err := json.Marshal([]any{audits, sources, src, logs.String()})
	require.NoError(t, err)
	for _, value := range []string{fakeReadToken, fakeHookSecret} {
		require.NotContains(t, string(captured), value)
	}
}

// TestGitOpsInvalidInput 非法引用、未知字段和不完整请求不得落库或污染审计和访问日志。
func TestGitOpsInvalidInput(t *testing.T) {
	r, db, transport, admin, logs := sourceRouter(t)
	for _, tc := range []struct {
		key    string
		val    any
		status int
	}{
		{"extra", fakeReadToken, 400}, {"owner", "https://example.invalid", 400}, {"repo", "file/name", 400},
		{"branch", "../main", 400}, {"pollSeconds", 30.5, 400}, {"pollSeconds", 3601, 400},
		{"tokenEnv", fakeReadToken, 400}, {"webhookEnv", fakeHookSecret, 400}, {"enabled", nil, 400},
		{"tokenEnv", "JM_GITOPS_TOKEN_MISSING", 422}, {"revision", -1, 400},
	} {
		b := sourceBinding()
		b[tc.key] = tc.val
		w := makeRequest(r, "PUT", sourcePath, b, admin)
		require.Equal(t, tc.status, w.Code, tc.key)
		if tc.status == 422 {
			require.JSONEq(t, `{"error":"REFERENCE_UNAVAILABLE"}`, w.Body.String())
		} else {
			require.JSONEq(t, `{"error":"INVALID_REQUEST"}`, w.Body.String())
		}
	}
	b := sourceBinding()
	delete(b, "enabled")
	require.Equal(t, 400, makeRequest(r, "PUT", sourcePath, b, admin).Code)
	for _, q := range []string{"page=0", "page=1&page=2", "page=1&raw=bad", "page=1&tokenEnv=" + fakeReadToken} {
		require.Equal(t, 400, makeRequest(r, "GET", sourcePath+"/branches?owner=team&repo=config&"+q, nil, admin).Code)
	}
	require.Zero(t, transport.calls.Load())
	var count int64
	require.NoError(t, db.Model(&model.GitOpsSource{}).Count(&count).Error)
	require.Zero(t, count)
	var audits []model.AuditLog
	require.NoError(t, db.Find(&audits).Error)
	a, err := json.Marshal(audits)
	require.NoError(t, err)
	for _, value := range []string{fakeReadToken, fakeHookSecret} {
		require.NotContains(t, logs.String()+string(a), value)
	}
}

// TestGitOpsBindingSize 正文总长度包含尾随数据，分块传输与显式长度遵循同一上限。
func TestGitOpsBindingSize(t *testing.T) {
	r, db, transport, admin, _ := sourceRouter(t)
	b := sourceBinding()
	b["enabled"] = false
	encoded, err := json.Marshal(b)
	require.NoError(t, err)
	atLimit := string(encoded) + strings.Repeat(" ", (16<<10)-len(encoded))
	put := func(body string, chunked bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, sourcePath, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+admin)
		req.Header.Set("Content-Type", "application/json")
		if chunked {
			req.ContentLength = -1
			req.TransferEncoding = []string{"chunked"}
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for _, body := range []string{atLimit + " ", string(encoded) + "{}" + strings.Repeat(" ", 16<<10), `{"owner":"` + strings.Repeat("x", 16<<10)} {
		for _, chunked := range []bool{false, true} {
			w := put(body, chunked)
			require.Equal(t, 413, w.Code)
			require.JSONEq(t, `{"error":"PAYLOAD_TOO_LARGE"}`, w.Body.String())
		}
	}
	require.Equal(t, 400, put(string(encoded)+"{}", false).Code)
	require.Equal(t, 400, put(strings.Replace(string(encoded), "main", "\xff", 1), true).Code)
	var n int64
	require.NoError(t, db.Model(&model.GitOpsSource{}).Count(&n).Error)
	require.Zero(t, n)
	require.Equal(t, 200, put(atLimit, true).Code)
	require.Zero(t, transport.calls.Load())
}

// TestGitOpsRetryAt 最早重试时刻供管理页展示，同一令牌下修改绑定不能跳过等待。
func TestGitOpsRetryAt(t *testing.T) {
	r, db, transport, admin, _ := sourceRouter(t)
	until := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	b := model.GitOpsBinding{Revision: 1, Owner: "team", Repo: "config", Branch: "main", Enabled: true, PollSeconds: 30, TokenEnv: "JM_GITOPS_TOKEN_TEST"}
	require.NoError(t, db.Create(&model.GitOpsSource{ID: 1, GitOpsBinding: b, State: "error", RetryAt: &until, LastErrorCode: "GITHUB_RATE_LIMITED"}).Error)
	w := makeRequest(r, "GET", sourcePath, nil, admin)
	require.Equal(t, until.Format(time.RFC3339), parseJSON(t, w)["retryAt"])
	b.PollSeconds = 60
	w = makeRequest(r, "PUT", sourcePath, b, admin)
	require.Equal(t, 200, w.Code)
	require.Equal(t, until.Format(time.RFC3339), parseJSON(t, w)["retryAt"])
	require.Zero(t, transport.calls.Load())
}

// TestGitOpsWebhook 验证原始字节签名、推送过滤、重复投递、停用及消息上限。
func TestGitOpsWebhook(t *testing.T) {
	r, db, transport, admin, logs := sourceRouter(t)
	post := func(body, event, key string) *httptest.ResponseRecorder {
		rq := httptest.NewRequest("POST", hookPath, strings.NewReader(body))
		rq.Header.Set("X-GitHub-Event", event)
		rq.Header.Set("X-GitHub-Delivery", "synthetic-delivery")
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(body))
		rq.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, rq)
		return w
	}
	push := " {\n" + `"repository":{"full_name":"TEAM/Config"},"ref":"refs/heads/main","after":"synthetic-stale-payload"}`
	require.Equal(t, 404, post(push, "push", fakeHookSecret).Code)
	b := sourceBinding()
	b["webhookEnv"] = ""
	require.Equal(t, 200, makeRequest(r, "PUT", sourcePath, b, admin).Code)
	require.Equal(t, 404, post(push, "push", fakeHookSecret).Code)
	b["revision"], b["webhookEnv"] = 1, "JM_GITOPS_WEBHOOK_TEST"
	require.Equal(t, 200, makeRequest(r, "PUT", sourcePath, b, admin).Code)
	var src model.GitOpsSource
	require.Eventually(t, func() bool { return db.Take(&src).Error == nil && src.Revision == 2 && src.State == "ready" }, time.Second*3, 5*time.Millisecond)
	before := transport.calls.Load()
	require.Equal(t, 401, post(push, "push", "invalid-key").Code)
	require.Equal(t, 413, post(strings.Repeat("x", (2<<20)+1), "push", fakeHookSecret).Code)
	require.Equal(t, 400, post("{", "push", fakeHookSecret).Code)
	for _, tc := range []struct{ body, event string }{{"{}", "ping"}, {strings.Replace(push, "main", "main-old", 1), "push"}, {strings.Replace(push, "TEAM", "other", 1), "push"}, {strings.Replace(push, "heads", "tags", 1), "push"}} {
		w := post(tc.body, tc.event, fakeHookSecret)
		require.Equal(t, 202, w.Code)
		require.JSONEq(t, `{"accepted":false}`, w.Body.String())
	}
	require.Equal(t, before, transport.calls.Load())
	for range 2 {
		w := post(push, "push", fakeHookSecret)
		require.Equal(t, 202, w.Code)
		require.JSONEq(t, `{"accepted":true}`, w.Body.String())
	}
	require.Eventually(t, func() bool { return db.Take(&src).Error == nil && src.State == "ready" && src.Trigger == "webhook" }, time.Second*3, 5*time.Millisecond)
	// 已受理的投递标识也要先验签、匹配完整目标，不能用去重结果代替校验。
	require.Equal(t, 401, post(push, "push", "invalid-key").Code)
	w := post(strings.Replace(push, "main", "Main", 1), "push", fakeHookSecret)
	require.Equal(t, 202, w.Code)
	require.JSONEq(t, `{"accepted":false}`, w.Body.String())
	require.Equal(t, before+1, transport.calls.Load())
	require.Equal(t, strings.Repeat("a", 40), src.Commit)
	var count int64
	require.NoError(t, db.Model(&model.GitOpsObservation{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	b["revision"], b["enabled"] = 2, false
	require.Equal(t, 200, makeRequest(r, "PUT", sourcePath, b, admin).Code)
	require.Equal(t, 404, post(push, "push", fakeHookSecret).Code)
	require.NotContains(t, logs.String(), "synthetic-stale-payload")
	require.NotContains(t, logs.String(), fakeHookSecret)
}
