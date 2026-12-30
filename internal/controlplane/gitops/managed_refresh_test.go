package gitops

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type advancingReader importGitFixture

func (f advancingReader) ReadImportFiles(ctx context.Context, source model.GitOpsSource, accept func(string) bool) (map[string]string, error) {
	source.Commit, source.Tree = importCommit, importTree
	return importGitFixture(f).ReadImportFiles(ctx, source, accept)
}

func TestInstanceGitRefreshKeepsManagementAndResamples(t *testing.T) {
	s, ctx, in, git, root := instanceGitFixture(t, "proxy")
	s.WithGitReader(advancingReader(git))
	adopt := func() (ManagedFileResponse, error) {
		p, err := s.PreviewImport(ctx, 7, in)
		require.NoError(t, err)
		entry := p.Entries[0]
		if p.State != ImportStateConfirmed {
			_, err = s.Confirm(ctx, 7, p.ID, p.Revision, []ImportSelection{{EntryID: entry.ID, Selected: true}})
			require.NoError(t, err)
		}
		return s.AdoptManagedFile(ctx, 7, in.InstanceID, p.ID, entry.ID, in.Revision)
	}
	first, err := adopt()
	require.NoError(t, err)
	in.Revision = strings.Repeat("c", 40)
	require.NoError(t, s.db.Model(&model.GitOpsSource{}).Where("id = 1").Updates(map[string]any{"commit_sha": in.Revision, "tree_sha": strings.Repeat("d", 40)}).Error)
	second, err := adopt()
	require.NoError(t, err)
	require.Equal(t, first.ID, second.ID)
	require.NotEqual(t, first.BatchID, second.BatchID)
	require.Equal(t, in.Revision, second.SourceCommit)
	require.Equal(t, first.ExpectedHash, second.ExpectedHash)
	third, err := adopt()
	require.NoError(t, err)
	require.Equal(t, second.ID, third.ID)
	var shared model.GitOpsDrift
	require.NoError(t, s.db.Where("owner_id = 0").First(&shared).Error)
	require.Equal(t, second.SourceCommit, shared.SourceRevision)
	require.Equal(t, DriftStateUnknown, shared.State)
	require.Empty(t, shared.ActualHash)
	// 换成不同内容不能静默覆盖已接管版本。
	in.Revision = strings.Repeat("e", 40)
	git[root+"files/velocity.toml"] = "show-max-players=20"
	require.NoError(t, s.db.Model(&model.GitOpsSource{}).Where("id = 1").Updates(map[string]any{"commit_sha": in.Revision, "tree_sha": strings.Repeat("f", 40)}).Error)
	_, err = adopt()
	require.ErrorIs(t, err, ErrSourceChanged)
	rows, err := s.ListManagedFiles(ctx, in.InstanceID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, second.SourceCommit, rows[0].SourceCommit)
}

func TestManualSampleUsesVisibleManagedProjection(t *testing.T) {
	s, inst, w := samplingFixture(t)
	private := samplingExpectation(t, s.db, inst.ID, importPath)
	require.NoError(t, s.db.Create(&model.GitOpsManagedFile{InstanceID: inst.ID, Path: importPath, ExpectedHash: private.ExpectedHash, SourceCommit: importCommit}).Error)
	shared := model.GitOpsDrift{OwnerID: 0, InstanceID: inst.ID, Path: importPath, ExpectedHash: private.ExpectedHash, SourceType: managedGitSourceType, SourceRevision: importCommit, State: DriftStateUnknown, Reason: "not_sampled"}
	require.NoError(t, s.db.Create(&shared).Error)
	_, err := s.SampleDrift(t.Context(), 7, inst.ID)
	require.NoError(t, err)
	require.Equal(t, DriftStateChecked, samplingResult(t, s.db, shared).State)
	require.Equal(t, DriftStateUnknown, samplingResult(t, s.db, private).State)
	w.files[importPath] = "motd=different"
	_, err = s.SampleDrift(t.Context(), 8, inst.ID)
	require.NoError(t, err)
	require.Equal(t, DriftStateMismatch, samplingResult(t, s.db, shared).State)
}
