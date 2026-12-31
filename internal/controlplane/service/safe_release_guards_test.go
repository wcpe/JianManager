package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

// 缺少运行证据和绑定的节点不能通过内部接口跳过路由上的保护。
func TestSafeReleaseCheckpointsFailClosed(t *testing.T) {
	db := newApprovalTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SafeRelease{}, &model.TestZoneLease{}, &model.Instance{}, &model.User{},
		&model.RoleTemplate{}, &model.UserRoleBinding{}, &model.UserPermissionOverride{}, &model.RolePermission{}, &model.Node{}, &model.InstanceBinaryBinding{}))
	for _, user := range []model.User{{ID: 11, Username: "operator", Role: model.RolePlatformAdmin}, {ID: 15, Username: "reviewer", Role: model.RolePlatformAdmin}} {
		require.NoError(t, db.Create(&user).Error)
	}
	node := model.Node{Name: "lab", UUID: uuid.NewString(), Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	inst := model.Instance{Name: "lab-backend", UUID: uuid.NewString(), NodeID: node.ID, Role: model.InstanceRoleBackend, ServerPort: 25565, Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(&inst).Error)
	client, err := topology.NewClient("https://example.com", "bk_example", nil)
	require.NoError(t, err)
	top := NewTopologyReleaseService(db, nil, NewApprovalService(db), NewAuthzService(db), client, []string{"test"})
	instance := NewInstanceService(db, nil, cpgrpc.NewClientPool())
	t.Cleanup(instance.Shutdown)
	s := NewSafeReleaseService(top, instance, nil)
	ctx := t.Context()
	run := uuid.NewString()
	p := SafeReleasePlan{SafeReleaseInput: SafeReleaseInput{InstanceID: inst.ID, Namespace: "test", Operation: "restart"}, Actor: 11, RunID: run, ProcessID: run,
		Port: inst.ServerPort, NodeID: node.ID, InstanceUUID: inst.UUID, InstanceRef: inst.Name, NodeUUID: node.UUID, LaunchDigest: launchDigest(db, &inst)}
	operation := model.SafeRelease{ID: 1, Actor: p.Actor, InstanceID: inst.ID, ActiveInstanceID: &inst.ID, OperationID: uuid.NewString(), Phase: "drain", State: "running", Version: 1}
	require.NoError(t, db.Create(&operation).Error)

	require.ErrorIs(t, s.authorize(0), ErrTopologyForbidden)
	_, err = s.Get(ctx, 15, operation.ID)
	require.ErrorIs(t, err, gitops.ErrNotFound)
	require.ErrorIs(t, s.checkRoute(ctx, p), ErrTopologyForbidden)
	require.ErrorIs(t, s.checkProcess(ctx, p, run, 0), ErrSafeReleaseBlocked)
	require.ErrorIs(t, s.checkProcess(ctx, p, run, 1), ErrSafeReleaseBlocked)
	require.ErrorIs(t, s.drain(ctx, &operation, p), ErrSafeReleaseBlocked)
	require.ErrorIs(t, s.confirmStop(ctx, &operation, p), ErrSafeReleaseBlocked)
	require.ErrorIs(t, s.warm(ctx, &operation, p), ErrSafeReleaseBlocked)
	require.ErrorIs(t, s.reopen(ctx, &operation, p, false), ErrSafeReleaseBlocked)
	require.ErrorIs(t, s.run(ctx, &operation, SafeReleasePlan{}), ErrSafeReleaseBlocked)
	require.ErrorIs(t, s.recheckAuthority(ctx, p), ErrTopologyForbidden)
	grant := safeReleaseAuthority{reviewer: 15}
	require.ErrorIs(t, s.recheckAuthority(context.WithValue(ctx, safeReleaseAuthorityKey{}, grant), p), ErrTestLeaseRequired)
	grant.lease = &TestLeaseClaim{ID: uuid.NewString(), operation: uuid.NewString()}
	require.ErrorIs(t, s.recheckAuthority(context.WithValue(ctx, safeReleaseAuthorityKey{}, grant), p), ErrTestLeaseLost)
	require.ErrorIs(t, s.intent(ctx, &operation, p, run, true), ErrTopologyForbidden)
	_, err = s.reserve(ctx, p, inst)
	require.ErrorIs(t, err, ErrTestLeaseRequired)
	_, _, err = s.ticket(ctx, safeReleaseRequest{Plan: p}, " ")
	require.ErrorIs(t, err, gitops.ErrInvalidRequest)
	_, err = s.execute(ctx, &model.ApprovalTicket{}, map[string]any{})
	require.ErrorIs(t, err, ErrApprovalPayloadTampered)
	require.ErrorIs(t, s.wait(ctx, &operation, time.Millisecond, func(context.Context) (bool, error) { return false, nil }), ErrSafeReleaseBlocked)
	require.NoError(t, s.Pause(ctx, 11, operation.ID, 1))
	require.ErrorIs(t, s.permitted(ctx, &operation), ErrSafeReleaseBlocked)
	require.ErrorIs(t, s.advance(ctx, &operation, "starting", "running"), ErrSafeReleaseBlocked)
	p.BatchID = 3
	require.ErrorIs(t, s.stop(ctx, &operation, p), ErrDeliveryManifestChanged)
	require.ErrorIs(t, s.start(ctx, &operation, p), ErrDeliveryManifestChanged)
}

// 探测可能与到期或取消同时结束。即使底层返回成功，也不能再推进发布。
func TestSafeReleaseWaitRejectsLateProbe(t *testing.T) {
	db := newApprovalTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SafeRelease{}))
	op := model.SafeRelease{ID: 1, Version: 1, State: "running"}
	require.NoError(t, db.Create(&op).Error)
	s := &SafeReleaseService{db: db, poll: time.Second}

	t.Run("取消后的成功回执", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		err := s.wait(ctx, &op, time.Minute, func(context.Context) (bool, error) {
			cancel()
			return true, nil
		})
		require.ErrorIs(t, err, ErrSafeReleaseBlocked)
	})
	t.Run("探测期间到期", func(t *testing.T) {
		err := s.wait(t.Context(), &op, 50*time.Millisecond, func(ctx context.Context) (bool, error) {
			<-ctx.Done()
			return false, ctx.Err()
		})
		require.ErrorIs(t, err, ErrSafeReleaseBlocked)
	})
}
