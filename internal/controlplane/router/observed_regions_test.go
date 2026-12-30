package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type observedMetricsWorker struct {
	workerpb.WorkerServiceClient
	requests []*workerpb.GetInstanceMetricsRequest
	snapshot *workerpb.ObservedRegionSnapshot
}

func (w *observedMetricsWorker) GetInstanceMetrics(_ context.Context, req *workerpb.GetInstanceMetricsRequest, _ ...grpc.CallOption) (*workerpb.GetInstanceMetricsResponse, error) {
	w.requests = append(w.requests, req)
	return &workerpb.GetInstanceMetricsResponse{
		Tps: 19.5, ProbeAvailable: true, ObservedRegionSnapshot: w.snapshot,
		Worlds: []*workerpb.WorldMetric{{Name: "normal", Entities: 123}},
	}, nil
}

func TestInstanceMetrics_ObservedRegionsAuthorizationAndOptIn(t *testing.T) {
	db := setupTestDB(t)
	pool := cpgrpc.NewClientPool()
	r := setupTestRouterWithPool(db, pool)
	admin := getAdminToken(t, r)
	node := createTestNode(t, db)
	groupID := createGroupViaAPI(t, r, admin, "metrics-readers")
	created := makeRequest(r, http.MethodPost, "/api/v1/instances", map[string]any{
		"nodeId": node.ID, "name": "region-server", "type": "minecraft_java", "processType": "direct",
		"startCommand": "java -jar server.jar", "groupId": groupID, "probePort": 29011,
	}, admin)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	inst := parseJSON(t, created)
	path := "/api/v1/instances/" + itoa(uint(inst["id"].(float64))) + "/metrics"
	monitor := path + "?observedRegions=true"
	worker := &observedMetricsWorker{}
	pool.SetWorkerClientForTest(node.UUID, worker)

	noRead, err := service.NewUserService(db).Create("metrics-none", "password123", model.RoleMember, model.UserStatusActive)
	require.NoError(t, err)
	perms := service.NewAuthzService(db).Permissions()
	role, err := perms.CreateRole("metrics-none-role", "", nil)
	require.NoError(t, err)
	require.NoError(t, perms.BindUserRole(noRead.ID, role.ID))
	noReadToken := loginUserToken(t, r, noRead.Username, "password123")
	reader := getMemberToken(t, r, "metrics-reader", "password123")
	require.Equal(t, http.StatusUnauthorized, makeRequest(r, http.MethodGet, monitor, nil, "").Code)
	require.Equal(t, http.StatusForbidden, makeRequest(r, http.MethodGet, monitor, nil, noReadToken).Code)
	require.Equal(t, http.StatusNotFound, makeRequest(r, http.MethodGet, monitor, nil, reader).Code)
	require.Empty(t, worker.requests, "未授权不应触达节点")

	readerID := findUserIDByUsername(t, db, "metrics-reader")
	addMemberViaAPI(t, r, admin, groupID, readerID, model.GroupMemberRoleMember)
	for _, query := range []string{"", "?observedRegions=false", "?observedRegions=invalid", "?tool=server_status"} {
		w := makeRequest(r, http.MethodGet, path+query, nil, reader)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.False(t, worker.requests[len(worker.requests)-1].IncludeObservedRegions)
		require.Equal(t, 19.5, parseJSON(t, w)["tps"])
		require.NotContains(t, w.Body.String(), "observedRegion")
	}

	// 旧节点忽略请求位、返回旧响应时仅区域部分缺测。
	w := makeRequest(r, http.MethodGet, monitor, nil, reader)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := parseJSON(t, w)
	require.Equal(t, "unavailable", body["observedRegionsFreshness"])
	require.Equal(t, false, body["observedRegionsAvailable"])
	require.Equal(t, []any{}, body["observedRegions"])
	require.Equal(t, []any{}, body["observedRegionWorlds"])
	require.Equal(t, 19.5, body["tps"])

	worker.snapshot = &workerpb.ObservedRegionSnapshot{Freshness: "fresh", Regions: []*workerpb.ObservedRegionMetric{{
		WorldName: "world", FoliaRegionId: 9007199254740993, RegionSequence: 4, Observed: true,
	}}}
	w = makeRequest(r, http.MethodGet, monitor+"&domain=other&tool=other&params=other&instanceUuid=other&probePort=9999", nil, reader)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	last := worker.requests[len(worker.requests)-1]
	require.True(t, last.IncludeObservedRegions)
	require.Equal(t, inst["uuid"], last.InstanceUuid)
	require.Equal(t, int32(29011), last.ProbePort)
	body = parseJSON(t, w)
	require.Equal(t, true, body["observedRegionsAvailable"])
	require.Equal(t, "fresh", body["observedRegionsFreshness"])
	require.Equal(t, "9007199254740993", body["observedRegions"].([]any)[0].(map[string]any)["foliaRegionId"])
	require.Equal(t, "normal", body["worlds"].([]any)[0].(map[string]any)["name"])
	require.NotContains(t, w.Body.String(), "other")

	// 代理不适用区域探针，即使节点误回快照也不应覆盖实例类型判断。
	proxy := &model.Instance{NodeID: node.ID, Name: "proxy", Role: model.InstanceRoleProxy, Type: model.InstanceTypeMinecraftJava, ProbePort: 29012}
	require.NoError(t, db.Create(proxy).Error)
	w = makeRequest(r, http.MethodGet, "/api/v1/instances/"+itoa(proxy.ID)+"/metrics?observedRegions=true", nil, admin)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	last = worker.requests[len(worker.requests)-1]
	require.False(t, last.IncludeObservedRegions)
	require.Zero(t, last.ProbePort)
	require.Equal(t, "not_folia", parseJSON(t, w)["observedRegionsFreshness"])

	worker.snapshot = &workerpb.ObservedRegionSnapshot{Freshness: "not_folia"}
	w = makeRequest(r, http.MethodGet, monitor, nil, reader)
	require.Equal(t, http.StatusOK, w.Code)
	body = parseJSON(t, w)
	require.Equal(t, "not_folia", body["observedRegionsFreshness"])
	require.Equal(t, false, body["observedRegionsAvailable"])
	require.Equal(t, 19.5, body["tps"])
}

type interruptedMetricsWorker struct {
	workerpb.WorkerServiceClient
	cancelCaller context.CancelFunc
}

func (w *interruptedMetricsWorker) GetInstanceMetrics(context.Context, *workerpb.GetInstanceMetricsRequest, ...grpc.CallOption) (*workerpb.GetInstanceMetricsResponse, error) {
	if w.cancelCaller != nil {
		w.cancelCaller()
	}
	return nil, context.Canceled
}

func TestInstanceMetricsClientCancellation(t *testing.T) {
	db := setupTestDB(t)
	pool := cpgrpc.NewClientPool()
	r := setupTestRouterWithPool(db, pool)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)
	inst := model.Instance{Name: "metrics-test", NodeID: node.ID, Type: model.InstanceTypeGeneric, Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(&inst).Error)
	path := "/api/v1/instances/" + itoa(inst.ID) + "/metrics"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	worker := &interruptedMetricsWorker{cancelCaller: cancel}
	pool.SetWorkerClientForTest(node.UUID, worker)
	q := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	q.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, q)
	require.Equal(t, 499, w.Code, "浏览器离开页面取消查询，不应报告节点故障")
	require.Empty(t, w.Body.String())
	// 即使底层返回相同错误，只要客户端仍在等待，就要保留 503。
	worker.cancelCaller = nil
	live := makeRequest(r, http.MethodGet, path, nil, token)
	require.Equal(t, http.StatusServiceUnavailable, live.Code)
	require.Contains(t, live.Body.String(), "METRICS_UNAVAILABLE")
}
