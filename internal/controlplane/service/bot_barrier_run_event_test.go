package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type decodedBarrierRunEvent struct {
	row     model.BotLoadRunEvent
	payload map[string]any
}

func decodedBarrierEvents(t *testing.T, h *botActionResultHarness) []decodedBarrierRunEvent {
	t.Helper()
	var rows []model.BotLoadRunEvent
	require.NoError(t, h.db.Where(
		"stress_session_id = ? AND type = ?", h.session.ID, model.BotLoadRunEventBarrier,
	).Order("id ASC").Find(&rows).Error)
	out := make([]decodedBarrierRunEvent, 0, len(rows))
	for _, row := range rows {
		payload := decodeJSONMap(row.PayloadJSON)
		require.NotEmpty(t, payload)
		out = append(out, decodedBarrierRunEvent{row: row, payload: payload})
	}
	return out
}

func barrierEventStates(events []decodedBarrierRunEvent) []string {
	states := make([]string, 0, len(events))
	for _, event := range events {
		states = append(states, barrierPayloadString(event.payload, "state"))
	}
	return states
}

func barrierEventAffected(event decodedBarrierRunEvent) []string {
	raw, _ := event.payload["affectedBotUuids"].([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if value, ok := item.(string); ok {
			out = append(out, value)
		}
	}
	return out
}

func requireBarrierEventSharedFields(t *testing.T, event decodedBarrierRunEvent, source string) {
	t.Helper()
	require.Equal(t, source, barrierPayloadString(event.payload, "source"))
	require.Equal(t, 0, int(int64Value(event.payload["stageIndex"])))
	require.NotNil(t, event.row.StageIndex)
	require.Equal(t, 0, *event.row.StageIndex)
	require.NotEmpty(t, barrierPayloadString(event.payload, "barrierKey"))
	require.Greater(t, int64Value(event.payload["round"]), int64(0))
	if source == barrierEventSourceScenario {
		require.NotEmpty(t, barrierPayloadString(event.payload, "scenarioDeadlineAt"))
		_, hasPrepare := event.payload["prepareDeadlineAt"]
		_, hasWindow := event.payload["releaseWindowMs"]
		_, hasCommand := event.payload["firstCommandId"]
		require.False(t, hasPrepare)
		require.False(t, hasWindow)
		require.False(t, hasCommand)
	}
}

func requireNoAffectedFields(t *testing.T, event decodedBarrierRunEvent) {
	t.Helper()
	_, hasAffected := event.payload["affectedBotUuids"]
	_, hasChunkIndex := event.payload["chunkIndex"]
	_, hasChunkCount := event.payload["chunkCount"]
	require.False(t, hasAffected, "非 timed_out/cancelled 状态不得携带 affectedBotUuids")
	require.False(t, hasChunkIndex)
	require.False(t, hasChunkCount)
}

func TestBarrierRunEventRecorder_ReleaseLifecycleIsIdempotentAndDoesNotInflateReleased(t *testing.T) {
	h := newBotActionResultHarness(t)
	recorder := newBarrierRunEventRecorder(h.db)
	require.NotNil(t, recorder)
	scope := BarrierScope{
		RunID: h.session.UUID, StageIndex: 0, CohortKey: "combat", BarrierKey: "ready", Round: 1,
	}
	now := h.now
	deadline := now.Add(time.Minute)
	expected := []string{"bot-a", "bot-b"}
	preparing := BarrierSnapshot{
		Expected: 2, Arrived: 0, ExpectedBotUUIDs: expected,
		Deadline: deadline, Pending: 2, TimeoutPolicy: "fail",
	}
	require.NoError(t, recorder.Prepare(
		context.Background(), h.session.ID, h.session.UUID, "barrier-step", scope, preparing, true, now,
	))
	require.NoError(t, recorder.Prepare(
		context.Background(), h.session.ID, h.session.UUID, "barrier-step", scope, preparing, true, now,
	))
	events := decodedBarrierEvents(t, h)
	require.Len(t, events, 1)
	require.Equal(t, barrierEventStatePreparing, barrierPayloadString(events[0].payload, "state"))
	require.Equal(t, 2, int(int64Value(events[0].payload["expected"])))
	require.Equal(t, 0, int(int64Value(events[0].payload["arrived"])))
	require.Equal(t, 0, int(int64Value(events[0].payload["released"])))
	require.Equal(t, 0, int(int64Value(events[0].payload["timedOut"])))
	require.Equal(t, "barrier-step", pointerString(events[0].row.StepID))
	requireBarrierEventSharedFields(t, events[0], barrierEventSourceScenario)
	requireNoAffectedFields(t, events[0])
	_, hasDecided := events[0].payload["decidedAt"]
	require.False(t, hasDecided)

	arrivedOne := BarrierSnapshot{
		Expected: 2, Arrived: 1, ExpectedBotUUIDs: expected, ArrivedBotUUIDs: []string{"bot-a"},
		Deadline: deadline, Pending: 1, TimeoutPolicy: "fail",
	}
	require.NoError(t, recorder.ObserveArrival(
		context.Background(), scope, BarrierResult{Decision: BarrierWaiting, Expected: 2, Arrived: 1},
		arrivedOne, true, now.Add(time.Second),
	))
	require.Len(t, decodedBarrierEvents(t, h), 1)

	releaseAt := now.Add(1500 * time.Millisecond)
	arrivedAll := BarrierSnapshot{
		Expected: 2, Arrived: 2, ExpectedBotUUIDs: expected, ArrivedBotUUIDs: expected,
		Deadline: deadline, Pending: 2, ReleaseAtUnixMS: releaseAt.UnixMilli(),
		SignalType: barrierSignalTypeRelease, TimeoutPolicy: "fail",
	}
	releasedResult := BarrierResult{
		Decision: BarrierReleased, Expected: 2, Arrived: 2,
		Release: &BarrierRelease{
			Round: 1, SignalType: barrierSignalTypeRelease, ReleaseAtUnixMS: releaseAt.UnixMilli(),
		},
	}
	require.NoError(t, recorder.ObserveArrival(
		context.Background(), scope, releasedResult, arrivedAll, true, now.Add(2*time.Second),
	))
	require.NoError(t, recorder.ObserveArrival(
		context.Background(), scope, releasedResult, arrivedAll, true, now.Add(2*time.Second),
	))
	events = decodedBarrierEvents(t, h)
	require.Equal(t, []string{barrierEventStatePreparing, barrierEventStateDecision}, barrierEventStates(events))
	decision := events[1]
	require.Equal(t, barrierEventDecisionRelease, barrierPayloadString(decision.payload, "decision"))
	require.NotEmpty(t, barrierPayloadString(decision.payload, "decidedAt"))
	require.Equal(t, releaseAt, parseBarrierEventTime(barrierPayloadString(decision.payload, "releaseAt")))
	require.Equal(t, 0, int(int64Value(decision.payload["released"])),
		"decision 尚未执行发送，不得提前累计 released")
	requireNoAffectedFields(t, decision)
	_, hasReason := decision.payload["reason"]
	require.False(t, hasReason)

	dispatchedSnapshot := arrivedAll
	dispatchedSnapshot.Pending = 2
	require.NoError(t, recorder.ObserveReleaseDispatched(
		context.Background(), scope, dispatchedSnapshot, true, now.Add(2100*time.Millisecond),
	))
	require.NoError(t, recorder.ObserveReleaseDispatched(
		context.Background(), scope, dispatchedSnapshot, true, now.Add(2100*time.Millisecond),
	))
	acceptedSnapshot := dispatchedSnapshot
	acceptedSnapshot.Pending = 0
	require.NoError(t, recorder.ObserveReleaseAccepted(
		context.Background(), scope, acceptedSnapshot, true, now.Add(2200*time.Millisecond),
	))
	require.NoError(t, recorder.ObserveReleaseAccepted(
		context.Background(), scope, acceptedSnapshot, true, now.Add(2200*time.Millisecond),
	))
	events = decodedBarrierEvents(t, h)
	require.Equal(t, []string{
		barrierEventStatePreparing, barrierEventStateDecision,
		barrierEventStateReleaseDispatched, barrierEventStateReleaseAccepted,
	}, barrierEventStates(events))
	for _, event := range events[2:] {
		require.Equal(t, 0, int(int64Value(event.payload["released"])),
			"dispatched/accepted 不得增加 released")
		require.Equal(t, releaseAt, parseBarrierEventTime(barrierPayloadString(event.payload, "releaseAt")))
		require.NotEmpty(t, barrierPayloadString(event.payload, "decidedAt"))
		requireNoAffectedFields(t, event)
	}

	require.NoError(t, recorder.ObserveActionTerminal(
		context.Background(), scope, "bot-a", string(model.BotLoadActionSucceeded), "",
		acceptedSnapshot, true, now.Add(3*time.Second),
	))
	require.Len(t, decodedBarrierEvents(t, h), 4, "仍有到达 Bot 未终态，不写 released 终局")
	require.NoError(t, recorder.ObserveActionTerminal(
		context.Background(), scope, "bot-b", string(model.BotLoadActionSucceeded), "",
		acceptedSnapshot, true, now.Add(3200*time.Millisecond),
	))
	require.NoError(t, recorder.ObserveActionTerminal(
		context.Background(), scope, "bot-b", string(model.BotLoadActionSucceeded), "",
		acceptedSnapshot, true, now.Add(3200*time.Millisecond),
	))
	events = decodedBarrierEvents(t, h)
	require.Equal(t, []string{
		barrierEventStatePreparing, barrierEventStateDecision,
		barrierEventStateReleaseDispatched, barrierEventStateReleaseAccepted,
		barrierEventStateReleased,
	}, barrierEventStates(events))
	released := events[4]
	require.Equal(t, 2, int(int64Value(released.payload["released"])))
	require.Equal(t, 0, int(int64Value(released.payload["timedOut"])))
	require.Equal(t, releaseAt, parseBarrierEventTime(barrierPayloadString(released.payload, "releaseAt")))
	require.NotEmpty(t, barrierPayloadString(released.payload, "decidedAt"))
	requireNoAffectedFields(t, released)
	require.Empty(t, recorder.Scopes())
}

func TestBarrierRunEventRecorder_FailTimeoutChunksAffectedBots(t *testing.T) {
	h := newBotActionResultHarness(t)
	recorder := newBarrierRunEventRecorder(h.db)
	scope := BarrierScope{
		RunID: h.session.UUID, StageIndex: 0, CohortKey: "combat", BarrierKey: "ready", Round: 1,
	}
	now := h.now
	deadline := now.Add(5 * time.Second)
	expected := make([]string, 0, 205)
	for index := 0; index < 205; index++ {
		expected = append(expected, fmt.Sprintf("bot-%03d", index))
	}
	preparing := BarrierSnapshot{
		Expected: 205, ExpectedBotUUIDs: expected, Deadline: deadline,
		Pending: 205, TimeoutPolicy: "fail",
	}
	require.NoError(t, recorder.Prepare(
		context.Background(), h.session.ID, h.session.UUID, "barrier-step", scope, preparing, true, now,
	))
	timedOut := preparing
	timedOut.TimedOut = true
	timedOut.FailureAtUnixMS = deadline.UnixMilli()
	require.NoError(t, recorder.ObserveSchedulerState(
		context.Background(), scope, timedOut, true, deadline,
	))
	require.NoError(t, recorder.ObserveSchedulerState(
		context.Background(), scope, timedOut, true, deadline,
	))
	require.NoError(t, recorder.ObserveCancellation(context.Background(), scope.RunID, deadline))
	events := decodedBarrierEvents(t, h)
	require.Len(t, events, 5, "1 preparing + 1 decision + 3 timed_out chunks")
	require.Equal(t, barrierEventStatePreparing, barrierPayloadString(events[0].payload, "state"))
	requireNoAffectedFields(t, events[0])

	decision := events[1]
	require.Equal(t, barrierEventStateDecision, barrierPayloadString(decision.payload, "state"))
	require.Equal(t, barrierEventDecisionFail, barrierPayloadString(decision.payload, "decision"))
	require.Equal(t, barrierEventReasonDeadlineExceeded, barrierPayloadString(decision.payload, "reason"))
	require.NotEmpty(t, barrierPayloadString(decision.payload, "decidedAt"))
	require.Equal(t, 205, int(int64Value(decision.payload["timedOut"])))
	require.Equal(t, 0, int(int64Value(decision.payload["released"])))
	_, hasRelease := decision.payload["releaseAt"]
	require.False(t, hasRelease)
	requireNoAffectedFields(t, decision)
	requireBarrierEventSharedFields(t, decision, barrierEventSourceScenario)

	combined := make([]string, 0, 205)
	for index, event := range events[2:] {
		require.Equal(t, barrierEventStateTimedOut, barrierPayloadString(event.payload, "state"))
		require.Equal(t, barrierEventReasonDeadlineExceeded, barrierPayloadString(event.payload, "reason"))
		require.Equal(t, 205, int(int64Value(event.payload["timedOut"])))
		require.Equal(t, 0, int(int64Value(event.payload["released"])))
		require.Equal(t, 205, int(int64Value(event.payload["expected"])))
		require.Equal(t, index, int(int64Value(event.payload["chunkIndex"])))
		require.Equal(t, 3, int(int64Value(event.payload["chunkCount"])))
		affected := barrierEventAffected(event)
		require.LessOrEqual(t, len(affected), barrierEventAffectedChunkSize)
		require.NotEmpty(t, affected)
		combined = append(combined, affected...)
		_, hasRelease := event.payload["releaseAt"]
		require.False(t, hasRelease)
		requireBarrierEventSharedFields(t, event, barrierEventSourceScenario)
	}
	require.Equal(t, expected, combined, "受影响 Bot 必须按 botUuid ASC 稳定分块")
	require.Empty(t, recorder.Scopes())
}

func TestBarrierRunEventRecorder_CountReleaseAccumulatesReleasedUntilAllExpected(t *testing.T) {
	h := newBotActionResultHarness(t)
	recorder := newBarrierRunEventRecorder(h.db)
	scope := BarrierScope{
		RunID: h.session.UUID, StageIndex: 0, CohortKey: "combat", BarrierKey: "ready", Round: 1,
	}
	now := h.now
	deadline := now.Add(time.Minute)
	releaseAt := now.Add(time.Second)
	expected := []string{"bot-a", "bot-b", "bot-c"}
	preparing := BarrierSnapshot{
		Expected: 3, ExpectedBotUUIDs: expected, Deadline: deadline, Pending: 3, TimeoutPolicy: "fail",
	}
	require.NoError(t, recorder.Prepare(
		context.Background(), h.session.ID, h.session.UUID, "barrier-step", scope, preparing, true, now,
	))
	// count=2 阈值释放：前两个到达即释放，第三个稍后到达仍复用同一 releaseAt。
	thresholdSnapshot := BarrierSnapshot{
		Expected: 3, Arrived: 2, ExpectedBotUUIDs: expected, ArrivedBotUUIDs: []string{"bot-a", "bot-b"},
		Deadline: deadline, Pending: 2, ReleaseAtUnixMS: releaseAt.UnixMilli(),
		SignalType: barrierSignalTypeRelease, TimeoutPolicy: "fail",
	}
	release := &BarrierRelease{Round: 1, SignalType: barrierSignalTypeRelease, ReleaseAtUnixMS: releaseAt.UnixMilli()}
	require.NoError(t, recorder.ObserveArrival(
		context.Background(), scope,
		BarrierResult{Decision: BarrierReleased, Expected: 3, Arrived: 2, Release: release},
		thresholdSnapshot, true, now,
	))
	dispatched := thresholdSnapshot
	dispatched.Pending = 2
	require.NoError(t, recorder.ObserveReleaseDispatched(
		context.Background(), scope, dispatched, true, now.Add(100*time.Millisecond),
	))
	accepted := dispatched
	accepted.Pending = 0
	require.NoError(t, recorder.ObserveReleaseAccepted(
		context.Background(), scope, accepted, true, now.Add(200*time.Millisecond),
	))

	require.NoError(t, recorder.ObserveActionTerminal(
		context.Background(), scope, "bot-a", string(model.BotLoadActionSucceeded), "",
		accepted, true, now.Add(time.Second),
	))
	require.Len(t, decodedBarrierEvents(t, h), 4, "到达 Bot 尚未全部终态，不写 released")
	require.NoError(t, recorder.ObserveActionTerminal(
		context.Background(), scope, "bot-b", string(model.BotLoadActionSucceeded), "",
		accepted, true, now.Add(1100*time.Millisecond),
	))
	events := decodedBarrierEvents(t, h)
	require.Equal(t, []string{
		barrierEventStatePreparing, barrierEventStateDecision,
		barrierEventStateReleaseDispatched, barrierEventStateReleaseAccepted,
		barrierEventStateReleased,
	}, barrierEventStates(events))
	require.Equal(t, 2, int(int64Value(events[4].payload["released"])))
	require.NotEmpty(t, recorder.ScopesForStep(h.session.UUID, "barrier-step"))

	// 第三个 Bot 到达（AlreadyReleased）并完成屏障动作后，released 收敛到完整分母。
	lateSnapshot := BarrierSnapshot{
		Expected: 3, Arrived: 3, ExpectedBotUUIDs: expected,
		ArrivedBotUUIDs: []string{"bot-a", "bot-b", "bot-c"},
		Deadline:        deadline, Pending: 0, ReleaseAtUnixMS: releaseAt.UnixMilli(),
		SignalType: barrierSignalTypeRelease, TimeoutPolicy: "fail",
	}
	require.NoError(t, recorder.ObserveArrival(
		context.Background(), scope,
		BarrierResult{Decision: BarrierAlreadyReleased, Expected: 3, Arrived: 3, Release: release},
		lateSnapshot, true, now.Add(2*time.Second),
	))
	require.NoError(t, recorder.ObserveActionTerminal(
		context.Background(), scope, "bot-c", string(model.BotLoadActionSucceeded), "",
		lateSnapshot, true, now.Add(2200*time.Millisecond),
	))
	require.NoError(t, recorder.ObserveActionTerminal(
		context.Background(), scope, "bot-c", string(model.BotLoadActionSucceeded), "",
		lateSnapshot, true, now.Add(2200*time.Millisecond),
	))
	events = decodedBarrierEvents(t, h)
	require.Equal(t, []string{
		barrierEventStatePreparing, barrierEventStateDecision,
		barrierEventStateReleaseDispatched, barrierEventStateReleaseAccepted,
		barrierEventStateReleased, barrierEventStateReleased,
	}, barrierEventStates(events))
	last := events[len(events)-1]
	require.Equal(t, 3, int(int64Value(last.payload["expected"])))
	require.Equal(t, 3, int(int64Value(last.payload["arrived"])))
	require.Equal(t, 3, int(int64Value(last.payload["released"])))
	require.Equal(t, 0, int(int64Value(last.payload["timedOut"])))
	require.Equal(t, releaseAt, parseBarrierEventTime(barrierPayloadString(last.payload, "releaseAt")))
	requireNoAffectedFields(t, last)
	require.Empty(t, recorder.Scopes())
	require.Empty(t, recorder.ScopesForStep(h.session.UUID, "barrier-step"))
}

func TestBarrierRunEventRecorder_CancellationPreservesReleasedAndChunksPending(t *testing.T) {
	h := newBotActionResultHarness(t)
	recorder := newBarrierRunEventRecorder(h.db)
	scope := BarrierScope{
		RunID: h.session.UUID, StageIndex: 0, CohortKey: "combat", BarrierKey: "ready", Round: 1,
	}
	now := h.now
	deadline := now.Add(time.Minute)
	expected := []string{"bot-a", "bot-b", "bot-c"}
	releaseAt := now.Add(time.Second)
	preparing := BarrierSnapshot{
		Expected: 3, ExpectedBotUUIDs: expected, Deadline: deadline, Pending: 3, TimeoutPolicy: "fail",
	}
	require.NoError(t, recorder.Prepare(
		context.Background(), h.session.ID, h.session.UUID, "barrier-step", scope, preparing, true, now,
	))
	releasedSnapshot := BarrierSnapshot{
		Expected: 3, Arrived: 3, ExpectedBotUUIDs: expected, ArrivedBotUUIDs: expected,
		Deadline: deadline, Pending: 3, ReleaseAtUnixMS: releaseAt.UnixMilli(),
		SignalType: barrierSignalTypeRelease, TimeoutPolicy: "fail",
	}
	require.NoError(t, recorder.ObserveArrival(
		context.Background(), scope, BarrierResult{
			Decision: BarrierReleased, Expected: 3, Arrived: 3,
			Release: &BarrierRelease{
				Round: 1, SignalType: barrierSignalTypeRelease, ReleaseAtUnixMS: releaseAt.UnixMilli(),
			},
		}, releasedSnapshot, true, now.Add(time.Second),
	))
	accepted := releasedSnapshot
	accepted.Pending = 0
	require.NoError(t, recorder.ObserveReleaseDispatched(
		context.Background(), scope, releasedSnapshot, true, now.Add(1100*time.Millisecond),
	))
	require.NoError(t, recorder.ObserveReleaseAccepted(
		context.Background(), scope, accepted, true, now.Add(1200*time.Millisecond),
	))
	require.NoError(t, recorder.ObserveActionTerminal(
		context.Background(), scope, "bot-a", string(model.BotLoadActionSucceeded), "",
		accepted, true, now.Add(2*time.Second),
	))
	require.NoError(t, recorder.ObserveActionTerminal(
		context.Background(), scope, "bot-b", string(model.BotLoadActionTimedOut), ActionErrorBarrierTimeout,
		accepted, true, now.Add(2100*time.Millisecond),
	))
	stopAt := now.Add(3 * time.Second)
	require.NoError(t, recorder.ObserveCancellation(context.Background(), scope.RunID, stopAt))
	require.NoError(t, recorder.ObserveCancellation(context.Background(), scope.RunID, stopAt))
	events := decodedBarrierEvents(t, h)
	states := barrierEventStates(events)
	require.Contains(t, states, barrierEventStateTimedOut)
	require.Equal(t, barrierEventStateReleased, states[len(states)-2],
		"取消前必须固化已释放 Bot 的终局快照")
	require.Equal(t, barrierEventStateCancelled, states[len(states)-1])
	releasedEvent := events[len(events)-2]
	require.Equal(t, 1, int(int64Value(releasedEvent.payload["released"])))
	require.Equal(t, 1, int(int64Value(releasedEvent.payload["timedOut"])))
	requireNoAffectedFields(t, releasedEvent)
	cancelledEvent := events[len(events)-1]
	require.Equal(t, []string{"bot-c"}, barrierEventAffected(cancelledEvent),
		"已 released/timed_out 的 Bot 不重复计入 cancelled")
	require.Equal(t, barrierEventReasonRunStopped, barrierPayloadString(cancelledEvent.payload, "reason"))
	require.Equal(t, 0, int(int64Value(cancelledEvent.payload["chunkIndex"])))
	require.Equal(t, 1, int(int64Value(cancelledEvent.payload["chunkCount"])))
	require.Equal(t, releaseAt, parseBarrierEventTime(barrierPayloadString(cancelledEvent.payload, "releaseAt")))
	require.Empty(t, recorder.Scopes())
}

func TestBarrierRunEventRecorder_RestoresPersistedStateWithoutDuplicates(t *testing.T) {
	h := newBotActionResultHarness(t)
	scope := BarrierScope{
		RunID: h.session.UUID, StageIndex: 0, CohortKey: "combat", BarrierKey: "ready", Round: 1,
	}
	now := h.now
	deadline := now.Add(time.Minute)
	snapshot := BarrierSnapshot{
		Expected: 2, ExpectedBotUUIDs: []string{"bot-a", "bot-b"}, Deadline: deadline,
		Pending: 2, TimeoutPolicy: "fail",
	}
	first := newBarrierRunEventRecorder(h.db)
	require.NoError(t, first.Prepare(
		context.Background(), h.session.ID, h.session.UUID, "barrier-step", scope, snapshot, true, now,
	))
	releaseAt := now.Add(time.Second)
	released := snapshot
	released.Arrived = 2
	released.ArrivedBotUUIDs = []string{"bot-a", "bot-b"}
	released.ReleaseAtUnixMS = releaseAt.UnixMilli()
	released.SignalType = barrierSignalTypeRelease
	require.NoError(t, first.ObserveArrival(
		context.Background(), scope, BarrierResult{
			Decision: BarrierReleased, Expected: 2, Arrived: 2,
			Release: &BarrierRelease{
				Round: 1, SignalType: barrierSignalTypeRelease, ReleaseAtUnixMS: releaseAt.UnixMilli(),
			},
		}, released, true, now.Add(time.Second),
	))
	require.NoError(t, first.ObserveReleaseDispatched(
		context.Background(), scope, released, true, now.Add(1100*time.Millisecond),
	))
	accepted := released
	accepted.Pending = 0
	require.NoError(t, first.ObserveReleaseAccepted(
		context.Background(), scope, accepted, true, now.Add(1200*time.Millisecond),
	))
	before := len(decodedBarrierEvents(t, h))

	restored := newBarrierRunEventRecorder(h.db)
	require.NoError(t, restored.Prepare(
		context.Background(), h.session.ID, h.session.UUID, "barrier-step", scope, accepted, true, now.Add(2*time.Second),
	))
	require.NoError(t, restored.ObserveArrival(
		context.Background(), scope, BarrierResult{
			Decision: BarrierReleased, Expected: 2, Arrived: 2,
			Release: &BarrierRelease{
				Round: 1, SignalType: barrierSignalTypeRelease, ReleaseAtUnixMS: releaseAt.UnixMilli(),
			},
		}, accepted, true, now.Add(2*time.Second),
	))
	require.NoError(t, restored.ObserveReleaseDispatched(
		context.Background(), scope, accepted, true, now.Add(2100*time.Millisecond),
	))
	require.NoError(t, restored.ObserveReleaseAccepted(
		context.Background(), scope, accepted, true, now.Add(2200*time.Millisecond),
	))
	require.Len(t, decodedBarrierEvents(t, h), before, "恢复后不得重复写 preparing/decision/dispatched/accepted")
}

func TestScenarioActionEventService_BarrierLifecycleWritesCompleteEventChain(t *testing.T) {
	h := newBotActionResultHarness(t)
	setBarrierScenario(t, h, time.Minute, ScenarioBarrierRelease{Type: "all"}, "fail")
	botB := &model.Bot{
		UUID: "bot-barrier-b", InstanceID: h.bot.InstanceID, StressSessionID: &h.session.ID,
		ExecutorNodeID: h.bot.ExecutorNodeID, Name: "load-002", Status: model.BotStatusConnected,
		DesiredStateGeneration: 3, CohortKey: "combat", Config: `{}`, Behavior: "idle",
	}
	require.NoError(t, h.db.Create(botB).Error)
	clock := &botLoadFakeClock{now: h.now}
	barriers := NewBarrierCoordinator(clock)
	router := NewActionSignalRouter(h.service, &fakeActionSignalClient{handler: acceptActionSignals}, clock)
	events := NewScenarioActionEventService(
		h.service, barriers, router, fixedBarrierExpectedBots{h.bot.UUID: 3, botB.UUID: 3},
	)
	t.Cleanup(events.Close)
	scope := BarrierScope{
		RunID: h.session.UUID, StageIndex: 0, CohortKey: "combat", BarrierKey: "ready", Round: 1,
	}

	first := barrierActionEvent(h.bot.UUID, h.session.UUID, "00000000-0000-4000-8000-000000000701", testBarrierCorrelationTokenA, h.now)
	second := barrierActionEvent(botB.UUID, h.session.UUID, "00000000-0000-4000-8000-000000000702", testBarrierCorrelationTokenB, h.now)
	_, err := events.Ingest(context.Background(), h.node.ID, h.session.UUID, first)
	require.NoError(t, err)
	_, err = events.Ingest(context.Background(), h.node.ID, h.session.UUID, second)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		release := barriers.PendingRelease(scope)
		return release != nil && len(release.Pending) == 0
	}, 2*time.Second, 10*time.Millisecond)
	events.dispatchReady()
	current := decodedBarrierEvents(t, h)
	require.Equal(t, []string{
		barrierEventStatePreparing, barrierEventStateDecision,
		barrierEventStateReleaseDispatched, barrierEventStateReleaseAccepted,
	}, barrierEventStates(current))
	for _, event := range current[2:] {
		require.Equal(t, 0, int(int64Value(event.payload["released"])))
	}

	terminalAt := h.now.Add(3 * time.Second)
	for _, item := range []struct {
		botUUID       string
		actionRunID   string
		correlationID string
	}{
		{h.bot.UUID, "00000000-0000-4000-8000-000000000701", testBarrierCorrelationTokenA},
		{botB.UUID, "00000000-0000-4000-8000-000000000702", testBarrierCorrelationTokenB},
	} {
		terminal := barrierActionEvent(item.botUUID, h.session.UUID, item.actionRunID, item.correlationID, h.now)
		terminal.Status = "succeeded"
		terminal.ObservedAtUnixMs = terminalAt.UnixMilli()
		terminal.ResultJson = `{"released":true}`
		result, ingestErr := events.Ingest(context.Background(), h.node.ID, h.session.UUID, terminal)
		require.NoError(t, ingestErr)
		require.Equal(t, ActionResultApplied, result.Decision, result.Diagnostic)
	}
	current = decodedBarrierEvents(t, h)
	require.Equal(t, []string{
		barrierEventStatePreparing, barrierEventStateDecision,
		barrierEventStateReleaseDispatched, barrierEventStateReleaseAccepted,
		barrierEventStateReleased,
	}, barrierEventStates(current))
	final := current[len(current)-1]
	require.Equal(t, 2, int(int64Value(final.payload["expected"])))
	require.Equal(t, 2, int(int64Value(final.payload["arrived"])))
	require.Equal(t, 2, int(int64Value(final.payload["released"])))
	require.Equal(t, 0, int(int64Value(final.payload["timedOut"])))
	require.Equal(t, "barrier-step", pointerString(final.row.StepID))
	requireNoAffectedFields(t, final)

	events.StopRun(h.session.UUID)
	require.Equal(t, len(current), len(decodedBarrierEvents(t, h)),
		"已完成屏障关闭后自动停止不得误写 cancelled")
}

func TestScenarioActionEventService_StopRunWritesCancelledForUnresolvedBarrier(t *testing.T) {
	h := newBotActionResultHarness(t)
	setBarrierScenario(t, h, time.Minute, ScenarioBarrierRelease{Type: "all"}, "fail")
	botB := &model.Bot{
		UUID: "bot-barrier-c", InstanceID: h.bot.InstanceID, StressSessionID: &h.session.ID,
		ExecutorNodeID: h.bot.ExecutorNodeID, Name: "load-002", Status: model.BotStatusConnected,
		DesiredStateGeneration: 3, CohortKey: "combat", Config: `{}`, Behavior: "idle",
	}
	require.NoError(t, h.db.Create(botB).Error)
	clock := &botLoadFakeClock{now: h.now}
	barriers := NewBarrierCoordinator(clock)
	events := NewScenarioActionEventService(
		h.service, barriers, NewActionSignalRouter(h.service, &fakeActionSignalClient{handler: acceptActionSignals}, clock),
		fixedBarrierExpectedBots{h.bot.UUID: 3, botB.UUID: 3},
	)
	t.Cleanup(events.Close)
	event := barrierActionEvent(h.bot.UUID, h.session.UUID, "00000000-0000-4000-8000-000000000703", testBarrierCorrelationTokenA, h.now)
	_, err := events.Ingest(context.Background(), h.node.ID, h.session.UUID, event)
	require.NoError(t, err)
	require.Len(t, decodedBarrierEvents(t, h), 1)

	events.StopRun(h.session.UUID)
	current := decodedBarrierEvents(t, h)
	require.Len(t, current, 2)
	require.Equal(t, barrierEventStatePreparing, barrierPayloadString(current[0].payload, "state"))
	cancelled := current[1]
	require.Equal(t, barrierEventStateCancelled, barrierPayloadString(cancelled.payload, "state"))
	require.Equal(t, barrierEventReasonRunStopped, barrierPayloadString(cancelled.payload, "reason"))
	expectedAffected := []string{h.bot.UUID, botB.UUID}
	require.Equal(t, expectedAffected, barrierEventAffected(cancelled),
		"取消必须覆盖冻结 expected set 中所有未释放 Bot，分母不缩小")
	require.Equal(t, 2, int(int64Value(cancelled.payload["expected"])))
	require.Equal(t, 1, int(int64Value(cancelled.payload["arrived"])))
	require.Equal(t, 0, int(int64Value(cancelled.payload["released"])))
	require.Equal(t, 0, int(int64Value(cancelled.payload["chunkIndex"])))
	require.Equal(t, 1, int(int64Value(cancelled.payload["chunkCount"])))
	requireNoAffectedFields(t, current[0])
}

func pointerString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
