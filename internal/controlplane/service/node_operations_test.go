package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 以停止回执作为排空完成的依据。正常返回但未保存的假成功会诱导运维提前关机。
type drainWorker struct {
	workerpb.WorkerServiceClient
	gate    <-chan struct{}
	entered chan struct{}
	refused string
	mu      sync.Mutex
	calls   []string
}

func (w *drainWorker) StopInstance(ctx context.Context, r *workerpb.InstanceActionRequest, _ ...grpc.CallOption) (*workerpb.InstanceActionResponse, error) {
	w.mu.Lock()
	w.calls = append(w.calls, r.InstanceUuid)
	w.mu.Unlock()
	if w.entered != nil {
		w.entered <- struct{}{}
	}
	if w.gate != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-w.gate:
		}
	}
	if r.InstanceUuid == w.refused {
		return &workerpb.InstanceActionResponse{Success: false, Error: "保存未完成"}, nil
	}
	return &workerpb.InstanceActionResponse{Success: true}, nil
}
func (w *drainWorker) GetInstanceStatus(context.Context, *workerpb.InstanceActionRequest, ...grpc.CallOption) (*workerpb.GetInstanceStatusResponse, error) {
	return &workerpb.GetInstanceStatusResponse{State: "RUNNING"}, nil
}
func drainEnv(t *testing.T, count int) (*NodeService, *drainWorker, *model.Node, []model.Instance) {
	t.Helper()
	db := newNodeTestDB(t)
	pool := cpgrpc.NewClientPool()
	node := newTestNode(t, db, "drain-test")
	worker := &drainWorker{}
	pool.SetWorkerClientForTest(node.UUID, worker)
	s := NewNodeService(db)
	s.SetClientPool(pool)
	s.SetInstanceService(NewInstanceService(db, nil, pool))
	t.Cleanup(s.instanceSvc.Shutdown)
	instances := make([]model.Instance, count)
	for i := range instances {
		instances[i] = model.Instance{NodeID: node.ID, Name: "test", Type: model.InstanceTypeGeneric, ProcessType: model.ProcessTypeDirect, Status: model.InstanceStatusRunning, StartCommand: "test"}
		require.NoError(t, db.Create(&instances[i]).Error)
	}
	return s, worker, node, instances
}

func TestNodeDrainWaitsForWorkerConfirmation(t *testing.T) {
	s, w, node, instances := drainEnv(t, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	w.gate = release
	w.entered = make(chan struct{}, 1)
	result := make(chan *DrainResult, 1)
	go func() { res, _ := s.Drain(node.ID); result <- res }()
	select {
	case <-w.entered:
	case <-result:
		t.Fatal("Worker 未确认前返回排空结果")
	case <-time.After(2 * time.Second):
		t.Fatal("没有派发停止")
	}
	select {
	case <-result:
		t.Fatal("保存期间误报已停止")
	default:
	}
	// 同步停止可能跨过心跳。心跳只可在操作保护期外写入中间状态。
	db := s.db
	written := db.Model(&model.Instance{}).Where("id = ?", instances[0].ID).
		Where("lifecycle_deadline_at IS NULL OR lifecycle_deadline_at <= ?", time.Now()).
		Update("status", model.InstanceStatusStopping)
	require.NoError(t, written.Error)
	require.Zero(t, written.RowsAffected)
	stopping, err := s.instanceSvc.GetByID(instances[0].ID)
	require.NoError(t, err)
	require.Equal(t, model.InstanceStatusStopping, stopping.Status)
	require.NotNil(t, stopping.LifecycleDeadlineAt)
	unblock()
	select {
	case res := <-result:
		require.NotNil(t, res)
		require.Equal(t, []uint{instances[0].ID}, res.Stopped)
		require.Equal(t, 1, res.StoppedCount)
		got, err := s.instanceSvc.GetByID(instances[0].ID)
		require.NoError(t, err)
		require.Equal(t, model.InstanceStatusStopped, got.Status)
		require.Nil(t, got.LifecycleDeadlineAt)
	case <-time.After(3 * time.Second):
		t.Fatal("停止完成后没有返回")
	}
}

func TestNodeDrainPartialAndOffline(t *testing.T) {
	s, w, node, items := drainEnv(t, 2)
	w.refused = items[1].UUID
	res, err := s.Drain(node.ID)
	require.NoError(t, err)
	require.Equal(t, 1, res.StoppedCount)
	require.Equal(t, []uint{items[1].ID}, res.Failed)
	require.Len(t, res.Errors, 1)
	require.Contains(t, res.Errors[0], "保存未完成")
	require.NoError(t, s.db.Model(node).Update("status", model.NodeStatusOffline).Error)
	_, err = s.Drain(node.ID)
	require.ErrorIs(t, err, ErrNodeOffline)
	require.Len(t, w.calls, 2)
}

type alwaysConnected struct{}

func (alwaysConnected) Connected(string) bool { return true }

func TestNodeRetireRejectsConnectingAndLiveTunnel(t *testing.T) {
	for _, online := range []bool{false, true} {
		db := newNodeTestDB(t)
		node := newTestNode(t, db, "retire")
		svc := NewNodeService(db)
		state := model.NodeStatusStarting
		if online {
			state = model.NodeStatusOffline
			svc.SetTunnelStatus(alwaysConnected{})
		}
		require.NoError(t, db.Model(node).Update("status", state).Error)
		_, err := svc.Delete(node.ID, true)
		require.Error(t, err)
		_, err = svc.GetByID(node.ID)
		require.NoError(t, err)
	}
}

func TestNodeRetireRemovesMembershipAndBinding(t *testing.T) {
	s, _, node, items := drainEnv(t, 1)
	db := s.db
	require.NoError(t, db.AutoMigrate(&model.InstanceGroupMember{}, &model.InstanceBinaryBinding{}))
	require.NoError(t, db.Model(node).Update("status", model.NodeStatusOffline).Error)
	require.NoError(t, db.Model(&items[0]).Update("status", model.InstanceStatusStopped).Error)
	require.NoError(t, db.Create(&model.InstanceGroupMember{InstanceID: items[0].ID}).Error)
	require.NoError(t, db.Create(&model.InstanceBinaryBinding{InstanceID: items[0].ID}).Error)
	result, err := s.Delete(node.ID, true)
	require.NoError(t, err)
	require.Equal(t, 1, result.InstancesPurged)
	for _, row := range []any{&model.InstanceGroupMember{}, &model.InstanceBinaryBinding{}} {
		var n int64
		require.NoError(t, db.Model(row).Where("instance_id = ?", items[0].ID).Count(&n).Error)
		require.Zero(t, n)
	}
	_, err = s.Purge(node.ID, false)
	var blocked *NodeHasInstancesError
	require.True(t, errors.As(err, &blocked))
	_, err = s.Purge(node.ID, true)
	require.NoError(t, err)
}

func TestNodeDrainDoesNotClaimNewerOperationStopped(t *testing.T) {
	s, w, node, items := drainEnv(t, 1)
	gate := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(gate) })
	defer unblock()
	w.gate, w.entered = gate, make(chan struct{}, 1)
	done := make(chan *DrainResult, 1)
	go func() { res, _ := s.Drain(node.ID); done <- res }()
	select {
	case <-w.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("排空未开始")
	}
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id = ?", items[0].ID).Updates(map[string]any{
		"lifecycle_revision": 8, "status": model.InstanceStatusRunning,
	}).Error)
	unblock()
	select {
	case res := <-done:
		require.NotNil(t, res)
		require.Zero(t, res.StoppedCount)
		require.Equal(t, []uint{items[0].ID}, res.Failed)
	case <-time.After(2 * time.Second):
		t.Fatal("排空未结束")
	}
}

func TestNodeRetireRejectsNewInstancesAfterArchive(t *testing.T) {
	s, _, node, _ := drainEnv(t, 0)
	require.NoError(t, s.db.Delete(node).Error)
	req := CreateInstanceRequest{NodeID: node.ID, Name: "example", Type: model.InstanceTypeGeneric, ProcessType: model.ProcessTypeDirect, StartCommand: "echo test"}
	_, err := s.instanceSvc.CreateManual(req)
	require.ErrorIs(t, err, ErrNodeNotFound)
	_, err = s.instanceSvc.Create(req)
	require.ErrorIs(t, err, ErrNodeNotFound)
	var count int64
	require.NoError(t, s.db.Model(&model.Instance{}).Where("node_id = ?", node.ID).Count(&count).Error)
	require.Zero(t, count)
}

func TestNodeProcessDetailEmptyCollections(t *testing.T) {
	got := managedProcessDetailFromProto(&workerpb.ManagedProcessInspectResponse{
		RootPid: 123, Target: &workerpb.ManagedProcessInfo{Pid: 123, IsRoot: true},
	}, &model.Instance{}, &model.Node{}, ManagedProcessHistory{}, nil)
	require.Equal(t, []ManagedProcessInfo{}, got.Ancestors)
	require.Equal(t, []ManagedProcessInfo{}, got.Children)
	require.Equal(t, []ManagedProcessDiagnostic{}, got.Diagnostics)
}
