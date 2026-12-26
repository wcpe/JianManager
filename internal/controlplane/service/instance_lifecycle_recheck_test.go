package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc"
)

type lifecycleEvidenceWorker struct {
	workerpb.WorkerServiceClient
	reply *workerpb.GetInstanceStatusResponse
	calls int
}

func (w *lifecycleEvidenceWorker) GetInstanceStatus(context.Context, *workerpb.InstanceActionRequest, ...grpc.CallOption) (*workerpb.GetInstanceStatusResponse, error) {
	w.calls++
	return w.reply, nil
}

func TestLifecycleUpgradePreservesPreviousInstance(t *testing.T) {
	db, inst, _ := newLifecycleObservationInstance(t, model.InstanceStatusStopping, "停止失败")
	old := time.Now().Add(-time.Hour)
	require.NoError(t, db.Model(inst).Updates(map[string]any{"crash_count": 7, "updated_at": old}).Error)
	// 还原升级前的实例表，再走生产使用的 GORM 自动迁移。
	for _, column := range []string{"lifecycle", "lifecycle_deadline_at", "lifecycle_revision"} {
		require.NoError(t, db.Exec("ALTER TABLE instances DROP COLUMN "+column).Error)
	}
	require.NoError(t, db.AutoMigrate(&model.Instance{}))
	var got model.Instance
	require.NoError(t, db.First(&got, inst.ID).Error)
	require.Equal(t, model.InstanceStatusStopping, got.Status)
	require.Equal(t, "停止失败", got.StatusReason)
	require.Equal(t, 7, got.CrashCount)
	require.Zero(t, got.LifecycleRevision)
	require.Nil(t, got.Lifecycle)
	require.True(t, lifecycleDue(&got, time.Now()))
	svc := NewInstanceService(db, nil, nil)
	defer svc.Shutdown()
	svc.recheckOverdue(time.Now())
	updated, err := svc.GetByID(inst.ID)
	require.NoError(t, err)
	require.NotNil(t, updated.Lifecycle)
	require.True(t, updated.Lifecycle.WorkerOffline)
	require.Equal(t, got.Status, updated.Status)
	require.Equal(t, got.StatusReason, updated.StatusReason)
	require.True(t, lifecycleDue(updated, time.Now()), "旧记录的未决复核不得重新开始一段等待")
}

func TestLifecycleRecheckDeadlineBusyOfflineAndReconnect(t *testing.T) {
	for _, state := range []model.InstanceStatus{model.InstanceStatusStopping, model.InstanceStatusStarting} {
		t.Run(string(state), func(t *testing.T) {
			db, inst, _ := newLifecycleObservationInstance(t, state, "启动或停止失败")
			var node model.Node
			require.NoError(t, db.First(&node, inst.NodeID).Error)
			pool := cpgrpc.NewClientPool()
			svc := NewInstanceService(db, nil, pool)
			defer svc.Shutdown()
			now := time.Now()
			deadline := now.Add(time.Minute)
			require.NoError(t, db.Model(inst).Updates(map[string]any{
				"lifecycle_deadline_at": deadline,
				"lifecycle":             cpgrpc.LifecycleJSON(&model.InstanceLifecycle{Business: "running", ConfirmedAtMs: 1234, CheckedAtMs: 1234}),
			}).Error)
			svc.recheckOverdue(now)
			got, err := svc.GetByID(inst.ID)
			require.NoError(t, err)
			require.NotNil(t, got.Lifecycle)
			require.EqualValues(t, 1234, got.Lifecycle.CheckedAtMs)
			release := svc.acquireInstanceOperation(inst.ID)
			svc.recheckOverdue(deadline.Add(time.Second))
			release()
			got, err = svc.GetByID(inst.ID)
			require.NoError(t, err)
			require.True(t, got.Lifecycle.InFlight)
			require.Equal(t, state, got.Status)
			require.EqualValues(t, 1234, got.Lifecycle.ConfirmedAtMs)
			svc.recheckOverdue(deadline.Add(2 * time.Second))
			got, err = svc.GetByID(inst.ID)
			require.NoError(t, err)
			require.True(t, got.Lifecycle.WorkerOffline)
			require.Contains(t, got.Lifecycle.PendingReason, "Worker")
			require.Equal(t, state, got.Status)
			require.EqualValues(t, 1234, got.Lifecycle.ConfirmedAtMs)
			require.Greater(t, got.Lifecycle.CheckedAtMs, int64(1234))

			reply := &workerpb.GetInstanceStatusResponse{InstanceUuid: inst.UUID, State: "STOPPED", Lifecycle: &workerpb.InstanceLifecycle{
				Wrapper: "exited", Business: "unknown", InFlight: true, PendingReason: "操作未结束", CheckedAtMs: now.UnixMilli(),
			}}
			worker := &lifecycleEvidenceWorker{reply: reply}
			pool.SetWorkerClientForTest(node.UUID, worker)
			got, err = svc.RecheckLifecycle(context.Background(), inst.ID)
			require.NoError(t, err)
			require.Equal(t, state, got.Status, "Worker 在途时不得仅凭状态字面值抢写终态")
			require.Equal(t, "启动或停止失败", got.StatusReason)
			require.True(t, got.Lifecycle.InFlight)
			require.EqualValues(t, 1234, got.Lifecycle.ConfirmedAtMs, "未知读数不能抹掉最近确认时间")
			reply.Lifecycle = &workerpb.InstanceLifecycle{Wrapper: "exited", Business: "exited", CheckedAtMs: now.UnixMilli(), ConfirmedAtMs: now.UnixMilli()}
			svc.recheckOverdue(deadline.Add(3 * time.Second))
			got, err = svc.GetByID(inst.ID)
			require.NoError(t, err)
			require.Equal(t, model.InstanceStatusStopped, got.Status)
			require.Nil(t, got.LifecycleDeadlineAt)
			require.Equal(t, "启动或停止失败", got.StatusReason)
			require.EqualValues(t, now.UnixMilli(), got.Lifecycle.ConfirmedAtMs)
			require.Equal(t, 2, worker.calls)
		})
	}
}

func TestLifecycleRecheckKeepsWorkerReasonSource(t *testing.T) {
	const reason = "窗口内反复崩溃，暂停自动重启"
	db, inst, _ := newLifecycleObservationInstance(t, model.InstanceStatusCrashed, reason)
	require.NoError(t, db.Model(inst).Updates(map[string]any{
		"status_reason_source": "worker",
		"lifecycle":            cpgrpc.LifecycleJSON(&model.InstanceLifecycle{Business: "exited", Wrapper: "exited", CircuitReason: reason}),
	}).Error)
	var node model.Node
	require.NoError(t, db.First(&node, inst.NodeID).Error)
	pool := cpgrpc.NewClientPool()
	svc := NewInstanceService(db, nil, pool)
	defer svc.Shutdown()
	offline, err := svc.RecheckLifecycle(context.Background(), inst.ID)
	require.NoError(t, err)
	require.Equal(t, reason, offline.StatusReason)
	require.Equal(t, "worker", offline.StatusReasonSource, "断线复核不能把熔断改成控制面的失败原因")

	worker := &lifecycleEvidenceWorker{reply: &workerpb.GetInstanceStatusResponse{
		InstanceUuid: inst.UUID, State: "CRASHED", Lifecycle: &workerpb.InstanceLifecycle{
			Business: "exited", Wrapper: "exited", CircuitReason: reason,
		},
	}}
	pool.SetWorkerClientForTest(node.UUID, worker)
	confirmed, err := svc.RecheckLifecycle(context.Background(), inst.ID)
	require.NoError(t, err)
	require.Equal(t, reason, confirmed.StatusReason)
	require.Equal(t, "worker", confirmed.StatusReasonSource)
	worker.reply.State = "RUNNING"
	worker.reply.Lifecycle = &workerpb.InstanceLifecycle{Business: "running", Wrapper: "running", AutoRestart: true}
	healthy, err := svc.RecheckLifecycle(context.Background(), inst.ID)
	require.NoError(t, err)
	require.Equal(t, model.InstanceStatusRunning, healthy.Status)
	require.Empty(t, healthy.StatusReason)
	require.Empty(t, healthy.StatusReasonSource)
}

func TestLifecycleManualRecheckDoesNotExtendLegacyBudget(t *testing.T) {
	db, inst, _ := newLifecycleObservationInstance(t, model.InstanceStatusStopping, "")
	since := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	require.NoError(t, db.Model(inst).UpdateColumn("updated_at", since).Error)
	svc := NewInstanceService(db, nil, nil)
	defer svc.Shutdown()
	for range 2 {
		got, err := svc.RecheckLifecycle(context.Background(), inst.ID)
		require.NoError(t, err)
		require.NotNil(t, got.LifecycleDeadlineAt)
		require.True(t, since.Add(delegateRPCTimeout("restart", 0)).Equal(*got.LifecycleDeadlineAt))
	}
}

func TestLifecycleObservationPreservesNewerRevisionDuringQuery(t *testing.T) {
	db, inst, observed := newLifecycleObservationInstance(t, model.InstanceStatusStarting, "")
	w := &changingLifecycleWorker{first: func() {
		require.NoError(t, db.Model(inst).Updates(map[string]any{"status": model.InstanceStatusStopping,
			"status_reason": "新操作", "lifecycle_revision": observed.LifecycleRevision + 1,
			"lifecycle_deadline_at": time.Now().Add(-time.Hour)}).Error)
	}}
	reconcileLifecycleObservation(db, w, observed, "旧操作超时")
	require.Equal(t, 1, w.calls, "不能替新操作补发查询或回写")
	var got model.Instance
	require.NoError(t, db.First(&got, inst.ID).Error)
	require.Equal(t, model.InstanceStatusStopping, got.Status)
	require.Equal(t, "新操作", got.StatusReason)
}

// 同一节点、同一实例先后两次进入相同状态。状态名和 UpdatedAt 都不能代表操作归属。
func TestLifecycleObservationDoesNotOverwriteNewStop(t *testing.T) {
	db, inst, _ := newLifecycleObservationInstance(t, model.InstanceStatusRunning, "")
	svc := NewInstanceService(db, nil, nil)
	defer svc.Shutdown()
	require.NoError(t, svc.transition(inst.ID, model.InstanceStatusStopping, "停止"))
	var old model.Instance
	require.NoError(t, db.First(&old, inst.ID).Error)
	require.NoError(t, svc.UpdateStatus(inst.ID, model.InstanceStatusRunning))
	require.NoError(t, svc.transition(inst.ID, model.InstanceStatusStopping, "停止"))
	writeLifecycleObservation(db, &old, model.InstanceStatusStopped, "迟到结果")
	var got model.Instance
	require.NoError(t, db.First(&got, inst.ID).Error)
	require.Equal(t, model.InstanceStatusStopping, got.Status)
	require.Empty(t, got.StatusReason)
}

type changingLifecycleWorker struct {
	workerpb.WorkerServiceClient
	calls int
	first func()
}

func (w *changingLifecycleWorker) GetInstanceStatus(_ context.Context, req *workerpb.InstanceActionRequest, _ ...grpc.CallOption) (*workerpb.GetInstanceStatusResponse, error) {
	w.calls++
	if w.calls == 1 {
		w.first()
		return &workerpb.GetInstanceStatusResponse{InstanceUuid: req.InstanceUuid, State: "RUNNING"}, nil
	}
	return &workerpb.GetInstanceStatusResponse{InstanceUuid: req.InstanceUuid, State: "STOPPED"}, nil
}

func TestLifecycleObservationRequeriesSameExpiredOperation(t *testing.T) {
	db, inst, old := newLifecycleObservationInstance(t, model.InstanceStatusStarting, "")
	w := &changingLifecycleWorker{first: func() {
		require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", inst.ID).
			Updates(map[string]any{"status": model.InstanceStatusStopping, "updated_at": time.Now().Add(-time.Hour)}).Error)
	}}
	reconcileLifecycleObservation(db, w, old, "响应超时")
	require.Equal(t, 2, w.calls)
	var got model.Instance
	require.NoError(t, db.First(&got, inst.ID).Error)
	require.Equal(t, model.InstanceStatusStopped, got.Status)
}
