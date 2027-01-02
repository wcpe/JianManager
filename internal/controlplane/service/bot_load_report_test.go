package service

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestBotLoadReportService_BuildJSONAndCSV(t *testing.T) {
	db := openRunIntentDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.BotLoadMetricSample{}, &model.Bot{}, &model.BotLoadBatch{},
		&model.BotLoadCommandCheckpoint{}, &model.BotLoadActionResult{},
	))
	// 终态 completed
	sess := seedV2Session(t, db, model.BotLoadRunCompleted)
	passed := model.BotLoadVerdictPassed
	maxStable := 10
	require.NoError(t, db.Model(sess).Updates(map[string]any{
		"verdict": passed, "max_stable_bots": maxStable,
	}).Error)
	svc := NewBotLoadReportService(db)

	rep, err := svc.BuildJSON(sess.ID)
	require.NoError(t, err)
	require.Equal(t, sess.ID, rep.Run.ID)
	require.Equal(t, string(model.BotLoadRunCompleted), rep.Run.RunState)
	require.Contains(t, rep.Disclaimer, "bot.chat")

	csvBytes, err := svc.BuildCSV(sess.ID)
	require.NoError(t, err)
	require.True(t, len(csvBytes) > 10)
	require.Contains(t, string(csvBytes), "section,run_uuid,stage_index")
	require.Contains(t, string(csvBytes), sess.UUID)

	// 非终态拒绝
	pending := seedV2Session(t, db, model.BotLoadRunRunning)
	_, err = svc.BuildJSON(pending.ID)
	require.ErrorIs(t, err, ErrBotLoadReportNotReady)
}

func TestBuildBotLoadCapacityReport_AggregatesStagesAndKeepsScaleHonest(t *testing.T) {
	passed := model.BotLoadVerdictPassed
	sess := model.BotStressSession{Verdict: &passed, MaxStableBots: intPointer(5)}
	rows := append(capacityFixtureRows(0, 0, 100), capacityFixtureRows(1, 5, 200)...)
	report := buildBotLoadCapacityReport(sess, rows)

	require.Len(t, report.Stages, 2)
	metric := report.Stages[0].Target["processRssBytes"]
	require.Equal(t, 130.0, *metric.Baseline)
	require.Equal(t, 140.0, *metric.Peak)
	require.Equal(t, 140.0, *metric.P95)
	require.Equal(t, 10.0, *metric.Delta)
	require.Equal(t, 10.0, *metric.SlopePerBot)
	require.False(t, report.TestedScale.ClaimedAs500)
	require.Equal(t, int64(300), *report.Recommended.TargetProcessRssBytes)
	require.Equal(t, int64(64*1024*1024*1024), *report.TargetHostMemory.TotalBytes)
	require.True(t, *report.TargetHostMemory.WithinReserve)

	insufficient := buildBotLoadCapacityReport(sess, capacityFixtureRows(2, 10, 300)[:3])
	require.Nil(t, insufficient.Stages[0].Target["processRssBytes"].Baseline)
	require.Contains(t, insufficient.Stages[0].Unavailable, "processRssBytes:INSUFFICIENT_SAMPLES")
}

func TestBuildBotLoadCapacityReport_DoesNotCalculateSlopeWithoutBotGrowth(t *testing.T) {
	rows := capacityFixtureRows(0, 0, 100)
	for index := range rows {
		rows[index].CountsJSON = capacityFixtureJSON(map[string]any{"connected": 1})
	}
	report := buildBotLoadCapacityReport(model.BotStressSession{}, rows)
	metric := report.Stages[0].Target["processRssBytes"]
	require.Nil(t, metric.SlopePerBot)
	require.Contains(t, report.Stages[0].Unavailable, "processRssBytes:DELTA_BOTS_NOT_POSITIVE")
}

func TestBuildBotLoadCapacityReport_ExecutorSlopeUsesExecutorBots(t *testing.T) {
	rows := capacityFixtureRows(0, 0, 100)
	for index := range rows {
		rows[index].ExecutorJSON = capacityFixtureJSON([]map[string]any{{"nodeId": 1, "activeBots": 1}})
	}
	report := buildBotLoadCapacityReport(model.BotStressSession{}, rows)
	require.NotNil(t, report.Stages[0].Target["processRssBytes"].SlopePerBot)
	require.Nil(t, report.Stages[0].Executors[0].Metrics["activeBots"].SlopePerBot)
	require.Contains(t, report.Stages[0].Executors[0].Unavailable, "activeBots:DELTA_BOTS_NOT_POSITIVE")
}

func TestBuildBotLoadCapacityReport_HidesMaxStableWithoutPassedReserve(t *testing.T) {
	failed := model.BotLoadVerdictFailed
	sess := model.BotStressSession{Verdict: &failed, MaxStableBots: intPointer(5)}
	report := buildBotLoadCapacityReport(sess, capacityFixtureRows(0, 0, 100))
	require.Nil(t, report.TestedScale.MaxStableBots)

	passed := model.BotLoadVerdictPassed
	rows := capacityFixtureRows(0, 0, 100)
	for index := range rows {
		rows[index].TargetLegacyJSON = stringPointer(capacityFixtureJSON(map[string]any{"targetResource": map[string]any{
			"hostMemUsedBytes": 60 * 1024 * 1024 * 1024, "hostMemTotalBytes": 64 * 1024 * 1024 * 1024,
		}}))
	}
	report = buildBotLoadCapacityReport(model.BotStressSession{Verdict: &passed, MaxStableBots: intPointer(5)}, rows)
	require.Nil(t, report.TestedScale.MaxStableBots)
}

func capacityFixtureRows(stage, offset int, rss int) []model.BotLoadMetricSample {
	rows := make([]model.BotLoadMetricSample, 0, 5)
	for index := 0; index < 5; index++ {
		rows = append(rows, model.BotLoadMetricSample{
			SampledAt: time.Date(2026, 7, 27, 0, offset+index, 0, 0, time.UTC), StageIndex: stage,
			CountsJSON:       capacityFixtureJSON(map[string]any{"connected": index + 1}),
			ExecutorJSON:     capacityFixtureJSON([]map[string]any{{"nodeId": 1, "activeBots": index + 1, "botWorkerRssBytes": 10 + index, "eventLoopP95Ms": 2.0, "nodeMemUsedBytes": 20 + index, "nodeMemTotalBytes": 30, "nodeCpuPercent": 3.0, "workerProcessRssBytes": 4 + index, "health": "ready"}}),
			TargetLegacyJSON: stringPointer(capacityFixtureJSON(map[string]any{"targetResource": map[string]any{"processRssBytes": rss + index*10, "heapUsedBytes": 1, "heapMaxBytes": 2, "cpuPercent": 3.0, "uptimeSeconds": 4, "hostMemUsedBytes": 40 * 1024 * 1024 * 1024, "hostMemTotalBytes": 64 * 1024 * 1024 * 1024, "tps": 20.0, "mspt": 50.0, "onlinePlayers": 0}})),
		})
	}
	return rows
}

func capacityFixtureJSON(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func intPointer(value int) *int { return &value }

func stringPointer(value string) *string { return &value }

func TestBotLoadReportService_BuildJSONRejectsNonTerminalAndNonFinalVerdict(t *testing.T) {
	db := openMetricSamplerDB(t)
	svc := NewBotLoadReportService(db)

	running := seedV2Session(t, db, model.BotLoadRunRunning)
	_, err := svc.BuildJSON(running.ID)
	require.ErrorIs(t, err, ErrBotLoadReportNotReady)

	completed := seedV2Session(t, db, model.BotLoadRunCompleted)
	require.NoError(t, db.Model(completed).Update("verdict", nil).Error)
	_, err = svc.BuildJSON(completed.ID)
	require.ErrorIs(t, err, ErrBotLoadReportNotReady)

	pending := model.BotLoadVerdictPending
	require.NoError(t, db.Model(completed).Update("verdict", pending).Error)
	_, err = svc.BuildJSON(completed.ID)
	require.ErrorIs(t, err, ErrBotLoadReportNotReady)

	invalid := model.BotLoadVerdict("unknown")
	require.NoError(t, db.Model(completed).Update("verdict", invalid).Error)
	_, err = svc.BuildJSON(completed.ID)
	require.ErrorIs(t, err, ErrBotLoadReportNotReady)

	passed := model.BotLoadVerdictPassed
	require.NoError(t, db.Model(completed).Update("verdict", passed).Error)
	_, err = svc.BuildJSON(completed.ID)
	require.NoError(t, err)
}

func TestBotLoadReportService_JSONAndCSVAreDeterministicAndContractCompliant(t *testing.T) {
	db := openMetricSamplerDB(t)
	sess, _ := seedMetricSession(t, db)
	base := time.Date(2026, 7, 25, 3, 0, 0, 0, time.UTC)
	startedAt := base
	endedAt := base.Add(10 * time.Second)

	var bots []model.Bot
	require.NoError(t, db.Where("stress_session_id = ?", sess.ID).Order("id ASC").Find(&bots).Error)
	require.Len(t, bots, 2)
	batch := model.BotLoadBatch{
		StressSessionID: sess.ID, ExecutorNodeID: 1, Ordinal: 0, PlannedCount: 2,
		UUID: "00000000-0000-4000-8000-000000000d01", IdempotencyKey: "report-fixture-batch",
		ConnectStartAt: base, ConnectIntervalMS: 500, AcceptedCount: 2, ConnectedCount: 72, State: model.BotLoadBatchStopped,
	}
	require.NoError(t, db.Create(&batch).Error)
	plan, err := encodeBotLoadAllocationPlan(BotLoadAllocationPlan{
		RunID: sess.ID, RunUUID: sess.UUID, TargetBots: 2,
		Allocations: []BotLoadAllocation{{
			BatchID: batch.UUID, Ordinal: 0, ExecutorNodeID: 1,
			ExecutorNodeUUID: "node-metric", ExecutorNodeName: "m",
			PlannedCount: 2, ConnectStartAt: base, ConnectIntervalMS: 500,
			IdempotencyKey: batch.IdempotencyKey,
		}},
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(sess).Updates(map[string]any{
		"allocation_plan": plan, "status": model.BotStressSessionStopped,
		"run_state": model.BotLoadRunCompleted, "verdict": model.BotLoadVerdictPassed,
		"max_stable_bots": 2, "started_at": startedAt, "ended_at": endedAt,
		"current_stage": 0, "verdict_reasons": `[{"key":"online_rate","state":"pass","expected":0.99,"actual":1,"unit":"ratio","message":"含逗号,和\"引号\""}]`,
	}).Error)
	for index := range bots {
		connected := base.Add(750 * time.Millisecond)
		if index == 1 {
			connected = base.Add(1500 * time.Millisecond)
		}
		require.NoError(t, db.Model(&bots[index]).Updates(map[string]any{
			"load_batch_id": batch.ID, "status": model.BotStatusConnected,
			"connected_at": connected, "cohort_key": "combat",
		}).Error)
	}
	planned, sentAt := base.UnixMilli(), base.Add(1200*time.Millisecond).UnixMilli()
	require.NoError(t, db.Model(&model.BotLoadCommandCheckpoint{}).
		Where("stress_session_id = ? AND status = ?", sess.ID, model.BotLoadCommandCheckpointSent).
		Updates(map[string]any{"planned_at_unix_ms": planned, "sent_at_unix_ms": sentAt}).Error)
	require.NoError(t, db.Create(&model.BotLoadCommandCheckpoint{
		StressSessionID: sess.ID, RunUUID: sess.UUID, BotUUID: bots[0].UUID,
		StepID: commandScheduleDefaultStepID, CommandID: "say2", Occurrence: 0,
		Generation: 1, ScheduleRunID: "00000000-0000-4000-8000-000000000d11",
		ActionRunID: "00000000-0000-4000-8000-000000000d12",
		Status:      model.BotLoadCommandCheckpointFailed, ErrorCode: CommandErrorSendFailed,
		EndedAt: ptrTime(base.Add(2 * time.Second)),
	}).Error)
	failureMessage := "失败, \"详情\"\n第二行"
	require.NoError(t, db.Create(&model.BotLoadActionResult{
		StressSessionID: sess.ID, BotID: bots[0].ID, CohortKey: "combat",
		StepID: "step-fail", ActionRunID: "00000000-0000-4000-8000-000000000d13",
		Attempt: 1, Status: model.BotLoadActionFailed, ErrorCode: ActionErrorInternal,
		Message: failureMessage, StartedAt: base.Add(2 * time.Second),
		EndedAt: ptrTime(base.Add(2100 * time.Millisecond)), CorrelationToken: testActionCorrelationToken,
	}).Error)
	require.NoError(t, db.Create(&model.BotLoadActionResult{
		StressSessionID: sess.ID, BotID: bots[0].ID, CohortKey: "combat",
		StepID: "ready-step", ActionRunID: "00000000-0000-4000-8000-000000000d14",
		Attempt: 1, Status: model.BotLoadActionRunning, StartedAt: base.Add(2900 * time.Millisecond),
		CorrelationToken: testActionCorrelationToken,
	}).Error)
	require.NoError(t, db.Create(&model.BotLoadActionResult{
		StressSessionID: sess.ID, BotID: bots[0].ID, CohortKey: "combat",
		StepID: "post-barrier", ActionRunID: "00000000-0000-4000-8000-000000000d15",
		Attempt: 1, Status: model.BotLoadActionRunning, StartedAt: base.Add(3500 * time.Millisecond),
		CorrelationToken: testActionCorrelationToken,
	}).Error)
	stage := 0
	stepID := "ready-step"
	require.NoError(t, db.Create(&model.BotLoadRunEvent{
		StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventBarrier,
		OccurredAt: base.Add(3 * time.Second), StageIndex: &stage, StepID: &stepID,
		PayloadJSON: `{"stageIndex":0,"cohortKey":"combat","barrierKey":"ready","round":1,"expected":1,"arrived":1,"released":1,"timedOut":0,"source":"scenario","state":"released","releaseAt":"2026-07-25T03:00:03Z"}`,
	}).Error)

	svc := NewBotLoadReportService(db)
	rep, err := svc.BuildJSON(sess.ID)
	require.NoError(t, err)
	require.Equal(t, model.BotLoadRunCompleted, model.BotLoadRunState(rep.Run.RunState))
	require.Equal(t, model.BotLoadVerdictPassed, model.BotLoadVerdict(rep.Run.Verdict))
	require.Equal(t, 2, rep.MaxStableBots)
	require.Len(t, rep.Run.Batches, 1)
	require.Equal(t, 2, rep.Run.Batches[0].ConnectedCount)
	require.NotNil(t, rep.Latency.ConnectP50Ms)
	require.InDelta(t, 750, *rep.Latency.ConnectP50Ms, 0.01)
	require.NotNil(t, rep.Latency.ScheduleLagP50Ms)
	require.InDelta(t, 1200, *rep.Latency.ScheduleLagP50Ms, 0.01)
	require.NotNil(t, rep.Latency.BarrierReleaseLagP50Ms)
	require.InDelta(t, 500, *rep.Latency.BarrierReleaseLagP50Ms, 0.01)
	barrier, ok := rep.Barriers["0:ready:1"]
	require.True(t, ok)
	require.Equal(t, 1, barrier.Expected)
	require.Equal(t, 1, barrier.Arrived)
	require.Equal(t, 1, barrier.Released)
	require.NotNil(t, barrier.ReleaseLagP50Ms)
	require.InDelta(t, 500, *barrier.ReleaseLagP50Ms, 0.01)
	command, ok := rep.Commands["say"]
	require.True(t, ok)
	require.Equal(t, 1, command.Sent)
	require.NotNil(t, command.LagP50Ms)
	require.InDelta(t, 1200, *command.LagP50Ms, 0.01)
	require.Equal(t, 2, rep.Failures.Summary[string(BotLoadFailureScenario)])
	var foundFailure bool
	for _, item := range rep.Failures.Items {
		if item.Message == failureMessage {
			foundFailure = true
			require.Equal(t, string(BotLoadFailureScenario), item.Category)
		}
	}
	require.True(t, foundFailure, "报告失败明细应保留原始消息")

	csvOne, err := svc.BuildCSV(sess.ID)
	require.NoError(t, err)
	csvTwo, err := svc.BuildCSV(sess.ID)
	require.NoError(t, err)
	require.True(t, bytes.Equal(csvOne, csvTwo), "同一冻结报告必须生成字节一致的 CSV")
	require.True(t, bytes.HasPrefix(csvOne, []byte{0xEF, 0xBB, 0xBF}), "CSV 必须带 UTF-8 BOM")
	require.Contains(t, string(csvOne), "\r\n")
	require.Equal(t, 1, bytes.Count(csvOne, []byte("section,run_uuid,stage_index")))

	reader := csv.NewReader(strings.NewReader(string(bytes.TrimPrefix(csvOne, []byte{0xEF, 0xBB, 0xBF}))))
	reader.FieldsPerRecord = 30
	records, err := reader.ReadAll()
	require.NoError(t, err)
	require.NotEmpty(t, records)
	require.Equal(t, botLoadReportCSVHeader, records[0])
	sectionOrder := map[string]int{
		"summary": 0, "stage": 1, "verdict_reason": 2, "failure_summary": 3,
		"failure": 4, "executor": 5, "command": 6, "barrier": 7,
		"latency": 8, "legacy": 9, "disclaimer": 10,
	}
	last := -1
	seen := map[string]bool{}
	var sawFailureMessage, summaryCanonical bool
	for _, record := range records[1:] {
		section := record[0]
		order, exists := sectionOrder[section]
		require.True(t, exists, "未知 section: %s", section)
		require.GreaterOrEqual(t, order, last, "section 顺序必须固定: %s", section)
		last = order
		seen[section] = true
		if section == "failure" && strings.HasPrefix(record[4], "ar-") && record[28] == failureMessage {
			sawFailureMessage = true
		}
		if section == "summary" {
			value := record[29]
			require.True(t, json.Valid([]byte(value)))
			require.Less(t, strings.Index(value, `"maxStableBots"`), strings.Index(value, `"run"`),
				"value_json 对象键必须按 code point 升序")
			summaryCanonical = true
		}
	}
	for _, section := range []string{"summary", "stage", "verdict_reason", "failure_summary", "failure", "executor", "command", "barrier", "latency", "disclaimer"} {
		require.True(t, seen[section], "CSV 缺少 section: %s", section)
	}
	require.True(t, sawFailureMessage, "CSV 必须按 RFC4180 保留含逗号/引号/换行的消息")
	require.True(t, summaryCanonical)
	require.Equal(t, "disclaimer", records[len(records)-1][0])
	require.Contains(t, string(csvOne), `"失败, ""详情""`)
}

func TestBuildReportBarriers_CommandReleaseWindowFiltersOutOfWindowLags(t *testing.T) {
	base := time.Date(2026, 7, 25, 5, 0, 0, 0, time.UTC)
	stage := 0
	releaseAt := base.Add(time.Second)
	event := model.BotLoadRunEvent{
		Type: model.BotLoadRunEventBarrier, OccurredAt: releaseAt, StageIndex: &stage,
		PayloadJSON: `{"stageIndex":0,"cohortKey":"lobby","barrierKey":"go","round":1,"expected":2,"arrived":2,"released":1,"timedOut":0,"source":"command","firstCommandId":"say","firstOccurrence":0,"releaseAt":"2026-07-25T05:00:01Z","releaseWindowMs":500}`,
	}
	sentInside := base.Add(1200 * time.Millisecond).UnixMilli()
	sentOutside := base.Add(1700 * time.Millisecond).UnixMilli()
	sentBeforeRelease := base.Add(500 * time.Millisecond).UnixMilli()
	checkpoints := []model.BotLoadCommandCheckpoint{
		{CommandID: "say", Occurrence: 0, Status: model.BotLoadCommandCheckpointSent, SentAtUnixMs: &sentBeforeRelease},
		{CommandID: "say", Occurrence: 0, Status: model.BotLoadCommandCheckpointSent, SentAtUnixMs: &sentInside},
		{CommandID: "say", Occurrence: 0, Status: model.BotLoadCommandCheckpointSent, SentAtUnixMs: &sentOutside},
		{CommandID: "say", Occurrence: 1, Status: model.BotLoadCommandCheckpointSent, SentAtUnixMs: &sentInside},
	}
	barriers, lags := buildReportBarriers(nil, nil, []model.BotLoadRunEvent{event}, checkpoints, nil, nil)
	barrier, ok := barriers["0:go:1"]
	require.True(t, ok)
	require.Equal(t, 1, barrier.Released)
	require.Len(t, lags["0:go:1"], 1, "仅 release window 内的代表 occurrence sent 样本有效")
	require.NotNil(t, barrier.ReleaseLagP50Ms)
	require.InDelta(t, 200, *barrier.ReleaseLagP50Ms, 0.01)
}
