package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

const sidebarFreeLayoutPath = "/api/v1/sidebar/free-layout"

func TestSidebarFreeLayout_GetDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	w := makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, token)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	resp := parseJSON(t, w)
	require.Equal(t, float64(1), resp["version"])
	root, ok := resp["root"].([]interface{})
	require.True(t, ok, "root 必须是数组: %s", w.Body.String())
	require.Empty(t, root)
	require.Contains(t, w.Body.String(), `"root":[]`)
}

func TestSidebarFreeLayout_PutAndGet(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	body := map[string]interface{}{
		"version": 1,
		"root": []interface{}{
			map[string]interface{}{"type": "instance", "instanceId": 3},
			map[string]interface{}{
				"type":         "folder",
				"id":           " f_common ",
				"name":         " 常用服 ",
				"items":        []uint{1, 2},
				"pinned":       []uint{1},
				"folderPinned": true,
			},
			map[string]interface{}{"type": "folder", "id": "f_empty", "name": "空组"},
		},
	}

	w := makeRequest(r, http.MethodPut, sidebarFreeLayoutPath, body, token)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	saved := parseJSON(t, w)
	require.Equal(t, float64(1), saved["version"])
	root, ok := saved["root"].([]interface{})
	require.True(t, ok)
	require.Len(t, root, 3)
	folder, ok := root[1].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "f_common", folder["id"])
	require.Equal(t, "常用服", folder["name"])
	require.Equal(t, []interface{}{float64(1), float64(2)}, folder["items"])
	require.Equal(t, []interface{}{float64(1)}, folder["pinned"])
	require.Equal(t, true, folder["folderPinned"])
	emptyFolder, ok := root[2].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, []interface{}{}, emptyFolder["items"])
	require.Equal(t, []interface{}{}, emptyFolder["pinned"])

	// GET 返回同样布局。
	w = makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, token)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	got := parseJSON(t, w)
	require.True(t, reflect.DeepEqual(saved, got), "saved=%v got=%v", saved, got)

	// 再次 PUT 覆盖。
	replacement := map[string]interface{}{
		"version": 1,
		"root": []interface{}{
			map[string]interface{}{"type": "instance", "instanceId": 9},
		},
	}
	w = makeRequest(r, http.MethodPut, sidebarFreeLayoutPath, replacement, token)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	w = makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	got = parseJSON(t, w)
	root, ok = got["root"].([]interface{})
	require.True(t, ok)
	require.Len(t, root, 1)
	node := root[0].(map[string]interface{})
	require.Equal(t, "instance", node["type"])
	require.Equal(t, float64(9), node["instanceId"])
}

func TestSidebarFreeLayout_FolderPinned(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	body := map[string]interface{}{
		"version": 1,
		"root": []interface{}{
			map[string]interface{}{"type": "instance", "instanceId": 1, "folderPinned": true},
			map[string]interface{}{"type": "folder", "id": "f_pin", "name": "置顶组", "folderPinned": true},
			map[string]interface{}{"type": "folder", "id": "f_no", "name": "普通组", "folderPinned": false},
		},
	}
	w := makeRequest(r, http.MethodPut, sidebarFreeLayoutPath, body, token)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	saved := parseJSON(t, w)
	savedRoot := saved["root"].([]interface{})
	_, hasInstanceFlag := savedRoot[0].(map[string]interface{})["folderPinned"]
	require.False(t, hasInstanceFlag, "instance 节点不应输出 folderPinned")
	require.Equal(t, true, savedRoot[1].(map[string]interface{})["folderPinned"])
	_, hasFalseFlag := savedRoot[2].(map[string]interface{})["folderPinned"]
	require.False(t, hasFalseFlag, "folderPinned=false 应省略")

	w = makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, token)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	got := parseJSON(t, w)
	gotRoot := got["root"].([]interface{})
	_, hasInstanceFlag = gotRoot[0].(map[string]interface{})["folderPinned"]
	require.False(t, hasInstanceFlag, "GET 后 instance 节点仍不应含 folderPinned")
	require.Equal(t, true, gotRoot[1].(map[string]interface{})["folderPinned"], "GET 应保留 folderPinned=true")
	_, hasFalseFlag = gotRoot[2].(map[string]interface{})["folderPinned"]
	require.False(t, hasFalseFlag, "folderPinned=false 应省略")
	require.True(t, reflect.DeepEqual(saved, got), "saved=%v got=%v", saved, got)
}

func TestSidebarFreeLayout_InvalidRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	cases := []struct {
		name string
		body interface{}
	}{
		{
			name: "unsupported version",
			body: map[string]interface{}{"version": 2, "root": []interface{}{}},
		},
		{
			name: "duplicate instance",
			body: map[string]interface{}{
				"version": 1,
				"root": []interface{}{
					map[string]interface{}{"type": "instance", "instanceId": 1},
					map[string]interface{}{"type": "folder", "id": "f1", "name": "组", "items": []uint{1}},
				},
			},
		},
		{
			name: "pinned not subset",
			body: map[string]interface{}{
				"version": 1,
				"root": []interface{}{
					map[string]interface{}{"type": "folder", "id": "f1", "name": "组", "items": []uint{1}, "pinned": []uint{2}},
				},
			},
		},
		{
			name: "empty folder name",
			body: map[string]interface{}{
				"version": 1,
				"root": []interface{}{
					map[string]interface{}{"type": "folder", "id": "f1", "name": "   "},
				},
			},
		},
		{
			name: "folder id too long",
			body: map[string]interface{}{
				"version": 1,
				"root": []interface{}{
					map[string]interface{}{"type": "folder", "id": strings.Repeat("a", 65), "name": "组"},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := makeRequest(r, http.MethodPut, sidebarFreeLayoutPath, tc.body, token)
			require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
			resp := parseJSON(t, w)
			require.Equal(t, "INVALID_REQUEST", resp["error"])
			require.NotEmpty(t, resp["message"])
		})
	}

	// 非法 JSON。
	req := httptest.NewRequest(http.MethodPut, sidebarFreeLayoutPath, bytes.NewBufferString("{bad json"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "INVALID_REQUEST", parseJSON(t, w)["error"])

	// 超过 512KiB 请求体。
	big := bytes.NewBufferString(strings.Repeat(" ", 512*1024+10))
	big.WriteString(`{"version":1,"root":[]}`)
	req = httptest.NewRequest(http.MethodPut, sidebarFreeLayoutPath, big)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())
	require.Equal(t, "INVALID_REQUEST", parseJSON(t, w)["error"])
}

func TestSidebarFreeLayout_AuthAndPermissionIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupTestDB(t)
	r := setupTestRouter(db)
	adminToken := getAdminToken(t, r)
	authz := service.NewAuthzService(db)
	userSvc := service.NewUserService(db)

	// 未登录：401。
	w := makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, "")
	require.Equal(t, http.StatusUnauthorized, w.Code, "body=%s", w.Body.String())
	w = makeRequest(r, http.MethodPut, sidebarFreeLayoutPath, map[string]interface{}{
		"version": 1,
		"root":    []interface{}{},
	}, "")
	require.Equal(t, http.StatusUnauthorized, w.Code, "body=%s", w.Body.String())

	// 无 instance.read 权限：403（路由确已注册且受权限组保护，而非 404）。
	noPermToken := gateUserToken(t, r, db, authz, userSvc, "sidebar_noperm", nil, 0)
	w = makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, noPermToken)
	require.Equal(t, http.StatusForbidden, w.Code, "body=%s", w.Body.String())
	w = makeRequest(r, http.MethodPut, sidebarFreeLayoutPath, map[string]interface{}{
		"version": 1,
		"root":    []interface{}{},
	}, noPermToken)
	require.Equal(t, http.StatusForbidden, w.Code, "body=%s", w.Body.String())

	// 两个拥有 instance.read 的普通用户：布局按用户隔离，互不影响。
	tokenA := gateUserToken(t, r, db, authz, userSvc, "sidebar_user_a", []string{"instance.read"}, 0)
	tokenB := gateUserToken(t, r, db, authz, userSvc, "sidebar_user_b", []string{"instance.read"}, 0)

	layoutA := map[string]interface{}{
		"version": 1,
		"root": []interface{}{
			map[string]interface{}{"type": "instance", "instanceId": 1},
		},
	}
	w = makeRequest(r, http.MethodPut, sidebarFreeLayoutPath, layoutA, tokenA)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	// B 初始为空。
	w = makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, tokenB)
	require.Equal(t, http.StatusOK, w.Code)
	gotB := parseJSON(t, w)
	require.Empty(t, gotB["root"].([]interface{}))

	layoutB := map[string]interface{}{
		"version": 1,
		"root": []interface{}{
			map[string]interface{}{"type": "instance", "instanceId": 2},
		},
	}
	w = makeRequest(r, http.MethodPut, sidebarFreeLayoutPath, layoutB, tokenB)
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	// A 仍读到自己的布局；管理员读取自己的默认布局，不受普通用户影响。
	w = makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, tokenA)
	require.Equal(t, http.StatusOK, w.Code)
	gotA := parseJSON(t, w)
	rootA := gotA["root"].([]interface{})
	require.Len(t, rootA, 1)
	require.Equal(t, float64(1), rootA[0].(map[string]interface{})["instanceId"])

	w = makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, tokenB)
	require.Equal(t, http.StatusOK, w.Code)
	gotB = parseJSON(t, w)
	rootB := gotB["root"].([]interface{})
	require.Len(t, rootB, 1)
	require.Equal(t, float64(2), rootB[0].(map[string]interface{})["instanceId"])

	w = makeRequest(r, http.MethodGet, sidebarFreeLayoutPath, nil, adminToken)
	require.Equal(t, http.StatusOK, w.Code)
	gotAdmin := parseJSON(t, w)
	require.Empty(t, gotAdmin["root"].([]interface{}))

	// 响应体可被标准 JSON 解析（防 handler 输出非法 JSON）。
	var raw map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
}
