package gitops

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func instanceGitFixture(t *testing.T, role string) (*ImportDriftService, context.Context, ImportPreviewRequest, importGitFixture, string) {
	t.Helper()
	svc, ctx, in, _, _ := importFixture(t)
	in.SourceType = ImportSourceInstanceGit
	in.Environment = "sandbox"
	in.CollectionID = ""
	in.LegacyVersionIDs = nil
	tags := `["environment:sandbox","namespace:sandbox","platform:velocity"]`
	require.NoError(t, svc.db.Model(&model.Instance{}).Where("id = ?", in.InstanceID).Updates(map[string]any{
		"role": role, "tags": tags, "work_dir": "runtime/server", "server_port": 25561,
	}).Error)
	root := "environments/sandbox/instances/server/"
	paths := "[server.properties, 'config/**']"
	if role == "proxy" {
		paths = "[velocity.toml]"
	}
	d := fmt.Sprintf(`apiVersion: jianmanager.io/v1alpha1
kind: MinecraftInstance
metadata: {id: server, namespace: sandbox, environment: sandbox, role: %s}
spec:
  runtimePath: runtime/server
  serverPort: 25561
  beacon: {namespace: sandbox, serverId: server}
  sync: {filesRoot: files, allowedPaths: %s}
`, role, paths)
	git := importGitFixture{
		root + "instance.yaml": d, root + "files/server.properties": "motd=local", root + "files/config/paper.yml": "ok: true",
		root + "files/velocity.toml": "show-max-players=50", root + "files/plugins/other/settings.yml": "ignored",
		root + "files/config/../forbidden.yml": "ignored", root + "files/config/example.jar": "ignored",
		"environments/sandbox/instances/other/files/server.properties": "motd=other",
		"environments/unrelated/instances/server/files/velocity.toml":  "ignored",
		"environments/sandbox/topology.yaml":                           "ignored", "server.properties": "motd=flat",
	}
	return svc.WithGitReader(git), ctx, in, git, root
}

func TestInstanceGitImportsOnlyBoundFiles(t *testing.T) {
	for _, role := range []string{"backend", "proxy"} {
		t.Run(role, func(t *testing.T) {
			s, ctx, in, git, root := instanceGitFixture(t, role)
			preview, err := s.PreviewImport(ctx, 7, in)
			require.NoError(t, err)
			want := []string{"config/paper.yml", "server.properties"}
			if role == "proxy" {
				want = []string{"velocity.toml"}
			}
			require.Len(t, preview.Entries, len(want))
			selected := make([]ImportSelection, 0, len(want))
			for i, row := range preview.Entries {
				require.Equal(t, in.InstanceID, row.InstanceID)
				require.Equal(t, want[i], row.TargetPath)
				require.Equal(t, root+"files/"+want[i], row.RepoPath)
				require.Equal(t, ImportSourceInstanceGit, row.SourceKind)
				require.Equal(t, importSum(git[row.RepoPath]), row.SourceHash)
				require.Equal(t, row.TargetHash, row.GitHash)
				require.Zero(t, row.ConflictID)
				selected = append(selected, ImportSelection{EntryID: row.ID, Selected: true})
			}
			done, err := s.Confirm(ctx, 7, preview.ID, preview.Revision, selected)
			require.NoError(t, err)
			require.NotZero(t, done.WorkspaceID)
			require.Equal(t, ImportStateConfirmed, done.State)
			var files []model.GitOpsWorkspaceFile
			require.NoError(t, s.db.Where("workspace_id = ?", done.WorkspaceID).Order("path").Find(&files).Error)
			require.Len(t, files, len(want))
			for i, f := range files {
				require.Equal(t, root+"files/"+want[i], f.Path)
				require.Equal(t, git[f.Path], f.BaseContent)
				require.Equal(t, f.BaseContent, f.Content)
			}
		})
	}
}

func TestInstanceGitRejectsCrossScopeAndStaleIdentity(t *testing.T) {
	s, ctx, in, git, root := instanceGitFixture(t, "backend")
	for _, change := range []func(*ImportPreviewRequest){
		func(x *ImportPreviewRequest) { x.InstanceID = 0 },
		func(x *ImportPreviewRequest) { x.Environment = "another" },
		func(x *ImportPreviewRequest) { x.Environment = "" },
		func(x *ImportPreviewRequest) { x.Type = "special" },
		func(x *ImportPreviewRequest) { x.CollectionID = "sample" },
		func(x *ImportPreviewRequest) { x.Revision = importTree },
		func(x *ImportPreviewRequest) { x.LegacyVersionIDs = []uint{300} },
	} {
		bad := in
		change(&bad)
		_, err := s.PreviewImport(ctx, 7, bad)
		require.Error(t, err)
	}
	denied := WithImportInstanceAccess(context.Background(), func(uint) bool { return false })
	_, err := s.PreviewImport(denied, 7, in)
	require.Error(t, err)
	original := git[root+"instance.yaml"]
	for _, replace := range [][2]string{{"25561", "25560"}, {"runtime/server", "runtime/other"}, {"role: backend", "role: proxy"}, {"filesRoot: files", "filesRoot: other"}, {"config/**", "plugins/**"}, {"namespace: sandbox", "namespace: foreign"}} {
		git[root+"instance.yaml"] = strings.Replace(original, replace[0], replace[1], 1)
		_, err = s.PreviewImport(ctx, 7, in)
		require.Error(t, err)
	}
	git[root+"instance.yaml"] = original
	git[root+"files/config/paper.yml"] = "authorization: " + t.Name()
	_, err = s.PreviewImport(ctx, 7, in)
	require.ErrorIs(t, err, ErrSensitivePath)
	git[root+"files/config/paper.yml"] = "ok: true"
	checkImportCount(t, s.db, 0, &model.GitOpsImportBatch{})
	preview, err := s.PreviewImport(ctx, 7, in)
	require.NoError(t, err)
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id = ?", in.InstanceID).Update("name", "moved").Error)
	_, err = s.Confirm(ctx, 7, preview.ID, preview.Revision, []ImportSelection{{EntryID: preview.Entries[0].ID, Selected: true}})
	require.Error(t, err)
	checkImportCount(t, s.db, 0, &model.GitOpsWorkspace{})
}

func TestInstanceGitAdoptionAndManifestScope(t *testing.T) {
	s, ctx, in, git, root := instanceGitFixture(t, "proxy")
	require.NoError(t, s.db.AutoMigrate(&model.GitOpsManagedFile{}))
	preview, err := s.PreviewImport(ctx, 7, in)
	require.NoError(t, err)
	row := preview.Entries[0]
	_, err = s.Confirm(ctx, 7, preview.ID, preview.Revision, []ImportSelection{{EntryID: row.ID, Selected: true}})
	require.NoError(t, err)
	decl := git[root+"instance.yaml"]
	git[root+"instance.yaml"] = strings.ReplaceAll(decl, "25561", "25560")
	_, err = s.AdoptManagedFile(ctx, 7, in.InstanceID, preview.ID, row.ID, importCommit)
	require.ErrorIs(t, err, ErrSourceChanged)
	git[root+"instance.yaml"] = decl
	adopted, err := s.AdoptManagedFile(ctx, 7, in.InstanceID, preview.ID, row.ID, importCommit)
	require.NoError(t, err)
	require.Equal(t, row.RepoPath, adopted.RepoPath)
	m := &ManifestService{db: s.db}
	other := "environments/sandbox/instances/other/files/server.properties"
	files := map[string]string{other: "motd=different", root + "instance.yaml": decl, row.RepoPath: git[row.RepoPath], "environments/sandbox/base/ports.yaml": "ports: {}"}
	request := ManifestCreateRequest{Environment: in.Environment, TargetIDs: []uint{in.InstanceID}}
	owners, err := m.instanceConfigOwners(ctx, request, files)
	require.NoError(t, err)
	require.Equal(t, map[string]uint{row.RepoPath: in.InstanceID, other: 0}, owners)
	files[root+"files/server.properties"] = "motd=not-a-proxy"
	_, err = m.instanceConfigOwners(ctx, request, files)
	require.ErrorIs(t, err, ErrTargetUnsupported)
}
