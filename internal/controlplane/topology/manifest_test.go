package topology

import (
	"testing"

	"github.com/stretchr/testify/require"
)

const validManifestYAML = `
apiVersion: beacon.wcpe.dev/v1alpha1
kind: BeaconTopology
metadata:
  name: prod-routing
  namespace: prod
  environment: prod
spec:
  source:
    type: gitops
    repository: example/fleet-config
    path: environments/prod/topology.yaml
  physical:
    clusters:
      - code: prod-proxy
        kind: proxy
        proxies: [edge-north]
        regions:
          - code: main
            zones:
              - code: zone-1
                stableId: zone-1
  virtual:
    routeGroups:
      - code: prod-main
        zoneRefs: [zone-1]
  pools:
    lobby:
      members: [entry-east]
  servers:
    - serverId: edge-north
      instanceRef: prod-edge-north
      kind: proxy
      serviceRole: proxy
      agentRole: bungee
      clusterRef: prod-proxy
      desiredState: active
    - serverId: entry-east
      instanceRef: prod-entry-east
      kind: backend
      serviceRole: login
      agentRole: bukkit
      zoneRef: zone-1
      poolRefs: [lobby]
      routeGroupRefs: [prod-main]
      isDefaultEntry: true
      desiredState: active
  routes:
    - code: default-entry
      proxyRefs: [edge-north]
      targetPool: lobby
  allocation:
    strategy: least-loaded
    requireHealthy: true
    allowDraining: false
`

func TestParseAndValidateManifest(t *testing.T) {
	m, err := Parse([]byte(validManifestYAML))
	require.NoError(t, err)
	require.Equal(t, "prod", m.Metadata.Namespace)
	require.Len(t, m.Spec.Servers, 2)

	err = m.ValidateBindings(map[string]InstanceBinding{
		"prod-edge-north": {InstanceRef: "prod-edge-north", ServerID: "edge-north", Namespace: "prod", Role: "proxy"},
		"prod-entry-east": {InstanceRef: "prod-entry-east", ServerID: "entry-east", Namespace: "prod", Role: "backend"},
	})
	require.NoError(t, err)
	digest, err := m.Digest()
	require.NoError(t, err)
	require.Len(t, digest, 64)
}

func TestParseRejectsRuntimeFields(t *testing.T) {
	raw := []byte(validManifestYAML + "\n# unknown fields are rejected\n")
	raw = []byte(string(raw)[:len(raw)-1] + "\n")
	// Inject an endpoint into the server declaration. It is deliberately not part
	// of the contract because endpoints come from Agent runtime registration.
	bad := []byte(`
apiVersion: beacon.wcpe.dev/v1alpha1
kind: BeaconTopology
metadata: {name: prod, namespace: prod, environment: prod}
spec:
  source: {type: gitops, repository: repo, path: topology.yaml}
  endpoint: http://127.0.0.1:18089
`)
	_, err := Parse(bad)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrInvalidManifest)
	_ = raw
}

func TestValidateBindingsRejectsServerMismatch(t *testing.T) {
	m, err := Parse([]byte(validManifestYAML))
	require.NoError(t, err)
	err = m.ValidateBindings(map[string]InstanceBinding{
		"prod-edge-north": {InstanceRef: "prod-edge-north", ServerID: "edge-north", Namespace: "prod", Role: "proxy"},
		"prod-entry-east": {InstanceRef: "prod-entry-east", ServerID: "foyer-east", Namespace: "prod", Role: "backend"},
	})
	require.Error(t, err)
	require.ErrorIs(t, err, ErrInvalidManifest)
}

func TestPlanRevisionIsIdempotentAndRejectsGaps(t *testing.T) {
	decision, err := PlanRevision(7, "abc", 7, "abc")
	require.NoError(t, err)
	require.Equal(t, RevisionNoop, decision)

	decision, err = PlanRevision(7, "abc", 8, "def")
	require.NoError(t, err)
	require.Equal(t, RevisionApply, decision)

	_, err = PlanRevision(7, "abc", 6, "def")
	require.ErrorIs(t, err, ErrRevisionStale)
	_, err = PlanRevision(7, "abc", 9, "def")
	require.ErrorIs(t, err, ErrRevisionGap)
}

func TestDiffRouteGroupsDetectsMergeAndSplit(t *testing.T) {
	before, err := Parse([]byte(validManifestYAML))
	require.NoError(t, err)
	after := before
	after.Spec.Virtual.RouteGroups = []RouteGroup{{Code: "prod-main", ZoneRefs: []string{"zone-1", "zone-2"}}}
	// The additional zone is valid only after extending the physical inventory.
	after.Spec.Physical.Clusters[0].Regions[0].Zones = append(after.Spec.Physical.Clusters[0].Regions[0].Zones, Zone{Code: "zone-2", StableID: "zone-2"})
	changes, err := DiffRouteGroups(before, after)
	require.NoError(t, err)
	require.Len(t, changes, 1)
	require.Equal(t, "merge", changes[0].Kind)

	splitBefore := after
	splitAfter := after
	splitBefore.Spec.Servers = append([]Server(nil), after.Spec.Servers...)
	splitAfter.Spec.Servers = append([]Server(nil), after.Spec.Servers...)
	splitBefore.Spec.Virtual.RouteGroups = []RouteGroup{{Code: "prod-main", ZoneRefs: []string{"zone-1", "zone-2"}}}
	splitBefore.Spec.Servers[1].RouteGroupRefs = []string{"prod-main"}
	splitAfter.Spec.Virtual.RouteGroups = []RouteGroup{
		{Code: "prod-zone-1", ZoneRefs: []string{"zone-1"}},
		{Code: "prod-zone-2", ZoneRefs: []string{"zone-2"}},
	}
	splitAfter.Spec.Servers[1].RouteGroupRefs = []string{"prod-zone-1"}
	changes, err = DiffRouteGroups(splitBefore, splitAfter)
	require.NoError(t, err)
	var splitCount int
	for _, change := range changes {
		if change.Kind == "split" {
			splitCount++
		}
	}
	require.Equal(t, 2, splitCount)
}

func TestTopologyCrossSystemIdentityRules(t *testing.T) {
	for name, mutate := range map[string]func(*Manifest){
		"multiple groups for one zone": func(m *Manifest) {
			m.Spec.Virtual.RouteGroups = append(m.Spec.Virtual.RouteGroups, RouteGroup{Code: "other", ZoneRefs: []string{"zone-1"}})
		},
		"proxy in wrong cluster": func(m *Manifest) {
			m.Spec.Physical.Clusters = append(m.Spec.Physical.Clusters, Cluster{Code: "other"})
			m.Spec.Servers[0].ClusterRef = "other"
		},
		"duplicate proxy": func(m *Manifest) { m.Spec.Routes[0].ProxyRefs = []string{"edge-north", "edge-north"} },
		"oversize code": func(m *Manifest) {
			m.Metadata.Name = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		},
		"duplicate instance": func(m *Manifest) { m.Spec.Servers[1].InstanceRef = m.Spec.Servers[0].InstanceRef },
	} {
		t.Run(name, func(t *testing.T) {
			m, err := ParseYAML([]byte(validManifestYAML))
			if err != nil {
				t.Fatal(err)
			}
			mutate(&m)
			if m.Validate() == nil {
				t.Fatal("invalid identity accepted")
			}
		})
	}
}
