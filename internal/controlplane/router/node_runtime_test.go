package router

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestNodeRuntime_ArtifactCache_RequiresAdmin 非平台管理员访问制品缓存端点回 403。
func TestNodeRuntime_ArtifactCache_RequiresAdmin(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	_ = getAdminToken(t, r) // 先建管理员，避免后续注册被首启引导拦截
	memberToken := getMemberToken(t, r, "member1", "password123")
	node := createTestNode(t, db)

	w := makeRequest(r, http.MethodGet, "/api/v1/nodes/"+itoa(node.ID)+"/artifact-cache", nil, memberToken)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

// TestNodeRuntime_ArtifactCache_OfflineNode 管理员访问离线节点的缓存端点回 503 NODE_OFFLINE。
func TestNodeRuntime_ArtifactCache_OfflineNode(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db) // 测试无 Worker 连接 → 离线

	w := makeRequest(r, http.MethodGet, "/api/v1/nodes/"+itoa(node.ID)+"/artifact-cache", nil, token)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}

// TestNodeRuntime_Browse_OfflineNode 目录浏览对离线节点回 503。
func TestNodeRuntime_Browse_OfflineNode(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)

	w := makeRequest(r, http.MethodGet, "/api/v1/nodes/"+itoa(node.ID)+"/browse?path=/opt", nil, token)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}

// TestNodeRuntime_Catalog_MissingVendor 缺 vendor 回 400。
func TestNodeRuntime_Catalog_MissingVendor(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)

	w := makeRequest(r, http.MethodGet, "/api/v1/nodes/"+itoa(node.ID)+"/jdk/catalog", nil, token)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// TestNodeRuntime_SetCap_RejectsNegative 设负上限回 400。
func TestNodeRuntime_SetCap_RejectsNegative(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)

	w := makeRequest(r, http.MethodPut, "/api/v1/nodes/"+itoa(node.ID)+"/artifact-cache/cap",
		map[string]any{"capBytes": -1}, token)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

func TestNodeRuntime_SetCapRequiresExplicitLimit(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)
	for _, body := range []map[string]any{{}, {"capBytes": nil}, {"capBytes": "not-a-limit"}} {
		response := makeRequest(r, http.MethodPut, "/api/v1/nodes/"+itoa(node.ID)+"/artifact-cache/cap", body, token)
		require.Equal(t, http.StatusBadRequest, response.Code)
	}
	// 0 是显式取消上限，必须到达 Worker（此测试节点未接入）。
	w := makeRequest(r, http.MethodPut, "/api/v1/nodes/"+itoa(node.ID)+"/artifact-cache/cap", map[string]any{"capBytes": 0}, token)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestNodeProxy_EditBypassDoesNotReplaceAddress(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)
	endpoint := "/api/v1/nodes/" + itoa(node.ID) + "/proxy"
	original := "http://test-user@proxy.example.com:3128"
	require.NoError(t, db.Model(node).Updates(map[string]any{"proxy_mode": "custom", "proxy_url": original}).Error)
	edit := func(url string) int {
		w := makeRequest(r, http.MethodPatch, endpoint, map[string]any{
			"mode": "custom", "url": url, "keepUrl": true, "noProxy": "localhost",
		}, token)
		require.NotContains(t, w.Body.String(), "test-user")
		return w.Code
	}
	require.Equal(t, http.StatusUnprocessableEntity, edit("http://another.example.com:3128"))
	require.Equal(t, http.StatusOK, edit("http://proxy.example.com:3128"))
	require.NoError(t, db.First(node, node.ID).Error)
	require.Equal(t, original, node.ProxyURL)
	require.Equal(t, "localhost", node.ProxyNoProxy)
}
