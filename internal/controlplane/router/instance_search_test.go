package router

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// 验证 /instances/search 与 /:id 静态/参数同级共存（gin 不 panic）+ 分页信封 + 鉴权。
func TestInstance_Search_PaginatedEnvelope(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)

	for i := 0; i < 3; i++ {
		require.NoError(t, db.Create(&model.Instance{
			NodeID: 1, Name: "srv-" + itoa(uint(i)), Type: model.InstanceTypeGeneric,
			ProcessType: model.ProcessTypeDirect, StartCommand: "x",
			Status: model.InstanceStatusStopped, Role: model.InstanceRoleUniversal,
		}).Error)
	}

	w := makeRequest(r, "GET", "/api/v1/instances/search?page=1&pageSize=2", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	resp := parseJSON(t, w)
	assert.Equal(t, float64(3), resp["total"])
	assert.Equal(t, float64(1), resp["page"])
	assert.Equal(t, float64(2), resp["pageSize"])
	items, ok := resp["items"].([]interface{})
	require.True(t, ok, "items 应为数组")
	assert.Len(t, items, 2)

	// 末页余 1
	w = makeRequest(r, "GET", "/api/v1/instances/search?page=2&pageSize=2", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	resp = parseJSON(t, w)
	items, _ = resp["items"].([]interface{})
	assert.Len(t, items, 1)
}

// 验证 /instances/aggregate 计数信封。
func TestInstance_Aggregate_Counts(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)

	for i, st := range []model.InstanceStatus{model.InstanceStatusRunning, model.InstanceStatusRunning, model.InstanceStatusStopped} {
		require.NoError(t, db.Create(&model.Instance{
			NodeID: 1, Name: "a" + itoa(uint(i)), Type: model.InstanceTypeGeneric,
			ProcessType: model.ProcessTypeDirect, StartCommand: "x", Status: st, Role: model.InstanceRoleUniversal,
		}).Error)
	}

	w := makeRequest(r, "GET", "/api/v1/instances/aggregate", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	resp := parseJSON(t, w)
	assert.Equal(t, float64(3), resp["total"])
	byStatus, ok := resp["byStatus"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, float64(2), byStatus["RUNNING"])
	assert.Equal(t, float64(1), byStatus["STOPPED"])
	assert.Equal(t, float64(0), byStatus["CRASHED"], "缺席状态零补 0")
}

// 无权限令牌应 403（鉴权门）。
func TestInstance_Search_Forbidden(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	// 不带 token
	w := makeRequest(r, "GET", "/api/v1/instances/search", nil, "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestInstanceFilterOptionsAcrossPages(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	admin := getAdminToken(t, r)
	node := createTestNode(t, db)
	second := createTestNodeWithSuffix(t, db, "filter-other")
	group := createGroupViaAPI(t, r, admin, "可见实例")
	for i, item := range []struct {
		nodeID uint
		tags   string
	}{
		{node.ID, `["env:prod","lobby","lobby","region:east","zone:a"]`},
		{node.ID, `["env:dev","survival","environment:legacy","namespace:dev"]`},
		{node.ID, `["env:private","private"]`},
		{second.ID, `["env:other","remote"]`},
	} {
		inst := createNetworkResourceInstance(t, db, item.nodeID, "facet-"+itoa(uint(i+1)), model.InstanceRoleUniversal, 25565+i)
		require.NoError(t, db.Model(inst).Update("tags", item.tags).Error)
		if i != 2 {
			require.NoError(t, db.Create(&model.GroupInstance{GroupID: group, InstanceID: inst.ID}).Error)
		}
	}

	viewer := getMemberToken(t, r, "options-reader", "password123")
	userID := findUserIDByUsername(t, db, "options-reader")
	setGlobalRole(t, db, userID, model.RoleGroupViewer)
	addMemberViaAPI(t, r, admin, group, userID, model.GroupMemberRoleMember)
	base := "/api/v1/instances/filter-options?nodeId=" + itoa(node.ID)
	get := func(url string) map[string]any {
		t.Helper()
		w := makeRequest(r, http.MethodGet, url, nil, viewer)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return parseJSON(t, w)
	}
	require.Equal(t, http.StatusUnauthorized, makeRequest(r, http.MethodGet, base, nil, "").Code)
	require.Equal(t, http.StatusBadRequest, makeRequest(r, http.MethodGet, "/api/v1/instances/filter-options?nodeId=0", nil, admin).Code)
	page := get("/api/v1/instances/search?nodeId=" + itoa(node.ID) + "&page=1&pageSize=1")
	require.Len(t, page["items"], 1)
	require.Equal(t, float64(2), page["total"])
	// 即使只看一条记录，候选也要覆盖另一页，同时忽略没有读取权限的组和其他节点。
	all := get(base + "&page=1&pageSize=1")
	require.Len(t, all, 2)
	require.Equal(t, map[string]any{
		"envOptions": []any{"dev", "prod"},
		"tagOptions": []any{"environment:legacy", "lobby", "namespace:dev", "survival"},
	}, all)
	selected := get(base + "&env=prod")
	require.Equal(t, map[string]any{
		"envOptions": []any{"dev", "prod"},
		"tagOptions": []any{"lobby"},
	}, selected)
	none := get(base + "&q=absent")
	require.Equal(t, map[string]any{"envOptions": []any{}, "tagOptions": []any{}}, none)
}

func TestInstanceQueryTokenScope(t *testing.T) {
	db := setupTestDB(t)
	node := createTestNode(t, db)
	other := createTestNodeWithSuffix(t, db, "outside")
	a := createNetworkResourceInstance(t, db, node.ID, "allowed", model.InstanceRoleUniversal, 25565)
	b := createNetworkResourceInstance(t, db, other.ID, "other-node", model.InstanceRoleUniversal, 25566)
	c := createNetworkResourceInstance(t, db, node.ID, "other-instance", model.InstanceRoleUniversal, 25567)
	for _, inst := range []*model.Instance{a, b, c} {
		require.NoError(t, db.Model(inst).Update("tags", `["`+inst.Name+`"]`).Error)
	}
	handler := NewInstanceHandler(service.NewInstanceService(db, nil, nil), service.NewAuthzService(db))
	t.Run("缺少实例读取权限", func(t *testing.T) {
		r := gin.New()
		r.Use(func(ctx *gin.Context) { ctx.Set(middleware.CtxAccess, &service.UserAccess{}) })
		r.GET("/filter-options", handler.FilterOptions)
		w := makeRequest(r, http.MethodGet, "/filter-options", nil, "")
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Equal(t, "FORBIDDEN", parseJSON(t, w)["error"])
	})
	for _, tc := range []struct {
		name  string
		scope *service.UserAccess
		want  []any
	}{
		{"节点与实例范围取交集", &service.UserAccess{IsPlatformAdmin: true,
			TokenScopedInstanceIDs: map[uint]struct{}{a.ID: {}, b.ID: {}}, TokenScopedNodeIDs: map[uint]struct{}{node.ID: {}}}, []any{a.Name}},
		{"空实例授权", &service.UserAccess{IsPlatformAdmin: true, TokenScopedInstanceIDs: map[uint]struct{}{}}, []any{}},
		{"空节点授权", &service.UserAccess{IsPlatformAdmin: true, TokenScopedNodeIDs: map[uint]struct{}{}}, []any{}},
		{"没有可见组", &service.UserAccess{Nodes: map[string]struct{}{string(service.PermInstanceRead): {}}}, []any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.Use(func(ctx *gin.Context) { ctx.Set(middleware.CtxAccess, tc.scope) })
			r.GET("/search", handler.Search)
			r.GET("/aggregate", handler.Aggregate)
			r.GET("/filter-options", handler.FilterOptions)
			agg := makeRequest(r, http.MethodGet, "/aggregate", nil, "")
			require.Equal(t, http.StatusOK, agg.Code)
			body := parseJSON(t, agg)
			require.Equal(t, float64(len(tc.want)), body["total"])
			opts := makeRequest(r, http.MethodGet, "/filter-options", nil, "")
			require.Equal(t, http.StatusOK, opts.Code)
			require.Equal(t, map[string]any{"envOptions": []any{}, "tagOptions": tc.want}, parseJSON(t, opts))
			res := makeRequest(r, http.MethodGet, "/search", nil, "")
			require.Equal(t, http.StatusOK, res.Code)
			require.Equal(t, float64(len(tc.want)), parseJSON(t, res)["total"])
		})
	}
}
