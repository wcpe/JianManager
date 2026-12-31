package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const safeRoute = "/api/v1/gitops/safe-releases"

// 一条内存反向通道，共用实际的节点服务和安全停服协议。
type safeReleaseTunnel struct{ conn *grpc.ClientConn }

func (t safeReleaseTunnel) Channel(string) (grpc.ClientConnInterface, bool) { return t.conn, true }

type safeWorker struct {
	workerpb.UnimplementedWorkerServiceServer
	workerpb.UnimplementedSafeLifecycleServiceServer
	mu      sync.Mutex
	receipt workerpb.SafeLifecycleReceipt
	players int32
	stops   int
	checks  int
	onStart func()
}

func (w *safeWorker) inspect() *workerpb.SafeLifecycleReceipt {
	return &workerpb.SafeLifecycleReceipt{InstanceUuid: w.receipt.InstanceUuid, ProcessId: w.receipt.ProcessId, State: w.receipt.State,
		StoppedOperationId: w.receipt.StoppedOperationId, CheckedAtMs: time.Now().UnixMilli()}
}
func (w *safeWorker) Inspect(context.Context, *workerpb.SafeLifecycleTarget) (*workerpb.SafeLifecycleReceipt, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inspect(), nil
}
func (w *safeWorker) Stop(_ context.Context, in *workerpb.SafeStopRequest) (*workerpb.SafeLifecycleReceipt, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stops++
	if in.ExpectedProcessId != w.receipt.ProcessId || in.ValidUntilMs <= time.Now().UnixMilli() || in.Target.InstanceUuid != w.receipt.InstanceUuid || w.players != 0 {
		return nil, service.ErrSafeReleaseBlocked
	}
	w.receipt.StoppedOperationId = in.OperationId
	w.receipt.State = "STOPPED"
	return w.inspect(), nil
}
func (w *safeWorker) GetInstanceMetrics(context.Context, *workerpb.GetInstanceMetricsRequest) (*workerpb.GetInstanceMetricsResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.checks++
	return &workerpb.GetInstanceMetricsResponse{PlayersAvailable: true, OnlinePlayers: w.players}, nil
}

type safeReleaseFixture struct {
	release   *service.SafeReleaseService
	db        *gorm.DB
	r         *gin.Engine
	worker    *safeWorker
	approvals *service.ApprovalService
	exec      *service.ApprovalExecutor
	input     service.SafeReleaseInput
	token     bool
	delivery  *service.DeliveryService
}

func newSafeReleaseFixture(t *testing.T, client *topology.Client, ns, sid, ref string) *safeReleaseFixture {
	t.Helper()
	db := setupTestDB(t)
	for id, name := range map[uint]string{101: "sample-operator", 102: "sample-reviewer"} {
		require.NoError(t, db.Create(&model.User{ID: id, Username: name, Role: model.RolePlatformAdmin, Status: model.UserStatusActive}).Error)
	}
	node := createTestNode(t, db)
	state, err := client.Current(t.Context(), ns)
	require.NoError(t, err)
	require.NotNil(t, state.Manifest)
	zone := ""
	for _, srv := range state.Manifest.Spec.Servers {
		if srv.InstanceRef == ref && srv.ServerID == sid && srv.Kind == "backend" {
			zone = srv.ZoneRef
		}
	}
	require.NotEmpty(t, zone)
	tags, _ := json.Marshal([]string{"namespace:" + ns, "environment:" + ns, "zone:" + zone})
	inst := model.Instance{UUID: uuid.NewString(), Name: ref, ServerPort: 25565, Tags: string(tags), NodeID: node.ID, Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleBackend, ProcessType: model.ProcessTypeDaemon, Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(&inst).Error)
	require.NoError(t, db.Create(&model.TopologyPublication{EndpointDigest: client.EndpointDigest(), NamespaceID: state.NamespaceID, Namespace: ns, Revision: state.Revision,
		ManifestID: 1, SourceCommit: state.SourceCommit, SourcePath: state.SourcePath, ManifestDigest: state.ManifestDigest, Operation: "apply"}).Error)
	scopes, _ := json.Marshal(map[string]string{ref: zone})
	require.NoError(t, db.Create(&model.TestLeaseNamespace{Namespace: ns, EndpointDigest: client.EndpointDigest(), ScopeJSON: string(scopes)}).Error)
	w := &safeWorker{receipt: workerpb.SafeLifecycleReceipt{InstanceUuid: inst.UUID, ProcessId: uuid.NewString(), State: "RUNNING"}}
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	workerpb.RegisterWorkerServiceServer(server, w)
	workerpb.RegisterSafeLifecycleServiceServer(server, w)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	pool := cpgrpc.NewClientPool()
	pool.SetTunnelProvider(safeReleaseTunnel{conn})
	instances := service.NewInstanceService(db, nil, pool)
	t.Cleanup(instances.Shutdown)
	approvals := service.NewApprovalService(db)
	executor := service.NewApprovalExecutor(db, approvals, nil)
	executor.SetTargetVerifier(service.VerifyTargetDrift(instances, nil))
	leases := service.NewTestLeaseService(db)
	executor.SetTestLeases(leases)
	top := service.NewTopologyReleaseService(db, nil, approvals, service.NewAuthzService(db), client, []string{ns})
	top.SetTestLeases(leases)
	delivery := service.NewDeliveryService(db, nil, approvals)
	release := service.NewSafeReleaseService(top, instances, delivery)
	release.Register(executor)
	f := &safeReleaseFixture{release: release, delivery: delivery, db: db, r: gin.New(), worker: w, approvals: approvals, exec: executor, input: service.SafeReleaseInput{Namespace: ns, InstanceID: inst.ID, Operation: "stop"}}
	g := f.r.Group("/api/v1", func(c *gin.Context) {
		c.Set(middleware.CtxUserID, uint(101))
		c.Set(middleware.CtxAccess, &service.UserAccess{UserID: 101, IsPlatformAdmin: true})
		if f.token {
			c.Set(middleware.CtxUserTokenPrincipal, &service.UserTokenPrincipal{})
		}
		c.Next()
	})
	registerSafeRelease(g, release, nil)
	return f
}

func (f *safeReleaseFixture) submit(t *testing.T) uint {
	t.Helper()
	result := makeRequest(f.r, http.MethodPost, safeRoute+"/preview", f.input, "")
	require.Equal(t, 200, result.Code, result.Body.String())
	var preview service.SafeReleasePreview
	require.NoError(t, json.Unmarshal(result.Body.Bytes(), &preview))
	require.True(t, preview.Status.Serving(time.Now()))
	resp := makeRequest(f.r, http.MethodPost, safeRoute, map[string]any{"namespace": f.input.Namespace, "instanceId": f.input.InstanceID, "operation": f.input.Operation, "batchId": f.input.BatchID, "reason": "测试停服", "planDigest": preview.PlanDigest}, "")
	return f.approvalID(t, resp)
}
func (f *safeReleaseFixture) approvalID(t *testing.T, resp *httptest.ResponseRecorder) uint {
	t.Helper()
	require.Equal(t, 202, resp.Code, resp.Body.String())
	var ticket struct {
		ID uint `json:"approvalId"`
	}
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &ticket))
	require.NotZero(t, ticket.ID)
	return ticket.ID
}
func (f *safeReleaseFixture) approve(t *testing.T, ctx context.Context, id uint) error {
	t.Helper()
	_, err := f.approvals.Decide(ctx, service.DecideApprovalParams{TicketID: id, ActorUserID: 101, ActorCanSelfDecide: true, Approve: true})
	require.ErrorIs(t, err, service.ErrApprovalSelfDecision)
	_, err = f.approvals.Decide(ctx, service.DecideApprovalParams{TicketID: id, ActorUserID: 102, ActorIsUserToken: true, Approve: true})
	require.ErrorIs(t, err, service.ErrApprovalAgentCannotDecide)
	_, err = f.approvals.Decide(ctx, service.DecideApprovalParams{TicketID: id, ActorUserID: 102, Approve: true})
	require.NoError(t, err)
	return f.exec.Execute(ctx, id)
}
func (f *safeReleaseFixture) get(t *testing.T, id uint) model.SafeRelease {
	t.Helper()
	resp := makeRequest(f.r, http.MethodGet, fmt.Sprintf("%s/%d", safeRoute, id), nil, "")
	require.Equal(t, 200, resp.Code, resp.Body.String())
	var op model.SafeRelease
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &op))
	return op
}

func (f *safeReleaseFixture) exercise(t *testing.T, stop bool) {
	t.Helper()
	f.token = true
	require.Equal(t, 403, makeRequest(f.r, http.MethodPost, safeRoute+"/preview", f.input, "").Code)
	f.token = false
	id := f.submit(t)
	if !stop {
		f.worker.players = 1
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	err := f.approve(t, ctx, id)
	op := f.get(t, id)
	f.worker.mu.Lock()
	checks, stops := f.worker.checks, f.worker.stops
	f.worker.mu.Unlock()
	require.Equal(t, 1, checks)
	if stop {
		require.NoError(t, err)
		require.Equal(t, 1, stops)
		require.Equal(t, "stopped", op.State)
		return
	}
	require.Error(t, err)
	require.Equal(t, 0, stops, "节点仍有玩家，禁止派发停止")
	require.Equal(t, "paused", op.State)
	resp := makeRequest(f.r, http.MethodPost, fmt.Sprintf("%s/%d/cancel", safeRoute, id), map[string]any{"version": op.Version, "reason": "取消并恢复接入"}, "")
	undo := f.approvalID(t, resp)
	require.NoError(t, f.approve(t, ctx, undo))
	back := f.get(t, id)
	require.Equal(t, "cancelled", back.State)
	require.Equal(t, op.OperationID, back.OperationID)
}

// 仅联调调用方自行启动的本地临时 Beacon。既不启动共享服务，也不向外部网络发请求。
func TestSafeReleaseBeaconLab(t *testing.T) {
	if os.Getenv("JM_SERVING_LAB_ISOLATED") != "1" {
		t.Skip("没有指定一次性隔离服务")
	}
	ns, server, ref := os.Getenv("JM_SERVING_LAB_NAMESPACE"), os.Getenv("JM_SERVING_LAB_SERVER"), os.Getenv("JM_SERVING_LAB_INSTANCE_REF")
	require.True(t, ns == "dev" || ns == "test")
	require.NotEmpty(t, server)
	require.NotEmpty(t, ref)
	base := os.Getenv("JM_SERVING_LAB_URL")
	u, err := url.Parse(base)
	require.NoError(t, err)
	require.True(t, net.ParseIP(u.Hostname()).IsLoopback() && u.Port() != "")
	client, err := topology.NewClient(base, os.Getenv("JM_SERVING_LAB_KEY"), nil)
	require.NoError(t, err)
	f := newSafeReleaseFixture(t, client, ns, server, ref)
	initial, err := client.ServingStatus(t.Context(), ns, server)
	require.NoError(t, err)
	require.True(t, initial.Serving(time.Now()))
	f.worker.receipt.ProcessId = initial.RunID
	defer func() {
		var order model.SafeRelease
		if f.db.Limit(1).Find(&order).Error != nil || order.ID == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		v, e := client.ServingStatus(ctx, ns, server)
		if e == nil && v.Draining && v.OperationID == order.OperationID {
			_, e = client.SetServingDrain(ctx, topology.ServingIntent{Namespace: ns, ServerID: server, OperationID: order.OperationID, ExpectedRunID: v.RunID, Reason: "隔离联调结束，恢复测试进程"}, false)
			require.NoError(t, e)
		}
		require.Eventually(t, func() bool {
			current, e := client.ServingStatus(ctx, ns, server)
			return e == nil && current.Serving(time.Now())
		}, 25*time.Second, 200*time.Millisecond)
	}()
	f.exercise(t, os.Getenv("JM_SERVING_LAB_OPERATION") == "stop")
}

func (w *safeWorker) CreateInstance(context.Context, *workerpb.CreateInstanceRequest) (*workerpb.CreateInstanceResponse, error) {
	return &workerpb.CreateInstanceResponse{Success: true}, nil
}
func (w *safeWorker) PreflightStartInstance(context.Context, *workerpb.InstanceActionRequest) (*workerpb.InstanceActionResponse, error) {
	return &workerpb.InstanceActionResponse{Success: true}, nil
}
func (w *safeWorker) StartInstance(context.Context, *workerpb.InstanceActionRequest) (*workerpb.InstanceActionResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.receipt.ProcessId = uuid.NewString()
	w.receipt.State = "RUNNING"
	w.receipt.StoppedOperationId = ""
	w.onStart()
	return &workerpb.InstanceActionResponse{Success: true}, nil
}

type fakeServingNode struct {
	mu      sync.Mutex
	serving topology.ServingSnapshot
}

func mockSafeRelease(t *testing.T) (*safeReleaseFixture, *fakeServingNode) {
	t.Helper()
	m, err := topology.ParseYAML([]byte(`apiVersion: beacon.wcpe.dev/v1alpha1
kind: BeaconTopology
metadata: {name: test-routing, namespace: test, environment: test}
spec:
  physical:
    clusters:
      - code: main
        regions:
          - code: region-a
            zones: [{code: zone-a, stableId: zone-a}]
  virtual:
    routeGroups: [{code: services, zoneRefs: [zone-a]}]
  servers:
    - serverId: sample-node
      instanceRef: sample-test
      kind: backend
      serviceRole: game
      agentRole: bukkit
      zoneRef: zone-a
      desiredState: active
`))
	require.NoError(t, err)
	digest, err := m.CanonicalDigest()
	require.NoError(t, err)
	state := topology.Current{Namespace: "test", NamespaceID: 11, Revision: 1, Manifest: &m, ManifestDigest: digest, SourcePath: "environments/test/topology.yaml", SourceCommit: digest[:40], Consistent: true}
	node := &fakeServingNode{serving: topology.ServingSnapshot{Namespace: "test", NamespaceID: 11, ServerID: "sample-node", Sequence: 1, RunID: uuid.NewString(), Fresh: true, Ready: true, State: "SERVING"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer bk_example" {
			w.WriteHeader(403)
			return
		}
		node.mu.Lock()
		defer node.mu.Unlock()
		v := &node.serving
		switch r.URL.Path {
		case "/admin/v2/topology/current":
			_ = json.NewEncoder(w).Encode(state)
			return
		case "/admin/v2/serving/status":
			if r.URL.Query().Get("namespace") != v.Namespace || r.URL.Query().Get("serverId") != v.ServerID {
				w.WriteHeader(400)
				return
			}
		case "/admin/v2/serving/drain", "/admin/v2/serving/resume":
			var intent topology.ServingIntent
			if json.NewDecoder(r.Body).Decode(&intent) != nil || intent.Namespace != v.Namespace || intent.ServerID != v.ServerID || intent.ExpectedRunID != v.RunID {
				w.WriteHeader(409)
				return
			}
			if r.URL.Path == "/admin/v2/serving/drain" {
				v.OperationID = intent.OperationID
				v.State = "DRAINED"
				v.SafeToStop = true
				v.Draining = true
				v.AdmissionsClosed = true
			} else {
				if !v.Draining || intent.OperationID != v.OperationID {
					w.WriteHeader(409)
					return
				}
				v.OperationID = ""
				v.State = "SERVING"
				v.SafeToStop = false
				v.Draining = false
				v.AdmissionsClosed = false
			}
			v.Sequence++
		default:
			w.WriteHeader(404)
			return
		}
		v.ObservedAtMs = time.Now().UnixMilli()
		_ = json.NewEncoder(w).Encode(v)
	}))
	t.Cleanup(server.Close)
	client, err := topology.NewClient(server.URL, "bk_example", server.Client)
	require.NoError(t, err)
	f := newSafeReleaseFixture(t, client, "test", "sample-node", "sample-test")
	f.worker.receipt.ProcessId = node.serving.RunID
	f.worker.onStart = func() {
		node.mu.Lock()
		defer node.mu.Unlock()
		node.serving.RunID = f.worker.receipt.ProcessId
		node.serving.Sequence = 1
	}
	return f, node
}

func TestSafeReleaseFlow(t *testing.T) {
	t.Run("保留有人实例并审批取消", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		f.exercise(t, false)
	})
	t.Run("确认停服后按原单批准恢复", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		f.exercise(t, true)
		var op model.SafeRelease
		require.NoError(t, f.db.First(&op).Error)
		resp := makeRequest(f.r, http.MethodPost, fmt.Sprintf("%s/%d/restore", safeRoute, op.ID), map[string]any{"version": op.Version, "reason": "恢复服务"}, "")
		ticket := f.approvalID(t, resp)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		require.NoError(t, f.approve(t, ctx, ticket))
		finished := f.get(t, op.ID)
		require.Equal(t, "succeeded", finished.State)
		require.Equal(t, op.OperationID, finished.OperationID)
	})
	t.Run("重启必须新身份且业务就绪", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		f.input.Operation = "restart"
		id := f.submit(t)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		require.NoError(t, f.approve(t, ctx, id))
		finished := f.get(t, id)
		require.Equal(t, "succeeded", finished.State)
		require.NotEmpty(t, finished.NewRunID)
		require.NotEmpty(t, finished.NewProcessID)
	})
	t.Run("同名但不同进程不可预览", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		f.worker.receipt.ProcessId = uuid.NewString()
		require.Equal(t, 409, makeRequest(f.r, http.MethodPost, safeRoute+"/preview", f.input, "").Code)
		require.Zero(t, f.worker.stops)
	})
	t.Run("审批后更换节点代次不派发", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		id := f.submit(t)
		f.worker.receipt.ProcessId = uuid.NewString()
		require.Error(t, f.approve(t, t.Context(), id))
		require.Equal(t, 0, f.worker.stops)
	})
	t.Run("其他测试区持有人不得被覆盖", func(t *testing.T) {
		f, _ := mockSafeRelease(t)
		id := f.submit(t)
		require.NoError(t, f.db.Create(&model.TestZoneLease{Namespace: "test", Zone: "zone-a", LeaseID: uuid.NewString(), TokenID: 10, ExpiresAt: time.Now().Add(time.Minute)}).Error)
		require.ErrorIs(t, f.approve(t, t.Context(), id), service.ErrTestLeaseBusy)
		require.Equal(t, 0, f.worker.stops)
	})
}
