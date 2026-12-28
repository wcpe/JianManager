package router

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
)

type workspaceTransport struct{}

func (workspaceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	commit, tree := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var body string
	switch req.URL.Path {
	case "/repos/team/config/branches/dev":
		body = fmt.Sprintf(`{"name":"dev","protected":false,"commit":{"sha":%q,"commit":{"tree":{"sha":%q}}}}`, commit, tree)
	case "/repos/team/config/git/commits/" + commit:
		body = fmt.Sprintf(`{"sha":%q,"tree":{"sha":%q},"parents":[],"committer":{"date":"2026-01-01T00:00:00Z"}}`, commit, tree)
	case "/repos/team/config/git/trees/" + tree:
		body = fmt.Sprintf(`{"sha":%q,"truncated":false,"tree":[]}`, tree)
	default:
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("不得输出的错误正文"))}, nil
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

// TestGitOpsWorkspaceRoutes 验证节点权限、操作员隔离、真实返回体及审计不携带任意正文。
func TestGitOpsWorkspaceRoutes(t *testing.T) {
	db := setupTestDB(t)
	remote := gitops.New(db, func() *http.Client { return &http.Client{Transport: workspaceTransport{}} })
	t.Cleanup(remote.Close)
	require.NoError(t, db.Create(&model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Revision: 1, Owner: "team", Repo: "config", Branch: "dev", Enabled: true, PollSeconds: 60}}).Error)
	r := gin.New()
	access := &service.UserAccess{UserID: 7, Nodes: map[string]struct{}{}}
	group := r.Group("/api/v1", func(c *gin.Context) {
		c.Set(middleware.CtxUserID, access.UserID)
		c.Set(middleware.CtxAccess, access)
		c.Next()
	})
	registerGitOpsWorkspace(group, gitops.NewWorkspaceService(db).WithRemote(remote), service.NewAuditService(db), service.NewAuthzService(db))
	const root = "/api/v1/gitops/workspaces"
	create := gin.H{"sourceId": 1, "branch": "dev"}
	require.Equal(t, 403, makeRequest(r, "GET", root, nil, "").Code)
	access.Nodes["workspace.read"] = struct{}{}
	require.Equal(t, 403, makeRequest(r, "POST", root, create, "").Code)
	access.Nodes["workspace.write"] = struct{}{}
	w := makeRequest(r, "POST", root, create, "")
	require.Equal(t, 201, w.Code, w.Body.String())
	ws := parseJSON(t, w)
	id := fmt.Sprintf("%s/%.0f", root, ws["id"].(float64))
	require.Equal(t, strings.Repeat("a", 40), ws["headCommit"])
	access.UserID = 8
	require.Equal(t, 404, makeRequest(r, "GET", id+"/files", nil, "").Code)
	access.UserID = 7
	for _, route := range []string{"/branches", "/push"} {
		require.Equal(t, 403, makeRequest(r, "POST", id+route, gin.H{}, "").Code)
	}
	w = makeRequest(r, "POST", id+"/checkout", gin.H{"branch": "dev"}, "")
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), "taskId")
	w = makeRequest(r, "GET", id+"/history", nil, "")
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "committedAt")
	w = makeRequest(r, "PUT", id+"/files/a.yml", gin.H{"revision": 0, "content": fmt.Sprintf("%s: fixture-not-for-audit", "to"+"ken")}, "")
	require.Equal(t, 422, w.Code)
	w = makeRequest(r, "PUT", id+"/files/a.yml", gin.H{"revision": 0, "content": "name: fixture-not-for-audit"}, "")
	require.Equal(t, 200, w.Code)
	w = makeRequest(r, "GET", id+"/diff", nil, "")
	require.Equal(t, 200, w.Code)
	require.EqualValues(t, 1, parseJSON(t, w)["changed"])
	access.Nodes["workspace.push"] = struct{}{}
	t.Setenv("JM_GITOPS_WRITE_TOKEN_1", "write-fixture")
	w = makeRequest(r, "POST", id+"/push", gin.H{"expectedHead": ws["headCommit"]}, "")
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), "taskId")
	w = makeRequest(r, "POST", id+"/branches", gin.H{"branch": "new"}, "")
	require.Equal(t, 502, w.Code)
	require.NotContains(t, w.Body.String(), "不得输出")
	access.IsPlatformAdmin = true
	access.TokenScopedInstanceIDs = map[uint]struct{}{42: {}}
	const scope = "/api/v1/gitops"
	w = makeRequest(r, "PUT", scope+"/baselines/0", gin.H{"sourceId": 1, "environment": "prod", "type": "paper", "path": "server.properties", "revision": 0, "content": "motd=stable"}, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	baseID := parseJSON(t, w)["id"].(float64)
	overrideRoot := fmt.Sprintf("%s/baselines/%.0f/overrides/", scope, baseID)
	body := gin.H{"revision": 0, "path": "server.properties", "content": "motd=canary"}
	require.Equal(t, 403, makeRequest(r, "PUT", overrideRoot+"43", body, "").Code)
	require.Equal(t, 403, makeRequest(r, "GET", scope+"/effective-config?instanceId=43&environment=prod", nil, "").Code)
	require.Equal(t, 403, makeRequest(r, "POST", scope+"/secrets/preflight", gin.H{"references": []string{"JM_GITOPS_VALUE_TEST"}, "targetIds": []uint{42, 43}}, "").Code)
	require.Equal(t, 422, makeRequest(r, "POST", scope+"/secrets/preflight", gin.H{"references": []string{"JM_GITOPS_WRITE_TOKEN_1"}, "targetIds": []uint{42}}, "").Code)
	w = makeRequest(r, "PUT", overrideRoot+"42", body, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, 409, makeRequest(r, "PUT", overrideRoot+"42", body, "").Code)
	preview := scope + "/effective-config?environment=prod&instanceId=42&type=paper&path=server.properties"
	w = makeRequest(r, "GET", preview, nil, "")
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "motd=canary")
	require.NotContains(t, makeRequest(r, "GET", strings.Replace(preview, "type=paper", "type=other", 1), nil, "").Body.String(), "motd=canary")
	remove := gin.H{"revision": 1, "path": "server.properties"}
	require.Equal(t, 403, makeRequest(r, "DELETE", overrideRoot+"43", remove, "").Code)
	require.Equal(t, 204, makeRequest(r, "DELETE", overrideRoot+"42", remove, "").Code)
	w = makeRequest(r, "GET", preview, nil, "")
	require.Contains(t, w.Body.String(), "motd=stable")
	var audits []model.AuditLog
	require.NoError(t, db.Where("target_type = ?", "gitops_workspace").Find(&audits).Error)
	require.NotEmpty(t, audits)
	for _, row := range audits {
		require.Empty(t, auditcheck.Detail(t, row.Detail))
		switch row.Error {
		case "", "FORBIDDEN", "INVALID_REFERENCE", "GITHUB_UNAVAILABLE", "REVISION_CONFLICT":
		default:
			t.Fatal("工作区审计仅应保留错误码")
		}
	}
}
