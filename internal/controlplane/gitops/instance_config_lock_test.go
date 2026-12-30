package gitops

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestInstanceConfigManifestOnlyContainsManagedPaths(t *testing.T) {
	files := topologyFixtureFiles()
	svc, ctx, in := topologyReleaseFixture(t, files)
	db := svc.db
	require.NoError(t, db.AutoMigrate(&model.GitOpsManagedFile{}))
	in.ArtifactLockID = ""
	in.Environment = "test"
	id := in.TargetIDs[1]
	in.TargetIDs = []uint{id}
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", id).Updates(map[string]any{"server_port": 25561, "work_dir": "runtime/server", "tags": `["environment:test","namespace:test"]`}).Error)
	root := "environments/test/instances/server/"
	files[root+"instance.yaml"] = `apiVersion: jianmanager.io/v1alpha1
kind: MinecraftInstance
metadata: {id: server, namespace: test, environment: test, role: backend}
spec:
  runtimePath: runtime/server
  serverPort: 25561
  beacon: {namespace: test, serverId: server}
  sync: {filesRoot: files, allowedPaths: [server.properties, 'config/**']}
`
	files[root+"files/config/unmanaged.yml"] = "extra: true"
	files[root+"files/server.properties"] = "motd=target"
	files["environments/test/instances/other/files/server.properties"] = "motd=other"
	var src model.GitOpsSource
	require.NoError(t, db.First(&src, singletonID).Error)
	row := model.GitOpsManagedFile{InstanceID: id, Path: "server.properties", Environment: in.Environment, RepoPath: root + "files/server.properties", SourceID: src.ID, BindingRevision: src.Revision, SourceCommit: src.Commit, SourceTree: src.Tree, ExpectedHash: importSum("motd=target")}
	require.NoError(t, db.Create(&row).Error)
	created, err := svc.Create(ctx, 7, in)
	require.NoError(t, err)
	mid := created.Manifest.ID
	v, err := svc.Verify(ctx, 7, mid)
	require.NoError(t, err)
	require.Equal(t, ManifestStateVerified, v.State, v.Reasons)
	items, _, err := svc.Items(ctx, mid, "", "")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "server.properties", items[0].Path)
	midText := strconv.Itoa(int(mid))
	body, err := svc.ResolveContent(ctx, midText, id, "server.properties")
	require.NoError(t, err)
	require.Equal(t, "motd=target", string(body))
	files[row.RepoPath] = "motd=changed"
	_, err = svc.ResolveContent(ctx, midText, id, row.Path)
	require.ErrorIs(t, err, ErrInputChanged)
	files[row.RepoPath] = "motd=target"
	require.NoError(t, db.Model(&model.GitOpsSource{}).Where("id = ?", singletonID).Update("revision", src.Revision+1).Error)
	_, err = svc.ResolveContent(ctx, midText, id, row.Path)
	require.ErrorIs(t, err, ErrInputChanged)
	require.NoError(t, db.Model(&model.GitOpsSource{}).Where("id = ?", singletonID).Update("revision", src.Revision).Error)
	_, err = svc.ResolveContent(ctx, midText, id, "config/unmanaged.yml")
	require.Error(t, err)
	_, err = svc.LoadTopology(ctx, 7, mid)
	require.ErrorIs(t, err, ErrTopologyMissing)
	require.NoError(t, db.Delete(&row).Error)
	_, err = svc.ResolveContent(ctx, midText, id, "server.properties")
	require.ErrorIs(t, err, ErrInputChanged)
	v, err = svc.Verify(ctx, 7, mid)
	require.NoError(t, err)
	require.Equal(t, ManifestStateInvalid, v.State)
}
