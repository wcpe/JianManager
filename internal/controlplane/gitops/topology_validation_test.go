package gitops

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const validGitOpsTopology = `apiVersion: beacon.wcpe.dev/v1alpha1
kind: BeaconTopology
metadata:
  name: prod-routing
  namespace: prod
  environment: prod
spec:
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

func TestIsTopologyPath(t *testing.T) {
	for _, name := range []string{"topology.yaml", "environments/prod/topology.yml", "BEACON-TOPOLOGY.YAML"} {
		require.True(t, IsTopologyPath(name), name)
	}
	for _, name := range []string{"server.properties", "config/topology.json", "topologies.yaml"} {
		require.False(t, IsTopologyPath(name), name)
	}
}

func TestValidateTopologyDocumentBindsEnvironment(t *testing.T) {
	require.NoError(t, ValidateTopologyDocument("environments/prod/topology.yaml", validGitOpsTopology, "prod"))
	require.ErrorIs(t, ValidateTopologyDocument("environments/prod/topology.yaml", validGitOpsTopology, "test"), ErrTopologyInvalid)
	require.ErrorIs(t, ValidateTopologyDocument("environments/prod/topology.yaml", strings.Replace(validGitOpsTopology, "stableId: zone-1", "endpoint: 127.0.0.1\n                stableId: zone-1", 1), "prod"), ErrTopologyInvalid)
}

func TestValidateTopologyDocumentsAllowsRepositoriesWithoutTopology(t *testing.T) {
	require.NoError(t, ValidateTopologyDocuments(map[string]string{"environments/prod/base/server.properties": "motd=prod"}, "prod"))
	require.ErrorIs(t, ValidateTopologyDocuments(map[string]string{"environments/prod/topology.yaml": "kind: invalid"}, "prod"), ErrTopologyInvalid)
}

func TestImportPlanAddRejectsInvalidTopology(t *testing.T) {
	p := &importPlan{batch: model.GitOpsImportBatch{Environment: "prod"}, files: make(map[string]*importFile)}
	require.NoError(t, p.add("topology.yaml", ImportSourceFlatGit, validGitOpsTopology, nil))
	require.ErrorIs(t, p.add("topology.yaml", ImportSourceFlatGit, "kind: invalid", nil), ErrTopologyInvalid)
}

func TestReleaseCollectItemsRejectsInvalidTopology(t *testing.T) {
	files := topologyFixtureFiles()
	svc, ctx, in := topologyReleaseFixture(t, files)
	_, err := svc.Create(ctx, 7, in)
	require.NoError(t, err)
	files[topologyPath] = strings.Replace(validGitOpsTopology, "stableId: zone-1", "endpoint: 127.0.0.1\n                stableId: zone-1", 1)
	_, err = svc.Create(ctx, 7, in)
	require.ErrorIs(t, err, ErrTopologyInvalid)
}

func TestTopologyEnvironmentImportAndManualResolution(t *testing.T) {
	db := importDriftDB(t)
	workspace := NewWorkspaceService(db).WithRemote(&Service{store: repository{db}})
	files := importGitFixture{topologyPath: "kind: invalid", "environments/test/topology.yaml": "kind: ignored"}
	svc := NewImportDriftService(db, workspace, nil).WithGitReader(files)
	ctx := t.Context()
	preview := func() (*ImportPreviewResponse, error) {
		return svc.Preview(ctx, 7, ImportSourceFlatGit, 1, importCommit, "prod")
	}
	_, err := preview()
	require.ErrorIs(t, err, ErrTopologyInvalid)
	files[topologyPath] = validGitOpsTopology
	files["environments/prod/base/beacon-topology.yml"] = validGitOpsTopology
	_, err = preview()
	require.ErrorIs(t, err, ErrTopologyInvalid)
	delete(files, "environments/prod/base/beacon-topology.yml")
	files["topology.yaml"] = strings.Replace(validGitOpsTopology, "prod-routing", "prod-new", 1)
	p, err := preview()
	require.NoError(t, err)
	require.Len(t, p.Entries, 1)
	e := p.Entries[0]
	require.Zero(t, e.InstanceID)
	require.Equal(t, topologyPath, e.RepoPath)
	require.Equal(t, BeaconTopologyKind, e.TargetKind)
	require.NotZero(t, e.ConflictID)
	_, err = svc.ResolveConflict(ctx, 7, e.ConflictID, 1, "manual", "kind: invalid")
	require.ErrorIs(t, err, ErrTopologyInvalid)
	_, err = svc.ResolveConflict(ctx, 7, e.ConflictID, 1, "manual", validGitOpsTopology)
	require.NoError(t, err)
	p, err = svc.GetPreview(ctx, 7, p.ID)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.GitOpsImportConflict{}).Where("id = ?", e.ConflictID).Update("manual_content", "kind: invalid").Error)
	_, err = svc.Confirm(ctx, 7, p.ID, p.Revision, []ImportSelection{{EntryID: e.ID, Selected: true}})
	require.ErrorIs(t, err, ErrTopologyInvalid)
}

func TestTopologyEnvironmentImportKeepsRepositoryPath(t *testing.T) {
	db := importDriftDB(t)
	workspace := NewWorkspaceService(db).WithRemote(&Service{store: repository{db}})
	const path = "environments/prod/base/topology.yaml"
	files := importGitFixture{path: validGitOpsTopology, "environments/test/topology.yaml": "kind: ignored"}
	svc := NewImportDriftService(db, workspace, nil).WithGitReader(files)
	ctx := t.Context()
	p, err := svc.Preview(ctx, 7, ImportSourceFlatGit, 1, importCommit, "prod")
	require.NoError(t, err)
	require.Len(t, p.Entries, 1)
	e := p.Entries[0]
	require.Equal(t, path, e.RepoPath)
	require.Zero(t, e.InstanceID)
	require.Equal(t, BeaconTopologyKind, e.TargetKind)
	require.Zero(t, e.ConflictID)
	confirmed, err := svc.Confirm(ctx, 7, p.ID, p.Revision, []ImportSelection{{EntryID: e.ID, Selected: true}})
	require.NoError(t, err)
	require.NotZero(t, confirmed.WorkspaceID)
}
