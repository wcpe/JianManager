package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestBotLoadRunCoordinator_RegisterAndCancel(t *testing.T) {
	c := NewBotLoadRunCoordinator(nil)
	ctx, err := c.RegisterStarting(1)
	require.NoError(t, err)
	require.NotNil(t, ctx)
	require.True(t, c.IsActive(1))
	require.Equal(t, 1, c.ActiveCount())

	_, err = c.RegisterStarting(1)
	require.ErrorIs(t, err, ErrBotLoadInvalidState)

	c.Cancel(1)
	require.False(t, c.IsActive(1))
	require.Equal(t, 0, c.ActiveCount())
	// 上下文应已取消
	select {
	case <-ctx.Done():
	default:
		t.Fatal("期望 ctx 已取消")
	}
}

func TestBotLoadRunCoordinator_RequestStopUsesIntent(t *testing.T) {
	db := openRunIntentDB(t)
	intents := NewBotLoadRunIntentService(db)
	sess := seedV2Session(t, db, model.BotLoadRunRunning)
	coord := NewBotLoadRunCoordinator(intents)
	_, err := coord.RegisterStarting(sess.ID)
	require.NoError(t, err)

	require.NoError(t, coord.RequestStop(context.Background(), sess.ID, "test_stop"))
	require.False(t, coord.IsActive(sess.ID))

	reloaded, err := intents.LoadV2Session(context.Background(), sess.ID)
	require.NoError(t, err)
	require.NotNil(t, reloaded.RunState)
	require.Equal(t, model.BotLoadRunStopping, *reloaded.RunState)
}

func startV2CoordinatorHarness(t *testing.T, target int) (*botLoadExecutionHarness, []model.Bot, *BotLoadRunCoordinator) {
	t.Helper()
	h := newBotLoadExecutionHarness(t, []int{target}, target, nil)
	require.NoError(t, h.db.AutoMigrate(&model.BotLoadActionResult{}, &model.BotLoadMetricSample{}))
	runState := model.BotLoadRunRunning
	require.NoError(t, h.db.Model(h.session).Updates(map[string]any{
		"schema_version": 2, "run_state": runState,
	}).Error)
	h.session.SchemaVersion = 2
	h.session.RunState = &runState
	h.service.SetRunIntentService(NewBotLoadRunIntentService(h.db))
	_, err := h.service.Start(context.Background(), h.session.ID, h.token)
	require.NoError(t, err)

	var bots []model.Bot
	require.NoError(t, h.db.Where("stress_session_id = ?", h.session.ID).Order("id ASC").Find(&bots).Error)
	require.Len(t, bots, target)

	coord := NewBotLoadRunCoordinator(NewBotLoadRunIntentService(h.db))
	coord.SetClock(h.clock)
	coord.SetExecution(h.service)
	return h, bots, coord
}

func ingestScenarioComplete(t *testing.T, h *botLoadExecutionHarness, bot model.Bot, index int, status, errorCode string) {
	t.Helper()
	results := NewActionResultService(h.db, h.clock)
	event := &workerpb.BotActionEvent{
		BotUuid: bot.UUID, SessionUuid: h.session.UUID, Generation: bot.DesiredStateGeneration,
		ActionRunId: fmt.Sprintf("00000000-0000-4000-8000-%012d", 900+index),
		StepId:      ScenarioCompleteStepID, Attempt: 1, Status: status,
		CorrelationToken: testActionCorrelationToken, ObservedAtUnixMs: h.clock.Now().UnixMilli(), DurationMs: 1200,
		ErrorCode: errorCode,
	}
	result, err := results.Ingest(context.Background(), h.nodes[0].ID, h.session.UUID, event)
	require.NoError(t, err)
	require.Equal(t, ActionResultApplied, result.Decision, result.Diagnostic)
}

func TestBotLoadRunCoordinator_ScenarioCompletedAutoStopsAndFinalizesWithoutAbort(t *testing.T) {
	h, bots, coord := startV2CoordinatorHarness(t, 2)
	for index, bot := range bots {
		ingestScenarioComplete(t, h, bot, index, "succeeded", "")
	}

	coord.TickOnce(context.Background())
	stopping := loadBotLoadSession(t, h.db, h.session.ID)
	require.NotNil(t, stopping.RunState)
	require.Equal(t, model.BotLoadRunStopping, *stopping.RunState)
	var intent struct {
		Operation string `json:"operation"`
		Reason    string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal([]byte(stopping.LastError), &intent))
	require.Equal(t, "stop", intent.Operation)
	require.Equal(t, "auto:scenario_completed", intent.Reason)
	require.Equal(t, model.BotStressSessionRunning, stopping.Status)

	var actionCount int64
	require.NoError(t, h.db.Model(&model.BotLoadActionResult{}).
		Where("stress_session_id = ?", h.session.ID).Count(&actionCount).Error)
	require.Zero(t, actionCount, "场景完成事件不得污染动作账本")

	require.NoError(t, h.db.Model(&model.Bot{}).
		Where("stress_session_id = ?", h.session.ID).
		Update("status", model.BotStatusStopped).Error)
	coord.TickOnce(context.Background())

	finished := loadBotLoadSession(t, h.db, h.session.ID)
	require.NotNil(t, finished.RunState)
	require.Equal(t, model.BotLoadRunCompleted, *finished.RunState)
	require.NotNil(t, finished.Verdict)
	require.NotEqual(t, model.BotLoadVerdictPending, *finished.Verdict)
	require.NotEqual(t, model.BotLoadVerdictAborted, *finished.Verdict, "auto: 原因不得判为人工中止")
	require.NotNil(t, finished.EndedAt)

	var reportReady int64
	require.NoError(t, h.db.Model(&model.BotLoadRunEvent{}).
		Where("stress_session_id = ? AND type = ?", h.session.ID, model.BotLoadRunEventReportReady).
		Count(&reportReady).Error)
	require.Equal(t, int64(1), reportReady)
	require.NoError(t, persistReportReadyRunEvent(context.Background(), h.db, h.session.ID))
	require.NoError(t, h.db.Model(&model.BotLoadRunEvent{}).
		Where("stress_session_id = ? AND type = ?", h.session.ID, model.BotLoadRunEventReportReady).
		Count(&reportReady).Error)
	require.Equal(t, int64(1), reportReady, "report-ready 必须幂等")
}

func TestBotLoadRunCoordinator_ScenarioFailureRequestsFailedAutoStop(t *testing.T) {
	h, bots, coord := startV2CoordinatorHarness(t, 2)
	ingestScenarioComplete(t, h, bots[0], 0, "succeeded", "")
	ingestScenarioComplete(t, h, bots[1], 1, "failed", ActionErrorTargetNotFound)

	coord.TickOnce(context.Background())
	stopping := loadBotLoadSession(t, h.db, h.session.ID)
	require.NotNil(t, stopping.RunState)
	require.Equal(t, model.BotLoadRunStopping, *stopping.RunState)
	var intent struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal([]byte(stopping.LastError), &intent))
	require.Equal(t, "auto:scenario_failed", intent.Reason)
}

func TestBotLoadRunCoordinator_StoppingConvergesOnlyAfterAllBotsStopped(t *testing.T) {
	h := newBotLoadExecutionHarness(t, []int{2}, 2, nil)
	require.NoError(t, h.db.AutoMigrate(&model.BotLoadActionResult{}, &model.BotLoadMetricSample{}))
	stopping := model.BotLoadRunStopping
	verdict := model.BotLoadVerdictPending
	require.NoError(t, h.db.Model(h.session).Updates(map[string]any{
		"schema_version": 2, "run_state": stopping, "verdict": verdict,
		"last_error": `{"operation":"stop","state":"accepted","reason":"auto:scenario_completed"}`,
		"started_at": time.Now().UTC().Add(-time.Minute),
	}).Error)
	h.service.SetRunIntentService(NewBotLoadRunIntentService(h.db))
	for i := 0; i < 2; i++ {
		require.NoError(t, h.db.Create(&model.Bot{
			UUID:       fmt.Sprintf("00000000-0000-4000-8000-%012d", 950+i),
			InstanceID: h.instance.ID, StressSessionID: &h.session.ID,
			ExecutorNodeID: &h.nodes[0].ID, Name: fmt.Sprintf("load-%03d", i+1),
			Status: model.BotStatusConnected, Config: `{}`, Behavior: "idle",
		}).Error)
	}
	coord := NewBotLoadRunCoordinator(NewBotLoadRunIntentService(h.db))
	coord.SetClock(h.clock)
	coord.SetExecution(h.service)

	coord.TickOnce(context.Background())
	still := loadBotLoadSession(t, h.db, h.session.ID)
	require.NotNil(t, still.RunState)
	require.Equal(t, model.BotLoadRunStopping, *still.RunState, "仍有 Bot 未停时不得提前终态")

	require.NoError(t, h.db.Model(&model.Bot{}).
		Where("stress_session_id = ?", h.session.ID).
		Update("status", model.BotStatusStopped).Error)
	coord.TickOnce(context.Background())
	finished := loadBotLoadSession(t, h.db, h.session.ID)
	require.NotNil(t, finished.RunState)
	require.Equal(t, model.BotLoadRunCompleted, *finished.RunState)
	require.NotNil(t, finished.Verdict)
	require.NotEqual(t, model.BotLoadVerdictPending, *finished.Verdict)
}
