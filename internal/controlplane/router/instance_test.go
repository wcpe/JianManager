package router

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstance_Create_Success(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)

	body := map[string]interface{}{
		"nodeId":       1,
		"name":         "测试实例",
		"type":         "minecraft_java",
		"processType":  "direct",
		"startCommand": "java -jar server.jar",
	}
	w := makeRequest(r, "POST", "/api/v1/instances", body, token)
	assert.Equal(t, http.StatusCreated, w.Code)

	resp := parseJSON(t, w)
	assert.Equal(t, "测试实例", resp["name"])
	assert.Equal(t, "STOPPED", resp["status"])
	assert.NotNil(t, resp["uuid"])
}

func TestInstance_Create_InvalidRequest(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	body := map[string]interface{}{
		"name": "缺少必要字段",
	}
	w := makeRequest(r, "POST", "/api/v1/instances", body, token)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestInstance_Create_PortsPropagate 真机验收抓到：路由层 createInstanceRequest
// 缺 serverPort/queryPort/probePort 字段导致 gin 绑定静默丢弃、创建后恒为 0，
// ServerProbe 插件桥上联 Worker 失败。回归断言三端口正确透传到 model。
func TestInstance_Create_PortsPropagate(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)

	body := map[string]interface{}{
		"nodeId":       1,
		"name":         "端口透传实例",
		"type":         "minecraft_java",
		"processType":  "direct",
		"startCommand": "java -jar server.jar",
		"serverPort":   25599,
		"queryPort":    25599,
		"probePort":    29999,
	}
	w := makeRequest(r, "POST", "/api/v1/instances", body, token)
	assert.Equal(t, http.StatusCreated, w.Code)

	resp := parseJSON(t, w)
	assert.Equal(t, float64(25599), resp["serverPort"], "serverPort 必须透传")
	assert.Equal(t, float64(25599), resp["queryPort"], "queryPort 必须透传")
	assert.Equal(t, float64(29999), resp["probePort"], "probePort 必须透传")
}

func TestInstance_Create_ManualPortConflicts(t *testing.T) {
	db := setupTestDB(t)
	router := setupTestRouter(db)
	token := getAdminToken(t, router)
	createTestNode(t, db)
	body := map[string]any{
		"nodeId": 1, "name": "game", "type": "minecraft_java", "role": "backend",
		"processType": "daemon", "startCommand": "java -jar server.jar",
		"serverPort": 25630, "queryPort": 25630, "probePort": 25631,
	}
	create := func() int {
		return makeRequest(router, "POST", "/api/v1/instances", body, token).Code
	}
	require.Equal(t, http.StatusCreated, create())
	body["name"] = "other"
	body["queryPort"], body["probePort"] = 0, 0
	require.Equal(t, http.StatusConflict, create())
	body["serverPort"] = 25631
	require.Equal(t, http.StatusConflict, create())
	for _, port := range []int{65536, -1} {
		body["serverPort"] = port
		require.Equal(t, http.StatusBadRequest, create())
	}
	body["serverPort"], body["probePort"] = 25632, 25632
	require.Equal(t, http.StatusBadRequest, create())
	body["serverPort"], body["probePort"] = 0, 0
	require.Equal(t, http.StatusCreated, create())
}

func TestInstance_List_Empty(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	w := makeRequest(r, "GET", "/api/v1/instances", nil, token)
	assert.Equal(t, http.StatusOK, w.Code)

	resp := parseJSONArray(t, w)
	assert.Len(t, resp, 0)
}

func TestInstance_List_WithData(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)

	createBody := map[string]interface{}{
		"nodeId":       1,
		"name":         "实例1",
		"type":         "minecraft_java",
		"processType":  "direct",
		"startCommand": "java -jar server.jar",
	}
	w := makeRequest(r, "POST", "/api/v1/instances", createBody, token)
	require.Equal(t, http.StatusCreated, w.Code)

	w = makeRequest(r, "GET", "/api/v1/instances", nil, token)
	assert.Equal(t, http.StatusOK, w.Code)

	resp := parseJSONArray(t, w)
	assert.Len(t, resp, 1)
}

func TestInstance_Recheck_Offline(t *testing.T) {
	db := setupTestDB(t)
	router := setupTestRouter(db)
	token := getAdminToken(t, router)
	createTestNode(t, db)
	w := makeRequest(router, "POST", "/api/v1/instances", map[string]any{
		"nodeId": 1, "name": "待复核", "type": "generic", "processType": "daemon", "startCommand": "run",
	}, token)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	id := uint(parseJSON(t, w)["id"].(float64))
	require.NoError(t, db.Exec("UPDATE instances SET status = ?, status_reason = ? WHERE id = ?", "STOPPING", "停止失败", id).Error)
	path := "/api/v1/instances/" + itoa(id) + "/recheck"
	require.Equal(t, http.StatusUnauthorized, makeRequest(router, "POST", path, nil, "").Code)
	w = makeRequest(router, "POST", path, nil, token)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	data := parseJSON(t, w)
	require.Equal(t, "STOPPING", data["status"])
	require.Equal(t, "停止失败", data["statusReason"])
	require.NotContains(t, data, "lifecycleRevision")
	facts := data["lifecycle"].(map[string]any)
	require.Equal(t, true, facts["workerOffline"])
	require.NotEmpty(t, facts["pendingReason"])
	require.NotZero(t, facts["checkedAtMs"])
}

func TestInstance_Get_Success(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)

	createBody := map[string]interface{}{
		"nodeId":       1,
		"name":         "测试实例",
		"type":         "minecraft_java",
		"processType":  "direct",
		"startCommand": "java -jar server.jar",
	}
	w := makeRequest(r, "POST", "/api/v1/instances", createBody, token)
	require.Equal(t, http.StatusCreated, w.Code)

	created := parseJSON(t, w)
	id := uint(created["id"].(float64))

	w = makeRequest(r, "GET", "/api/v1/instances/"+itoa(id), nil, token)
	assert.Equal(t, http.StatusOK, w.Code)

	resp := parseJSON(t, w)
	assert.Equal(t, "测试实例", resp["name"])
	assert.Equal(t, "STOPPED", resp["status"])
}

func TestInstance_Get_NotFound(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	w := makeRequest(r, "GET", "/api/v1/instances/999", nil, token)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestInstance_Update_Success(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)

	createBody := map[string]interface{}{
		"nodeId":       1,
		"name":         "原始名称",
		"type":         "minecraft_java",
		"processType":  "direct",
		"startCommand": "java -jar server.jar",
	}
	w := makeRequest(r, "POST", "/api/v1/instances", createBody, token)
	require.Equal(t, http.StatusCreated, w.Code)

	created := parseJSON(t, w)
	id := uint(created["id"].(float64))

	newName := "更新后名称"
	updateBody := map[string]interface{}{"name": newName}
	w = makeRequest(r, "PUT", "/api/v1/instances/"+itoa(id), updateBody, token)
	assert.Equal(t, http.StatusOK, w.Code)

	resp := parseJSON(t, w)
	assert.Equal(t, "更新后名称", resp["name"])
}

func TestInstance_DockerResourceLimitsCreateUpdateAndValidate(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)

	createBody := map[string]interface{}{
		"nodeId":      1,
		"name":        "docker-limited",
		"type":        "minecraft_java",
		"processType": "docker",
		"image":       "itzg/minecraft-server:latest",
		"cpuLimit":    1.5,
		"memLimitMb":  2048,
		"diskLimitMb": 10240,
	}
	w := makeRequest(r, "POST", "/api/v1/instances", createBody, token)
	require.Equal(t, http.StatusCreated, w.Code)
	created := parseJSON(t, w)
	assert.Equal(t, 1.5, created["cpuLimit"])
	assert.Equal(t, float64(2048), created["memLimitMb"])
	assert.Equal(t, float64(10240), created["diskLimitMb"])
	id := uint(created["id"].(float64))

	updateBody := map[string]interface{}{"cpuLimit": 0, "memLimitMb": 0, "diskLimitMb": 0}
	w = makeRequest(r, "PUT", "/api/v1/instances/"+itoa(id), updateBody, token)
	require.Equal(t, http.StatusOK, w.Code)
	updated := parseJSON(t, w)
	assert.Equal(t, float64(0), updated["cpuLimit"])
	assert.Equal(t, float64(0), updated["memLimitMb"])
	assert.Equal(t, float64(0), updated["diskLimitMb"])

	negativeBody := map[string]interface{}{
		"nodeId":      1,
		"name":        "docker-negative",
		"type":        "minecraft_java",
		"processType": "docker",
		"image":       "itzg/minecraft-server:latest",
		"cpuLimit":    -1,
	}
	w = makeRequest(r, "POST", "/api/v1/instances", negativeBody, token)
	require.Equal(t, http.StatusCreated, w.Code)
	negative := parseJSON(t, w)
	assert.Equal(t, float64(0), negative["cpuLimit"])
}

func TestInstance_Delete_Success(t *testing.T) {
	db := setupTestDB(t)
	r, pool := setupDeleteTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)

	createBody := map[string]interface{}{
		"nodeId":       node.ID,
		"name":         "待删除实例",
		"type":         "minecraft_java",
		"processType":  "direct",
		"startCommand": "java -jar server.jar",
	}
	w := makeRequest(r, "POST", "/api/v1/instances", createBody, token)
	require.Equal(t, http.StatusCreated, w.Code)

	created := parseJSON(t, w)
	id := uint(created["id"].(float64))
	connectDeleteTestWorker(pool, node.UUID)

	w = makeRequest(r, "DELETE", "/api/v1/instances/"+itoa(id), nil, token)
	assert.Equal(t, http.StatusOK, w.Code)

	// 确认已删除
	w = makeRequest(r, "GET", "/api/v1/instances/"+itoa(id), nil, token)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestInstance_Create_ManualGuards(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	create := func(node, port, query, probe int, name string, want int) {
		t.Helper()
		w := makeRequest(r, "POST", "/api/v1/instances", map[string]any{
			"nodeId": node, "name": name, "type": "minecraft_java", "processType": "daemon",
			"startCommand": "java -jar server.jar", "serverPort": port, "queryPort": query, "probePort": probe,
		}, token)
		assert.Equal(t, want, w.Code, w.Body.String())
	}
	create(1, 25565, 25565, 28001, "main", http.StatusCreated)
	create(1, 25565, 0, 0, "duplicate", http.StatusConflict)
	create(1, 28001, 0, 0, "uses-probe", http.StatusConflict)
	create(1, 0, 25565, 0, "uses-query", http.StatusConflict)
	create(1, 25566, 0, 25566, "self", http.StatusBadRequest)
	create(1, 65536, 0, 0, "overflow", http.StatusBadRequest)
	create(1, 0, -1, 0, "negative", http.StatusBadRequest)
	create(1, 0, 0, 0, "  ", http.StatusBadRequest)
	create(404, 0, 0, 0, "absent", http.StatusNotFound)
	create(1, 0, 0, 0, "unset", http.StatusCreated)
	list := makeRequest(r, "GET", "/api/v1/instances", nil, token)
	assert.Len(t, parseJSONArray(t, list), 2)
}
