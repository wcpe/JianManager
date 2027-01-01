package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type proxyIdentityStub struct {
	workerpb.WorkerServiceClient
	calls   []*workerpb.ManageProxyProbeRequest
	failure error
}

func (w *proxyIdentityStub) ManageProxyProbe(_ context.Context, in *workerpb.ManageProxyProbeRequest, _ ...grpc.CallOption) (*workerpb.ManageProxyProbeResponse, error) {
	w.calls = append(w.calls, in)
	return &workerpb.ManageProxyProbeResponse{Revision: strings.Repeat("b", 64), JarSha256: strings.Repeat("a", 64), IdentityState: "present", Changed: in.Operation != "inspect"}, w.failure
}

func TestProxyProbeTrustedTarget(t *testing.T) {
	b, inst, node := newBridgeFixture(t, nil)
	require.NoError(t, b.db.Model(node).Updates(map[string]any{"ws_port": 19110, "status": model.NodeStatusOnline}).Error)
	stub := &proxyIdentityStub{}
	b.pool.SetWorkerClientForTest(node.UUID, stub)
	svc := NewProbeUpdateService(b.db, b.pool, NewPluginBridgeService(t.Name()))
	call := func(nodeID uint, op ProxyProbeOperation) (*ProxyProbeState, error) {
		return svc.ManageProxyProbe(context.Background(), inst.ID, nodeID, inst.UUID, inst.Name, op)
	}
	op := ProxyProbeOperation{Platform: "velocity", Mode: "inspect"}
	require.NoError(t, b.db.Model(inst).Updates(map[string]any{"role": model.InstanceRoleBackend, "type": model.InstanceTypeMinecraftJava}).Error)
	_, err := call(inst.NodeID, op)
	require.Error(t, err)
	require.NoError(t, b.db.Model(inst).Updates(map[string]any{"role": model.InstanceRoleProxy, "tags": `["platform:velocity"]`}).Error)
	_, err = call(inst.NodeID+1, op)
	require.ErrorIs(t, err, ErrApprovalTargetDrift)
	_, err = call(inst.NodeID, ProxyProbeOperation{Platform: "bungeecord", Mode: "inspect"})
	require.Error(t, err)
	require.Empty(t, stub.calls)
	st, err := call(inst.NodeID, op)
	require.NoError(t, err)
	require.Empty(t, stub.calls[0].IdentityJson)
	op.Mode = "attach"
	op.Revision = st.Revision
	res, err := call(inst.NodeID, op)
	require.NoError(t, err)
	require.True(t, res.RestartRequired)
	var identity ManagedAgentIdentity
	require.NoError(t, json.Unmarshal([]byte(stub.calls[1].IdentityJson), &identity))
	require.Equal(t, inst.UUID, identity.InstanceID)
	require.Equal(t, "ws://127.0.0.1:19110/ws/plugin-bridge", identity.Endpoint)
	require.NotEmpty(t, identity.Credential)
	data, err := json.Marshal(res)
	require.NoError(t, err)
	require.NotContains(t, string(data), identity.Credential)
	op.Mode = "reissue"
	_, err = call(inst.NodeID, op)
	require.NoError(t, err)
	require.NotContains(t, stub.calls[2].IdentityJson, identity.Credential)
	stub.failure = status.Error(codes.Unimplemented, identity.Credential)
	_, err = call(inst.NodeID, op)
	require.ErrorContains(t, err, "Worker")
	require.NotContains(t, err.Error(), identity.Credential)
}
