package router

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupTrashPathGuardRoute(t *testing.T) (*gin.Engine, string, uint) {
	t.Helper()
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	instanceID := createInstanceViaAPI(t, r, token, 1, 0)
	return r, token, instanceID
}

func TestFileRoutes_RejectTrashPath(t *testing.T) {
	const trashPath = ".jianmanager-trash/deleted.jar"

	cases := []struct {
		name   string
		method string
		path   func(uint) string
		body   map[string]interface{}
	}{
		{
			name:   "单文件下载",
			method: http.MethodGet,
			path:   func(id uint) string { return "/api/v1/instances/" + itoa(id) + "/files/download?path=" + trashPath },
		},
		{
			name:   "批量下载",
			method: http.MethodPost,
			path:   func(id uint) string { return "/api/v1/instances/" + itoa(id) + "/files/archive" },
			body:   map[string]interface{}{"paths": []string{trashPath}},
		},
		{
			name:   "搜索范围",
			method: http.MethodPost,
			path:   func(id uint) string { return "/api/v1/instances/" + itoa(id) + "/files/search" },
			body:   map[string]interface{}{"query": "motd", "rootPath": ".jianmanager-trash"},
		},
		{
			name:   "归档条目",
			method: http.MethodGet,
			path: func(id uint) string {
				return "/api/v1/instances/" + itoa(id) + "/files/archive/entries?path=" + trashPath
			},
		},
		{
			name:   "归档读取",
			method: http.MethodGet,
			path: func(id uint) string {
				return "/api/v1/instances/" + itoa(id) + "/files/archive/read?path=" + trashPath + "&entry=Main.class"
			},
		},
		{
			name:   "反编译",
			method: http.MethodPost,
			path:   func(id uint) string { return "/api/v1/instances/" + itoa(id) + "/files/decompile" },
			body:   map[string]interface{}{"path": trashPath},
		},
		{
			name:   "修改权限",
			method: http.MethodPost,
			path:   func(id uint) string { return "/api/v1/instances/" + itoa(id) + "/files/chmod" },
			body:   map[string]interface{}{"path": trashPath, "mode": "600"},
		},
		{
			name:   "历史版本",
			method: http.MethodGet,
			path:   func(id uint) string { return "/api/v1/instances/" + itoa(id) + "/files/versions?path=" + trashPath },
		},
		{
			name:   "历史差异",
			method: http.MethodGet,
			path: func(id uint) string {
				return "/api/v1/instances/" + itoa(id) + "/files/diff?path=" + trashPath + "&from=1"
			},
		},
		{
			name:   "历史回滚",
			method: http.MethodPost,
			path:   func(id uint) string { return "/api/v1/instances/" + itoa(id) + "/files/rollback" },
			body:   map[string]interface{}{"path": trashPath, "versionId": 1},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, token, instanceID := setupTrashPathGuardRoute(t)
			w := makeRequest(r, tc.method, tc.path(instanceID), tc.body, token)
			require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
			body := parseJSON(t, w)
			require.Equal(t, "BUSINESS_ERROR", body["error"])
			require.Contains(t, body["message"], "回收站")
		})
	}
}
