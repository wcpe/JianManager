package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type mcbotWorkerStub struct {
	workerpb.WorkerServiceClient
	calls int
	reply func(*workerpb.ManageMcbotRequest) (*workerpb.ManageMcbotResponse, error)
}

func (f *mcbotWorkerStub) ManageMcbot(_ context.Context, req *workerpb.ManageMcbotRequest, _ ...grpc.CallOption) (*workerpb.ManageMcbotResponse, error) {
	f.calls++
	return f.reply(req)
}

func TestNodeMcbotVersionAndReservations(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.AutoMigrate(&model.Node{}, &model.BotLoadBatch{}))
	node := &model.Node{Name: "node-a", UUID: "node-a", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	svc := NewNodeService(db)
	ctx := t.Context()
	_, err = svc.ManageMcbot(ctx, node.ID, nil)
	require.ErrorIs(t, err, ErrMcbotUnavailable)
	pool := cpgrpc.NewClientPool()
	fake := &mcbotWorkerStub{}
	pool.SetWorkerClientForTest(node.UUID, fake)
	svc.SetClientPool(pool)
	reservations := NewBotLoadReservationStore(nil, time.Minute)
	svc.SetBotReservations(reservations)
	target := &McbotUpdate{Version: "v1.2.3", SHA256: strings.Repeat("a", 64)}
	_, err = svc.ManageMcbot(ctx, node.ID, &McbotUpdate{Version: "v1.2.3"})
	require.ErrorIs(t, err, ErrMcbotConfirmation)
	require.Zero(t, fake.calls)
	reserve := func(id uint) error {
		_, err := reservations.Replace(id, map[uint]int{node.ID: 1}, map[uint]int{node.ID: 3})
		return err
	}
	fake.reply = func(req *workerpb.ManageMcbotRequest) (*workerpb.ManageMcbotResponse, error) {
		if req.Update {
			require.Equal(t, target.SHA256, req.Sha256)
			require.Equal(t, target.Version, req.Version)
			require.ErrorIs(t, reserve(2), ErrBotLoadReservationCapacity)
		}
		return &workerpb.ManageMcbotResponse{CurrentVersion: "v1.2.3", LatestVersion: "v1.2.3", Sha256: target.SHA256, Updated: req.Update}, nil
	}
	require.NoError(t, reserve(1))
	svc.SetMcbotImportDir(t.TempDir())
	_, err = svc.ImportMcbot(ctx, node.ID, target.Version, target.SHA256)
	require.ErrorIs(t, err, ErrMcbotBusy)
	check, err := svc.ManageMcbot(ctx, node.ID, nil)
	require.NoError(t, err)
	require.True(t, check.Busy)
	_, err = svc.ManageMcbot(ctx, node.ID, target)
	require.ErrorIs(t, err, ErrMcbotBusy)
	require.Equal(t, 1, fake.calls)
	reservations.Release(1)
	_, err = svc.ImportMcbot(ctx, node.ID, target.Version, target.SHA256)
	require.ErrorIs(t, err, ErrMcbotArtifact)
	res, err := svc.ManageMcbot(ctx, node.ID, target)
	require.NoError(t, err)
	require.True(t, res.Updated)
	require.NoError(t, reserve(2))
	reservations.Release(2)
	fake.reply = func(*workerpb.ManageMcbotRequest) (*workerpb.ManageMcbotResponse, error) {
		return nil, status.Error(codes.Unimplemented, "unknown service")
	}
	_, err = svc.ManageMcbot(ctx, node.ID, target)
	require.ErrorIs(t, err, ErrMcbotUnsupported)
	require.NoError(t, reserve(3))
	reservations.Release(3)
	require.NoError(t, db.Create(&model.BotLoadBatch{ExecutorNodeID: node.ID, State: model.BotLoadBatchRunning, PlannedCount: 1, AcceptedCount: 1}).Error)
	_, err = svc.ManageMcbot(ctx, node.ID, target)
	require.ErrorIs(t, err, ErrMcbotBusy)
	_, err = svc.ImportMcbot(ctx, node.ID, target.Version, target.SHA256)
	require.ErrorIs(t, err, ErrMcbotBusy)
}
