package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

const (
	topologyPath = "environments/prod/topology.yaml"
	instancePath = "environments/prod/instances/prod-entry-east/instance.yaml"
)

func topologyFixtureFiles() map[string]string {
	instance := func(id, role string) string {
		return fmt.Sprintf(`apiVersion: jianmanager.io/v1alpha1
kind: MinecraftInstance
metadata:
  id: prod-%s
  namespace: prod
  environment: prod
  role: %s
spec:
  type: minecraft-folia
  beacon:
    namespace: prod
    serverId: %s
`, id, role, id)
	}
	return map[string]string{
		topologyPath: validGitOpsTopology,
		instancePath: instance("entry-east", "backend"),
		"environments/prod/instances/prod-edge-north/instance.yaml": instance("edge-north", "proxy"),
		"environments/prod/base/server.properties":                  "motd=prod",
		"environments/test/topology.yaml":                           "kind: invalid",
	}
}

func topologyReleaseFixture(t *testing.T, files map[string]string) (*ManifestService, context.Context, ManifestCreateRequest) {
	t.Helper()
	remote, source := remoteFixture(t, func(_ *http.Request, route string) *http.Response {
		switch route {
		case "git/commits/" + remoteBase:
			return response(200, remoteObject(remoteBase, remoteTree))
		case "git/trees/" + remoteTree + "?recursive=1":
			var entries []string
			for name, text := range files {
				entries = append(entries, fixtureEntry(name, "100644", text))
			}
			return remoteListing(remoteTree, entries...)
		default:
			for _, text := range files {
				if route == "git/blobs/"+fixtureBlobSHA(text) {
					return fixtureBlob(text)
				}
			}
			t.Fatalf("不应访问分支头或其他提交 %s", route)
			return nil
		}
	})
	db := remote.store.db
	require.NoError(t, db.AutoMigrate(&model.GitOpsBaseline{}, &model.GitOpsInstanceOverride{}, &model.GitOpsSecretReference{},
		&model.GitOpsDrift{}, &model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseArtifactLock{},
		&model.ReleaseManifestTargetSnapshot{}, &model.ReleaseManifestVerification{}, &model.Node{}, &model.Instance{}))
	inst := importInstance(t, db)
	require.NoError(t, db.Model(&inst).Updates(map[string]any{"role": model.InstanceRoleBackend, "status": model.InstanceStatusRunning}).Error)
	proxy := model.Instance{UUID: "proxy-uuid", NodeID: inst.NodeID, Name: "proxy", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect, Role: model.InstanceRoleProxy, Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(&proxy).Error)
	entries := []artifactLockEntry{{Kind: "config", Path: "server.properties", Digest: strings.Repeat("f", 64), Source: "git"}}
	data, err := json.Marshal(entries)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.ReleaseArtifactLock{ID: "lock", Entries: string(data), Digest: ManifestDigest(data), Available: true}).Error)
	ctx := WithManifestTargetAccess(t.Context(), func(id uint) bool { return id == inst.ID || id == proxy.ID })
	return NewManifestService(db, remote, nil), ctx, ManifestCreateRequest{
		Environment: "prod", SourceCommit: source.Commit, ExpectedRevision: source.Revision,
		TargetIDs: []uint{proxy.ID, inst.ID}, ArtifactLockID: "lock",
	}
}

func TestTopologyReleaseFrozenCommitAndVisibility(t *testing.T) {
	files := topologyFixtureFiles()
	svc, ctx, in := topologyReleaseFixture(t, files)
	created, err := svc.Create(ctx, 7, in)
	require.NoError(t, err)
	id := created.Manifest.ID
	_, err = svc.LoadTopology(ctx, 7, id)
	require.ErrorIs(t, err, ErrManifestImmutable)
	items, _, err := svc.Items(ctx, id, "", "")
	require.NoError(t, err)
	manifest, err := topology.ParseYAML([]byte(validGitOpsTopology))
	require.NoError(t, err)
	digest, err := manifest.CanonicalDigest()
	require.NoError(t, err)
	count := 0
	for _, item := range items {
		if IsTopologyPath(item.Path) || item.Kind == BeaconTopologyKind {
			count++
			require.Equal(t, BeaconTopologyKind, item.Kind)
			require.Equal(t, topologyPath, item.Path)
			require.Zero(t, item.TargetID)
			require.Equal(t, "git", item.Source)
			require.Equal(t, digest, item.Digest)
			require.Empty(t, item.SecretReference)
		}
	}
	require.Equal(t, 1, count)
	verified, err := svc.Verify(ctx, 7, id)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, verified.State, verified.Reasons)
	_, err = svc.LoadTopology(ctx, 8, id)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = svc.LoadTopology(WithManifestTargetAccess(ctx, func(id uint) bool { return id == in.TargetIDs[0] }), 7, id)
	require.ErrorIs(t, err, ErrNotFound)

	require.NoError(t, svc.db.Model(&model.GitOpsSource{}).Where("id = ?", singletonID).Updates(map[string]any{"commit_sha": remoteTip, "tree_sha": remoteNewTree}).Error)
	got, err := svc.LoadTopology(ctx, 7, id)
	require.NoError(t, err)
	require.Equal(t, manifest, got)
	files[topologyPath] = strings.Replace(validGitOpsTopology, "prod-routing", "prod-changed", 1)
	_, err = svc.LoadTopology(ctx, 7, id)
	require.ErrorIs(t, err, ErrInputChanged)
	files[topologyPath] = validGitOpsTopology
	files[instancePath] += "# changed"
	_, err = svc.LoadTopology(ctx, 7, id)
	require.ErrorIs(t, err, ErrInputChanged)
	require.NoError(t, svc.db.Model(&model.GitOpsSource{}).Where("id = ?", singletonID).Update("revision", in.ExpectedRevision+1).Error)
	_, err = svc.LoadTopology(ctx, 7, id)
	require.ErrorIs(t, err, ErrInputChanged)
}

func TestTopologyReleaseRejectsChangedItemsAndTopology(t *testing.T) {
	files := topologyFixtureFiles()
	svc, ctx, in := topologyReleaseFixture(t, files)
	files["environments/prod/base/beacon-topology.yml"] = validGitOpsTopology
	_, err := svc.Create(ctx, 7, in)
	require.ErrorIs(t, err, ErrTopologyInvalid)
	delete(files, "environments/prod/base/beacon-topology.yml")
	created, err := svc.Create(ctx, 7, in)
	require.NoError(t, err)
	id := created.Manifest.ID
	files[topologyPath] = strings.Replace(validGitOpsTopology, "prod-routing", "prod-changed", 1)
	verified, err := svc.Verify(ctx, 7, id)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, verified.State)
	files[topologyPath] = validGitOpsTopology
	verified, err = svc.Verify(ctx, 7, id)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, verified.State)
	require.NoError(t, svc.db.Model(&model.ReleaseManifestItem{}).Where("manifest_id = ? AND kind = ?", id, BeaconTopologyKind).Update("digest", strings.Repeat("0", 64)).Error)
	_, err = svc.LoadTopology(ctx, 7, id)
	require.ErrorIs(t, err, ErrInputChanged)
	verified, err = svc.Verify(ctx, 7, id)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, verified.State)
}

func TestTopologyReleaseInstanceBindings(t *testing.T) {
	files := topologyFixtureFiles()
	svc, ctx, in := topologyReleaseFixture(t, files)
	original := files[instancePath]
	for _, change := range [][2]string{
		{"id: prod-entry-east", "id: prod-entry-west"}, {"environment: prod", "environment: test"},
		{"  namespace: prod", "  namespace: test"}, {"role: backend", "role: proxy"},
		{"    namespace: prod", "    namespace: test"}, {"serverId: entry-east", "serverId: entry-west"},
		{"kind: MinecraftInstance", "kind: Other"},
	} {
		files[instancePath] = strings.Replace(original, change[0], change[1], 1)
		_, err := svc.Create(ctx, 7, in)
		require.ErrorIs(t, err, ErrTopologyInvalid, change[0])
	}
	delete(files, instancePath)
	_, err := svc.Create(ctx, 7, in)
	require.ErrorIs(t, err, ErrTopologyInvalid)
}

func TestTopologyReleaseOptionalAndReservedKind(t *testing.T) {
	files := topologyFixtureFiles()
	delete(files, topologyPath)
	svc, ctx, in := topologyReleaseFixture(t, files)
	created, err := svc.Create(ctx, 7, in)
	require.NoError(t, err)
	verified, err := svc.Verify(ctx, 7, created.Manifest.ID)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, verified.State)
	_, err = svc.LoadTopology(ctx, 7, created.Manifest.ID)
	require.ErrorIs(t, err, ErrTopologyMissing)
	for _, pair := range [][2]string{{" BEACON_TOPOLOGY ", "plugin.jar"}, {"config", "beacon-topology.yml"}} {
		data, err := json.Marshal([]artifactLockEntry{{Kind: pair[0], Path: pair[1], Digest: strings.Repeat("f", 64), Source: "git"}})
		require.NoError(t, err)
		require.NoError(t, svc.db.Model(&model.ReleaseArtifactLock{}).Where("id = ?", in.ArtifactLockID).Updates(map[string]any{"entries": string(data), "digest": ManifestDigest(data)}).Error)
		_, err = svc.Create(ctx, 7, in)
		require.ErrorIs(t, err, ErrMissingArtifactDigest)
	}
}

func TestDesiredTopologyReadsPinnedSourceAndChecksBindings(t *testing.T) {
	files := topologyFixtureFiles()
	s, ctx, in := topologyReleaseFixture(t, files)
	m, commit, err := s.DesiredTopology(ctx, in.Environment)
	require.NoError(t, err)
	require.Equal(t, in.SourceCommit, commit)
	require.Len(t, m.Spec.Servers, 2)
	delete(files, instancePath)
	_, _, err = s.DesiredTopology(ctx, in.Environment)
	require.ErrorIs(t, err, ErrTopologyInvalid)
}
