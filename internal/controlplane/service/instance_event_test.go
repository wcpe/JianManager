package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// Worker 在响应 RPC 之前就会报告进程终态。浏览器必须在面板完成状态回写后也能收到一次通知。
func TestInstanceRefreshFollowsCommittedLifecycle(t *testing.T) {
	imports, _, db, node := newImportEnv(t)
	instances := imports.instance
	events := NewEventService(imports.pool)
	t.Cleanup(events.Stop)
	instances.SetEventService(events)
	ch, cancel := events.SubscribeState()
	defer cancel()
	inst := &model.Instance{NodeID: node.ID, Name: "lifecycle", Type: model.InstanceTypeGeneric,
		ProcessType: model.ProcessTypeDirect, StartCommand: "example", Status: model.InstanceStatusStopping}
	require.NoError(t, db.Create(inst).Error)
	imports.pool.SetWorkerClientForTest(node.UUID, &uncertainLifecycleWorker{beforeReturn: func() {
		events.broadcast(InstanceEvent{InstanceUUID: inst.UUID, Type: "state_change", Data: "STOPPING→STOPPED"})
		var before model.Instance
		require.NoError(t, db.First(&before, inst.ID).Error)
		require.Equal(t, model.InstanceStatusStopping, before.Status)
	}})
	instances.delegateToWorker(inst, "stop")
	select {
	case event := <-ch:
		require.Equal(t, "state_change", event.Type)
	case <-time.After(time.Second):
		t.Fatal("节点事件未送达")
	}
	select {
	case event := <-ch:
		require.Equal(t, "instance_refresh", event.Type)
		require.Equal(t, inst.UUID, event.InstanceUUID)
		current, err := instances.GetByID(inst.ID)
		require.NoError(t, err)
		require.Equal(t, model.InstanceStatusStopped, current.Status)
	case <-time.After(time.Second):
		t.Fatal("回写完成后没有刷新信号")
	}
}

func TestBrowserStateSubscriptionExcludesProcessOutput(t *testing.T) {
	events := NewEventService(nil)
	states, cancel := events.SubscribeState()
	all, unsubscribe := events.Subscribe()
	for range 256 {
		events.broadcast(InstanceEvent{Type: "stdout", Data: "example output"})
		events.broadcast(InstanceEvent{Type: "stderr", Data: "example error"})
	}
	events.broadcast(InstanceEvent{Type: "state_change"})
	require.Equal(t, "stdout", (<-all).Type, "内部告警仍然接收日志")
	require.Len(t, states, 1)
	require.Equal(t, "state_change", (<-states).Type)
	cancel()
	events.Stop()
	cancel()
	unsubscribe()
}

func TestInstanceEventsRespectGroupAndTokenScopes(t *testing.T) {
	db := newAuthzTestDB(t)
	auth := NewAuthzService(db)
	inst := &model.Instance{Name: "scoped", NodeID: 2, Type: model.InstanceTypeGeneric, ProcessType: model.ProcessTypeDirect}
	require.NoError(t, db.Create(inst).Error)
	require.NoError(t, db.Create(&model.GroupInstance{GroupID: 3, InstanceID: inst.ID}).Error)
	for _, tc := range []struct {
		access *UserAccess
		want   bool
	}{
		{&UserAccess{IsPlatformAdmin: true}, true},
		{&UserAccess{IsPlatformAdmin: true, TokenScopedNodeIDs: map[uint]struct{}{1: {}}}, false},
		{&UserAccess{IsPlatformAdmin: true, TokenScopedInstanceIDs: map[uint]struct{}{inst.ID + 1: {}}}, false},
		{&UserAccess{AccessibleGroups: map[uint]struct{}{4: {}}}, false},
		{&UserAccess{AccessibleGroups: map[uint]struct{}{3: {}}}, true},
		{&UserAccess{AccessibleGroups: map[uint]struct{}{3: {}}, Nodes: map[string]struct{}{}}, false},
	} {
		allowed, err := auth.CanReadInstanceEvent(tc.access, inst.UUID)
		require.NoError(t, err)
		require.Equal(t, tc.want, allowed)
	}
}
