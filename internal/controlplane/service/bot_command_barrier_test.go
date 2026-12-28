package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/proto/workerpb"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const commandBarrierTestSchedule = `{"commands":[{"id":"say-ready","atMs":0,"command":"/say ready {{botName}} {{botOrdinal}}"},{"id":"say-late","atMs":500,"command":"/say late"}],"durationMs":3000,"jitterMs":100}`

func TestValidateCommandScheduleBarrierProfile(t *testing.T) {
	profile := &BotLoadProfile{Type: "spike", Spike: &BotLoadProfileSpike{
		Type: "spike", TargetBots: 2, ConnectWindowSeconds: 10, HoldSeconds: 30,
		Barrier: &BotLoadProfileSpikeBarrier{Key: "ready", ReleaseWindowMS: 3000},
	}}
	valid := `{"commands":[{"id":"late","atMs":500,"command":"/say late"},{"id":"first","atMs":0,"command":"/say first"},{"id":"second","atMs":0,"command":"/say second"}],"durationMs":3000}`
	first, err := ValidateCommandScheduleBarrierProfile(profile, valid)
	require.NoError(t, err)
	require.NotNil(t, first)
	require.Equal(t, "first", first.CommandID)
	require.Equal(t, 0, first.Occurrence)

	_, err = ValidateCommandScheduleBarrierProfile(profile, `{"commands":[{"id":"late","atMs":500,"command":"/say late"}],"durationMs":3000}`)
	require.ErrorIs(t, err, ErrBotLoadProfileInvalid)

	req := CreateBotStressSessionRequest{
		Count:           2,
		CommandSchedule: json.RawMessage(`{"commands":[{"id":"late","atMs":500,"command":"/say late"}],"durationMs":3000}`),
		LoadProfile:     json.RawMessage(`{"type":"spike","targetBots":2,"connectWindowSeconds":10,"holdSeconds":30,"barrier":{"key":"ready","releaseWindowMs":3000}}`),
	}
	_, _, _, _, _, err = normalizeStressSessionV2Payload(req, `{"server":"127.0.0.1","port":25565,"auth":"offline"}`, "", true)
	require.ErrorIs(t, err, ErrBotLoadProfileInvalid)

	_, _, _, _, _, _, err = (&BotLoadTemplateService{}).normalizeInput(BotLoadTemplateInput{
		Name:            "bad-barrier",
		CommandSchedule: req.CommandSchedule,
		LoadProfile:     req.LoadProfile,
	})
	require.ErrorIs(t, err, ErrBotLoadProfileInvalid)
}

func TestCommandBarrierReleaseAllPreparedAndWindowSent(t *testing.T) {
	h, session, bots := startCommandBarrierHarness(t, 2, 3000)
	ctx := context.Background()
	markCommandBarrierBotsConnected(t, h, bots)

	status, err := h.service.advanceCommandBarrier(ctx, session)
	require.NoError(t, err)
	require.True(t, status.Active)
	require.Len(t, h.dispatcher.ScheduleCalls(), 1)
	applyCall := h.dispatcher.ScheduleCalls()[0]
	requireBotScheduleOrdinals(t, session, h.dispatcher.ScheduleCalls())
	require.Len(t, applyCall.request.Items, 2)
	for _, item := range applyCall.request.Items {
		require.Equal(t, "barrier", item.StartMode)
		require.Equal(t, "ready", item.BarrierKey)
		require.Zero(t, item.ScheduleStartAtUnixMs)
	}
	require.Len(t, h.dispatcher.ReleaseCalls(), 1)
	require.Len(t, h.dispatcher.ReleaseCalls()[0].request.Items, 2)

	events := loadCommandBarrierTestEvents(t, h, session.ID)
	require.Equal(t, []string{
		barrierEventStatePreparing,
		barrierEventStateDecision,
		barrierEventStateReleaseDispatched,
		barrierEventStateReleaseAccepted,
	}, commandBarrierStates(events))
	decision := events[1]
	require.Equal(t, barrierEventSourceCommand, decision.Source)
	require.Equal(t, barrierEventDecisionRelease, decision.Decision)
	require.Equal(t, "say-ready", decision.FirstCommandID)
	require.Equal(t, 0, decision.FirstOccurrence)
	require.Equal(t, 2, decision.Expected)
	releaseAt := parseBarrierEventTime(decision.ReleaseAt)
	require.False(t, releaseAt.IsZero())
	require.Equal(t, h.clock.Now().Add(2*time.Second).UTC(), releaseAt)
	require.Equal(t, releaseAt.UnixMilli(), h.dispatcher.ReleaseCalls()[0].request.Items[0].ReleaseAtUnixMs)

	var checkpoints []model.BotLoadCommandCheckpoint
	require.NoError(t, h.db.Where("run_uuid = ? AND step_id = ?", session.UUID, commandScheduleDefaultStepID).
		Order("bot_uuid ASC, occurrence ASC").Find(&checkpoints).Error)
	require.NotEmpty(t, checkpoints)
	for _, checkpoint := range checkpoints {
		require.Equal(t, model.BotLoadCommandCheckpointScheduled, checkpoint.Status)
		require.NotNil(t, checkpoint.PlannedAtUnixMs)
	}
	// 屏障释放后冻结的计划时间必须与 Worker 的排序、单调和 deadline 夹取一致。
	expectedPlanned := make(map[string]int64, len(checkpoints))
	for _, item := range applyCall.request.Items {
		plan := &CommandSchedulePlan{}
		for _, occ := range item.Plan.Occurrences {
			plan.Occurrences = append(plan.Occurrences, CommandScheduleOccurrence{
				CommandID: occ.CommandId, Occurrence: int(occ.Occurrence),
				BaseAtMS: occ.BaseAtMs, JitterOffsetMS: occ.JitterOffsetMs,
			})
		}
		for key, at := range commandSchedulePlannedTimes(plan, releaseAt.UnixMilli(), item.RunDeadlineUnixMs) {
			expectedPlanned[item.BotUuid+"\x00"+key] = at
		}
	}
	for _, checkpoint := range checkpoints {
		key := checkpoint.BotUUID + "\x00" + commandOccurrenceKey(checkpoint.CommandID, checkpoint.Occurrence)
		require.Equal(t, expectedPlanned[key], *checkpoint.PlannedAtUnixMs, key)
	}
	// 重放不得覆盖已冻结的计划时间。
	first := checkpoints[0]
	require.NoError(t, NewBotLoadCommandCheckpointService(h.db).SetPlannedTimes(ctx, session.UUID, first.BotUUID,
		commandScheduleDefaultStepID, first.ScheduleRunID, map[string]int64{commandOccurrenceKey(first.CommandID, first.Occurrence): 1}))
	var reloaded model.BotLoadCommandCheckpoint
	require.NoError(t, h.db.First(&reloaded, first.ID).Error)
	require.Equal(t, *first.PlannedAtUnixMs, *reloaded.PlannedAtUnixMs)

	sentAt := releaseAt.Add(500 * time.Millisecond).UnixMilli()
	checkpointService := NewBotLoadCommandCheckpointService(h.db)
	for _, bot := range bots {
		require.NoError(t, checkpointService.MarkSent(ctx, session.UUID, bot.UUID,
			commandScheduleDefaultStepID, "say-ready", 0, 1, sentAt))
	}
	h.clock.Advance(releaseAt.Sub(h.clock.Now()) + 3500*time.Millisecond)
	status, err = h.service.advanceCommandBarrier(ctx, session)
	require.NoError(t, err)
	require.False(t, status.Active)

	events = loadCommandBarrierTestEvents(t, h, session.ID)
	terminal := events[len(events)-1]
	require.Equal(t, barrierEventStateReleased, terminal.State)
	require.Equal(t, 2, terminal.Expected)
	require.Equal(t, 2, terminal.Arrived)
	require.Equal(t, 2, terminal.Released)
	require.Zero(t, terminal.TimedOut)

	require.NoError(t, h.db.Where("run_uuid = ? AND step_id = ?", session.UUID, commandScheduleDefaultStepID).Find(&checkpoints).Error)
	eventRows := loadCommandBarrierTestEventRows(t, h, session.ID)
	counts, lags := metricBarrierState(eventRows, checkpoints, nil, map[uint]string{}, 0, h.clock.Now())
	require.Equal(t, int64(2), counts["released"])
	require.Equal(t, int64(0), counts["timedOut"])
	require.Len(t, lags, 2)
	for _, lag := range lags {
		require.InDelta(t, 500, lag, 0.001)
	}
}

func TestCommandBarrierPrepareDeadlineReleasesPreparedSubset(t *testing.T) {
	h, session, bots := startCommandBarrierHarness(t, 2, 3000)
	ctx := context.Background()
	require.NoError(t, h.db.Model(&model.Bot{}).Where("id = ?", bots[0].ID).
		Update("status", model.BotStatusConnected).Error)

	status, err := h.service.advanceCommandBarrier(ctx, session)
	require.NoError(t, err)
	require.True(t, status.Active)
	require.Len(t, h.dispatcher.ScheduleCalls(), 1)
	require.Len(t, h.dispatcher.ScheduleCalls()[0].request.Items, 1)
	require.Equal(t, bots[0].UUID, h.dispatcher.ScheduleCalls()[0].request.Items[0].BotUuid)

	h.clock.Advance(70 * time.Second)
	status, err = h.service.advanceCommandBarrier(ctx, session)
	require.NoError(t, err)
	require.True(t, status.Active)
	require.Len(t, h.dispatcher.ReleaseCalls(), 1)
	require.Len(t, h.dispatcher.ReleaseCalls()[0].request.Items, 1)

	events := loadCommandBarrierTestEvents(t, h, session.ID)
	require.Contains(t, commandBarrierStates(events), barrierEventStateTimedOut)
	var timedOut *botLoadCommandBarrierPayload
	for index := range events {
		if events[index].State == barrierEventStateTimedOut {
			timedOut = &events[index]
			break
		}
	}
	require.NotNil(t, timedOut)
	require.Equal(t, []string{bots[1].UUID}, timedOut.AffectedBotUUIDs)
	require.Equal(t, 0, *timedOut.ChunkIndex)
	require.Equal(t, 1, *timedOut.ChunkCount)
	require.Equal(t, botCommandBarrierReasonDeadline, timedOut.Reason)

	var decision *botLoadCommandBarrierPayload
	for index := range events {
		if events[index].State == barrierEventStateDecision {
			decision = &events[index]
			break
		}
	}
	require.NotNil(t, decision)
	releaseAt := parseBarrierEventTime(decision.ReleaseAt)
	require.NoError(t, NewBotLoadCommandCheckpointService(h.db).MarkSent(ctx, session.UUID, bots[0].UUID,
		commandScheduleDefaultStepID, "say-ready", 0, 1, releaseAt.Add(100*time.Millisecond).UnixMilli()))
	h.clock.Advance(releaseAt.Sub(h.clock.Now()) + 3100*time.Millisecond)
	status, err = h.service.advanceCommandBarrier(ctx, session)
	require.NoError(t, err)
	require.False(t, status.Active)

	events = loadCommandBarrierTestEvents(t, h, session.ID)
	terminal := events[len(events)-1]
	require.Equal(t, barrierEventStateReleased, terminal.State)
	require.Equal(t, 1, terminal.Released)
	require.Equal(t, 1, terminal.TimedOut)
}

func TestCommandBarrierReleaseRejectsDuplicateBotReceipt(t *testing.T) {
	h, session, bots := startCommandBarrierHarness(t, 2, 3000)
	markCommandBarrierBotsConnected(t, h, bots)
	h.dispatcher.releaseHandler = func(_ string, req *workerpb.ReleaseBotCommandSchedulesRequest) (*workerpb.ReleaseBotCommandSchedulesResponse, error) {
		item := req.Items[0]
		return &workerpb.ReleaseBotCommandSchedulesResponse{Results: []*workerpb.ReleaseBotCommandScheduleItemResult{
			{BotUuid: item.BotUuid, ScheduleRunId: item.ScheduleRunId, Disposition: "accepted"},
			{BotUuid: item.BotUuid, ScheduleRunId: item.ScheduleRunId, Disposition: "accepted"},
		}}, nil
	}
	status, err := h.service.advanceCommandBarrier(context.Background(), session)
	require.NoError(t, err)
	require.True(t, status.Failed)
	events := loadCommandBarrierTestEvents(t, h, session.ID)
	require.Contains(t, commandBarrierStates(events), barrierEventStateFailed)
}

func TestCommandBarrierReleaseFailureStaysFailedAfterWindow(t *testing.T) {
	for _, cause := range []string{"rpc", "missing", "wrong-schedule"} {
		t.Run(cause, func(t *testing.T) {
			h, session, bots := startCommandBarrierHarness(t, 2, 3000)
			markCommandBarrierBotsConnected(t, h, bots)
			calls := 0
			h.dispatcher.releaseHandler = func(_ string, req *workerpb.ReleaseBotCommandSchedulesRequest) (*workerpb.ReleaseBotCommandSchedulesResponse, error) {
				calls++
				if cause == "rpc" {
					return nil, fmt.Errorf("模拟 release 失败")
				}
				resp := &workerpb.ReleaseBotCommandSchedulesResponse{RequestId: req.RequestId}
				if cause == "wrong-schedule" {
					for _, item := range req.Items {
						resp.Results = append(resp.Results, &workerpb.ReleaseBotCommandScheduleItemResult{
							BotUuid: item.BotUuid, ScheduleRunId: "other", Disposition: "accepted",
						})
					}
				}
				return resp, nil
			}
			for range 2 {
				state, err := h.service.advanceCommandBarrier(t.Context(), session)
				require.NoError(t, err)
				require.True(t, state.Failed)
				h.clock.Advance(10 * time.Second)
			}
			require.Equal(t, 1, calls)
			states := commandBarrierStates(loadCommandBarrierTestEvents(t, h, session.ID))
			require.Contains(t, states, barrierEventStateFailed)
			require.NotContains(t, states, barrierEventStateReleased)
		})
	}
}

func TestCommandBarrierReleaseAtRunDeadlineFailsWithoutRelease(t *testing.T) {
	h, session, bots := startCommandBarrierHarness(t, 2, 3000)
	ctx := context.Background()
	startedAt := h.clock.Now().Add(-99 * time.Second).UTC()
	require.NoError(t, h.db.Model(&model.BotStressSession{}).Where("id = ?", session.ID).
		Update("started_at", startedAt).Error)
	session.StartedAt = &startedAt

	status, err := h.service.advanceCommandBarrier(ctx, session)
	require.NoError(t, err)
	require.True(t, status.Failed)
	require.Empty(t, h.dispatcher.ReleaseCalls())

	events := loadCommandBarrierTestEvents(t, h, session.ID)
	require.Contains(t, commandBarrierStates(events), barrierEventStateDecision)
	var decision *botLoadCommandBarrierPayload
	var timedOut []botLoadCommandBarrierPayload
	for index := range events {
		switch events[index].State {
		case barrierEventStateDecision:
			decision = &events[index]
		case barrierEventStateTimedOut:
			timedOut = append(timedOut, events[index])
		}
	}
	require.NotNil(t, decision)
	require.Equal(t, barrierEventDecisionFail, decision.Decision)
	require.Equal(t, botCommandBarrierReasonReleaseDeadline, decision.Reason)
	require.Empty(t, decision.ReleaseAt)
	require.Len(t, timedOut, 1)
	require.ElementsMatch(t, []string{bots[0].UUID, bots[1].UUID}, timedOut[0].AffectedBotUUIDs)
}

func TestCommandBarrierCancellationWritesAffectedChunks(t *testing.T) {
	h, session, bots := startCommandBarrierHarness(t, 2, 3000)
	ctx := context.Background()
	markCommandBarrierBotsConnected(t, h, bots)
	status, err := h.service.advanceCommandBarrier(ctx, session)
	require.NoError(t, err)
	require.True(t, status.Active)

	require.NoError(t, h.service.cancelCommandBarrier(ctx, session, "manual_cancel"))
	events := loadCommandBarrierTestEvents(t, h, session.ID)
	require.Equal(t, barrierEventStateCancelled, events[len(events)-1].State)
	cancelled := events[len(events)-1]
	require.ElementsMatch(t, []string{bots[0].UUID, bots[1].UUID}, cancelled.AffectedBotUUIDs)
	require.Equal(t, 0, *cancelled.ChunkIndex)
	require.Equal(t, 1, *cancelled.ChunkCount)
	require.Equal(t, "manual_cancel", cancelled.Reason)
	require.NotEmpty(t, cancelled.ReleaseAt)
}

func startCommandBarrierHarness(t *testing.T, target int, releaseWindowMS int) (*botLoadExecutionHarness, *model.BotStressSession, []model.Bot) {
	t.Helper()
	h := newBotLoadExecutionHarness(t, []int{target}, target, nil)
	profile := BotLoadProfile{Type: "spike", Spike: &BotLoadProfileSpike{
		Type: "spike", TargetBots: target, ConnectWindowSeconds: 10, HoldSeconds: 30,
		Barrier: &BotLoadProfileSpikeBarrier{Key: "ready", ReleaseWindowMS: releaseWindowMS},
	}}
	profileJSON, err := EncodeJSON(profile)
	require.NoError(t, err)
	runState := model.BotLoadRunRunning
	verdict := model.BotLoadVerdictPending
	stage := 0
	maxStable := 0
	require.NoError(t, h.db.Model(h.session).Updates(map[string]any{
		"schema_version":        2,
		"run_state":             runState,
		"verdict":               verdict,
		"current_stage":         stage,
		"max_stable_bots":       maxStable,
		"command_schedule_snap": commandBarrierTestSchedule,
		"load_profile":          profileJSON,
	}).Error)
	_, err = h.service.Start(context.Background(), h.session.ID, h.token)
	require.NoError(t, err)
	session := loadBotLoadSession(t, h.db, h.session.ID)
	var bots []model.Bot
	require.NoError(t, h.db.Where("stress_session_id = ?", session.ID).Order("uuid ASC").Find(&bots).Error)
	require.Len(t, bots, target)
	return h, &session, bots
}

func markCommandBarrierBotsConnected(t *testing.T, h *botLoadExecutionHarness, bots []model.Bot) {
	t.Helper()
	for _, bot := range bots {
		require.NoError(t, h.db.Model(&model.Bot{}).Where("id = ?", bot.ID).
			Update("status", model.BotStatusConnected).Error)
	}
}

func loadCommandBarrierTestEvents(t *testing.T, h *botLoadExecutionHarness, sessionID uint) []botLoadCommandBarrierPayload {
	t.Helper()
	rows := loadCommandBarrierTestEventRows(t, h, sessionID)
	out := make([]botLoadCommandBarrierPayload, 0, len(rows))
	for _, row := range rows {
		var payload botLoadCommandBarrierPayload
		require.NoError(t, json.Unmarshal([]byte(row.PayloadJSON), &payload))
		out = append(out, payload)
	}
	return out
}

func loadCommandBarrierTestEventRows(t *testing.T, h *botLoadExecutionHarness, sessionID uint) []model.BotLoadRunEvent {
	t.Helper()
	var rows []model.BotLoadRunEvent
	require.NoError(t, h.db.Where("stress_session_id = ? AND type = ? AND step_id = ?",
		sessionID, model.BotLoadRunEventBarrier, commandScheduleDefaultStepID).
		Order("id ASC").Find(&rows).Error)
	return rows
}

func commandBarrierStates(events []botLoadCommandBarrierPayload) []string {
	states := make([]string, 0, len(events))
	for _, event := range events {
		states = append(states, event.State)
	}
	return states
}
