package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type rosterWorker struct {
	workerpb.WorkerServiceClient
	metrics *workerpb.GetInstanceMetricsResponse
}

func (w *rosterWorker) SendPluginCommand(_ context.Context, r *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	if w.metrics == nil {
		return &workerpb.SendPluginCommandResponse{Success: true, Output: `{"players":[{"name":"DemoA"},{"name":"DemoB"}]}`, RequestId: r.Command.RequestId}, nil
	}
	return &workerpb.SendPluginCommandResponse{Success: false, Error: "UNSUPPORTED", RequestId: r.Command.RequestId}, nil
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
