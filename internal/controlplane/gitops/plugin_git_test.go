package gitops

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const pluginRepo = "plugin-config/Example/config.yml"
const pluginPath = "plugins/Example/config.yml"
const examplePlugin = `apiVersion: jianmanager.io/v1alpha1
kind: PluginConfig
targets: [sandbox/server, qa/other]
mode: fields
fields: [/delay, /enabled]
global:
  values: {delay: 30, enabled: true}
environments:
  sandbox:
    values: {enabled: false}
types:
  arena:
    values: {delay: 20}
instances:
  sandbox/server:
    values: {delay: 12}
`

type pluginWorker struct {
	importDriftWorker
	live    string
	invalid bool
}

func (w *pluginWorker) ProcessGitOpsPlugins(_ context.Context, in *workerpb.PluginConfigRequest, _ ...grpc.CallOption) (*workerpb.PluginConfigResponse, error) {
	if in.InstanceUuid != "instance-uuid" || in.Apply {
		return nil, ErrSourceChanged
	}
	out := &workerpb.PluginConfigResponse{Generation: importSum("generation")}
	for _, file := range in.Files {
		p, err := pluginconfig.Decode(file.Path, file.Plan)
		if err != nil {
			return nil, err
		}
		v, err := pluginconfig.Project(p, []byte(w.live), os.LookupEnv)
		if err != nil {
			return nil, err
		}
		item := &workerpb.PluginConfigReading{Path: p.Path, Sha256: v.Hash, Snapshot: importSum("snapshot"), ChangedFields: v.Changed}
		if w.invalid {
			item.ChangedFields = []string{"/untrusted"}
		}
		out.Files = append(out.Files, item)
	}
	return out, nil
}
func pluginFixture(t *testing.T, role string) (*ImportDriftService, context.Context, ImportPreviewRequest, importGitFixture, *pluginWorker) {
	t.Helper()
	s, ctx, in, git, root := instanceGitFixture(t, role)
	require.NoError(t, s.db.AutoMigrate(&model.GitOpsManagedFile{}))
	git[root+"instance.yaml"] = strings.Replace(git[root+"instance.yaml"], "spec:\n", "spec:\n  type: arena\n", 1)
	git[pluginRepo] = examplePlugin
	git["plugin-config/Other/config.yml"] = strings.ReplaceAll(examplePlugin, "sandbox/server", "sandbox/other")
	w := &pluginWorker{live: "delay: 2\nenabled: false\nlocal: 'node only'\n"}
	s.pool.SetWorkerClientForTest("node-uuid", w)
	in.SourceType = ImportSourcePluginGit
	return s, ctx, in, git, w
}
func TestPluginGitFlow(t *testing.T) {
	for _, role := range []string{"backend", "proxy"} {
		t.Run(role, func(t *testing.T) {
			s, ctx, in, _, w := pluginFixture(t, role)
			got, err := s.PreviewImport(ctx, 7, in)
			require.NoError(t, err)
			require.Len(t, got.Entries, 1)
			e := got.Entries[0]
			require.Equal(t, pluginPath, e.TargetPath)
			require.Equal(t, pluginRepo, e.RepoPath)
			require.Equal(t, ImportSourcePluginGit, e.SourceKind)
			require.NotNil(t, e.Plugin)
			require.Equal(t, []string{"/delay"}, e.Plugin.Changed)
			require.Equal(t, "instance", e.Plugin.Origins["/delay"])
			require.Equal(t, "environment", e.Plugin.Origins["/enabled"])
			body, _ := json.Marshal(got)
			require.NotContains(t, string(body), "node only")
			require.NotContains(t, string(body), "qa/other")
			_, err = s.AdoptManagedFile(ctx, 7, in.InstanceID, got.ID, e.ID, in.Revision)
			require.Error(t, err)
			selection := []ImportSelection{{EntryID: e.ID, Selected: true}}
			done, err := s.Confirm(ctx, 7, got.ID, got.Revision, selection)
			require.NoError(t, err)
			checkImportCount(t, s.db, 0, &model.GitOpsWorkspaceFile{})
			row, err := s.AdoptManagedFile(ctx, 7, in.InstanceID, done.ID, e.ID, in.Revision)
			require.NoError(t, err)
			require.Equal(t, e.SourceHash, row.ExpectedHash)
			for _, x := range []struct{ live, state string }{{w.live, DriftStateMismatch}, {"delay: 12\nenabled: false\nlocal: 'other'\n", DriftStateChecked}} {
				w.live = x.live
				_, err = s.SampleDrift(ctx, 7, in.InstanceID)
				require.NoError(t, err)
				rows, _, err := s.ListDrift(ctx, 7, in.InstanceID, "", "", "")
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.Equal(t, x.state, rows[0].State)
			}
			w.invalid = true
			_, err = s.SampleDrift(ctx, 7, in.InstanceID)
			require.Error(t, err)
			_, err = s.ReleaseManagedFile(ctx, in.InstanceID, row.ID)
			require.NoError(t, err)
		})
	}
}
func TestPluginGitConfirmCAS(t *testing.T) {
	s, ctx, in, files, w := pluginFixture(t, "backend")
	got, err := s.PreviewImport(ctx, 7, in)
	require.NoError(t, err)
	w.live = "delay: 6\nenabled: false\n"
	_, err = s.Confirm(ctx, 7, got.ID, got.Revision, []ImportSelection{{EntryID: got.Entries[0].ID, Selected: true}})
	require.Error(t, err)
	got2, err := s.PreviewImport(ctx, 7, in)
	require.NoError(t, err)
	require.NotEqual(t, got.ID, got2.ID)
	files[pluginRepo] = strings.ReplaceAll(examplePlugin, "delay", "zone-id")
	_, err = s.PreviewImport(ctx, 7, in)
	require.Error(t, err)
	checkImportCount(t, s.db, 0, &model.GitOpsWorkspace{})
}

func TestPluginImpactAndBatchAdoption(t *testing.T) {
	s, ctx, in, files, _ := pluginFixture(t, "backend")
	files["plugin-config/Spare/config.yml"] = examplePlugin
	_, err := s.PluginImpact(ctx, 7, in.Environment, in.Revision, []uint{in.InstanceID, in.InstanceID + 99})
	require.Error(t, err)
	got, err := s.PluginImpact(ctx, 7, in.Environment, in.Revision, []uint{in.InstanceID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Len(t, got[0].Entries, 2)
	require.Equal(t, 2, got[0].Changed)
	checkImportCount(t, s.db, 0, &model.GitOpsImportBatch{})
	p, err := s.PreviewImport(ctx, 7, in)
	require.NoError(t, err)
	ids := []uint{p.Entries[0].ID, p.Entries[1].ID}
	_, err = s.Confirm(ctx, 7, p.ID, p.Revision, []ImportSelection{{EntryID: ids[0], Selected: true}, {EntryID: ids[1], Selected: true}})
	require.NoError(t, err)
	_, err = s.AdoptPluginFiles(ctx, 7, in.InstanceID, p.ID, []uint{ids[0], 99}, in.Revision)
	require.Error(t, err)
	files["plugin-config/Spare/config.yml"] = strings.Replace(examplePlugin, "12", "13", 1)
	_, err = s.AdoptPluginFiles(ctx, 7, in.InstanceID, p.ID, ids, in.Revision)
	require.Error(t, err)
	checkImportCount(t, s.db, 0, &model.GitOpsManagedFile{})
	files["plugin-config/Spare/config.yml"] = examplePlugin
	for range 2 {
		rows, err := s.AdoptPluginFiles(ctx, 7, in.InstanceID, p.ID, ids, in.Revision)
		require.NoError(t, err)
		require.Len(t, rows, 2)
	}
	checkImportCount(t, s.db, 2, &model.GitOpsManagedFile{})
}
