package router

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestInstanceGroup_HTTPLifecycle(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	// 建根组
	w := makeRequest(r, "POST", "/api/v1/instance-groups", map[string]interface{}{"name": "亚洲区"}, token)
	if w.Code != http.StatusCreated {
		t.Fatalf("建根组失败: status=%d body=%s", w.Code, w.Body.String())
	}
	root := parseJSON(t, w)
	rootID := uint(root["id"].(float64))

	// 嵌套子组
	w = makeRequest(r, "POST", "/api/v1/instance-groups", map[string]interface{}{"name": "生存", "parentId": rootID}, token)
	if w.Code != http.StatusCreated {
		t.Fatalf("嵌套子组失败: status=%d body=%s", w.Code, w.Body.String())
	}
	child := parseJSON(t, w)
	childID := uint(child["id"].(float64))

	// 改名
	w = makeRequest(r, "PUT", "/api/v1/instance-groups/"+itoa(childID), map[string]interface{}{"name": "生存服"}, token)
	if w.Code != http.StatusOK {
		t.Fatalf("改名失败: status=%d body=%s", w.Code, w.Body.String())
	}

	// 移动成环（根移到子下）→ 409
	w = makeRequest(r, "PUT", "/api/v1/instance-groups/"+itoa(rootID), map[string]interface{}{"parentId": childID}, token)
	if w.Code != http.StatusConflict {
		t.Fatalf("移动成环应 409，得 status=%d body=%s", w.Code, w.Body.String())
	}

	// 删非空根（有子组）→ 409
	w = makeRequest(r, "DELETE", "/api/v1/instance-groups/"+itoa(rootID), nil, token)
	if w.Code != http.StatusConflict {
		t.Fatalf("删非空组应 409，得 status=%d body=%s", w.Code, w.Body.String())
	}

	// 加成员（造实例）
	node := createTestNode(t, db)
	inst := &model.Instance{
		Name: "srv-1", NodeID: node.ID, Type: model.InstanceTypeMinecraftJava,
		Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDaemon,
		StartCommand: "x", Status: model.InstanceStatusStopped,
	}
	if err := db.Create(inst).Error; err != nil {
		t.Fatalf("造实例失败: %v", err)
	}
	w = makeRequest(r, "POST", "/api/v1/instance-groups/"+itoa(childID)+"/members", map[string]interface{}{"instanceIds": []uint{inst.ID}}, token)
	if w.Code != http.StatusOK {
		t.Fatalf("加成员失败: status=%d body=%s", w.Code, w.Body.String())
	}
	added := parseJSON(t, w)
	if int(added["added"].(float64)) != 1 {
		t.Fatalf("应新增 1 个成员，得 %v", added["added"])
	}

	// 子树实例集合（根含子树 → 含该实例）
	w = makeRequest(r, "GET", "/api/v1/instance-groups/"+itoa(rootID)+"/instances", nil, token)
	if w.Code != http.StatusOK {
		t.Fatalf("查子树实例失败: status=%d body=%s", w.Code, w.Body.String())
	}
	subtree := parseJSON(t, w)
	ids, _ := subtree["instanceIds"].([]interface{})
	if len(ids) != 1 || uint(ids[0].(float64)) != inst.ID {
		t.Fatalf("子树实例集合应含 [%d]，得 %v", inst.ID, subtree["instanceIds"])
	}

	// 树视图：根子树聚合计数 = 1
	w = makeRequest(r, "GET", "/api/v1/instance-groups", nil, token)
	if w.Code != http.StatusOK {
		t.Fatalf("查树失败: status=%d body=%s", w.Code, w.Body.String())
	}
	tree := parseJSONArray(t, w)
	var rootCount int
	for _, n := range tree {
		nm := n.(map[string]interface{})
		if uint(nm["id"].(float64)) == rootID {
			rootCount = int(nm["instanceCount"].(float64))
		}
	}
	if rootCount != 1 {
		t.Fatalf("根子树聚合计数应为 1，得 %d", rootCount)
	}

	// 移除成员后删子组、再删根 → 成功
	w = makeRequest(r, "DELETE", "/api/v1/instance-groups/"+itoa(childID)+"/members", map[string]interface{}{"instanceIds": []uint{inst.ID}}, token)
	if w.Code != http.StatusNoContent {
		t.Fatalf("移除成员失败: status=%d body=%s", w.Code, w.Body.String())
	}
	w = makeRequest(r, "DELETE", "/api/v1/instance-groups/"+itoa(childID), nil, token)
	if w.Code != http.StatusNoContent {
		t.Fatalf("删空子组失败: status=%d body=%s", w.Code, w.Body.String())
	}
	w = makeRequest(r, "DELETE", "/api/v1/instance-groups/"+itoa(rootID), nil, token)
	if w.Code != http.StatusNoContent {
		t.Fatalf("删空根组失败: status=%d body=%s", w.Code, w.Body.String())
	}
}

// TestInstanceGroup_HTTPMarker 覆盖 PUT 的 marker 三态（设置/清除/缺省不改）与超长校验。
func TestInstanceGroup_HTTPMarker(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	w := makeRequest(r, "POST", "/api/v1/instance-groups", map[string]interface{}{"name": "带标记组"}, token)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	id := uint(parseJSON(t, w)["id"].(float64))

	// 设置 marker
	w = makeRequest(r, "PUT", "/api/v1/instance-groups/"+itoa(id), map[string]interface{}{"marker": "star"}, token)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "star", parseJSON(t, w)["marker"])

	// 树视图透出 marker
	w = makeRequest(r, "GET", "/api/v1/instance-groups", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	var gotMarker string
	for _, n := range parseJSONArray(t, w) {
		nm := n.(map[string]interface{})
		if uint(nm["id"].(float64)) == id {
			gotMarker, _ = nm["marker"].(string)
		}
	}
	require.Equal(t, "star", gotMarker)

	// 缺省 marker 字段：只改名，不清空标记
	w = makeRequest(r, "PUT", "/api/v1/instance-groups/"+itoa(id), map[string]interface{}{"name": "带标记组-改名"}, token)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "star", parseJSON(t, w)["marker"])

	// 超长 marker → 400
	w = makeRequest(r, "PUT", "/api/v1/instance-groups/"+itoa(id),
		map[string]interface{}{"marker": strings.Repeat("a", 17)}, token)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// 空字符串清除 marker
	w = makeRequest(r, "PUT", "/api/v1/instance-groups/"+itoa(id), map[string]interface{}{"marker": ""}, token)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "", parseJSON(t, w)["marker"])
}

// TestInstanceGroup_HTTPMerge 覆盖合并端点：计数、成员去重、子分组迁移、树视图与错误码。
func TestInstanceGroup_HTTPMerge(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)
	mkInst := func(name string) *model.Instance {
		inst := &model.Instance{
			Name: name, NodeID: node.ID, Type: model.InstanceTypeMinecraftJava,
			Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDaemon,
			StartCommand: "x", Status: model.InstanceStatusStopped,
		}
		require.NoError(t, db.Create(inst).Error)
		return inst
	}
	i1, i2, i3 := mkInst("merge-1"), mkInst("merge-2"), mkInst("merge-3")

	createGroup := func(name string, parentID *uint) uint {
		body := map[string]interface{}{"name": name}
		if parentID != nil {
			body["parentId"] = *parentID
		}
		w := makeRequest(r, "POST", "/api/v1/instance-groups", body, token)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		return uint(parseJSON(t, w)["id"].(float64))
	}
	targetID := createGroup("目标", nil)
	sourceID := createGroup("源", nil)

	// 空分组只要仍有配置层就不能删除或合并。目标分组有配置层则不影响接收成员。
	layer := model.ConfigLayerVersion{ConfigFileID: 1, ScopeLevel: model.ConfigScopeGroup, ScopeRefID: targetID, VersionNo: 1, Content: "motd=test"}
	require.NoError(t, db.Create(&layer).Error)
	for _, action := range []string{"delete", "merge"} {
		method, path, body := "DELETE", "/api/v1/instance-groups/"+itoa(targetID), map[string]interface{}{}
		if action == "merge" {
			method = "POST"
			path += "/merge"
			body["targetGroupId"] = sourceID
		}
		resp := makeRequest(r, method, path, body, token)
		require.Equal(t, http.StatusConflict, resp.Code, resp.Body.String())
		require.Equal(t, "INSTANCE_GROUP_HAS_LAYERS", parseJSON(t, resp)["error"])
	}

	w := makeRequest(r, "POST", "/api/v1/instance-groups/"+itoa(targetID)+"/members",
		map[string]interface{}{"instanceIds": []uint{i2.ID, i3.ID}}, token)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = makeRequest(r, "POST", "/api/v1/instance-groups/"+itoa(sourceID)+"/members",
		map[string]interface{}{"instanceIds": []uint{i1.ID, i2.ID}}, token)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	sourceChildID := createGroup("源子", &sourceID)

	// 合并：i1 新增、i2 去重、1 个子分组迁移
	w = makeRequest(r, "POST", "/api/v1/instance-groups/"+itoa(sourceID)+"/merge",
		map[string]interface{}{"targetGroupId": targetID}, token)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	res := parseJSON(t, w)
	require.Equal(t, float64(1), res["movedMembers"])
	require.Equal(t, float64(1), res["duplicateMembers"])
	require.Equal(t, float64(1), res["movedChildren"])

	// 树视图：源消失，子分组挂到目标末尾，目标子树聚合计数 = 3
	w = makeRequest(r, "GET", "/api/v1/instance-groups", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	found := false
	childParent := uint(0)
	var targetCount int
	for _, n := range parseJSONArray(t, w) {
		nm := n.(map[string]interface{})
		id := uint(nm["id"].(float64))
		if id == sourceID {
			found = true
		}
		if id == sourceChildID {
			childParent = uint(nm["parentId"].(float64))
		}
		if id == targetID {
			targetCount = int(nm["instanceCount"].(float64))
		}
	}
	require.False(t, found, "源分组应已从树中消失")
	require.Equal(t, targetID, childParent, "源子分组应迁移到目标下")
	require.Equal(t, 3, targetCount, "目标子树计数应含去重后的 3 个实例")

	// 目标为源自身 → 400
	w = makeRequest(r, "POST", "/api/v1/instance-groups/"+itoa(targetID)+"/merge",
		map[string]interface{}{"targetGroupId": targetID}, token)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Equal(t, "INSTANCE_GROUP_MERGE_SAME", parseJSON(t, w)["error"])

	// 目标在源子树内 → 409
	s2 := createGroup("源2", nil)
	c2 := createGroup("源2子", &s2)
	w = makeRequest(r, "POST", "/api/v1/instance-groups/"+itoa(s2)+"/merge",
		map[string]interface{}{"targetGroupId": c2}, token)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Equal(t, "INSTANCE_GROUP_CYCLE", parseJSON(t, w)["error"])

	// 缺少 targetGroupId → 400
	w = makeRequest(r, "POST", "/api/v1/instance-groups/"+itoa(s2)+"/merge", map[string]interface{}{}, token)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// 目标不存在 → 404
	w = makeRequest(r, "POST", "/api/v1/instance-groups/"+itoa(s2)+"/merge",
		map[string]interface{}{"targetGroupId": 999999}, token)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
