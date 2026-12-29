package service

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestPlayerRosterSyncIgnoresCachedZero(t *testing.T) {
	db := newBusinessTestDB(t)
	node := &model.Node{Name: "node", UUID: "node-review"}
	require.NoError(t, db.Create(node).Error)
	inst := mkBizInstance(t, db, "sample", node.ID)
	pool := cpgrpc.NewClientPool()
	worker := &rosterWorker{manifest: `{"domains":{"serverops":{"specDeclared":true,"actions":[]}}}`, metrics: &workerpb.GetInstanceMetricsResponse{ProbeAvailable: true, PlayersAvailable: true, OnlinePlayers: 0}}
	pool.SetWorkerClientForTest(node.UUID, worker)
	players := NewPlayerService(db, pool, NewBusinessService(db, pool))
	players.SetInstanceService(NewInstanceService(db, nil, pool))
	s := NewPlayerEventService(pool, db)
	defer s.Stop()
	s.consumeEvent(node.UUID, &workerpb.PluginEvent{InstanceUuid: inst.UUID, Type: "heartbeat"})
	s.consumeEvent(node.UUID, &workerpb.PluginEvent{InstanceUuid: inst.UUID, Type: "player_join", PlayerName: "Alex"})
	ch, unsub := s.Subscribe(inst.UUID)
	defer unsub()
	s.RequestRosterSync(inst.UUID, players)
	require.Eventually(t, func() bool {
		s.roster.mu.RLock()
		defer s.roster.mu.RUnlock()
		return !s.roster.byInstance[inst.UUID].syncing
	}, 5*time.Second, 5*time.Millisecond)
	require.Empty(t, ch)
	require.Equal(t, []string{"jbis.manifest"}, worker.calls)
	snapshot := s.LiveRoster(inst.UUID)
	require.True(t, snapshot.Incomplete)
	require.Equal(t, []rosterPlayer{{Name: "Alex"}}, snapshot.Players)
}

func TestPlayerRosterOverflowRequiresResubscribe(t *testing.T) {
	s := NewPlayerEventService(nil, nil)
	defer s.Stop()
	s.consumeEvent("node", &workerpb.PluginEvent{InstanceUuid: "sample", Type: "heartbeat"})
	ch, cancel := s.Subscribe("sample")
	for range cap(ch) {
		s.broadcast(PlayerEvent{InstanceUUID: "sample", Type: "chat"})
	}
	healthy, stop := s.Subscribe("sample")
	defer stop()
	entry := s.roster.byInstance["sample"]
	s.installRoster("sample", entry, entry.revision, map[string]string{"Alex": "sample"})
	select {
	case _, ok := <-ch:
		require.False(t, ok)
	default:
		t.Fatal("慢订阅应结束，触发浏览器重连")
	}
	cancel()
	require.Len(t, healthy, 1)
	require.Equal(t, s.LiveRoster("sample"), *(<-healthy).Roster)
	next, done := s.Subscribe("sample")
	defer done()
	snapshot := s.LiveRoster("sample")
	require.False(t, snapshot.Incomplete)
	require.Equal(t, []rosterPlayer{{Name: "Alex", Server: "sample"}}, snapshot.Players)
	s.consumeEvent("node", &workerpb.PluginEvent{Type: "disconnected", InstanceUuid: "sample"})
	require.Equal(t, "disconnected", (<-next).Type)
}

type leaseWorker struct {
	workerpb.WorkerServiceClient
	calls atomic.Int32
	query func(context.Context, string) (*workerpb.QueryBridgeStatusResponse, error)
}

func (w *leaseWorker) QueryBridgeStatus(ctx context.Context, req *workerpb.QueryBridgeStatusRequest, _ ...grpc.CallOption) (*workerpb.QueryBridgeStatusResponse, error) {
	w.calls.Add(1)
	return w.query(ctx, req.InstanceUuid)
}

func TestPlayerRosterReconcilesAfterControlPlaneRestart(t *testing.T) {
	db := newBusinessTestDB(t)
	node := &model.Node{Name: "node", UUID: "node-review"}
	require.NoError(t, db.Create(node).Error)
	inst := mkBizInstance(t, db, "sample", node.ID)
	other := mkBizInstance(t, db, "active", node.ID)
	mkBizInstance(t, db, "elsewhere", node.ID+1)
	s := NewPlayerEventService(nil, db)
	defer s.Stop()
	s.consumeEvent(node.UUID, &workerpb.PluginEvent{InstanceUuid: other.UUID, Type: "heartbeat"})
	worker := &leaseWorker{query: func(_ context.Context, id string) (*workerpb.QueryBridgeStatusResponse, error) {
		return &workerpb.QueryBridgeStatusResponse{Connected: id == inst.UUID}, nil
	}}
	ch, cancel := s.Subscribe(inst.UUID)
	defer cancel()
	s.checkBridgeLeases(s.ctx, node.UUID, worker, true)
	select {
	case evt := <-ch:
		require.Equal(t, "heartbeat", evt.Type)
		require.True(t, evt.RosterReset)
	case <-time.After(5 * time.Second):
		t.Fatal("缺少存量会话的连接确认")
	}
	require.True(t, s.IsProbeConnected(inst.UUID))
	require.True(t, s.LiveRoster(inst.UUID).Incomplete)
	require.EqualValues(t, 1, worker.calls.Load())
}

func TestPlayerRosterIdleLeaseNeedsPositiveEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewPlayerEventService(nil, nil)
		defer s.Stop()
		var calls int
		worker := &leaseWorker{query: func(ctx context.Context, id string) (*workerpb.QueryBridgeStatusResponse, error) {
			calls++
			if calls == 1 {
				return &workerpb.QueryBridgeStatusResponse{Connected: true}, nil
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		s.consumeEvent("node", &workerpb.PluginEvent{Type: "connected", InstanceUuid: "sample"})
		s.consumeEvent("node", &workerpb.PluginEvent{Type: "player_join", InstanceUuid: "sample", PlayerName: "Alex"})
		go s.watchLeases()
		go s.verifyIdleBridges(s.ctx, "node", worker)
		synctest.Wait()
		time.Sleep(probeLease / 2)
		synctest.Wait()
		require.Equal(t, 1, calls)
		time.Sleep(probeLease/2 + time.Second)
		synctest.Wait()
		require.True(t, s.IsProbeConnected("sample"))
		require.Len(t, s.LiveRoster("sample").Players, 1)
		time.Sleep(probeLease/2 + 5*time.Second)
		synctest.Wait()
		require.False(t, s.IsProbeConnected("sample"))
		require.Empty(t, s.LiveRoster("sample").Players)
		require.Empty(t, s.leaseSlots)
	})
}

func TestPlayerRosterLateVerificationCannotRestoreDisconnectedSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewPlayerEventService(nil, nil)
		defer s.Stop()
		resume := make(chan struct{})
		worker := &leaseWorker{query: func(context.Context, string) (*workerpb.QueryBridgeStatusResponse, error) {
			<-resume
			return &workerpb.QueryBridgeStatusResponse{Connected: true}, nil
		}}
		s.consumeEvent("node", &workerpb.PluginEvent{Type: "connected", InstanceUuid: "sample"})
		time.Sleep(probeLease / 2)
		s.checkBridgeLeases(s.ctx, "node", worker, false)
		s.checkBridgeLeases(s.ctx, "node", worker, false)
		synctest.Wait()
		require.EqualValues(t, 1, worker.calls.Load())
		s.consumeEvent("node", &workerpb.PluginEvent{Type: "disconnected", InstanceUuid: "sample"})
		close(resume)
		synctest.Wait()
		require.False(t, s.IsProbeConnected("sample"))
		require.Empty(t, s.leasePending)
	})
}
