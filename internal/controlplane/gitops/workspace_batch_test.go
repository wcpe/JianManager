package gitops

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkspaceBatchBoundReview(t *testing.T) {
	s, provider := workspaceProvider(t)
	ctx := t.Context()
	w, err := s.CreateWorkspace(ctx, 7, 1, "dev")
	require.NoError(t, err)
	changes := map[string]string{"server.properties": "motd=next", "config/paper.yml": "value: yes"}
	_, err = s.WriteDraftSet(ctx, w.ID, 8, w.Revision, changes)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.WriteDraftSet(ctx, w.ID, 7, w.Revision, map[string]string{"server.properties": "motd=ok", "../outside.yml": "x"})
	require.Error(t, err)
	_, err = s.WriteDraftSet(ctx, w.ID, 7, w.Revision, map[string]string{"extra.yml": "x", "EXTRA.yml": "y"})
	require.Error(t, err)
	summary, err := s.DiffSummary(ctx, w.ID, 7)
	require.NoError(t, err)
	require.Zero(t, summary.Changed)
	next, err := s.WriteDraftSet(ctx, w.ID, 7, w.Revision, changes)
	require.NoError(t, err)
	require.Equal(t, w.Revision+1, next.Revision)
	_, err = s.WriteDraftSet(ctx, w.ID, 7, w.Revision, changes)
	require.ErrorIs(t, err, ErrRevisionConflict)
	require.NoError(t, s.Stage(ctx, w.ID, 7, []string{"server.properties", "config/paper.yml"}))
	workspaceEdit(t, s, w.ID, "config/paper.yml", "value: later", false)
	summary, err = s.DiffSummary(ctx, w.ID, 7)
	require.NoError(t, err)
	require.EqualValues(t, 1, summary.Staged)
	require.EqualValues(t, 1, summary.Unstaged)
	commit, err := s.Commit(ctx, w.ID, 7, "publish example", w.HeadCommit)
	require.NoError(t, err)
	require.Equal(t, ManifestDigest([]byte(commit.ChangedFiles)), commit.SnapshotDigest)
	var selected map[string]string
	require.NoError(t, json.Unmarshal([]byte(commit.ChangedFiles), &selected))
	require.Equal(t, map[string]string{"server.properties": "motd=next"}, selected)
	require.Zero(t, provider.pushes)
	response, err := json.Marshal(commit)
	require.NoError(t, err)
	require.NotContains(t, string(response), "motd=next")
}
