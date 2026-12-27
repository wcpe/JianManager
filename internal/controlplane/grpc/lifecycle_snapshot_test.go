package grpc

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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
