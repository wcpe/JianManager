package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 保留真实制品读取、隧道缓存和控制面生命周期。测试 Worker 仅在内存里保留原包摘要。
type jarWorkerStub struct {
	backend bool
	workerpb.WorkerServiceClient
	workerpb.SafeLifecycleServiceClient
	instance, process, operation, disk, version string
	available, enabled                          bool
	players                                     int32
	stops, writes, starts                       int
	hook                                        func()
}

func (w *jarWorkerStub) Inspect(_ context.Context, req *workerpb.SafeLifecycleTarget, _ ...grpc.CallOption) (*workerpb.SafeLifecycleReceipt, error) {
	if req.InstanceUuid != w.instance || req.ServerPort == 0 {
		return nil, errors.New("wrong target")
	}
	r := &workerpb.SafeLifecycleReceipt{InstanceUuid: w.instance, ProcessId: w.process, StoppedOperationId: w.operation, State: "RUNNING", CheckedAtMs: time.Now().UnixMilli()}
	if req.ObserveBackend && w.backend {
		r.Backend = &workerpb.BackendObservation{ServerPort: req.ServerPort, ObservedMax: 20, ConfigDigest: gitops.ManifestDigest([]byte("properties")), SemanticDigest: gitops.ManifestDigest([]byte("settings")), ProcessStartedMs: time.Now().Add(-time.Minute).UnixMilli()}
	}
	if w.operation != "" {
		r.State = "STOPPED"
	}
	return r, nil
}
func (w *jarWorkerStub) Stop(ctx context.Context, req *workerpb.SafeStopRequest, _ ...grpc.CallOption) (*workerpb.SafeLifecycleReceipt, error) {
	if req.ExpectedProcessId != w.process || req.OperationId == "" || req.ValidUntilMs <= time.Now().UnixMilli() || w.operation != "" {
		return nil, errors.New("invalid stop")
	}
	w.stops++
	w.operation = req.OperationId
	return w.Inspect(ctx, req.Target)
}
func (w *jarWorkerStub) CreateInstance(context.Context, *workerpb.CreateInstanceRequest, ...grpc.CallOption) (*workerpb.CreateInstanceResponse, error) {
	return &workerpb.CreateInstanceResponse{Success: true}, nil
}
func (w *jarWorkerStub) PreflightStartInstance(context.Context, *workerpb.InstanceActionRequest, ...grpc.CallOption) (*workerpb.InstanceActionResponse, error) {
	return &workerpb.InstanceActionResponse{Success: true}, nil
}
func (w *jarWorkerStub) StartInstance(context.Context, *workerpb.InstanceActionRequest, ...grpc.CallOption) (*workerpb.InstanceActionResponse, error) {
	w.operation = ""
	w.process = uuid.NewString()
	w.starts++
	return &workerpb.InstanceActionResponse{Success: true}, nil
}
func (w *jarWorkerStub) GetInstanceMetrics(context.Context, *workerpb.GetInstanceMetricsRequest, ...grpc.CallOption) (*workerpb.GetInstanceMetricsResponse, error) {
	return &workerpb.GetInstanceMetricsResponse{PlayersAvailable: w.available, OnlinePlayers: w.players}, nil
}
func (w *jarWorkerStub) HashFile(_ context.Context, req *workerpb.HashFileRequest, _ ...grpc.CallOption) (*workerpb.HashFileResponse, error) {
	if req.Path != "plugins/same.jar" || req.InstanceUuid != w.instance {
		return nil, errors.New("wrong file")
	}
	return &workerpb.HashFileResponse{Sha256: w.disk}, nil
}
func (w *jarWorkerStub) UploadFile(context.Context, ...grpc.CallOption) (workerpb.WorkerService_UploadFileClient, error) {
	return nil, status.Error(codes.Unimplemented, "fixture")
}
func (w *jarWorkerStub) WriteFile(_ context.Context, req *workerpb.WriteFileRequest, _ ...grpc.CallOption) (*workerpb.WriteFileResponse, error) {
	if req.Path != "plugins/same.jar" || req.InstanceUuid != w.instance || w.operation == "" {
		return nil, errors.New("unsafe write")
	}
	w.writes++
	w.disk = gitops.ManifestDigest(req.Content)
	return &workerpb.WriteFileResponse{Success: true}, nil
}
func (w *jarWorkerStub) InspectManagedProcess(_ context.Context, req *workerpb.ManagedProcessInspectRequest, _ ...grpc.CallOption) (*workerpb.ManagedProcessInspectResponse, error) {
	if req.InstanceUuid != w.instance || req.Pid != 123 {
		return nil, errors.New("wrong process")
	}
	return &workerpb.ManagedProcessInspectResponse{Success: true, RootPid: 123, Target: &workerpb.ManagedProcessInfo{Pid: 123, Name: "wrapper", IsRoot: true, StartedAtUnixMs: 123}, Children: []*workerpb.ManagedProcessInfo{{Pid: 124, Name: "java", StartedAtUnixMs: 124}}}, nil
}
func (w *jarWorkerStub) SendPluginCommand(_ context.Context, req *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	if req.InstanceUuid != w.instance || !req.Wait || req.Command.GetAction() != "mcp" {
		return nil, errors.New("wrong command")
	}
	if w.hook != nil {
		w.hook()
	}
	raw := fmt.Sprintf(`{"available":true,"plugins":[{"name":"same","version":%q,"enabled":%t}]}`, w.version, w.enabled)
	out, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"content": []map[string]any{{"type": "text", "text": raw}}}})
	return &workerpb.SendPluginCommandResponse{Success: true, Output: string(out), RequestId: req.Command.RequestId}, err
}

func jarWorkerFixture(t *testing.T) (*workerJarDriver, *jarWorkerStub, JarPlan) {
	t.Helper()
	assets, catalog := newCatalogTest(t)
	db := assets.db
	require.NoError(t, db.AutoMigrate(&model.Instance{}, &model.ServerRegistration{}, &model.Task{}))
	asset := catalogJAR(t, assets, model.AssetTypePlugin, "plugin")
	v, _, err := catalog.Register(t.Context(), catalogRequest(asset, "1.0"), 7)
	require.NoError(t, err)
	nodes, nid, _ := catalogTunnel(t, db, false)
	var node model.Node
	require.NoError(t, db.First(&node, nid).Error)
	require.NoError(t, db.Model(&node).Update("status", model.NodeStatusOnline).Error)
	i := model.Instance{Name: "example", Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleProxy, NodeID: nid, ServerPort: 25565, Status: model.InstanceStatusRunning,
		ProcessType: model.ProcessTypeDaemon, WorkDir: "fixtures/demo", Tags: `["environment:test","namespace:test","platform:velocity"]`, PID: 123}
	require.NoError(t, db.Create(&i).Error)
	require.NoError(t, db.Create(&model.ServerRegistration{ProxyID: i.ID, BackendID: 42, Alias: "backend", Enabled: true}).Error)
	worker := &jarWorkerStub{instance: i.UUID, process: uuid.NewString(), available: true, enabled: true, disk: gitops.ManifestDigest([]byte("old")), version: v.Version}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	c, _ := pool.Get(node.UUID)
	c.SafeLifecycle = worker
	inst := NewInstanceService(db, nil, pool)
	t.Cleanup(inst.Shutdown)
	driver := NewWorkerJarDriver(inst, NewPluginService(db, pool, assets), catalog, nodes, NewBusinessService(db, pool), NewFileService(db, pool))
	return driver.(*workerJarDriver), worker, JarPlan{TargetID: i.ID, NodeID: nid, VersionID: *v.ID, AssetID: asset.ID, Filename: asset.Filename, Plugin: "same", Version: v.Version, SHA256: asset.SHA256}
}

func TestWorkerJarDriver(t *testing.T) {
	d, w, p := jarWorkerFixture(t)
	ctx := t.Context()
	before, err := d.Inspect(ctx, p)
	require.NoError(t, err)
	require.Equal(t, w.disk, before.SHA256)
	require.True(t, validSum(before.Generation))
	require.NoError(t, d.Distribute(ctx, p))
	require.Error(t, d.Install(ctx, p, before.SHA256))
	require.NoError(t, d.Stop(ctx, p, before))
	require.Equal(t, 1, w.stops)
	stopped, err := d.Inspect(ctx, p)
	require.NoError(t, err)
	require.True(t, stopped.Stopped)
	require.Empty(t, stopped.Generation)
	require.Error(t, d.Start(ctx, p))
	require.Error(t, d.Install(ctx, p, gitops.ManifestDigest([]byte("wrong baseline"))))
	require.Zero(t, w.writes)
	require.NoError(t, d.Install(ctx, p, before.SHA256))
	require.Equal(t, 1, w.writes)
	require.Equal(t, p.SHA256, w.disk)
	require.NoError(t, d.Start(ctx, p))
	d.inst.bgWG.Wait()
	require.Equal(t, 1, w.starts)
	// 隔离测试中的心跳补充受管根 PID。
	require.NoError(t, d.inst.db.Model(&model.Instance{}).Where("id = ?", p.TargetID).Update("p_id", 123).Error)
	after, err := d.Confirm(ctx, p, before.Generation)
	require.NoError(t, err)
	require.NotEqual(t, before.Generation, after.Generation)
	require.Equal(t, p.SHA256, after.SHA256)
	_, err = d.Confirm(ctx, p, after.Generation)
	require.Error(t, err)
}

func TestWorkerJarDriverRejectsUnsafeStop(t *testing.T) {
	for _, fault := range []string{"unknown_players", "occupied", "different_process", "changed_bytes", "cancelled", "offline", "worker_missing", "test_scope", "drift", "binding", "name"} {
		t.Run(fault, func(t *testing.T) {
			d, w, p := jarWorkerFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			old, err := d.Inspect(ctx, p)
			require.NoError(t, err)
			db := d.inst.db
			switch fault {
			case "unknown_players":
				w.available = false
			case "occupied":
				w.players = 1
			case "different_process":
				w.process = uuid.NewString()
			case "changed_bytes":
				w.disk = p.SHA256
			case "cancelled":
				cancel()
			case "offline":
				require.NoError(t, db.Model(&model.Node{}).Where("id = ?", p.NodeID).Update("status", model.NodeStatusOffline).Error)
			case "worker_missing":
				var node model.Node
				require.NoError(t, db.First(&node, p.NodeID).Error)
				d.inst.pool.Disconnect(node.UUID)
			case "test_scope":
				require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", p.TargetID).Update("tags", `["environment:test","namespace:test","platform:velocity","namespace:prod"]`).Error)
			case "drift":
				require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", p.TargetID).Update("runtime_drift_pid", 456).Error)
			case "binding":
				p.NodeID++
			case "name":
				p.Filename = "../other.jar"
			}
			require.Error(t, d.Stop(ctx, p, old))
			require.Zero(t, w.stops)
			require.Zero(t, w.writes)
			require.Zero(t, w.starts)
		})
	}
}

func TestWorkerJarDriverRejectsStaleConfirmation(t *testing.T) {
	for _, fault := range []string{"disabled", "version", "process", "hash", "missing_stop"} {
		t.Run(fault, func(t *testing.T) {
			d, w, p := jarWorkerFixture(t)
			w.disk = p.SHA256
			switch fault {
			case "disabled":
				w.enabled = false
			case "version":
				w.version = "other"
			case "process":
				w.hook = func() { w.process = uuid.NewString() }
			case "hash":
				w.hook = func() { w.disk = gitops.ManifestDigest([]byte("unexpected")) }
			case "missing_stop":
				w.operation = uuid.NewString()
				require.NoError(t, d.inst.db.Model(&model.Instance{}).Where("id = ?", p.TargetID).Updates(map[string]any{"status": model.InstanceStatusStopped, "p_id": 0}).Error)
				_, err := d.Inspect(t.Context(), p)
				require.Error(t, err)
				return
			}
			_, err := d.Confirm(t.Context(), p, gitops.ManifestDigest([]byte("previous")))
			require.Error(t, err)
		})
	}
}

func TestBackendRefusesMaintenanceBeforeWrites(t *testing.T) {
	for _, test := range []string{"old-worker", "drift-before-stop", "no-plugin", "held", "available"} {
		t.Run(test, func(t *testing.T) {
			d, w, p := jarWorkerFixture(t)
			db := d.inst.db
			require.NoError(t, db.AutoMigrate(&model.OperationHold{}))
			p.Platform = "paper"
			p.PreviousProperties = gitops.ManifestDigest([]byte("properties"))
			if test == "drift-before-stop" {
				p.PreviousProperties = gitops.ManifestDigest([]byte("other"))
			}
			require.NoError(t, db.Model(&model.Instance{}).Where("id=?", p.TargetID).Updates(map[string]any{"role": model.InstanceRoleBackend, "tags": `["platform:paper","environment:test","namespace:test","role:game"]`}).Error)
			w.backend = test != "old-worker"
			w.enabled = test != "no-plugin"
			if test == "held" {
				require.NoError(t, db.Create(&model.OperationHold{InstanceID: p.TargetID, OperationID: 1}).Error)
			}
			before, e := d.Inspect(t.Context(), p)
			require.NoError(t, e)
			e = d.Stop(t.Context(), p, before)
			if test == "available" {
				require.NoError(t, e)
				require.Equal(t, 1, w.stops)
				return
			}
			require.Error(t, e)
			require.Zero(t, w.stops)
			require.Zero(t, w.writes)
		})
	}
}

func TestExternalStartBlockedBetweenConfigAndJar(t *testing.T) {
	d, w, p := jarWorkerFixture(t)
	db := d.inst.db
	require.NoError(t, db.AutoMigrate(&model.DeliveryBatch{}, &model.DeliveryTarget{}))
	ctx := t.Context()
	before, err := d.Inspect(ctx, p)
	require.NoError(t, err)
	require.NoError(t, d.Stop(ctx, p, before))
	b := model.DeliveryBatch{UUID: uuid.NewString(), State: model.DeliveryBatchApplying, JarLockID: gitops.ManifestDigest([]byte("lock"))}
	require.NoError(t, db.Create(&b).Error)
	require.NoError(t, db.Create(&model.DeliveryTarget{TargetID: p.TargetID, BatchID: b.ID}).Error)
	require.ErrorIs(t, d.inst.Start(p.TargetID), ErrDeskBlocked)
	require.ErrorIs(t, d.inst.StartForExpectedNode(p.TargetID, p.NodeID), ErrDeskBlocked)
	batch := NewInstanceBatchService(db, d.inst.pool)
	batch.SetInstanceService(d.inst)
	i, err := d.inst.GetByID(p.TargetID)
	require.NoError(t, err)
	for _, action := range []InstanceBatchAction{InstanceBatchStart, InstanceBatchRestart} {
		require.ErrorIs(t, batch.delegateBatchOne(InstanceBatchRequest{Action: action}, i), ErrDeskBlocked)
	}
	require.Zero(t, w.starts)
	require.NoError(t, d.Install(ctx, p, before.SHA256))
	require.NoError(t, d.Start(ctx, p))
	d.inst.bgWG.Wait()
	require.Equal(t, 1, w.starts)
}
