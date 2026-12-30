package gitops

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestSemanticDriftUsesManagedBaselineAndProtectsRawHashes(t *testing.T) {
	svc, inst, w := samplingFixture(t)
	row := samplingExpectation(t, svc.db, inst.ID, importPath)
	base := w.files[importPath]
	sem := gitopsconfig.SemanticDigest(importPath, base)
	require.NotEmpty(t, sem)
	require.NoError(t, svc.db.Model(&row).Update("expected_semantic_hash", sem).Error)
	w.files[importPath] = "# generated\n" + base
	w.reply = func(_ context.Context, req *workerpb.SampleGitOpsConfigRequest, out *workerpb.SampleGitOpsConfigResponse) error {
		require.False(t, req.IncludeContent)
		for _, f := range out.Files {
			f.SemanticSha256 = gitopsconfig.SemanticDigest(f.Path, w.files[f.Path])
		}
		return nil
	}
	_, err := svc.SampleDrift(t.Context(), 7, inst.ID)
	require.NoError(t, err)
	got := samplingResult(t, svc.db, row)
	require.Equal(t, DriftStateEquivalent, got.State)
	require.Equal(t, "semantic_match", got.Reason)
	require.NotEqual(t, got.ExpectedHash, got.ActualHash)
	list, _, err := svc.ListDrift(t.Context(), 7, inst.ID, DriftStateEquivalent, "", "")
	require.NoError(t, err)
	require.Len(t, list, 1)
	m := &ManifestService{db: svc.db}
	require.NoError(t, m.validateP4State(t.Context(), 7, "", []uint{inst.ID}, map[string]string{importPath: base}))
	require.ErrorIs(t, m.validateP4State(t.Context(), 7, "", []uint{inst.ID}, map[string]string{importPath: "motd=other"}), ErrInputChanged)
	w.files[importPath] = "motd=real-change"
	_, err = svc.SampleDrift(t.Context(), 7, inst.ID)
	require.NoError(t, err)
	require.Equal(t, DriftStateMismatch, samplingResult(t, svc.db, row).State)
	w.reply = nil
	w.files[importPath] = "# generated\n" + base
	_, err = svc.SampleDrift(t.Context(), 7, inst.ID)
	require.NoError(t, err)
	require.Equal(t, DriftStateMismatch, samplingResult(t, svc.db, row).State)
	w.reply = func(_ context.Context, _ *workerpb.SampleGitOpsConfigRequest, out *workerpb.SampleGitOpsConfigResponse) error {
		out.Files[0].SemanticSha256 = strings.Repeat("z", 64)
		return nil
	}
	_, err = svc.SampleDrift(t.Context(), 7, inst.ID)
	require.Error(t, err)
	require.Equal(t, DriftStateUnknown, samplingResult(t, svc.db, row).State)
}
func TestSemanticBackfillRequiresPinnedContent(t *testing.T) {
	s, ctx, in, files, root := instanceGitFixture(t, "proxy")
	p, err := s.PreviewImport(ctx, 7, in)
	require.NoError(t, err)
	e := p.Entries[0]
	c, err := s.Confirm(ctx, 7, p.ID, p.Revision, []ImportSelection{{EntryID: e.ID, Selected: true}})
	require.NoError(t, err)
	_, err = s.AdoptManagedFile(ctx, 7, in.InstanceID, p.ID, e.ID, importCommit)
	require.NoError(t, err)
	var row model.GitOpsDrift
	require.NoError(t, s.db.Where("owner_id=0").First(&row).Error)
	r := repository{s.db}
	want := gitopsconfig.SemanticDigest(e.TargetPath, files[root+"files/"+e.TargetPath])
	require.NotEmpty(t, want)
	require.Equal(t, want, row.ExpectedSemanticHash)
	require.Equal(t, want, r.previousSemantic(row))
	require.NoError(t, s.db.Model(&model.GitOpsWorkspaceFile{}).Where("workspace_id=?", c.WorkspaceID).Update("content", "new=1").Error)
	require.Empty(t, r.previousSemantic(row))
}
