package service

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/memguard"
)

func TestDaemonMemoryApprovalFields(t *testing.T) {
	for _, bad := range []any{nil, "1638", false, -1, 1.5, math.Inf(1), math.NaN(), int64(math.MaxInt64), json.Number("3.5")} {
		_, err := updateFieldsFromPayload(map[string]any{"daemonMemoryMb": bad})
		require.Error(t, err)
	}
	for _, v := range []any{float64(1638), 1638, int64(1638), json.Number("1638")} {
		fields, err := updateFieldsFromPayload(map[string]any{"daemonMemoryMb": v})
		require.NoError(t, err)
		require.Equal(t, int64(1638), *fields.DaemonMemoryMB)
	}
	fields, err := updateFieldsFromPayload(map[string]any{})
	require.NoError(t, err)
	require.Nil(t, fields.DaemonMemoryMB)
}

func TestDaemonMemorySyncAndClear(t *testing.T) {
	db := newInstanceUpdateSyncDB(t)
	node := &model.Node{UUID: "budget-node", Name: "budget-node", Host: "127.0.0.1", Status: model.NodeStatusOnline, OS: "linux"}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{NodeID: node.ID, Name: "budget", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDaemon, StartCommand: "java -Xmx1G -jar paper.jar", Status: model.InstanceStatusRunning, WorkDir: "var/servers/budget", EnvVars: `{"OTHER":"keep","JM_DAEMON_CPU_LIMIT":"2"}`, MemLimitMB: 777}
	require.NoError(t, db.Create(inst).Error)
	worker := &captureInstanceUpdateWorker{}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewInstanceService(db, NewGroupService(db), pool)
	t.Cleanup(svc.Shutdown)
	budget := int64(1638)
	cmd := "java -Xmx2G -jar paper.jar"
	_, err := svc.Update(inst.ID, UpdateInstanceFields{DaemonMemoryMB: &budget, StartCommand: &cmd})
	require.Error(t, err)
	_, err = svc.Update(inst.ID, UpdateInstanceFields{DaemonMemoryMB: &budget, EnvVars: &map[string]string{}})
	require.Error(t, err)
	require.Empty(t, worker.requests)
	updated, err := svc.Update(inst.ID, UpdateInstanceFields{DaemonMemoryMB: &budget})
	require.NoError(t, err)
	require.Equal(t, inst.StartCommand, updated.StartCommand)
	require.Equal(t, int64(777), updated.MemLimitMB)
	require.Len(t, worker.requests, 1)
	env := worker.requests[0].EnvVars
	require.Equal(t, map[string]string{"OTHER": "keep", "JM_DAEMON_CPU_LIMIT": "2", "JM_DAEMON_MEMORY_MB": "1638"}, env)
	limits, err := memguard.DaemonLimits(env)
	require.NoError(t, err)
	limit, err := memguard.LaunchMB(updated.StartCommand, limits.MemoryMB, true)
	require.NoError(t, err)
	require.Equal(t, int64(2048), limit)
	budget = 0
	updated, err = svc.Update(inst.ID, UpdateInstanceFields{DaemonMemoryMB: &budget})
	require.NoError(t, err)
	require.JSONEq(t, inst.EnvVars, updated.EnvVars)
	require.Len(t, worker.requests, 2)
	require.NotContains(t, worker.requests[1].EnvVars, "JM_DAEMON_MEMORY_MB")
}

func TestDaemonMemoryRejectsWrongTypeOrInvalidEnv(t *testing.T) {
	inst := &model.Instance{ProcessType: model.ProcessTypeDocker}
	_, err := patchDaemonMemory(inst, "", 1638)
	require.Error(t, err)
	inst.ProcessType = model.ProcessTypeDaemon
	inst.EnvVars = "{"
	_, err = patchDaemonMemory(inst, "", 1638)
	require.Error(t, err)
	inst.EnvVars = "null"
	env, err := patchDaemonMemory(inst, "", 1638)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"JM_DAEMON_MEMORY_MB": "1638"}, env)
}
