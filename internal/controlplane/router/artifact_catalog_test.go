package router

import (
	"bytes"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
)

func TestArtifactCatalogMultipartReupload(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(t.TempDir())
	require.NoError(t, err)
	assets := service.NewAssetService(db, root)
	catalog := service.NewArtifactCatalogService(assets)
	r := gin.New()
	group := r.Group("/api/v1", func(c *gin.Context) {
		c.Set(middleware.CtxAccess, &service.UserAccess{UserID: 1, IsPlatformAdmin: true})
	})
	NewAssetHandler(assets).RegisterRoutes(group)
	artifactCatalogHandler{catalog: catalog}.registerRoutes(group)
	const base = "/api/v1/artifact-catalog"
	data := []byte("catalog bytes")
	upload := func(name string, expected int) map[string]any {
		w := uploadAsset(t, r, "", "core", name, data, map[string]string{"name": "paper"})
		require.Equal(t, expected, w.Code, w.Body.String())
		return parseJSON(t, w)
	}
	first := upload("paper.jar", 201)
	id := uint(first["id"].(float64))
	path := root.Abs(first["relPath"].(string))
	body := map[string]any{"assetId": id, "sha256": first["sha256"], "type": "core", "packageKey": "paper", "sourceKey": "local", "version": "A"}
	require.Equal(t, 201, makeRequest(r, "POST", base, body, "").Code)
	require.NoError(t, os.Remove(path))
	require.Equal(t, 422, makeRequest(r, "POST", base, body, "").Code)
	unavailable := func() any {
		return parseJSON(t, makeRequest(r, "GET", base+"?state=unavailable", nil, ""))["total"]
	}
	require.EqualValues(t, 1, unavailable())
	again := upload("renamed.bin", 201)
	require.Equal(t, first["id"], again["id"])
	require.Equal(t, first["relPath"], again["relPath"])
	require.EqualValues(t, 0, unavailable())
	require.Equal(t, 200, makeRequest(r, "POST", base, body, "").Code)
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte{'x'}, len(data)), 0o600))
	require.Equal(t, "CHECKSUM_MISMATCH", upload("retry.jar", 422)["error"])
	require.EqualValues(t, 1, unavailable())
	require.Equal(t, 409, makeRequest(r, "DELETE", "/api/v1/assets/"+itoa(id), nil, "").Code)
}

func TestArtifactCatalogAdminAndContract(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	admin := getAdminToken(t, r)
	member := getMemberToken(t, r, "viewer", "password123")
	operator := gateUserToken(t, r, db, service.NewAuthzService(db), service.NewUserService(db), "catalogops", []string{"node.manage", "node.read"}, 0)
	const path = "/api/v1/artifact-catalog"
	for _, route := range []struct{ method, path string }{{"GET", path}, {"POST", path}, {"GET", path + "/assets/1"}} {
		require.Equal(t, http.StatusUnauthorized, makeRequest(r, route.method, route.path, nil, "").Code)
		for _, token := range []string{member, operator} {
			w := makeRequest(r, route.method, route.path, nil, token)
			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			require.Equal(t, "FORBIDDEN", parseJSON(t, w)["error"])
		}
	}
	w := uploadAsset(t, r, admin, "core", "paper.jar", []byte("first"), map[string]string{"name": "paper", "version": "old", "sourceUrl": "https://example.invalid/private", "metadata": "private-data"})
	require.Equal(t, http.StatusCreated, w.Code)
	asset := parseJSON(t, w)
	id := itoa(uint(asset["id"].(float64)))
	get := func(query string) map[string]any {
		w := makeRequest(r, "GET", path+query, nil, admin)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		for _, key := range []string{"private", "sourceUrl", "metadata", "relPath", "storageChannelId", "var/artifacts"} {
			require.NotContains(t, w.Body.String(), key)
		}
		return parseJSON(t, w)
	}
	otherType := parseJSON(t, uploadAsset(t, r, admin, "blob", "other.bin", []byte("other"), nil))
	w = makeRequest(r, "GET", path+"/assets/"+itoa(uint(otherType["id"].(float64))), nil, admin)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, "ASSET_NOT_FOUND", parseJSON(t, w)["error"])
	page := get("?type=core&state=pending&keyword=PAPER")
	require.EqualValues(t, 1, page["total"])
	require.EqualValues(t, 20, page["pageSize"])
	entry := page["items"].([]any)[0].(map[string]any)
	require.Contains(t, entry, "id")
	require.Nil(t, entry["id"])
	require.Equal(t, "old", entry["version"])
	require.Empty(t, get("/assets/" + id)["versions"])
	body := map[string]any{"assetId": asset["id"], "sha256": strings.ToUpper(asset["sha256"].(string)), "type": "core", "packageKey": "paper", "sourceKey": "local", "version": "A"}
	post := func(code int, reason string) map[string]any {
		w := makeRequest(r, "POST", path, body, admin)
		require.Equal(t, code, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "private")
		got := parseJSON(t, w)
		if reason != "" {
			require.Equal(t, reason, got["error"])
		}
		return got
	}
	body["path"] = "private"
	post(400, "INVALID_REQUEST")
	delete(body, "path")
	body["type"] = "plugin"
	post(422, "ASSET_TYPE_MISMATCH")
	body["type"] = "core"
	created := post(201, "")
	require.Equal(t, "registered", created["state"])
	require.Equal(t, asset["sha256"], created["sha256"])
	require.Equal(t, created, post(200, ""))
	detail := get("/assets/" + id)
	require.Equal(t, created, detail["versions"].([]any)[0])
	require.EqualValues(t, 1, detail["references"].(map[string]any)["catalogVersions"])
	w = makeRequest(r, "DELETE", "/api/v1/assets/"+id, nil, admin)
	require.Equal(t, http.StatusConflict, w.Code)
	require.Equal(t, "CATALOG_VERSION", parseJSON(t, w)["reason"])
	other := parseJSON(t, uploadAsset(t, r, admin, "core", "paper.jar", []byte("second"), nil))
	body["assetId"], body["sha256"] = other["id"], other["sha256"]
	post(409, "VERSION_CONFLICT")
	body["sha256"] = asset["sha256"]
	post(422, "CHECKSUM_MISMATCH")
	body["assetId"] = 999999
	post(404, "ASSET_NOT_FOUND")
	for _, query := range []string{"?page=0", "?pageSize=invalid", "?page=-1", "?state=absent", "?type=blob", "/assets/0", "/assets/no-id"} {
		w = makeRequest(r, "GET", path+query, nil, admin)
		require.Equal(t, http.StatusBadRequest, w.Code, query)
		require.Equal(t, "INVALID_REQUEST", parseJSON(t, w)["error"])
	}
	require.EqualValues(t, 100, get("?pageSize=999")["pageSize"])
	var audits []model.AuditLog
	require.NoError(t, db.Where("action = ?", "artifact_catalog.register").Find(&audits).Error)
	var success, failure int
	reasons := []string{`"reason":"INVALID_REQUEST"`, `"reason":"ASSET_TYPE_MISMATCH"`, `"reason":"VERSION_CONFLICT"`, `"reason":"CHECKSUM_MISMATCH"`, `"reason":"ASSET_NOT_FOUND"`}
	readable := []string{"登记参数不符合约定", "请求格式不符合登记契约", "关联资产不存在", "该版本身份已绑定其他摘要", "关联资产类型不匹配", "资产记录或实际文件摘要不匹配"}
	seenReasons := map[string]bool{}
	for _, row := range audits {
		require.NotContains(t, row.Detail+row.Error, "private")
		if row.Failed {
			require.Contains(t, readable, row.Error)
			var matched string
			for _, marker := range reasons {
				if strings.Contains(row.Detail, marker) {
					matched = marker
				}
			}
			require.NotEmpty(t, matched, row.Detail)
			seenReasons[matched] = true
			failure++
		} else {
			success++
		}
	}
	require.Equal(t, 2, success)
	require.GreaterOrEqual(t, failure, 5)
	require.Len(t, seenReasons, len(reasons), "每个业务拒绝都应写入固定中文原因和稳定机器码")
}

// TestArtifactCatalogRegisterAuditsExactlyOnce 登记审计去重回归：
// 一次成功登记在审计表中必须恰好一行，且 detail 含 versionId/created——
// 该行由 handler 以固定字段精确记录，中间件豁免后不会再有第二条无维度重复行。
func TestArtifactCatalogRegisterAuditsExactlyOnce(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	admin := getAdminToken(t, r)
	const path = "/api/v1/artifact-catalog"

	w := uploadAsset(t, r, admin, "core", "paper.jar", []byte("once"), nil)
	require.Equal(t, http.StatusCreated, w.Code)
	asset := parseJSON(t, w)

	body := map[string]any{"assetId": asset["id"], "sha256": asset["sha256"], "type": "core", "packageKey": "paper", "sourceKey": "local", "version": "A"}
	w = makeRequest(r, "POST", path, body, admin)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var rows []model.AuditLog
	require.NoError(t, db.Where("action = ?", "artifact_catalog.register").Find(&rows).Error)
	require.Len(t, rows, 1, "一次登记必须恰好一条审计（豁免生效前若中间件双写则为两条）")
	require.False(t, rows[0].Failed)
	require.Contains(t, rows[0].Detail, `"versionId":`)
	require.Contains(t, rows[0].Detail, `"created":true`)
}
