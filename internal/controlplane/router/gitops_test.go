package router

import (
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
	"github.com/wcpe/JianManager/internal/testutil/logcapture"
)

const (
	sourcePath     = "/api/v1/gitops/source"
	hookPath       = "/api/v1/gitops/github/webhook"
	fakeReadToken  = "test-token"
	fakeHookSecret = "test-secret"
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
		}
	}
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

type sourceLogs struct {
	access accessRecorder
	syncer *logcapture.Handler
}

func (l *sourceLogs) check(t *testing.T) {
	t.Helper()
	paths := l.access.snapshot()
	require.NotEmpty(t, paths)
	for _, path := range paths {
		switch path {
		case "/api/v1/setup", "/api/v1/auth/login", "/api/v1/users", sourcePath, sourcePath + "/sync", hookPath:
		default:
			t.Errorf("配置源访问记录存在意外路径 %q", path)
		}
	}
	for _, row := range l.syncer.Records() {
		attrs := logcapture.Attrs(row)
		if revision, ok := attrs["revision"]; ok {
			require.IsType(t, uint64(0), revision)
			delete(attrs, "revision")
		}
		require.Empty(t, attrs)
		switch row.Message {
		case "读取 GitHub 配置源失败，稍后重试", "写入 GitHub 配置源检查结果失败":
		default:
			t.Fatal("配置源错误仅应使用公开的固定文案")
		}
	}
}

func checkSourceAudits(t *testing.T, audits []model.AuditLog) {
	t.Helper()
	for _, audit := range audits {
		if audit.TargetType != "gitops_source" {
			continue
		}
		var detail map[string]uint64
		require.NoError(t, json.Unmarshal([]byte(audit.Detail), &detail))
		delete(detail, "revision")
		require.Empty(t, detail)
		require.Equal(t, "1", audit.TargetID)
	}
}

func sourceRouter(t *testing.T) (*gin.Engine, *gorm.DB, *sourceTransport, string, *sourceLogs) {
	t.Helper()
	t.Setenv("JM_GITOPS_TOKEN_TEST", fakeReadToken)
	t.Setenv("JM_GITOPS_WEBHOOK_TEST", fakeHookSecret)
	t.Setenv("JM_GITOPS_TOKEN_MISSING", "")
	logs := sourceLogs{syncer: logcapture.New(slog.LevelInfo)}
	db := setupTestDB(t)
	transport := &sourceTransport{}
	s := gitops.NewWithLogger(db, func() *http.Client { return &http.Client{Transport: transport} }, slog.New(logs.syncer))
	t.Cleanup(s.Close)
	jwtCfg := config.JWTConfig{Secret: "test-secret", AccessTTL: 15 * time.Minute, RefreshTTL: 24 * time.Hour}
	r := setupWithAccessLog(&Services{Auth: service.NewAuthService(db, jwtCfg), User: service.NewUserService(db), Authz: service.NewAuthzService(db), Audit: service.NewAuditService(db), GitOps: s}, jwtCfg.Secret, logs.access.config())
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
	b := sourceBinding()
	w = makeRequest(r, "PUT", sourcePath, b, admin)
	require.Equal(t, 200, w.Code, w.Body.String())
	src := parseJSON(t, w)
	require.Len(t, src, 15)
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
		var result model.GitOpsSource
		return w.Code == http.StatusOK && json.Unmarshal(w.Body.Bytes(), &result) == nil && result.State == "ready" && result.Trigger == "manual"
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
	require.Len(t, sources, 1)
	require.Equal(t, "JM_GITOPS_TOKEN_TEST", sources[0].TokenEnv)
	require.Equal(t, "JM_GITOPS_WEBHOOK_TEST", sources[0].WebhookEnv)
	require.Equal(t, sources[0].TokenEnv, src["tokenEnv"])
	require.Equal(t, sources[0].WebhookEnv, src["webhookEnv"])
	checkSourceAudits(t, audits)
	logs.check(t)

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
	checkSourceAudits(t, audits)
	logs.check(t)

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
	require.Greater(t, transport.calls.Load(), before)
	require.Equal(t, strings.Repeat("a", 40), src.Commit)
	var count int64
	require.NoError(t, db.Model(&model.GitOpsObservation{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	b["revision"], b["enabled"] = 2, false
	require.Equal(t, 200, makeRequest(r, "PUT", sourcePath, b, admin).Code)
	require.Equal(t, 404, post(push, "push", fakeHookSecret).Code)
	logs.check(t)

}
