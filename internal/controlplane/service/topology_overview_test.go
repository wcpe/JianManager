package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

func overviewFixture() (topologySources, []model.Instance, []model.ServerRegistration) {
	m := topology.Manifest{Metadata: topology.Metadata{Namespace: "test", Environment: "test"}, Spec: topology.Spec{
		Physical: topology.Physical{Clusters: []topology.Cluster{{Code: "edge", Regions: []topology.Region{{Code: "area", Zones: []topology.Zone{{Code: "zone", StableID: "stable"}}}}}}},
		Servers: []topology.Server{
			{ServerID: "edge", InstanceRef: "proxy", Kind: "proxy", ClusterRef: "edge", DesiredState: "active"},
			{ServerID: "entry", InstanceRef: "test-login", Kind: "backend", LobbyClusterID: 5, DesiredState: "active"},
			{ServerID: "battle", InstanceRef: "test-game", Kind: "backend", ZoneRef: "zone", RouteGroupRefs: []string{"east"}, DesiredState: "active"},
		},
	}}
	live := topology.RuntimeSnapshot{Namespace: "test", Nodes: []topology.RuntimeNode{
		{ServerID: "edge", Role: "bungee", Status: "online"}, {ServerID: "entry", Role: "bukkit", Status: "online"}, {ServerID: "battle", Role: "bukkit", Status: "online", Group: "area", Zone: "zone", IdentityStatus: "verified"},
	}, Edges: []topology.RuntimeEdge{{Source: "edge", Target: "entry"}, {Source: "edge", Target: "battle"}}}
	insts := make([]model.Instance, 0, 3)
	for i, s := range m.Spec.Servers {
		insts = append(insts, model.Instance{ID: uint(i + 1), Name: s.InstanceRef, Status: model.InstanceStatusRunning, Role: model.InstanceRole(s.Kind), Type: model.InstanceTypeMinecraftJava, Tags: `["environment:test","namespace:test","platform:velocity"]`, ServerPort: 25565, WorkDir: "fixture/private"})
	}
	regs := []model.ServerRegistration{{ProxyID: 1, BackendID: 2, Enabled: true, Alias: "entry"}, {ProxyID: 1, BackendID: 3, Enabled: true, Alias: "battle"}}
	return topologySources{git: &m, current: topology.Current{Manifest: &m}, runtime: live}, insts, regs
}

func TestUnifiedTopologyKeepsNamespacesAndBindingsDistinct(t *testing.T) {
	in, insts, regs := overviewFixture()
	other := insts[1]
	other.ID = 71
	other.Tags = `["namespace:other","environment:other"]`
	out := TopologyOverview{Namespace: "test", GitState: "ok", BeaconState: "ok", RuntimeState: "ok"}
	out.project(in, append(insts, other), regs)
	require.Len(t, out.Rows, 3)
	for _, r := range out.Rows {
		require.Empty(t, r.Issues)
		require.Equal(t, "online", r.Online)
		if r.ServerID == "entry" {
			require.Equal(t, uint(2), r.InstanceID)
			require.Equal(t, uint(5), r.Published.LobbyClusterID)
		}
		if r.ServerID == "battle" {
			require.Equal(t, []string{"edge"}, r.RegisteredBy)
			require.Equal(t, "stable", r.Desired.StableID)
			require.Equal(t, "verified", r.Identity)
		}
	}
	data, err := json.Marshal(out)
	require.NoError(t, err)
	require.NotContains(t, string(data), "fixture/private")
	out = TopologyOverview{Namespace: "test", GitState: "ok", BeaconState: "ok", RuntimeState: "ok", Scoped: true}
	out.project(in, insts[2:], nil)
	require.Len(t, out.Rows, 1)
	data, err = json.Marshal(out)
	require.NoError(t, err)
	require.NotContains(t, string(data), "test-login")
	require.Empty(t, out.Rows[0].ConnectedTo)
}

func TestUnifiedTopologySurfacesDifferences(t *testing.T) {
	in, insts, regs := overviewFixture()
	in.runtime.Nodes[2].IdentityStatus = "mismatch"
	in.runtime.Nodes[2].Zone = "other"
	in.runtime.Edges = in.runtime.Edges[:1]
	regs[1].Alias = "unexpected"
	out := TopologyOverview{Namespace: "test", GitState: "ok", BeaconState: "ok", RuntimeState: "ok"}
	out.project(in, insts, regs)
	for _, r := range out.Rows {
		if r.ServerID == "battle" {
			require.ElementsMatch(t, []string{"alias", "identity", "runtime_placement", "registration"}, r.Issues)
		}
	}
	out = TopologyOverview{Namespace: "test", GitState: "ok", BeaconState: "unavailable", RuntimeState: "unavailable"}
	out.project(topologySources{git: in.git}, insts, regs)
	require.Len(t, out.Rows, 3)
	for _, r := range out.Rows {
		require.Equal(t, "unknown", r.Online)
		require.NotContains(t, r.Issues, "offline")
		require.Nil(t, r.Published)
	}
}

func TestUnifiedTopologyUnavailableAndUnauthorized(t *testing.T) {
	f := newTopologyApprovalFixture(t)
	db := f.svc.db
	require.NoError(t, db.AutoMigrate(&model.ServerRegistration{}))
	require.NoError(t, db.Model(&model.Instance{}).Where("name = ?", "sample-green").Updates(map[string]any{"tags": `["namespace:test","environment:test"]`}).Error)
	admin := &UserAccess{IsPlatformAdmin: true}
	_, err := f.svc.Overview(t.Context(), "unknown", admin)
	require.ErrorIs(t, err, ErrTopologyForbidden)
	_, err = f.svc.Overview(t.Context(), "test", &UserAccess{})
	require.ErrorIs(t, err, ErrTopologyForbidden)
	f.svc.client = nil
	out, err := f.svc.Overview(t.Context(), "test", admin)
	require.NoError(t, err)
	require.Len(t, out.Rows, 1)
	require.Equal(t, "unavailable", out.GitState)
	require.Equal(t, "unknown", out.Rows[0].Online)
}
