package router

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	importRouteRoot = "/api/v1/gitops"
	importRouteText = "motd=sample"
)

type importRouteGit struct{}

func (importRouteGit) ReadImportFiles(_ context.Context, _ model.GitOpsSource, accept func(string) bool) (map[string]string, error) {
	if !accept("server.properties") {
		return map[string]string{}, nil
	}
	return map[string]string{"server.properties": "motd=git"}, nil
}

type importRouteWorker struct {
	workerpb.WorkerServiceClient
	calls atomic.Int32
}

func (w *importRouteWorker) SampleGitOpsConfig(_ context.Context, in *workerpb.SampleGitOpsConfigRequest, _ ...grpc.CallOption) (*workerpb.SampleGitOpsConfigResponse, error) {
	w.calls.Add(1)
	out := &workerpb.SampleGitOpsConfigResponse{Generation: strings.Repeat("f", 64)}
	if !in.GenerationOnly {
		file := &workerpb.GitOpsConfigFile{Path: "server.properties", Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte(importRouteText))), SizeBytes: int64(len(importRouteText))}
		if in.IncludeContent {
			file.Content = []byte(importRouteText)
		}
		out.Files = []*workerpb.GitOpsConfigFile{file}
	}
	return out, nil
}

type importRouteFixture struct {
	r                        *gin.Engine
	db                       *gorm.DB
	authz                    *service.AuthzService
	tokens                   *service.UserTokenService
	worker                   *importRouteWorker
	member, admin            string
	uid, own, sibling, other uint
}

func newImportRouteFixture(t *testing.T) *importRouteFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := setupTestDB(t)
	authz := service.NewAuthzService(db)
	users := service.NewUserService(db)
	tokens := service.NewUserTokenService(db, authz)
	jwt := config.JWTConfig{Secret: "test-secret", AccessTTL: 15 * time.Minute, RefreshTTL: 24 * time.Hour}
	pool := cpgrpc.NewClientPool()
	node := createTestNode(t, db)
	worker := &importRouteWorker{}
	pool.SetWorkerClientForTest(node.UUID, worker)
	r := Setup(&Services{
		Auth: service.NewAuthService(db, jwt), User: users, Authz: authz, UserToken: tokens,
		Audit: service.NewAuditService(db), InstanceGroup: service.NewInstanceGroupService(db),
		GitOpsImportDrift: gitops.NewImportDriftService(db, nil, pool).WithGitReader(importRouteGit{}),
	}, jwt.Secret)
	f := &importRouteFixture{r: r, db: db, authz: authz, tokens: tokens, worker: worker, admin: getAdminToken(t, r)}
	own, other := model.Group{Name: "本组"}, model.Group{Name: "他组"}
	require.NoError(t, db.Create(&own).Error)
	require.NoError(t, db.Create(&other).Error)
	f.own = makeInstanceInGroup(t, db, node.ID, own.ID, "own", model.InstanceStatusRunning)
	f.sibling = makeInstanceInGroup(t, db, node.ID, own.ID, "sibling", model.InstanceStatusRunning)
	f.other = makeInstanceInGroup(t, db, node.ID, other.ID, "other", model.InstanceStatusRunning)
	f.member = gateUserToken(t, r, db, authz, users, "importer", []string{"workspace.read", "workspace.write", "instance.read"}, own.ID)
	f.uid = findUserIDByUsername(t, db, "importer")
	return f
}

func (f *importRouteFixture) request(t *testing.T, token, method, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := makeRequest(f.r, method, importRouteRoot+path, body, token)
	require.Equal(t, status, w.Code, "%s %s", method, path)
	return w
}

func (f *importRouteFixture) deny(t *testing.T, node string) {
	t.Helper()
	require.NoError(t, f.authz.Permissions().SetUserOverrides(f.uid, []model.UserPermissionOverride{{Node: node, Effect: model.OverrideDeny}}))
}

func (f *importRouteFixture) scopedToken(t *testing.T, ids ...uint) string {
	t.Helper()
	result, err := f.tokens.Create(f.uid, service.CreateUserTokenRequest{Name: "仅限所选实例", ScopedInstanceIDs: ids})
	require.NoError(t, err)
	return result.Plaintext
}

func (f *importRouteFixture) history(t *testing.T, targets ...uint) string {
	t.Helper()
	row := model.GitOpsCollection{ID: uuid.NewString(), OwnerID: f.uid, State: "finished", AllowlistRevision: 1}
	var ids []string
	for _, id := range targets {
		ids = append(ids, itoa(id))
	}
	row.InstanceIDs = strings.Join(ids, ",")
	require.NoError(t, f.db.Create(&row).Error)
	for _, id := range targets {
		require.NoError(t, f.db.Create(&model.GitOpsCollectionTarget{CollectionID: row.ID, InstanceID: id}).Error)
	}
	// 只有第一台返回快照，不能仅凭已返回的快照判断整个批次的可见性。
	require.NoError(t, f.db.Create(&model.GitOpsCollectionSnapshot{CollectionID: row.ID, InstanceID: targets[0], Path: "server.properties", Status: "checked"}).Error)
	return "/collections/" + row.ID
}

// TestGitOpsImportPermissions 使用同一登录态实时撤销单个权限，检查各入口要求的是交集。
func TestGitOpsImportPermissions(t *testing.T) {
	f := newImportRouteFixture(t)
	history := f.history(t, f.own)
	for _, tc := range []struct {
		method, path string
		body         any
		additional   string
	}{
		{"GET", "/collection-allowlists/" + itoa(f.own), nil, "instance.read"},
		{"POST", "/collections", gin.H{"instanceIds": []uint{f.own}, "allowlistRevision": 1}, "instance.read"},
		{"GET", history, nil, "instance.read"},
		{"GET", "/drift", nil, "instance.read"},
		{"GET", "/drift?instanceId=" + itoa(f.own), nil, "instance.read"},
		{"POST", "/drift/" + itoa(f.own) + "/sample", nil, "instance.read"},
		{"GET", "/managed-files/" + itoa(f.own), nil, "instance.read"},
		{"POST", "/managed-files/" + itoa(f.own) + "/adopt", gin.H{"batchId": 1, "entryId": 1, "sourceCommit": strings.Repeat("a", 40)}, "instance.write"},
		{"POST", "/managed-files/" + itoa(f.own) + "/release", gin.H{"id": 1}, "instance.write"},
		{"POST", "/imports/1/confirm", gin.H{"revision": 1, "entries": []gin.H{{"entryId": 1, "selected": true}}}, "workspace.write"},
		{"POST", "/conflicts/1/resolve", gin.H{"revision": 1, "decision": "git"}, "workspace.write"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			f.request(t, "", tc.method, tc.path, tc.body, 401)
			for _, missing := range []string{"workspace.read", tc.additional} {
				t.Run(missing, func(t *testing.T) {
					f.deny(t, missing)
					f.request(t, f.member, tc.method, tc.path, tc.body, 403)
				})
			}
		})
	}
	require.Zero(t, f.worker.calls.Load())
}

// TestGitOpsImportScope 验证单目标、混合批次和历史读取共用实时实例范围。
func TestGitOpsImportScope(t *testing.T) {
	f := newImportRouteFixture(t)
	scoped := f.scopedToken(t, f.own)
	for _, tc := range []struct {
		token string
		id    uint
	}{{f.member, f.other}, {scoped, f.sibling}, {f.admin, 99999}} {
		f.request(t, tc.token, "GET", "/collection-allowlists/"+itoa(tc.id), nil, 404)
		f.request(t, tc.token, "POST", "/drift/"+itoa(tc.id)+"/sample", nil, 404)
		f.request(t, tc.token, "GET", "/drift?instanceId="+itoa(tc.id), nil, 404)
		f.request(t, tc.token, "POST", "/collections", gin.H{"instanceIds": []uint{f.own, tc.id}, "allowlistRevision": 1}, 404)
	}
	for _, table := range []any{&model.Task{}, &model.GitOpsCollection{}, &model.GitOpsCollectionTarget{}, &model.GitOpsCollectionSnapshot{}} {
		var count int64
		require.NoError(t, f.db.Model(table).Count(&count).Error)
		require.Zero(t, count)
	}
	require.Zero(t, f.worker.calls.Load())
	f.request(t, scoped, "GET", "/collection-allowlists/"+itoa(f.own), nil, 200)
	own := f.history(t, f.own)
	both := f.history(t, f.own, f.sibling)
	f.request(t, scoped, "GET", own, nil, 200)
	f.request(t, scoped, "GET", both, nil, 404)
	f.request(t, f.member, "GET", both, nil, 200)
	f.request(t, f.admin, "GET", own, nil, 404)
	// 旧批次目标表不完整或快照指向未登记对象时，不能回退到只检查所有者。
	bothID := strings.TrimPrefix(both, "/collections/")
	require.NoError(t, f.db.Where("collection_id = ? AND instance_id = ?", bothID, f.sibling).Delete(&model.GitOpsCollectionTarget{}).Error)
	f.request(t, scoped, "GET", both, nil, 404)
	stray := f.history(t, f.own)
	require.NoError(t, f.db.Create(&model.GitOpsCollectionSnapshot{CollectionID: strings.TrimPrefix(stray, "/collections/"), InstanceID: f.other, Path: "server.properties", Status: "checked"}).Error)
	f.request(t, f.member, "GET", stray, nil, 404)
	require.NoError(t, f.db.Where("user_id = ?", f.uid).Delete(&model.GroupMember{}).Error)
	f.request(t, f.member, "GET", own, nil, 404)
	f.request(t, scoped, "GET", own, nil, 404)
}

// TestGitOpsImportDriftPagination 前一百条均不在令牌范围内，必须先收敛范围再算游标。
func TestGitOpsImportDriftPagination(t *testing.T) {
	f := newImportRouteFixture(t)
	scoped := f.scopedToken(t, f.own)
	rows := []model.GitOpsDrift{{OwnerID: findUserIDByUsername(t, f.db, "admin"), InstanceID: f.own, State: "unknown", Path: "other-owner.yml"}}
	for _, id := range []uint{f.other, f.sibling, f.own} {
		for i := 0; i < 101; i++ {
			rows = append(rows, model.GitOpsDrift{OwnerID: f.uid, InstanceID: id, State: gitops.DriftStateUnknown, Environment: "test", Path: fmt.Sprintf("config/%03d.yml", i)})
		}
	}
	require.NoError(t, f.db.CreateInBatches(&rows, 40).Error)
	page := func(token, suffix string, count int) string {
		t.Helper()
		w := f.request(t, token, "GET", "/drift"+suffix, nil, 200)
		var response struct {
			Items []gitops.DriftResponse `json:"items"`
			Next  *string                `json:"nextCursor"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		require.NotNil(t, response.Items)
		require.Len(t, response.Items, count)
		for _, item := range response.Items {
			require.Equal(t, f.own, item.InstanceID)
			require.Equal(t, "test", item.Environment)
		}
		if response.Next == nil {
			return ""
		}
		return *response.Next
	}
	cursor := page(scoped, "", 100)
	require.Equal(t, itoa(rows[len(rows)-2].ID), cursor)
	require.Empty(t, page(scoped, "?cursor="+cursor+"&state=unknown&environment=test", 1))
	require.Empty(t, page(scoped, "?cursor="+itoa(rows[len(rows)-101].ID), 100))
	require.Empty(t, page(scoped, "?state=mismatch", 0))
	require.Empty(t, page(scoped, "?environment=prod", 0))
	// 管理员的全量权限不能扩大其自助令牌所声明的节点范围。
	otherNode := createTestNodeWithSuffix(t, f.db, "restricted-node")
	admin, err := f.tokens.Create(rows[0].OwnerID, service.CreateUserTokenRequest{Name: "受限管理员", ScopedNodeIDs: []uint{otherNode.ID}})
	require.NoError(t, err)
	f.request(t, admin.Plaintext, "GET", "/collection-allowlists/"+itoa(f.own), nil, 404)
	require.Empty(t, page(admin.Plaintext, "", 0))
	w := f.request(t, f.admin, "GET", "/drift", nil, 200)
	require.Contains(t, w.Body.String(), "other-owner.yml")
	require.NoError(t, f.db.Where("user_id = ?", f.uid).Delete(&model.GroupMember{}).Error)
	require.Empty(t, page(f.member, "", 0))
	require.Empty(t, page(scoped, "?cursor="+cursor, 0))
}

// TestGitOpsImportStrictInput 拒绝可能放大查询范围的非法参数和歧义请求体。
func TestGitOpsImportStrictInput(t *testing.T) {
	f := newImportRouteFixture(t)
	for _, path := range []string{
		"/imports/0", "/imports/01", "/collections/invalid", "/collection-allowlists/4294967296",
		"/conflicts", "/conflicts?batchId=0", "/conflicts?batchId=invalid", "/conflicts?batchId=1&batchId=2", "/conflicts?batchId=1&state=bogus",
		"/drift?instanceId=", "/drift?instanceId=0", "/drift?instanceId=01", "/drift?instanceId=no", "/drift?instanceId=1&instanceId=2",
		"/drift?cursor=0", "/drift?cursor=-1", "/drift?cursor=18446744073709551616", "/drift?cursor=1&cursor=2", "/drift?state=bogus", "/drift?page=1",
	} {
		t.Run(path, func(t *testing.T) { f.request(t, f.member, "GET", path, nil, 400) })
	}
	for i, tc := range []struct{ path, body string }{
		{"/drift/1/sample", `{}`},
		{"/collections", `{"instanceIds":[1],"allowlistRevision":1} {}`},
		{"/collections", `{"instanceIds":[1],"instanceIds":[1],"allowlistRevision":1}`},
		{"/collections", `{"InstanceIds":[1],"allowlistRevision":1}`},
		{"/collections", `{"instanceIds":[1],"allowlistRevision":1,"extra":false}`},
		{"/collections", `{"instanceIds":[1,1],"allowlistRevision":1}`},
		{"/collections", `{"instanceIds":[0],"allowlistRevision":1}`},
		{"/collections", `{"instanceIds":[4294967296],"allowlistRevision":1}`},
		{"/collections", `{"instanceIds":[null],"allowlistRevision":1}`},
		{"/collections", `{"instanceIds":[1],"allowlistRevision":1}` + strings.Repeat(" ", 1<<20)},
		{"/imports/1/confirm", `{"revision":1,"entries":[{"entryId":1}]}`},
		{"/imports/1/confirm", `{"revision":1,"entries":[{"entryId":1,"selected":true,"selected":false}]}`},
		{"/imports/1/confirm", `{"revision":1,"entries":[{"entryId":1,"selected":true},{"entryId":1,"selected":false}]}`},
		{"/conflicts/1/resolve", `{"revision":1,"decision":"git","content":"忽略的正文"}`},
		{"/imports/preview", `{"sourceType":"legacy","sourceId":1,"revision":"1","instanceId":0}`},
	} {
		t.Run(fmt.Sprintf("请求体%d", i), func(t *testing.T) {
			req := httptest.NewRequest("POST", importRouteRoot+tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+f.member)
			w := httptest.NewRecorder()
			f.r.ServeHTTP(w, req)
			require.Equal(t, 400, w.Code, tc.path)
			require.JSONEq(t, `{"error":"INVALID_REQUEST"}`, w.Body.String())
		})
	}
	require.Zero(t, f.worker.calls.Load())
}

// TestGitOpsImportAudit 验证只读采集不需要工作区写权限，且成功和失败均只留固定摘要。
func TestGitOpsImportAudit(t *testing.T) {
	f := newImportRouteFixture(t)
	f.deny(t, "workspace.write")
	allow := f.request(t, f.member, "GET", "/collection-allowlists/"+itoa(f.own), nil, 200)
	w := f.request(t, f.member, "POST", "/collections", gin.H{"instanceIds": []uint{f.own}, "allowlistRevision": parseJSON(t, allow)["revision"]}, 201)
	collection := parseJSON(t, w)
	require.NotContains(t, collection, "taskId")
	id, ok := collection["collectionId"].(string)
	require.True(t, ok)
	require.NoError(t, uuid.Validate(id))
	f.request(t, f.member, "GET", "/collections/"+id, nil, 200)
	require.Positive(t, f.worker.calls.Load())
	require.NoError(t, f.db.Create(&model.GitOpsDrift{OwnerID: f.uid, InstanceID: f.own, State: gitops.DriftStateUnknown, Path: "server.properties", ExpectedHash: strings.Repeat("a", 64)}).Error)
	w = f.request(t, f.member, "POST", "/drift/"+itoa(f.own)+"/sample", nil, 200)
	require.NotContains(t, parseJSON(t, w), "taskId")
	const text = "正文不应进入审计或响应"
	f.request(t, f.member, "POST", "/conflicts/1/resolve", gin.H{"revision": 1, "decision": "manual", "content": text}, 403)
	f.request(t, f.member, "POST", "/imports/preview", gin.H{"sourceType": "legacy", "sourceId": 1, "content": text}, 400)
	var logs []model.AuditLog
	require.NoError(t, f.db.Where("user_id = ? AND action LIKE ?", f.uid, "gitops.%").Order("id").Find(&logs).Error)
	require.Len(t, logs, 4)
	for i, row := range logs {
		require.Equal(t, i >= 2, row.Failed)
		require.NotEmpty(t, row.Action)
		require.Equal(t, float64([]int{201, 200, 403, 400}[i]), auditcheck.Detail(t, row.Detail, "status")["status"])
		require.Equal(t, []string{"", "", "FORBIDDEN", "INVALID_REQUEST"}[i], row.Error)
		if i >= 2 {
			require.True(t, row.TargetID == "" || row.TargetID == "1", "拒绝的请求不应记录正文")
		}
	}
	require.Equal(t, id, logs[0].TargetID)
	require.Equal(t, itoa(f.own), logs[1].TargetID)
}

// 各授权场景各自建立来源和登录态，避免串接多个正常场景耗尽同一测试路由的写入限额。
func newImportLegacyFixture(t *testing.T) (*importRouteFixture, model.GitOpsSource, []model.ConfigLayerVersion) {
	t.Helper()
	f := newImportRouteFixture(t)
	var layers []model.ConfigLayerVersion
	src := model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Revision: 2, Owner: "team", Repo: "config", Branch: "main", Enabled: true}, Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40)}
	require.NoError(t, f.db.Create(&src).Error)
	cfg := model.ConfigFile{ID: 51, Name: "server.properties", Format: model.ConfigFormatProperties}
	require.NoError(t, f.db.Create(&cfg).Error)
	org := model.InstanceGroupNode{ID: 17, Name: "本组实例所在的组织"}
	require.NoError(t, f.db.Create(&org).Error)
	require.NoError(t, f.db.Create(&model.InstanceGroupMember{InstanceID: f.own, GroupID: org.ID}).Error)
	for i, scope := range []struct {
		level model.ConfigScopeLevel
		ref   uint
	}{{model.ConfigScopeGroup, org.ID}, {model.ConfigScopeInstance, f.own}} {
		layer := model.ConfigLayerVersion{ID: uint(300 + i), ConfigFileID: cfg.ID, ScopeLevel: scope.level, ScopeRefID: scope.ref, VersionNo: 1, Content: "motd=legacy"}
		layer.ContentHash = fmt.Sprintf("%x", sha256.Sum256([]byte(layer.Content)))
		require.NoError(t, f.db.Create(&layer).Error)
		layers = append(layers, layer)
	}
	return f, src, layers
}

// TestGitOpsImportLegacyAccess 用真实层版本验证隐式实例、组织分组和操作员隔离。
func TestGitOpsImportLegacyAccess(t *testing.T) {
	f, _, layers := newImportLegacyFixture(t)
	limited := f.scopedToken(t, f.sibling)
	for _, layer := range layers {
		body := gin.H{"sourceType": "legacy", "sourceId": layer.ConfigFileID, "revision": itoa(layer.ID), "environment": "test"}
		f.request(t, limited, "POST", "/imports/preview", body, 404)
		w := f.request(t, f.member, "POST", "/imports/preview", body, 200)
		var preview gitops.ImportPreviewResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &preview))
		require.NotZero(t, preview.ID)
		require.Len(t, preview.Entries, 1)
		require.NotContains(t, w.Body.String(), layer.Content)
		f.request(t, limited, "GET", "/imports/"+itoa(preview.ID), nil, 404)
	}
}

// TestGitOpsImportConflictAccess 检查三源裁决与确认前后的权限交集与审计。
func TestGitOpsImportConflictAccess(t *testing.T) {
	f, src, layers := newImportLegacyFixture(t)
	limited := f.scopedToken(t, f.sibling)
	allow := f.request(t, f.member, "GET", "/collection-allowlists/"+itoa(f.own), nil, 200)
	collection := f.request(t, f.member, "POST", "/collections", gin.H{"instanceIds": []uint{f.own, f.sibling}, "allowlistRevision": parseJSON(t, allow)["revision"]}, 201)
	body := gin.H{"sourceType": "flat_git", "sourceId": src.ID, "revision": src.Commit, "legacyVersionIds": []uint{layers[1].ID}, "instanceId": f.own, "collectionId": parseJSON(t, collection)["collectionId"]}
	// 即便能访问选中实例，也不能借导入读取已收窄范围外的同批目标。
	onlySelected := f.scopedToken(t, f.own)
	before := f.worker.calls.Load()
	f.request(t, limited, "POST", "/imports/preview", body, 404)
	f.request(t, onlySelected, "POST", "/imports/preview", body, 404)
	require.Equal(t, before, f.worker.calls.Load())
	w := f.request(t, f.member, "POST", "/imports/preview", body, 200)
	var preview gitops.ImportPreviewResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &preview))
	require.Len(t, preview.Entries, 1)
	require.NotContains(t, parseJSON(t, w), "taskId")
	entry := preview.Entries[0]
	require.NotZero(t, entry.ConflictID)
	path := "/imports/" + itoa(preview.ID)
	conflicts := "/conflicts?batchId=" + itoa(preview.ID)
	resolve := "/conflicts/" + itoa(entry.ConflictID) + "/resolve"
	const manual = "motd=manual-only-in-workspace"
	decision := gin.H{"revision": 1, "decision": "manual", "content": manual}
	confirm := gin.H{"revision": preview.Revision, "entries": []gin.H{{"entryId": entry.ID, "selected": true}}}
	require.NotEmpty(t, entry.InstanceHash)
	require.NotContains(t, w.Body.String(), importRouteText)
	for _, token := range []string{limited, onlySelected, f.admin} {
		f.request(t, token, "GET", path, nil, 404)
		f.request(t, token, "GET", conflicts, nil, 404)
		f.request(t, token, "POST", resolve, decision, 404)
		f.request(t, token, "POST", path+"/confirm", confirm, 404)
	}
	f.deny(t, "workspace.write")
	f.request(t, f.member, "GET", conflicts, nil, 200)
	f.request(t, f.member, "POST", resolve, decision, 403)
	f.request(t, f.member, "POST", path+"/confirm", confirm, 403)
	require.NoError(t, f.authz.Permissions().SetUserOverrides(f.uid, nil))
	w = f.request(t, f.member, "POST", resolve, decision, 200)
	require.NotContains(t, w.Body.String(), manual)
	w = f.request(t, f.member, "GET", path, nil, 200)
	confirm["revision"] = parseJSON(t, w)["revision"]
	w = f.request(t, f.member, "POST", path+"/confirm", confirm, 200)
	require.NotEmpty(t, parseJSON(t, w)["workspaceId"])
	require.NotContains(t, w.Body.String(), manual)
	var audit []model.AuditLog
	require.NoError(t, f.db.Where("action = ? AND failed = ?", "gitops.conflict.resolve", false).Find(&audit).Error)
	require.Len(t, audit, 1)
	require.Equal(t, itoa(entry.ConflictID), audit[0].TargetID)
	require.Empty(t, audit[0].Error)
	require.Equal(t, float64(200), auditcheck.Detail(t, audit[0].Detail, "status")["status"])
	f.deny(t, "instance.read")
	f.request(t, f.member, "GET", path, nil, 404)
	f.request(t, f.member, "POST", path+"/confirm", confirm, 404)
	f.request(t, f.member, "POST", "/imports/preview", body, 403)
	// 无任何实例或旧层的纯配置源预览，不应额外要求实例权限。
	w = f.request(t, f.member, "POST", "/imports/preview", gin.H{"sourceType": "flat_git", "sourceId": src.ID, "revision": src.Commit, "environment": "test", "type": "lobby"}, 200)
	require.Contains(t, w.Body.String(), "environments/test/types/lobby/server.properties")
}

func TestManagedBaselineRequiresWriteAndCompleteInput(t *testing.T) {
	f := newImportRouteFixture(t)
	path := "/managed-files/" + itoa(f.own) + "/adopt"
	body := gin.H{"batchId": 1, "entryId": 1, "sourceCommit": strings.Repeat("a", 40), "previousId": 1, "previousEntryId": 1, "previousCommit": strings.Repeat("b", 40), "previousHash": strings.Repeat("c", 64)}
	f.request(t, f.member, "POST", path, body, http.StatusForbidden)
	for _, name := range []string{"previousId", "previousEntryId", "previousCommit", "previousHash"} {
		v := body[name]
		delete(body, name)
		f.request(t, f.admin, "POST", path, body, http.StatusBadRequest)
		body[name] = v
	}
	require.Zero(t, f.worker.calls.Load())
}
