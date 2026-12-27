package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestBotLoadMetricSampler_DerivedMetricsUseObservedAtAndDetailedSemantics(t *testing.T) {
	db := openMetricSamplerDB(t)
	sess, _ := seedMetricSession(t, db)
	base := time.Date(2026, 7, 25, 3, 0, 0, 0, time.UTC)
	observedAt := base.Add(4900 * time.Millisecond)

	batch := model.BotLoadBatch{
		StressSessionID: sess.ID, ExecutorNodeID: 1, Ordinal: 0, PlannedCount: 2,
		UUID: "00000000-0000-4000-8000-000000000b01", IdempotencyKey: "metric-detail-batch",
		ConnectStartAt: base, ConnectIntervalMS: 1000,
	}
	require.NoError(t, db.Create(&batch).Error)
	plan, err := encodeBotLoadAllocationPlan(BotLoadAllocationPlan{
		RunID: sess.ID, RunUUID: sess.UUID, TargetBots: 2,
		Allocations: []BotLoadAllocation{{
			BatchID: batch.UUID, Ordinal: 0, ExecutorNodeID: 1,
			ExecutorNodeUUID: "node-metric", ExecutorNodeName: "m",
			PlannedCount: 2, ConnectStartAt: base, ConnectIntervalMS: 1000,
			IdempotencyKey: batch.IdempotencyKey,
		}},
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(sess).Update("allocation_plan", plan).Error)

	var bots []model.Bot
	require.NoError(t, db.Where("stress_session_id = ?", sess.ID).Order("id ASC").Find(&bots).Error)
	require.Len(t, bots, 2)
	connectedOne := base.Add(time.Second)
	connectedTwo := base.Add(3 * time.Second)
	require.NoError(t, db.Model(&bots[0]).Updates(map[string]any{
		"load_batch_id": batch.ID, "status": model.BotStatusConnected, "connected_at": connectedOne,
	}).Error)
	require.NoError(t, db.Model(&bots[1]).Updates(map[string]any{
		"load_batch_id": batch.ID, "status": model.BotStatusConnected, "connected_at": connectedTwo,
	}).Error)
	bots[0].LoadBatchID, bots[1].LoadBatchID = &batch.ID, &batch.ID
	bots[0].Status, bots[1].Status = model.BotStatusConnected, model.BotStatusConnected
	bots[0].CohortKey, bots[1].CohortKey = "combat", "combat"

	plannedSent, sentAt := base.Add(500*time.Millisecond).UnixMilli(), base.Add(2*time.Second).UnixMilli()
	require.NoError(t, db.Model(&model.BotLoadCommandCheckpoint{}).
		Where("stress_session_id = ? AND status = ?", sess.ID, model.BotLoadCommandCheckpointSent).
		Updates(map[string]any{"planned_at_unix_ms": plannedSent, "sent_at_unix_ms": sentAt}).Error)
	require.NoError(t, db.Create(&model.BotLoadCommandCheckpoint{
		StressSessionID: sess.ID, RunUUID: sess.UUID, BotUUID: bots[0].UUID,
		StepID: commandScheduleDefaultStepID, CommandID: "fail-cmd", Occurrence: 0,
		Generation: 1, ScheduleRunID: "00000000-0000-4000-8000-0000000000b1",
		ActionRunID: "00000000-0000-4000-8000-0000000000b2",
		Status:      model.BotLoadCommandCheckpointFailed, ErrorCode: CommandErrorSendFailed,
		EndedAt: ptrTime(base.Add(time.Second)),
	}).Error)

	require.NoError(t, db.Create(&model.BotLoadActionResult{
		StressSessionID: sess.ID, BotID: bots[0].ID, CohortKey: "combat",
		StepID: "early-fail", ActionRunID: "00000000-0000-4000-8000-0000000000b3",
		Attempt: 1, Status: model.BotLoadActionFailed, ErrorCode: ActionErrorTargetNotFound,
		Message: "目标不存在", StartedAt: base.Add(400 * time.Millisecond),
		EndedAt: ptrTime(base.Add(500 * time.Millisecond)), CorrelationToken: testActionCorrelationToken,
	}).Error)
	// 屏障后的首个动作（每 Bot 一条），用于计算 Scenario release lag。
	require.NoError(t, db.Create(&model.BotLoadActionResult{
		StressSessionID: sess.ID, BotID: bots[0].ID, CohortKey: "combat",
		StepID: "after-barrier", ActionRunID: "00000000-0000-4000-8000-0000000000b4",
		Attempt: 1, Status: model.BotLoadActionRunning, StartedAt: base.Add(3500 * time.Millisecond),
		CorrelationToken: testActionCorrelationToken,
	}).Error)
	require.NoError(t, db.Create(&model.BotLoadActionResult{
		StressSessionID: sess.ID, BotID: bots[1].ID, CohortKey: "combat",
		StepID: "after-barrier", ActionRunID: "00000000-0000-4000-8000-0000000000b5",
		Attempt: 1, Status: model.BotLoadActionRunning, StartedAt: base.Add(4000 * time.Millisecond),
		CorrelationToken: testActionCorrelationToken,
	}).Error)
	// 屏障步骤自身的 running 不得被当作屏障后的动作。
	require.NoError(t, db.Create(&model.BotLoadActionResult{
		StressSessionID: sess.ID, BotID: bots[0].ID, CohortKey: "combat",
		StepID: "ready-step", ActionRunID: "00000000-0000-4000-8000-0000000000b6",
		Attempt: 1, Status: model.BotLoadActionRunning, StartedAt: base.Add(3600 * time.Millisecond),
		CorrelationToken: testActionCorrelationToken,
	}).Error)
	stage := 0
	stepID := "ready-step"
	require.NoError(t, db.Create(&model.BotLoadRunEvent{
		StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventBarrier,
		OccurredAt: base.Add(2500 * time.Millisecond), StageIndex: &stage, StepID: &stepID,
		PayloadJSON: fmt.Sprintf(`{"stageIndex":0,"cohortKey":"combat","barrierKey":"ready","round":1,"expected":2,"arrived":2,"released":2,"timedOut":0,"source":"scenario","state":"released","releaseAt":%q}`,
			base.Add(3000*time.Millisecond).Format(time.RFC3339Nano)),
	}).Error)

	sampler := NewBotLoadMetricSampler(db, botFleetTestClock{now: observedAt})
	require.NoError(t, sampler.SampleSession(context.Background(), sess.ID))

	var row model.BotLoadMetricSample
	require.NoError(t, db.Where("stress_session_id = ?", sess.ID).First(&row).Error)
	require.Equal(t, base, row.SampledAt.UTC(), "样本时间应截断到 5s 桶")

	var latency map[string]*float64
	require.NoError(t, json.Unmarshal([]byte(row.LatencyJSON), &latency))
	require.NotNil(t, latency["connectP50Ms"])
	require.InDelta(t, 1000, *latency["connectP50Ms"], 0.01)
	require.NotNil(t, latency["connectP95Ms"])
	require.InDelta(t, 2000, *latency["connectP95Ms"], 0.01)
	require.NotNil(t, latency["scheduleLagP50Ms"])
	require.InDelta(t, 1500, *latency["scheduleLagP50Ms"], 0.01)
	require.NotNil(t, latency["barrierReleaseLagP50Ms"])
	require.InDelta(t, 500, *latency["barrierReleaseLagP50Ms"], 0.01)
	require.NotNil(t, latency["barrierReleaseLagP95Ms"])
	require.InDelta(t, 1000, *latency["barrierReleaseLagP95Ms"], 0.01)

	var barrier map[string]int64
	require.NoError(t, json.Unmarshal([]byte(row.BarrierJSON), &barrier))
	require.Equal(t, int64(2), barrier["expected"])
	require.Equal(t, int64(0), barrier["waiting"])
	require.Equal(t, int64(2), barrier["arrived"])
	require.Equal(t, int64(2), barrier["released"])
	require.Equal(t, int64(0), barrier["timedOut"])

	var errorsByCode map[string]int64
	require.NoError(t, json.Unmarshal([]byte(row.ErrorsJSON), &errorsByCode))
	require.Equal(t, int64(1), errorsByCode[ActionErrorTargetNotFound])
	require.Equal(t, int64(1), errorsByCode[CommandErrorSendFailed])
}

func TestBotLoadMetricSampler_MissingLatencyAndBarrierRemainNullAndEmpty(t *testing.T) {
	db := openMetricSamplerDB(t)
	sess, _ := seedMetricSession(t, db)
	observedAt := time.Date(2026, 7, 25, 3, 0, 7, 0, time.UTC)
	sampler := NewBotLoadMetricSampler(db, botFleetTestClock{now: observedAt})
	require.NoError(t, sampler.SampleSession(context.Background(), sess.ID))

	var row model.BotLoadMetricSample
	require.NoError(t, db.Where("stress_session_id = ?", sess.ID).First(&row).Error)
	require.Equal(t, "{}", row.BarrierJSON)
	require.Equal(t, "{}", row.ErrorsJSON)
	var latency map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.LatencyJSON), &latency))
	for _, key := range []string{
		"connectP50Ms", "connectP95Ms", "connectP99Ms",
		"scheduleLagP50Ms", "scheduleLagP95Ms", "scheduleLagP99Ms",
		"barrierReleaseLagP50Ms", "barrierReleaseLagP95Ms", "barrierReleaseLagP99Ms",
	} {
		value, exists := latency[key]
		require.True(t, exists, "缺失指标字段必须保留为 null: %s", key)
		require.Nil(t, value, "无样本字段必须为 null: %s", key)
	}
}

func TestMetricBarrierState_IgnoresCheckpointSentBeforeReleaseAt(t *testing.T) {
	base := time.Date(2026, 7, 25, 5, 0, 0, 0, time.UTC)
	stage := 0
	events := []model.BotLoadRunEvent{{
		Type: model.BotLoadRunEventBarrier, OccurredAt: base.Add(2 * time.Second), StageIndex: &stage,
		PayloadJSON: `{"stageIndex":0,"barrierKey":"go","round":1,"expected":2,"arrived":2,"released":1,"timedOut":0,"source":"command","firstCommandId":"say","firstOccurrence":0,"releaseAt":"2026-07-25T05:00:01Z","releaseWindowMs":500}`,
	}}
	sentBefore := base.Add(500 * time.Millisecond).UnixMilli()
	sentAfter := base.Add(1250 * time.Millisecond).UnixMilli()
	checkpoints := []model.BotLoadCommandCheckpoint{
		{CommandID: "say", Occurrence: 0, Status: model.BotLoadCommandCheckpointSent, SentAtUnixMs: &sentBefore},
		{CommandID: "say", Occurrence: 0, Status: model.BotLoadCommandCheckpointSent, SentAtUnixMs: &sentAfter},
	}

	counts, lags := metricBarrierState(events, checkpoints, nil, map[uint]string{}, 0, base.Add(3*time.Second))
	require.Equal(t, int64(1), counts["released"])
	require.Len(t, lags, 1)
	require.InDelta(t, 250, lags[0], 0.01)
}
