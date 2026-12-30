package router

import (
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"net/http"
	"testing"
)

func TestWorkspaceQueries(t *testing.T) {
	db := setupTestDB(t)
	node := createTestNode(t, db)
	a := createNetworkResourceInstance(t, db, node.ID, "z_one", model.InstanceRoleBackend, 25580)
	b := createNetworkResourceInstance(t, db, node.ID, "a-two", model.InstanceRoleBackend, 25581)
	other := createNetworkResourceInstance(t, db, node.ID, "z-three", model.InstanceRoleProxy, 25582)
	require.NoError(t, db.Model(a).Updates(map[string]any{"tags": "[\"cyan\",\"env:test\"]", "process_type": "direct"}).Error)
	require.NoError(t, db.Model(b).Updates(map[string]any{"tags": "[\"olive\"]", "process_type": "daemon"}).Error)
	groups := service.NewInstanceGroupService(db)
	top, err := groups.Create("top", nil)
	require.NoError(t, err)
	leaf, err := groups.Create("leaf", &top.ID)
	require.NoError(t, err)
	_, _, err = groups.AddMembers(top.ID, []uint{a.ID})
	require.NoError(t, err)
	_, _, err = groups.AddMembers(leaf.ID, []uint{a.ID, b.ID})
	require.NoError(t, err)
	svc := service.NewInstanceService(db, nil, nil)
	t.Cleanup(svc.Shutdown)
	h := NewInstanceHandler(svc, service.NewAuthzService(db))
	r := gin.New()
	access := &service.UserAccess{IsPlatformAdmin: true}
	r.Use(func(ctx *gin.Context) { ctx.Set(middleware.CtxAccess, access) })
	r.GET("/search", h.Search)
	r.GET("/aggregate", h.Aggregate)
	r.GET("/filter-options", h.FilterOptions)
	get := func(path string) map[string]any {
		t.Helper()
		res := makeRequest(r, "GET", path, nil, "")
		require.Equal(t, 200, res.Code, path)
		return parseJSON(t, res)
	}
	base := "?instanceGroupId=" + itoa(top.ID)
	for _, tc := range []struct {
		q     string
		want  int
		first string
	}{
		{base + "&sort=serverPort&pageSize=1", 2, a.Name},
		{base + "&sort=serverPort&order=desc&page=2&pageSize=1", 2, a.Name},
		{base + "&processType=direct", 1, a.Name},
		{base + "&q=cyan", 1, a.Name},
		{"?q=z_", 1, a.Name},
		{"?q=%25", 0, ""},
		{"?q=%3A25582", 1, other.Name},
		{"?q=25581", 1, b.Name},
		{"?q=" + node.Name, 3, b.Name},
		{"?instanceGroupId=99999", 0, ""},
	} {
		t.Run(tc.q, func(t *testing.T) {
			result := get("/search" + tc.q)
			require.Equal(t, float64(tc.want), result["total"])
			require.Equal(t, result["total"], get("/aggregate" + tc.q)["total"])
			if tc.first != "" {
				require.Equal(t, tc.first, result["items"].([]any)[0].(map[string]any)["name"])
			}
		})
	}
	for _, route := range []string{"/search", "/aggregate", "/filter-options"} {
		for _, bad := range []string{"?instanceGroupId=-1", "?instanceGroupId=0", "?instanceGroupId=", "?processType=unknown"} {
			require.Equal(t, 400, makeRequest(r, "GET", route+bad, nil, "").Code)
		}
	}
	access.TokenScopedInstanceIDs = map[uint]struct{}{a.ID: {}, other.ID: {}}
	require.Equal(t, []any{"cyan"}, get("/filter-options" + base)["tagOptions"])
	require.Equal(t, float64(1), get("/aggregate" + base)["total"])
}

func TestWorkspaceGroupPlacement(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	groups := service.NewInstanceGroupService(db)
	a, err := groups.Create("one", nil)
	require.NoError(t, err)
	b, err := groups.Create("two", nil)
	require.NoError(t, err)
	child, err := groups.Create("child", &a.ID)
	require.NoError(t, err)
	move := func(id, anchor uint, status int) {
		t.Helper()
		res := makeRequest(r, "PUT", "/api/v1/instance-groups/"+itoa(id), map[string]any{"beforeId": anchor}, token)
		require.Equal(t, status, res.Code, res.Body.String())
	}
	move(b.ID, a.ID, http.StatusOK)
	tree, err := groups.Tree()
	require.NoError(t, err)
	require.Equal(t, b.ID, tree[0].ID)
	move(b.ID, child.ID, http.StatusConflict)
	move(b.ID, b.ID, http.StatusConflict)
	move(b.ID, 0, http.StatusOK)
	tree, err = groups.Tree()
	require.NoError(t, err)
	require.Equal(t, a.ID, tree[0].ID)
}

func TestWorkspaceInstanceTaskSummary(t *testing.T) {
	db := setupTestDB(t)
	svc := service.NewTaskService(db)
	for i, item := range []model.Task{
		{InstanceID: 4, CreatedBy: 8, State: model.TaskStateRunning, Kind: model.TaskKindProvision},
		{InstanceID: 4, CreatedBy: 8, State: model.TaskStateSucceeded, Kind: model.TaskKindClone},
		{InstanceID: 5, CreatedBy: 8, State: model.TaskStateRunning, Kind: model.TaskKindClone},
		{InstanceID: 4, CreatedBy: 9, State: model.TaskStateRunning, Kind: model.TaskKindImport},
	} {
		item.TaskID = "op-" + itoa(uint(i))
		require.NoError(t, db.Create(&item).Error)
	}
	r := gin.New()
	access := &service.UserAccess{UserID: 8}
	r.Use(func(c *gin.Context) { c.Set(middleware.CtxAccess, access) })
	r.GET("/tasks", NewTaskHandler(svc).List)
	res := makeRequest(r, "GET", "/tasks?instanceId=4&activeFirst=1&limit=1", nil, "")
	body := parseJSON(t, res)
	require.Equal(t, float64(2), body["total"])
	require.Equal(t, "op-0", body["items"].([]any)[0].(map[string]any)["taskId"])
	require.Equal(t, 400, makeRequest(r, "GET", "/tasks?instanceId=bad", nil, "").Code)
	access.IsPlatformAdmin = true
	access.TokenScopedInstanceIDs = map[uint]struct{}{5: {}}
	body = parseJSON(t, makeRequest(r, "GET", "/tasks?instanceId=4", nil, ""))
	require.Zero(t, body["total"])
}
