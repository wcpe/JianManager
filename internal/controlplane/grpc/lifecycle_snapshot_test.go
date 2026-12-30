package grpc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	grpcapi "google.golang.org/grpc"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestLifecycleHeartbeatPendingDoesNotPostponeOverdueCheck(t *testing.T) {
	h, db, node := newStateSyncFixture(t)
	inst := &model.Instance{UUID: "legacy-lifecycle", NodeID: node.ID, Status: model.InstanceStatusStarting}
	require.NoError(t, db.Create(inst).Error)
	require.NoError(t, db.Model(inst).UpdateColumn("updated_at", time.Now().Add(-time.Hour)).Error)
	h.syncInstanceStates(node.UUID, []*workerpb.InstanceState{{
		InstanceUuid: inst.UUID, State: "STARTING", Lifecycle: &workerpb.InstanceLifecycle{Business: "unknown"},
	}})
	var got model.Instance
	require.NoError(t, db.First(&got, inst.ID).Error)
	require.NotNil(t, got.LifecycleDeadlineAt)
	require.True(t, got.LifecycleDeadlineAt.Before(time.Now()))
	require.NotEmpty(t, got.Lifecycle.PendingReason)
}

func TestLifecycleHeartbeatProtectsOperationAndPersistsIndependentFacts(t *testing.T) {
	h, db, node := newStateSyncFixture(t)
	deadline := time.Now().Add(time.Minute)
	inst := &model.Instance{UUID: "test-lifecycle", NodeID: node.ID, Status: model.InstanceStatusStopping, LifecycleRevision: 5, Lifecycle: &model.InstanceLifecycle{ConfirmedAtMs: 9}, LifecycleDeadlineAt: &deadline}
	require.NoError(t, db.Create(inst).Error)
	get := func() model.Instance {
		var got model.Instance
		require.NoError(t, db.First(&got, inst.ID).Error)
		return got
	}
	state := &workerpb.InstanceState{InstanceUuid: inst.UUID, State: "RUNNING", Health: "healthy",
		Lifecycle: &workerpb.InstanceLifecycle{Business: "running", Wrapper: "running", Connected: true, CheckedAtMs: 12, ConfirmedAtMs: 12}}
	beat := func() { h.syncInstanceStates(node.UUID, []*workerpb.InstanceState{state}) }
	beat()
	require.Equal(t, model.InstanceStatusStopping, get().Status, "新操作等待回执期间不得被旧心跳覆盖")
	require.NoError(t, db.Model(inst).Update("lifecycle_deadline_at", time.Now().Add(-time.Minute)).Error)
	state.Lifecycle.Business = "unknown"
	state.Lifecycle.ConfirmedAtMs = 0
	state.Lifecycle.PendingReason = "进程归属不明"
	beat()
	got := get()
	require.Equal(t, model.InstanceStatusStopping, got.Status)
	require.NotNil(t, got.Lifecycle)
	require.EqualValues(t, 9, got.Lifecycle.ConfirmedAtMs)
	require.Equal(t, "进程归属不明", got.Lifecycle.PendingReason)
	state.State = "CRASHED"
	state.Health = "circuit_broken"
	state.StatusReason = "持续崩溃已熔断"
	state.Lifecycle = &workerpb.InstanceLifecycle{Wrapper: "running", Business: "exited", Connected: true, CheckedAtMs: 20, ConfirmedAtMs: 20, CircuitReason: state.StatusReason}
	beat()
	got = get()
	require.Equal(t, model.InstanceStatusCrashed, got.Status)
	require.Equal(t, state.StatusReason, got.StatusReason)
	require.Equal(t, state.StatusReason, got.Lifecycle.CircuitReason)
	require.True(t, got.Lifecycle.Connected)
	require.False(t, got.Lifecycle.AutoRestart)
	require.Equal(t, "exited", got.Lifecycle.Business)
	require.Nil(t, got.LifecycleDeadlineAt)
	require.EqualValues(t, 5, got.LifecycleRevision)
}

func TestHeartbeatCannotReopenCompletedLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name                string
		done, delayed, next model.InstanceStatus
	}{
		{"started", model.InstanceStatusRunning, model.InstanceStatusStarting, model.InstanceStatusCrashed},
		{"restarted", model.InstanceStatusRunning, model.InstanceStatusStopping, model.InstanceStatusStopped},
		{"stopped", model.InstanceStatusStopped, model.InstanceStatusStopping, model.InstanceStatusRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, db, node := newStateSyncFixture(t)
			// 模拟委托的最终回执先落库，采集耗时更长的前一拍心跳稍后才送达。
			inst := &model.Instance{UUID: "completed", NodeID: node.ID, Status: tc.done, LifecycleRevision: 3}
			require.NoError(t, db.Create(inst).Error)
			beat := func(status model.InstanceStatus) model.Instance {
				h.syncInstanceStates(node.UUID, []*workerpb.InstanceState{{InstanceUuid: inst.UUID, State: string(status)}})
				var got model.Instance
				require.NoError(t, db.First(&got, inst.ID).Error)
				return got
			}
			got := beat(tc.delayed)
			require.Equal(t, tc.done, got.Status)
			require.Nil(t, got.LifecycleDeadlineAt)
			// 真正的崩溃、退出或再次运行仍应立即生效，不等待新的委托期限。
			require.Equal(t, tc.next, beat(tc.next).Status)
		})
	}
}

func TestHeartbeatStillObservesWorkerAutoRestart(t *testing.T) {
	h, db, node := newStateSyncFixture(t)
	inst := &model.Instance{UUID: "retry", NodeID: node.ID, Status: model.InstanceStatusCrashed, LifecycleRevision: 2}
	require.NoError(t, db.Create(inst).Error)
	h.syncInstanceStates(node.UUID, []*workerpb.InstanceState{{InstanceUuid: inst.UUID, State: "STARTING"}})
	var got model.Instance
	require.NoError(t, db.First(&got, inst.ID).Error)
	require.Equal(t, model.InstanceStatusStarting, got.Status)
	h.syncInstanceStates(node.UUID, []*workerpb.InstanceState{{InstanceUuid: inst.UUID, State: "RUNNING"}})
	require.NoError(t, db.First(&got, inst.ID).Error)
	require.Equal(t, model.InstanceStatusRunning, got.Status, "节点自己发起的重启不应等待面板委托超时")
}

type heartbeatInventory struct {
	workerpb.WorkerServiceClient
	items []*workerpb.InstanceInfo
	calls int
	err   error
}

func (p *heartbeatInventory) ListInstances(ctx context.Context, _ *workerpb.ListInstancesRequest, _ ...grpcapi.CallOption) (*workerpb.ListInstancesResponse, error) {
	p.calls++
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("no deadline")
	}
	return &workerpb.ListInstancesResponse{Instances: p.items}, p.err
}

func TestHeartbeatStableStateConflictsShareOneFreshInventory(t *testing.T) {
	h, db, node := newStateSyncFixture(t)
	// 同一批心跳逐台采样时，用户刚完成一次批量强制关服和另一次启动。
	first := &model.Instance{NodeID: node.ID, UUID: "just-stopped", Status: model.InstanceStatusStopped, LifecycleRevision: 5}
	second := &model.Instance{NodeID: node.ID, UUID: "just-started", Status: model.InstanceStatusRunning, LifecycleRevision: 2}
	for _, i := range []*model.Instance{first, second} {
		require.NoError(t, db.Create(i).Error)
	}
	current := &heartbeatInventory{items: []*workerpb.InstanceInfo{
		{InstanceUuid: first.UUID, State: "STOPPED"},
		{InstanceUuid: second.UUID, State: "RUNNING"},
	}}
	h.pool.SetWorkerClientForTest(node.UUID, current)
	states := []*workerpb.InstanceState{
		{InstanceUuid: first.UUID, State: "RUNNING", Health: "suspected_dead", StatusReason: "old sample"},
		{InstanceUuid: second.UUID, State: "STOPPED"},
	}
	check := func(wantFirst, wantSecond model.InstanceStatus) {
		t.Helper()
		for i, expected := range map[*model.Instance]model.InstanceStatus{first: wantFirst, second: wantSecond} {
			var row model.Instance
			require.NoError(t, db.First(&row, i.ID).Error)
			require.Equal(t, expected, row.Status)
			require.Empty(t, row.StatusReason)
		}
	}
	h.syncInstanceStates(node.UUID, states)
	check(model.InstanceStatusStopped, model.InstanceStatusRunning)
	require.Equal(t, 1, current.calls)
	current.err = errors.New("reverse tunnel interrupted")
	h.syncInstanceStates(node.UUID, states)
	check(model.InstanceStatusStopped, model.InstanceStatusRunning)
	require.Equal(t, 2, current.calls)
	current.err = nil
	current.items[0].State = "RUNNING"
	current.items[1].State = "STOPPED"
	states[0].Health, states[0].StatusReason = "", ""
	h.syncInstanceStates(node.UUID, states)
	check(model.InstanceStatusRunning, model.InstanceStatusStopped)
	require.Equal(t, 3, current.calls)
	h.syncInstanceStates(node.UUID, states)
	require.Equal(t, 3, current.calls, "稳定状态不应额外请求节点清单")
}
