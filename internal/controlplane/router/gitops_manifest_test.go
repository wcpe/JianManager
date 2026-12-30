package router

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
)

func TestGitOpsManifestRoutesPermissionsAndSensitiveFields(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{}, &model.ReleaseManifestVerification{}, &model.ReleaseManifestSupersession{}, &model.ReleaseArtifactLock{}))
	require.NoError(t, db.Create(&model.ReleaseManifest{Revision: 2, SourceCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SourceTree: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Environment: "prod", ArtifactLockID: "lock-1", ConfigDigest: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", ArtifactLockDigest: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", TargetSnapshotDigest: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", Digest: "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", State: gitops.ManifestStateCandidate, CreatedBy: 7}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: 1, TargetID: 42, InstanceRevision: 1, Status: "RUNNING", Online: true, Authorized: true, CapabilitiesDigest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SnapshotDigest: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", DriftState: "unknown"}).Error)
	r := gin.New()
	access := &service.UserAccess{UserID: 7, Nodes: map[string]struct{}{}}
	group := r.Group("/api/v1", func(c *gin.Context) {
		c.Set(middleware.CtxUserID, access.UserID)
		c.Set(middleware.CtxAccess, access)
		c.Next()
	})
	registerGitOpsManifest(group, gitops.NewManifestService(db, nil, nil), service.NewAuthzService(db), nil)
	path := "/api/v1/gitops/manifests/1"
	require.Equal(t, http.StatusForbidden, makeRequest(r, http.MethodGet, path, nil, "").Code)
	access.Nodes["workspace.read"] = struct{}{}
	require.Equal(t, http.StatusForbidden, makeRequest(r, http.MethodGet, path, nil, "").Code)
	access.Nodes["release.read"] = struct{}{}
	access.IsPlatformAdmin = true
	resp := makeRequest(r, http.MethodGet, path, nil, "")
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	require.NotContains(t, resp.Body.String(), "fixture-secret")
	resp = makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests", nil, "")
	require.Equal(t, http.StatusOK, resp.Code)
	require.Contains(t, resp.Body.String(), `"total":1`)
	resp = makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests/1/items", nil, "")
	require.Equal(t, http.StatusOK, resp.Code)
	access.UserID = 8
	resp = makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests", nil, "")
	require.Equal(t, http.StatusOK, resp.Code)
	require.Contains(t, resp.Body.String(), `"total":0`)
	require.Equal(t, http.StatusNotFound, makeRequest(r, http.MethodGet, path, nil, "").Code)
	require.Equal(t, http.StatusNotFound, makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests/1/items", nil, "").Code)

	resp = makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests?unknown=x", nil, "")
	require.Equal(t, http.StatusBadRequest, resp.Code)
}

const artifactLockRoute = "/api/v1/gitops/artifact-locks"

func TestGitOpsArtifactLockRoutePermissionsAndInput(t *testing.T) {
	db := setupTestDB(t)
	actor := model.User{Username: "operator", Role: model.RolePlatformAdmin}
	require.NoError(t, db.Create(&actor).Error)
	access := &service.UserAccess{UserID: actor.ID, IsPlatformAdmin: true, Nodes: map[string]struct{}{
		"release.read": {}, "release.write": {}, "instance.read": {},
	}}
	r := gin.New()
	group := r.Group("/api/v1", func(c *gin.Context) {
		c.Set(middleware.CtxUserID, actor.ID)
		c.Set(middleware.CtxAccess, access)
	})
	registerGitOpsManifest(group, gitops.NewManifestService(db, nil, nil), service.NewAuthzService(db), service.NewAuditService(db))
	const valid = `{"entries":[{"targetId":1,"versionId":1}]}`
	var auditID uint
	check := func(path, contentType, raw string, status int, code string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(raw))
		req.Header.Set("Content-Type", contentType)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		require.Equal(t, code, parseJSON(t, w)["error"])
		require.NotContains(t, w.Body.String(), "fixture-private")
		var audit model.AuditLog
		require.NoError(t, db.Where("id > ? AND action = ?", auditID, "gitops.artifact_lock.create").First(&audit).Error)
		auditID = audit.ID
		require.True(t, audit.Failed)
		require.Equal(t, code, audit.Error)
		require.Empty(t, audit.TargetID)
		require.JSONEq(t, fmt.Sprintf(`{"status":%d}`, status), audit.Detail)
	}
	for _, node := range []string{"release.read", "release.write", "instance.read"} {
		delete(access.Nodes, node)
		check(artifactLockRoute, "application/json", valid, 403, "FORBIDDEN")
		access.Nodes[node] = struct{}{}
	}
	maxBody := valid + strings.Repeat(" ", (60<<10)-len(valid))
	check(artifactLockRoute, "application/json", maxBody, 422, "MISSING_ARTIFACT_DIGEST")
	check(artifactLockRoute+"?extra=fixture-private", "application/json", valid, 400, "INVALID_REQUEST")
	check(artifactLockRoute, "text/plain", valid, 400, "INVALID_REQUEST")
	for _, raw := range []string{
		``, `null`, `[]`, `{}`, `{"entries":null}`, `{"entries":[]}`, `{"entries":[null]}`,
		`{"entries":[],"entries":[{"targetId":1,"versionId":1}]}`,
		`{"entries":[{"targetId":1,"target\u0049d":1,"versionId":1}]}`,
		`{"entries":[{"targetId":1,"versionId":1,"versionId":2}]}`,
		`{"entries":[{"targetId":1,"versionId":1,"path":"fixture-private"}]}`,
		`{"entries":[{"targetId":1,"versionId":1}],"ownerId":7}`,
		`{"Entries":[{"targetId":1,"versionId":1}]}`, `{"entries":[{"targetID":1,"versionId":1}]}`,
		`{"entries":[{"targetId":1}]}`, `{"entries":[{"targetId":0,"versionId":1}]}`,
		`{"entries":[{"targetId":1,"versionId":null}]}`, `{"entries":[{"targetId":1.5,"versionId":1}]}`,
		`{"entries":[{"targetId":1,"versionId":1},{"targetId":1,"versionId":1}]}`,
		valid + ` {}`, valid + ` private`, maxBody + " ",
	} {
		check(artifactLockRoute, "application/json", raw, 400, "INVALID_REQUEST")
	}
}

func TestGitOpsArtifactLockRouteCreateReuseAndAudit(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(t.TempDir())
	require.NoError(t, err)
	assets := service.NewAssetService(db, root)
	catalog := service.NewArtifactCatalogService(assets)
	manifest := gitops.NewManifestService(db, nil, nil)
	manifest.SetArtifactReader(catalog.VerifyArtifactBlob)
	authz := service.NewAuthzService(db)
	tokens := service.NewUserTokenService(db, authz)
	users := service.NewUserService(db)
	jwt := testJWTConfig()
	r := Setup(&Services{
		Auth: service.NewAuthService(db, jwt), Authz: authz, User: users, UserToken: tokens,
		Asset: assets, ArtifactCatalog: catalog, GitOpsManifest: manifest, Audit: service.NewAuditService(db),
	}, jwt.Secret)
	require.Equal(t, 401, makeRequest(r, http.MethodPost, artifactLockRoute, nil, "").Code)
	admin := getAdminToken(t, r)
	uid := findUserIDByUsername(t, db, "admin")
	node := createTestNode(t, db)
	group := model.Group{Name: "测试实例组"}
	require.NoError(t, db.Create(&group).Error)
	first := makeInstanceInGroup(t, db, node.ID, group.ID, "first", model.InstanceStatusRunning)
	second := makeInstanceInGroup(t, db, node.ID, group.ID, "second", model.InstanceStatusStopped)
	member := gateUserToken(t, r, db, authz, users, "operator", []string{"release.read", "release.write", "instance.read"}, group.ID)
	scoped, err := tokens.Create(uid, service.CreateUserTokenRequest{Name: "仅第一台", ScopedInstanceIDs: []uint{first}})
	require.NoError(t, err)
	w := uploadAsset(t, r, admin, "core", "paper.jar", []byte("bytes"), nil)
	require.Equal(t, 201, w.Code, w.Body.String())
	asset := parseJSON(t, w)
	w = makeRequest(r, http.MethodPost, "/api/v1/artifact-catalog", gin.H{
		"assetId": asset["id"], "sha256": asset["sha256"], "type": "core", "packageKey": "paper", "sourceKey": "local", "version": "1.0",
	}, admin)
	require.Equal(t, 201, w.Code, w.Body.String())
	version := parseJSON(t, w)["id"]
	a := gin.H{"targetId": first, "versionId": version}
	b := gin.H{"targetId": second, "versionId": version}
	post := func(token string, status int, entries ...gin.H) map[string]any {
		t.Helper()
		w := makeRequest(r, http.MethodPost, artifactLockRoute, gin.H{"entries": entries}, token)
		require.Equal(t, status, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		return parseJSON(t, w)
	}
	require.Equal(t, "FORBIDDEN", post(member, 403, a, b)["error"])
	require.Equal(t, "FORBIDDEN", post(scoped.Plaintext, 403, a, b)["error"])
	require.Equal(t, "TARGET_UNSUPPORTED", post(admin, 422, gin.H{"targetId": 999999, "versionId": version})["error"])
	created := post(admin, 201, a, b)
	require.Len(t, created, 3)
	require.NotEmpty(t, created["id"])
	require.Regexp(t, "^[0-9a-f]{64}$", created["digest"])
	require.EqualValues(t, 2, created["entryCount"])
	require.Equal(t, created, post(admin, 200, b, a))

	// 复用也必须读回制品：替换同长字节后拒绝，且不泄露文件位置。
	var stored model.Asset
	require.NoError(t, db.First(&stored).Error)
	require.NoError(t, os.WriteFile(assets.AbsPath(&stored), []byte("other"), 0600))
	require.Equal(t, map[string]any{"error": "MISSING_ARTIFACT_DIGEST"}, post(admin, 422, a, b))
	require.NoError(t, os.WriteFile(assets.AbsPath(&stored), []byte("bytes"), 0600))
	require.NoError(t, db.Exec(`CREATE TRIGGER fail_lock BEFORE INSERT ON release_artifact_locks BEGIN SELECT RAISE(ABORT, 'fixture-private'); END`).Error)
	require.Equal(t, map[string]any{"error": "INTERNAL_ERROR"}, post(admin, 500, a))

	// 文件校验期间登录身份失效，必须在触发写事务前拒绝。
	manifest.SetArtifactReader(func(ctx context.Context, asset model.Asset) error {
		if err := catalog.VerifyArtifactBlob(ctx, asset); err != nil {
			return err
		}
		return db.Model(&model.User{}).Where("id = ?", uid).Update("auth_version", 99).Error
	})
	require.Equal(t, "INPUT_CHANGED", post(admin, 409, a)["error"])
	var locks []model.ReleaseArtifactLock
	require.NoError(t, db.Find(&locks).Error)
	require.Len(t, locks, 1)
	require.Equal(t, created["id"], locks[0].ID)
	require.Equal(t, created["digest"], locks[0].Digest)
	var audits []model.AuditLog
	require.NoError(t, db.Where("action = ?", "gitops.artifact_lock.create").Order("id").Find(&audits).Error)
	require.Len(t, audits, 8)
	for i, expected := range []struct {
		status int
		code   string
	}{
		{403, "FORBIDDEN"}, {403, "FORBIDDEN"}, {422, "TARGET_UNSUPPORTED"},
		{201, ""}, {200, ""}, {422, "MISSING_ARTIFACT_DIGEST"}, {500, "INTERNAL_ERROR"}, {409, "INPUT_CHANGED"},
	} {
		row := audits[i]
		if i == 0 {
			require.Equal(t, findUserIDByUsername(t, db, "operator"), row.UserID)
		} else {
			require.Equal(t, uid, row.UserID)
		}
		require.Equal(t, "release_artifact_lock", row.TargetType)
		require.Equal(t, expected.code != "", row.Failed)
		require.Equal(t, expected.code, row.Error)
		require.JSONEq(t, fmt.Sprintf(`{"status":%d}`, expected.status), row.Detail)
		if row.Failed {
			require.Empty(t, row.TargetID)
		} else {
			require.Equal(t, created["id"], row.TargetID)
		}
	}
}
