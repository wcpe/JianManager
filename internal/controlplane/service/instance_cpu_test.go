package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestGetMetricsIgnoresAmbiguousLegacyCPU(t *testing.T) {
	db := newBusinessTestDB(t)
	node := &model.Node{Name: "test-node", UUID: "test-node"}
	require.NoError(t, db.Create(node).Error)
	inst := mkBizInstance(t, db, "sample", node.ID)
	pool := cpgrpc.NewClientPool()
	svc := NewInstanceService(db, nil, pool)
	for _, tc := range []struct {
		name      string
		available bool
		load      *float64
		percent   float64
	}{
		{"legacy", false, nil, 0},
		{"idle", true, new(0.0), 0},
		{"one core", true, new(0.125), 12.5},
		{"invalid", false, new(1.2), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf, err := proto.Marshal(&workerpb.GetInstanceMetricsResponse{CpuPercent: 95, ProcessCpuFraction: tc.load})
			require.NoError(t, err)
			var response workerpb.GetInstanceMetricsResponse
			require.NoError(t, proto.Unmarshal(buf, &response))
			pool.SetWorkerClientForTest(node.UUID, &rosterWorker{metrics: &response})
			got, err := svc.GetMetrics(inst.ID)
			require.NoError(t, err)
			require.Equal(t, tc.available, got.CPUAvailable)
			require.Equal(t, tc.percent, got.CPUPercent)
		})
	}
}
