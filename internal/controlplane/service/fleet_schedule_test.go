package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestFleetSchedulingAndNoImplicitResume(t *testing.T) {
	s, nodes, req := sampleWave(t)
	req.Spread = true
	ctx := t.Context()
	w, err := s.PrepareWave(ctx, 7, req)
	require.NoError(t, err)
	later := time.Now().UTC().Add(time.Minute)
	action := WaveAction{Digest: w.Digest, Confirmation: w.Confirmation, RunAt: &later}
	_, err = s.WaveAct(ctx, 7, w.ID, "schedule", action)
	require.Error(t, err, "unreviewed requests cannot be scheduled")
	s.allowed = func(actor, target uint, review bool) bool {
		return (actor == 7 && !review || actor == 8 && review) && target >= 2 && target <= 4
	}
	require.NoError(t, s.db.Model(&model.ReleaseOperation{}).Where("wave_id=?", w.ID).Update("reviewer_id", 8).Error)
	scheduled, err := s.WaveAct(ctx, 7, w.ID, "schedule", action)
	require.NoError(t, err)
	require.Equal(t, "scheduled", scheduled.State)
	s.dispatchDue(ctx, time.Now().UTC())
	require.Empty(t, nodes[1].actions)
	action.RunAt = nil
	_, err = s.WaveAct(ctx, 7, w.ID, "next", action)
	require.Error(t, err)
	paused, err := s.WaveAct(ctx, 7, w.ID, "pause", action)
	require.NoError(t, err)
	require.Equal(t, "paused", paused.State)
	s.dispatchDue(ctx, later.Add(time.Minute))
	require.Empty(t, nodes[1].actions)
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id=?", 3).Update("node_id", 1).Error)
	ids, err := s.spread(7, []uint{2, 3, 4})
	require.NoError(t, err)
	require.Equal(t, []uint{2, 4, 3}, ids)
	w.Position = 1
	w.Nodes = []uint{1, 2, 2}
	require.Len(t, w.next(), 1)
}

func TestScheduleApprovedByCurrentAdmin(t *testing.T) {
	s, _, req := sampleWave(t)
	ctx := t.Context()
	w, e := s.PrepareWave(ctx, 7, req)
	require.NoError(t, e)
	s.allowed = func(actor, target uint, review bool) bool { return actor == 7 && target >= 2 && target <= 4 }
	require.NoError(t, s.db.Model(&model.ReleaseOperation{}).Where("wave_id=?", w.ID).Update("reviewer_id", 7).Error)
	later := time.Now().UTC().Add(time.Minute)
	action := WaveAction{Digest: w.Digest, Confirmation: w.Confirmation, RunAt: &later}
	admin := false
	s.SetAdminReview(func(uid uint, ids []uint) bool { return admin && uid == 7 })
	_, e = s.WaveAct(ctx, 7, w.ID, "schedule", action)
	require.Error(t, e)
	admin = true
	scheduled, e := s.WaveAct(ctx, 7, w.ID, "schedule", action)
	require.NoError(t, e)
	require.Equal(t, "scheduled", scheduled.State)
}
