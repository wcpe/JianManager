package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type velocityProbeWorker struct {
	probeDeployWorker
	call *workerpb.DeployServerProbeRequest
	fail error
}

func (w *velocityProbeWorker) DeployVelocityProbe(_ context.Context, in *workerpb.DeployServerProbeRequest, _ ...grpc.CallOption) (*workerpb.DeployServerProbeResponse, error) {
	w.call = in
	if w.fail != nil {
		return nil, w.fail
	}
	return &workerpb.DeployServerProbeResponse{Success: true}, nil
}

func TestManagedVelocityProbeOnlyPinsOnReceipt(t *testing.T) {
	b, inst, node := newBridgeFixture(t, nil)
	require.NoError(t, b.db.Model(node).Update("ws_port", 18765).Error)
	artifacts := seedCachedServerProbe(t, b.db)
	ver, _, err := artifacts.ResolveInstanceProbeVersion(inst.ID)
	require.NoError(t, err)
	worker := &velocityProbeWorker{}
	b.pool.SetWorkerClientForTest(node.UUID, worker)
	svc := NewProbeUpdateService(b.db, b.pool, NewPluginBridgeService(t.Name()), artifacts)
	base := "https://cp.example.test"
	const tags = `["platform:velocity"]`
	for _, bad := range []struct {
		role    model.InstanceRole
		tags    string
		version uint
	}{
		{model.InstanceRoleBackend, tags, ver.ID}, {model.InstanceRoleProxy, `["platform:bungee"]`, ver.ID},
		{model.InstanceRoleProxy, `["other:platform:velocity"]`, ver.ID}, {model.InstanceRoleProxy, tags, 0},
	} {
		require.NoError(t, b.db.Model(inst).Updates(map[string]any{"type": model.InstanceTypeMinecraftJava, "role": bad.role, "tags": bad.tags, "probe_port": 0}).Error)
		_, e := svc.DeployVelocityVersion(inst.ID, bad.version, base)
		require.Error(t, e)
		require.Nil(t, worker.call)
	}
	_, err = svc.UpdateWithBaseURL(inst.ID, base)
	require.Error(t, err, "常规后端更新不能选中 Velocity")
	noBridge := NewProbeUpdateService(b.db, b.pool, nil, artifacts)
	_, err = noBridge.DeployVelocityVersion(inst.ID, ver.ID, base)
	require.ErrorContains(t, err, "托管身份")
	require.Nil(t, worker.call)
	worker.fail = status.Error(codes.Unimplemented, "legacy worker")
	_, err = svc.DeployVelocityVersion(inst.ID, ver.ID, base)
	require.ErrorContains(t, err, "更新节点")
	var record model.Instance
	require.NoError(t, b.db.First(&record, inst.ID).Error)
	require.Zero(t, record.ProbeVersionID)
	worker.fail = nil
	result, err := svc.DeployVelocityVersion(inst.ID, ver.ID, base)
	require.NoError(t, err)
	require.True(t, result.Deployed)
	require.False(t, result.Restarted)
	require.Zero(t, worker.deployments)
	require.NotNil(t, worker.call)
	require.Empty(t, worker.call.ConfigYaml)
	require.Equal(t, ver.ExpectedSHA256, worker.call.Sha256)
	var identity ManagedAgentIdentity
	require.NoError(t, json.Unmarshal([]byte(worker.call.IdentityJson), &identity))
	require.Equal(t, inst.UUID, identity.InstanceID)
	require.NotEmpty(t, identity.Credential)
	require.NoError(t, b.db.First(&record, inst.ID).Error)
	require.Equal(t, ver.ID, record.ProbeVersionID)
	require.Zero(t, record.ProbePort)
}
