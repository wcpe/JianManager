package service

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type rosterWorker struct {
	workerpb.WorkerServiceClient
	metrics      *workerpb.GetInstanceMetricsResponse
	manifest     string
	playerOutput string
	calls        []string
}

func (w *rosterWorker) SendPluginCommand(_ context.Context, r *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	w.calls = append(w.calls, r.Command.Domain+"."+r.Command.Action)
	if r.Command.Domain == "jbis" && r.Command.Action == "manifest" {
		return &workerpb.SendPluginCommandResponse{Success: w.manifest != "", Output: w.manifest, RequestId: r.Command.RequestId}, nil
	}
	if w.metrics == nil {
		if r.Command.Action == "whitelist" {
			return &workerpb.SendPluginCommandResponse{Success: true, Output: `{"players":["DemoA"], "readOnly":true,"unresolvedCount":2}`, RequestId: r.Command.RequestId}, nil
		}
		output := w.playerOutput
		if output == "" {
			output = `{"players":[{"name":"DemoA"},{"name":"DemoB"}]}`
		}
		return &workerpb.SendPluginCommandResponse{Success: true, Output: output, RequestId: r.Command.RequestId}, nil
	}
	return &workerpb.SendPluginCommandResponse{Success: false, Error: "UNSUPPORTED", RequestId: r.Command.RequestId}, nil
}

func TestPlayerRosterSkipsUndeclaredReads(t *testing.T) {
	db := newBusinessTestDB(t)
	node := &model.Node{Name: "n1", UUID: "demo-1"}
	require.NoError(t, db.Create(node).Error)
	inst := mkBizInstance(t, db, "sample", node.ID)
	worker := &rosterWorker{
		manifest: `{"domains":{"serverops":{"specDeclared":true,"actions":[{"name":"commands"}]}}}`,
		metrics:  &workerpb.GetInstanceMetricsResponse{ProbeAvailable: true, PlayersAvailable: true, OnlinePlayers: 2, PlayerNamesAvailable: true, PlayerNamesPartial: true, PlayerNames: []string{"DemoA"}},
	}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewPlayerService(db, pool, NewBusinessService(db, pool))
	svc.SetInstanceService(NewInstanceService(db, nil, pool))
	online, err := svc.OnlinePlayers(nil, false)
	require.NoError(t, err)
	require.Len(t, online.Backends, 1)
	require.True(t, online.Backends[0].Available)
	require.True(t, online.Backends[0].RosterIncomplete)
	require.NotNil(t, online.Backends[0].OnlineCount)
	require.EqualValues(t, 2, *online.Backends[0].OnlineCount)
	require.Len(t, online.Players, 1)
	require.Equal(t, "DemoA", online.Players[0].Name)
	whitelist, err := svc.Whitelist(inst.ID)
	require.NoError(t, err)
	require.False(t, whitelist.Available)
	require.Contains(t, whitelist.Error, "白名单")
	require.Equal(t, []string{"jbis.manifest"}, worker.calls)
}

func TestRosterCapabilitiesRequireDeclaredActions(t *testing.T) {
	for _, tc := range []struct {
		name, domain string
		known        bool
		want         rosterCapabilities
	}{
		{"legacy", `{"specDeclared":false,"actions":[]}`, false, rosterCapabilities{}},
		{"unspecified", `{"actions":[]}`, false, rosterCapabilities{}},
		{"incomplete", `{"specDeclared":true}`, false, rosterCapabilities{}},
		{"invalid", `{"specDeclared":true,"actions":[{}]}`, false, rosterCapabilities{}},
		{"empty", `{"specDeclared":true,"actions":[]}`, true, rosterCapabilities{playersMissing: true, whitelistMissing: true}},
		{"players", `{"specDeclared":true,"actions":[{"name":"players"}]}`, true, rosterCapabilities{whitelistMissing: true}},
		{"whitelist", `{"specDeclared":true,"actions":[{"name":"whitelist"}]}`, true, rosterCapabilities{playersMissing: true, whitelistDeclared: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caps, known := parseRosterCapabilities(json.RawMessage(`{"domains":{"serverops":` + tc.domain + `}}`))
			require.Equal(t, tc.known, known)
			require.Equal(t, tc.want, caps)
		})
	}
}

func TestRosterCapabilitiesIsolatedAndInvalidated(t *testing.T) {
	db := newBusinessTestDB(t)
	node := &model.Node{Name: "n1", UUID: "node-1"}
	require.NoError(t, db.Create(node).Error)
	first := mkBizInstance(t, db, "first", node.ID)
	second := mkBizInstance(t, db, "second", node.ID)
	worker := &rosterWorker{manifest: `{"domains":{"serverops":{"specDeclared":true,"actions":[]}}}`}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewPlayerService(db, pool, NewBusinessService(db, pool))

	// 玩家页和终端同时打开时，同一实例只有一次能力发现。
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { svc.rosterCapabilitiesFor(first) })
	}
	wg.Wait()
	require.Equal(t, []string{"jbis.manifest"}, worker.calls)
	worker.manifest = `{"domains":{"serverops":{"specDeclared":true,"actions":[{"name":"players"},{"name":"whitelist"}]}}}`
	players, backend := svc.serverOpsPlayers(second)
	require.True(t, backend.Available)
	require.Equal(t, []string{"DemoA", "DemoB"}, players)
	require.True(t, svc.rosterCapabilitiesFor(first).playersMissing)
	svc.InvalidateRosterCapabilities(first.UUID)
	allowed, err := svc.Whitelist(first.ID)
	require.NoError(t, err)
	require.True(t, allowed.Available)
	require.True(t, allowed.ReadOnly)
	require.Equal(t, []string{"DemoA"}, allowed.Players)
	require.Equal(t, 2, allowed.UnresolvedCount)
	for _, action := range []string{"add", "remove"} {
		_, err = svc.WhitelistAction(first.ID, action, "Example")
		require.ErrorIs(t, err, ErrWhitelistReadOnly)
		require.Equal(t, "serverops.whitelist", worker.calls[len(worker.calls)-1])
	}

	// TTL 到期后即使没有收到重连事件也会重新读取清单。
	entry, _ := svc.rosterCapabilities.Load(second.UUID)
	entry.(*rosterCapabilityEntry).expires = time.Time{}
	worker.manifest = `{"domains":{"serverops":{"specDeclared":true,"actions":[]}}}`
	require.True(t, svc.rosterCapabilitiesFor(second).playersMissing)
	require.Equal(t, []string{"jbis.manifest", "jbis.manifest", "serverops.players", "jbis.manifest", "serverops.whitelist", "serverops.whitelist", "serverops.whitelist", "jbis.manifest"}, worker.calls)
}

func (w *rosterWorker) GetInstanceMetrics(context.Context, *workerpb.GetInstanceMetricsRequest, ...grpc.CallOption) (*workerpb.GetInstanceMetricsResponse, error) {
	return w.metrics, nil
}

func TestPlayerRosterFallbackDistinguishesCountsAndNames(t *testing.T) {
	for _, tc := range []struct {
		name       string
		metrics    *workerpb.GetInstanceMetricsResponse
		names      int
		incomplete bool
		count      any
	}{
		{"business", nil, 2, false, nil},
		{"complete", &workerpb.GetInstanceMetricsResponse{ProbeAvailable: true, PlayersAvailable: true, OnlinePlayers: 2, PlayerNamesAvailable: true, PlayerNames: []string{"DemoA", "DemoB"}}, 2, false, float64(2)},
		{"no-names", &workerpb.GetInstanceMetricsResponse{ProbeAvailable: true, PlayersAvailable: true, OnlinePlayers: 2}, 0, true, float64(2)},
		{"partial", &workerpb.GetInstanceMetricsResponse{ProbeAvailable: true, PlayersAvailable: true, OnlinePlayers: 2, PlayerNamesAvailable: true, PlayerNamesPartial: true, PlayerNames: []string{"DemoA"}}, 1, true, float64(2)},
		{"mismatch", &workerpb.GetInstanceMetricsResponse{ProbeAvailable: true, PlayersAvailable: true, OnlinePlayers: 2, PlayerNamesAvailable: true, PlayerNames: []string{"DemoA"}}, 1, true, float64(2)},
		{"unreported", &workerpb.GetInstanceMetricsResponse{ProbeAvailable: true}, 0, true, nil},
		{"names-without-count", &workerpb.GetInstanceMetricsResponse{ProbeAvailable: true, PlayerNamesAvailable: true, PlayerNames: []string{"DemoA"}}, 1, true, nil},
		{"known-zero", &workerpb.GetInstanceMetricsResponse{ProbeAvailable: true, PlayersAvailable: true}, 0, false, float64(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newBusinessTestDB(t)
			node := &model.Node{Name: "n1", UUID: "demo-1"}
			require.NoError(t, db.Create(node).Error)
			mkBizInstance(t, db, "sample", node.ID)
			pool := cpgrpc.NewClientPool()
			pool.SetWorkerClientForTest(node.UUID, &rosterWorker{metrics: tc.metrics})
			svc := NewPlayerService(db, pool, NewBusinessService(db, pool))
			svc.SetInstanceService(NewInstanceService(db, nil, pool))
			result, err := svc.OnlinePlayers(nil, false)
			require.NoError(t, err)
			require.Len(t, result.Players, tc.names)
			require.Len(t, result.Backends, 1)
			status := result.Backends[0]
			require.True(t, status.Available)
			// 在线人数明确为零时也要保留字段，未知人数才省略。
			raw, err := json.Marshal(status)
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, json.Unmarshal(raw, &body))
			require.Equal(t, tc.incomplete, body["rosterIncomplete"] == true)
			require.Equal(t, tc.count, body["onlineCount"])
		})
	}
}
