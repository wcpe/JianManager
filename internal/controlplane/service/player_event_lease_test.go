package service

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type rosterTestStream struct {
	grpc.ServerStreamingClient[workerpb.PluginEvent]
	sent bool
}

func (f *rosterTestStream) Recv() (*workerpb.PluginEvent, error) {
	if f.sent {
		return nil, io.EOF
	}
	f.sent = true
	return &workerpb.PluginEvent{Type: "heartbeat", InstanceUuid: "sample"}, nil
}

type rosterTestSource struct{ workerpb.WorkerServiceClient }

func (rosterTestSource) StreamPluginEvents(context.Context, *workerpb.StreamPluginEventsRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[workerpb.PluginEvent], error) {
	return &rosterTestStream{}, nil
}

func TestPlayerRosterDropsOnlyDisconnectedWorker(t *testing.T) {
	s := NewPlayerEventService(nil, nil)
	defer s.Stop()
	s.consumeEvent("other", &workerpb.PluginEvent{Type: "connected", InstanceUuid: "other"})
	var states []bool
	s.SetProbeBridgeStateHook(func(id string, connected bool) { require.Equal(t, "sample", id); states = append(states, connected) })
	s.SetProbeConnectedHook(func(string) { t.Fatal("heartbeat must not trigger config push") })
	ch, cancel := s.Subscribe("sample")
	defer cancel()
	s.streamFromWorker("example-node", &cpgrpc.Client{Worker: rosterTestSource{}})
	require.Equal(t, []bool{true, false}, states)
	require.False(t, s.IsProbeConnected("sample"))
	require.True(t, s.IsProbeConnected("other"))
	require.Len(t, ch, 2)
	require.Equal(t, "heartbeat", (<-ch).Type)
	require.Equal(t, "disconnected", (<-ch).Type)
}

func TestPlayerRosterExpiresEvenWithoutDisconnect(t *testing.T) {
	s := NewPlayerEventService(nil, nil)
	defer s.Stop()
	ch, cancel := s.Subscribe("sample")
	defer cancel()
	now := time.Now()
	s.roster.observe("old", &workerpb.PluginEvent{InstanceUuid: "sample", Type: "player_join", PlayerName: "Example"}, now.Add(-probeLease))
	require.False(t, s.IsProbeConnected("sample"))
	require.Empty(t, s.LiveRoster("sample").Players)
	s.invalidateRosters("", now)
	s.invalidateRosters("", now)
	require.Len(t, ch, 1)
	require.Equal(t, "disconnected", (<-ch).Type)
	s.consumeEvent("new", &workerpb.PluginEvent{Type: "heartbeat", InstanceUuid: "sample"})
	s.invalidateRosters("old", now)
	status := s.LiveRoster("sample")
	require.True(t, status.Connected)
	require.True(t, status.Incomplete)
	require.Empty(t, status.Players)
	s.consumeEvent("new", &workerpb.PluginEvent{Type: "player_join", InstanceUuid: "sample", PlayerName: "Example"})
	require.True(t, s.LiveRoster("sample").Incomplete)
	require.Len(t, s.LiveRoster("sample").Players, 1)
	s.consumeEvent("new", &workerpb.PluginEvent{Type: "connected", InstanceUuid: "sample"})
	require.True(t, s.LiveRoster("sample").Incomplete)
}

func TestPlayerRosterRecoversAuthoritativeSnapshot(t *testing.T) {
	db := newBusinessTestDB(t)
	node := &model.Node{Name: "node", UUID: "example-node"}
	require.NoError(t, db.Create(node).Error)
	inst := mkBizInstance(t, db, "sample", node.ID)
	pool := cpgrpc.NewClientPool()
	worker := &rosterWorker{playerOutput: `{"total":2,"players":[{"name":"DemoA"},{"name":"DemoB"}]}`, manifest: `{"domains":{"serverops":{"specDeclared":true,"actions":[{"name":"players"}]}}}`}
	pool.SetWorkerClientForTest(node.UUID, worker)
	players := NewPlayerService(db, pool, NewBusinessService(db, pool))
	s := NewPlayerEventService(pool, db)
	defer s.Stop()
	s.consumeEvent(node.UUID, &workerpb.PluginEvent{InstanceUuid: inst.UUID, Type: "heartbeat"})
	ch, cancel := s.Subscribe(inst.UUID)
	defer cancel()
	for range 5 {
		s.RequestRosterSync(inst.UUID, players)
	}
	select {
	case event := <-ch:
		require.NotNil(t, event.Roster)
		require.False(t, event.Roster.Incomplete)
		require.Len(t, event.Roster.Players, 2)
		require.Equal(t, []string{"jbis.manifest", "serverops.players"}, worker.calls)
	case <-time.After(5 * time.Second):
		t.Fatal("未收到完整名册")
	}
	require.Equal(t, "DemoA", s.LiveRoster(inst.UUID).Players[0].Name)
}

func TestPlayerRosterDropsLateSnapshots(t *testing.T) {
	s := NewPlayerEventService(nil, nil)
	defer s.Stop()
	s.consumeEvent("node", &workerpb.PluginEvent{InstanceUuid: "sample", Type: "heartbeat"})
	old := s.roster.byInstance["sample"]
	rev := old.revision
	s.consumeEvent("node", &workerpb.PluginEvent{InstanceUuid: "sample", Type: "player_join", PlayerName: "Alex"})
	s.installRoster("sample", old, rev, map[string]string{"Stale": "before"})
	require.Equal(t, []rosterPlayer{{Name: "Alex"}}, s.OnlineSnapshot("sample"))
	s.invalidateRosters("node", time.Now())
	s.consumeEvent("node", &workerpb.PluginEvent{InstanceUuid: "sample", Type: "heartbeat"})
	s.installRoster("sample", old, old.revision, map[string]string{"Stale": "before"})
	require.Empty(t, s.OnlineSnapshot("sample"))
	require.True(t, s.LiveRoster("sample").Incomplete)
}

func TestPlayerRosterIgnoresPreviousNodeAndResetsExpiredSnapshot(t *testing.T) {
	s := NewPlayerEventService(nil, nil)
	defer s.Stop()
	s.consumeEvent("previous", &workerpb.PluginEvent{InstanceUuid: "sample", Type: "connected"})
	s.consumeEvent("current", &workerpb.PluginEvent{InstanceUuid: "sample", Type: "connected"})
	current := s.roster.byInstance["sample"]
	s.installRoster("sample", current, current.revision, map[string]string{"Alex": "sample"})
	ch, cancel := s.Subscribe("sample")
	defer cancel()
	var states []bool
	s.SetProbeBridgeStateHook(func(_ string, online bool) { states = append(states, online) })
	for _, kind := range []string{"heartbeat", "disconnected"} {
		s.consumeEvent("previous", &workerpb.PluginEvent{InstanceUuid: "sample", Type: kind})
	}
	require.Empty(t, states)
	require.Empty(t, ch)
	require.Len(t, s.LiveRoster("sample").Players, 1)
	current.seen = time.Now().Add(-probeLease)
	s.consumeEvent("current", &workerpb.PluginEvent{InstanceUuid: "sample", Type: "heartbeat"})
	require.Equal(t, []bool{true}, states)
	require.Len(t, ch, 1)
	require.True(t, (<-ch).RosterReset)
	require.True(t, s.LiveRoster("sample").Incomplete)
	require.Empty(t, s.OnlineSnapshot("sample"))
}
