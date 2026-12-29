package gitops

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScopedTopologyImportKeepsSensitivityChecks(t *testing.T) {
	db := importDriftDB(t)
	workspace := NewWorkspaceService(db).WithRemote(&Service{store: repository{db}})
	files := importGitFixture{topologyPath: validGitOpsTopology, "docs/binding.yaml": "source: JM_GITOPS_UNRESOLVED", "environments/other/topology.yaml": "kind: invalid"}
	svc := NewImportDriftService(db, workspace, nil).WithGitReader(files)
	ctx := t.Context()
	_, err := svc.Preview(ctx, 7, ImportSourceFlatGit, 1, importCommit, "prod")
	require.ErrorIs(t, err, ErrSensitivePath)
	p, err := svc.Preview(ctx, 7, ImportSourceTopologyGit, 1, importCommit, "prod")
	require.NoError(t, err)
	require.Len(t, p.Entries, 1)
	e := p.Entries[0]
	require.Equal(t, topologyPath, e.RepoPath)
	require.Equal(t, BeaconTopologyKind, e.TargetKind)
	require.Zero(t, e.InstanceID)
	confirmed, err := svc.Confirm(ctx, 7, p.ID, p.Revision, []ImportSelection{{EntryID: e.ID, Selected: true}})
	require.NoError(t, err)
	require.NotZero(t, confirmed.WorkspaceID)
	files[topologyPath] = "source: JM_GITOPS_UNRESOLVED"
	_, err = svc.Preview(ctx, 7, ImportSourceTopologyGit, 1, importCommit, "prod")
	require.ErrorIs(t, err, ErrSensitivePath)
	_, err = svc.Preview(ctx, 7, ImportSourceTopologyGit, 1, importCommit, "")
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = svc.PreviewImport(ctx, 7, ImportPreviewRequest{SourceID: 1, SourceType: ImportSourceTopologyGit, Revision: importCommit, Environment: "prod", InstanceID: 4})
	require.ErrorIs(t, err, ErrInvalidRequest)
}
