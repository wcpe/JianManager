package router

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/proto/workerpb"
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

// TestMetricClusterSnapshot_ZeroAt 零时间在进程查询中表示当前榜单，历史快照必须先拒绝。
func TestMetricClusterSnapshot_ZeroAt(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)
	now := time.Now().UTC()
	require.NoError(t, db.Model(node).Update("last_heartbeat", now).Error)
	inst := model.Instance{
		NodeID: node.ID, Name: "大厅", Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDaemon, StartCommand: "java -jar s.jar", Status: model.InstanceStatusRunning,
	}
	require.NoError(t, db.Create(&inst).Error)
	require.NoError(t, service.NewMetricService(db).IngestProcessMetrics(node.UUID, []*workerpb.ProcessMetricSample{
		{InstanceUuid: inst.UUID, Pid: 345, CpuPercent: 17, CpuAvailable: true, SampledAtUnixMs: now.UnixMilli()},
	}, now))
	current := makeRequest(r, http.MethodGet, "/api/v1/metrics/processes/top", nil, token)
	require.Equal(t, http.StatusOK, current.Code)
	require.Len(t, parseJSONArray(t, current), 1)

	for _, at := range []string{"0001-01-01T00:00:00Z", "0001-01-01T08:00:00+08:00"} {
		t.Run(at, func(t *testing.T) {
			w := makeRequest(r, http.MethodGet, "/api/v1/metrics/cluster-snapshot?at="+url.QueryEscape(at), nil, token)
			body := parseJSON(t, w)
			rows, _ := body["topProcesses"].([]interface{})
			t.Logf("零时刻 %s HTTP=%d error=%v 进程数=%d", at, w.Code, body["error"], len(rows))
			require.Equal(t, http.StatusBadRequest, w.Code)
			require.Equal(t, "INVALID_AT", body["error"])
			require.NotContains(t, body, "topProcesses")
		})
	}
}

// TestMetricClusterSnapshot_AlertOffsets 同库回放不同时区的存量事件，查询偏移不改变命中和排序。
func TestMetricClusterSnapshot_AlertOffsets(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	rule, err := service.NewAlertService(db).CreateRule(service.CreateRuleRequest{
		Name: "本地时钟", Metric: "cpu", Operator: ">", Threshold: 40, Level: model.AlertLevelWarn, TargetType: "node",
	})
	require.NoError(t, err)
	at := time.Date(2026, 6, 1, 12, 5, 0, 0, time.UTC)
	east, west := time.FixedZone("UTC+8", 8*3600), time.FixedZone("UTC-5", -5*3600)
	for i, zone := range []*time.Location{east, time.UTC, west} {
		start := at.Add(-5*time.Minute + time.Duration(i)*time.Millisecond).In(zone)
		end := at.Add(5 * time.Minute).In(zone)
		require.NoError(t, db.Create(&model.AlertEvent{
			RuleID: rule.ID, Message: zone.String(), Level: rule.Level, FiredAt: start, Resolved: true, ResolvedAt: &end,
		}).Error)
	}
	all := []string{"UTC-5", "UTC", "UTC+8"}
	for _, tc := range []struct {
		when time.Time
		want []string
	}{
		{at, all}, {at.In(east), all}, {at.In(west), all},
		{at.Add(8 * time.Hour), nil}, {at.Add(-5 * time.Hour), nil},
		{at.Add(-5*time.Minute + time.Millisecond), []string{"UTC", "UTC+8"}},
		{at.Add(5 * time.Minute), nil},
	} {
		stamp := tc.when.Format(time.RFC3339Nano)
		t.Run(stamp, func(t *testing.T) {
			w := makeRequest(r, http.MethodGet, "/api/v1/metrics/cluster-snapshot?at="+url.QueryEscape(stamp), nil, token)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var got struct {
				At     time.Time                `json:"at"`
				Alerts []service.AlertEventView `json:"burningAlerts"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
			require.True(t, got.At.Equal(tc.when))
			require.NotNil(t, got.Alerts)
			var zones []string
			for _, alert := range got.Alerts {
				zones = append(zones, alert.Message)
			}
			t.Logf("存量混存 %s HTTP=%d 命中=%v", stamp, w.Code, zones)
			require.Equal(t, tc.want, zones)
		})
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
