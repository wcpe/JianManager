package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestBotLoadMetricSampler_ProjectStreamSnapshot(t *testing.T) {
	db := openMetricSamplerDB(t)
	sess, _ := seedMetricSession(t, db)
	now := time.Date(2026, 7, 25, 6, 0, 0, 0, time.UTC)
	stage := 0
	for _, event := range []model.BotLoadRunEvent{
		{
			StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventBarrier,
			OccurredAt: now, StageIndex: &stage,
			PayloadJSON: `{"stageIndex":0,"cohortKey":"lobby","barrierKey":"ready","round":1,"expected":3,"arrived":1,"released":0,"timedOut":0}`,
		},
		{
			StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventBarrier,
			OccurredAt: now, StageIndex: &stage,
			PayloadJSON: `{"stageIndex":0,"cohortKey":"lobby","barrierKey":"ready","round":1,"expected":3,"arrived":2,"released":2,"timedOut":0}`,
		},
		{
			StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventBarrier,
			OccurredAt: now, StageIndex: &stage,
			PayloadJSON: `{"stageIndex":0,"cohortKey":"combat","barrierKey":"go","round":1,"expected":2,"arrived":2,"released":1,"timedOut":1}`,
		},
	} {
		require.NoError(t, db.Create(&event).Error)
	}
	sampler := NewBotLoadMetricSampler(db, botFleetTestClock{now: now})
	require.NoError(t, sampler.SampleSession(context.Background(), sess.ID))

	snap, err := sampler.ProjectStreamSnapshot(context.Background(), sess.ID, nil)
	require.NoError(t, err)
	require.Equal(t, string(model.BotLoadRunRunning), snap.RunState)
	require.False(t, snap.Terminal)
	require.Equal(t, int64(1), snap.LoadCounts["connected"])
	require.Equal(t, int64(1), snap.LoadCounts["connecting"])
	require.Equal(t, int64(1), snap.CommandTotal["sent"])
	require.Equal(t, int64(1), snap.Barrier["waiting"])
	require.Equal(t, int64(4), snap.Barrier["arrived"])
	require.Equal(t, int64(3), snap.Barrier["released"])
	require.Equal(t, int64(1), snap.Barrier["timedOut"])
	require.NotNil(t, snap.Metric)
	require.Equal(t, float64(sess.ID), float64(snap.Run["id"].(uint)))

	// 终态
	completed := model.BotLoadRunCompleted
	verdict := model.BotLoadVerdictPassed
	require.NoError(t, db.Model(sess).Updates(map[string]any{
		"run_state": completed, "verdict": verdict, "status": model.BotStressSessionStopped,
	}).Error)
	snap2, err := sampler.ProjectStreamSnapshot(context.Background(), sess.ID, nil)
	require.NoError(t, err)
	require.True(t, snap2.Terminal)
	require.True(t, snap2.ReportReady)
	require.Equal(t, "completed", snap2.RunState)
}

func TestLoadBotLoadBarrierCounts_AggregatesAppendOnlyScopes(t *testing.T) {
	db := openMetricSamplerDB(t)
	sess, _ := seedMetricSession(t, db)
	stage := 0
	rows := []model.BotLoadRunEvent{
		{
			StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventBarrier,
			OccurredAt: time.Unix(1, 0).UTC(), StageIndex: &stage,
			PayloadJSON: `{"stageIndex":0,"cohortKey":"lobby","barrierKey":"ready","round":1,"expected":3,"arrived":1,"released":0,"timedOut":0}`,
		},
		{
			StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventBarrier,
			OccurredAt: time.Unix(2, 0).UTC(), StageIndex: &stage,
			PayloadJSON: `{"stageIndex":0,"cohortKey":"lobby","barrierKey":"ready","round":1,"expected":3,"arrived":2,"released":1,"timedOut":0}`,
		},
		{
			StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventBarrier,
			OccurredAt: time.Unix(3, 0).UTC(), StageIndex: &stage,
			PayloadJSON: `{"stageIndex":0,"cohortKey":"combat","barrierKey":"go","round":1,"expected":2,"arrived":2,"released":2,"timedOut":0}`,
		},
		{
			StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventBarrier,
			OccurredAt: time.Unix(4, 0).UTC(), StageIndex: &stage,
			PayloadJSON: `{"stageIndex":0,"cohortKey":"boss","barrierKey":"go","round":1,"expected":1,"arrived":0,"released":0,"timedOut":1}`,
		},
	}
	require.NoError(t, db.Create(&rows).Error)

	counts, err := loadBotLoadBarrierCounts(context.Background(), db, sess.ID)
	require.NoError(t, err)
	require.Equal(t, int64(2), counts["waiting"])
	require.Equal(t, int64(4), counts["arrived"])
	require.Equal(t, int64(3), counts["released"])
	require.Equal(t, int64(1), counts["timedOut"])
}
