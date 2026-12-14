package router

import (
	"net/http"
	"testing"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// fp64 取 float64 指针（测试播种用）。
func fp64(v float64) *float64 { return &v }

// TestMetricClusterSnapshot_AdminOK 平台管理员拿到完整快照契约：
// at / nodes / topProcesses / burningAlerts 四个键都在，节点水位按 at 前最近一拍取值。
func TestMetricClusterSnapshot_AdminOK(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)

	// 落一拍 cpu（at 前 1 分钟）。
	at := time.Now().UTC().Add(-time.Minute)
	ms := service.NewMetricService(db)
	if err := ms.Ingest([]service.Sample{
		{NodeUUID: node.UUID, Scope: model.MetricScopeNode, MetricKey: model.MetricNodeCPUPct, Unit: "pct", TS: at.Add(-30 * time.Second), Value: fp64(61)},
	}); err != nil {
		t.Fatalf("seed 指标失败: %v", err)
	}

	w := makeRequest(r, "GET", "/api/v1/metrics/cluster-snapshot?at="+at.Format(time.RFC3339), nil, token)
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，得 %d，body=%s", w.Code, w.Body.String())
	}
	resp := parseJSON(t, w)
	for _, key := range []string{"at", "nodes", "topProcesses", "burningAlerts"} {
		if _, ok := resp[key]; !ok {
			t.Fatalf("响应缺少键 %s，body=%s", key, w.Body.String())
		}
	}
	nodes, ok := resp["nodes"].([]interface{})
	if !ok || len(nodes) != 1 {
		t.Fatalf("期望 1 个节点水位，得 %v", resp["nodes"])
	}
	n0 := nodes[0].(map[string]interface{})
	if n0["nodeUuid"] != node.UUID {
		t.Fatalf("期望 nodeUuid=%s，得 %v", node.UUID, n0["nodeUuid"])
	}
	if n0["nodeName"] != node.Name {
		t.Fatalf("期望 nodeName=%s，得 %v", node.Name, n0["nodeName"])
	}
	if cpu, ok := n0["cpuPct"].(float64); !ok || cpu != 61 {
		t.Fatalf("期望 cpuPct=61，得 %v", n0["cpuPct"])
	}
	// load/mem 未上报 → 键不存在或 null（指针缺测），绝不能是 0。
	if v, ok := n0["loadPct"]; ok && v != nil {
		t.Fatalf("loadPct 缺测应为 nil/缺键，得 %v", v)
	}
}

// TestMetricClusterSnapshot_MemberForbidden 非平台管理员跨节点聚合 → 403。
func TestMetricClusterSnapshot_MemberForbidden(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	_ = getAdminToken(t, r) // 触发 setup
	member := getMemberToken(t, r, "observer", "password123")

	at := time.Now().UTC().Format(time.RFC3339)
	w := makeRequest(r, "GET", "/api/v1/metrics/cluster-snapshot?at="+at, nil, member)
	if w.Code != http.StatusForbidden {
		t.Fatalf("期望 403，得 %d，body=%s", w.Code, w.Body.String())
	}
	if got := parseJSON(t, w)["error"]; got != "FORBIDDEN" {
		t.Fatalf("期望 FORBIDDEN，得 %v", got)
	}
}

// TestMetricClusterSnapshot_Unauthenticated 未认证请求不得穿透（中间件 401 或权限 403 都算拦住）。
func TestMetricClusterSnapshot_Unauthenticated(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	_ = getAdminToken(t, r)

	at := time.Now().UTC().Format(time.RFC3339)
	w := makeRequest(r, "GET", "/api/v1/metrics/cluster-snapshot?at="+at, nil, "")
	if w.Code == http.StatusOK {
		t.Fatalf("未认证不应得 200，body=%s", w.Body.String())
	}
}

// TestMetricClusterSnapshot_InvalidAt at 缺失/非法 → 400 INVALID_AT。
func TestMetricClusterSnapshot_InvalidAt(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	for _, path := range []string{
		"/api/v1/metrics/cluster-snapshot",               // 缺失
		"/api/v1/metrics/cluster-snapshot?at=not-a-time", // 非法
		"/api/v1/metrics/cluster-snapshot?at=2026-13-45T99:99:99Z",
	} {
		w := makeRequest(r, "GET", path, nil, token)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: 期望 400，得 %d，body=%s", path, w.Code, w.Body.String())
		}
		if got := parseJSON(t, w)["error"]; got != "INVALID_AT" {
			t.Fatalf("%s: 期望 INVALID_AT，得 %v", path, got)
		}
	}
}

// TestMetricClusterSnapshot_EmptyWhenNoData 没有任何样本时各区为空数组（不是 null、不是 500）。
func TestMetricClusterSnapshot_EmptyWhenNoData(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)

	at := time.Now().UTC().Format(time.RFC3339)
	w := makeRequest(r, "GET", "/api/v1/metrics/cluster-snapshot?at="+at, nil, token)
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，得 %d，body=%s", w.Code, w.Body.String())
	}
	resp := parseJSON(t, w)
	for _, key := range []string{"nodes", "topProcesses", "burningAlerts"} {
		arr, ok := resp[key].([]interface{})
		if !ok {
			t.Fatalf("%s 应为数组（空数据时为空数组而非 null），得 %v", key, resp[key])
		}
		if len(arr) != 0 {
			t.Fatalf("无数据时 %s 应为空数组，得 %v", key, arr)
		}
	}
}
