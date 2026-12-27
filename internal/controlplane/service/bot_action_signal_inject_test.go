package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestScenarioActionEventService_InjectSignalResolvesWaitingActionByStep(t *testing.T) {
	h := newBotActionResultHarness(t)
	_, err := h.service.Ingest(context.Background(), h.node.ID, h.session.UUID, h.event("running"))
	require.NoError(t, err)

	client := &fakeActionSignalClient{handler: acceptActionSignals}
	clock := &botLoadFakeClock{now: h.now}
	events := NewScenarioActionEventService(
		h.service, NewBarrierCoordinator(clock), NewActionSignalRouter(h.service, client, clock), nil,
	)
	t.Cleanup(events.Close)

	report, err := events.InjectSignal(
		context.Background(), h.session.ID, h.bot.UUID, "wait-room", "probe-event", []byte(`{"probe":"ready"}`),
	)
	require.NoError(t, err)
	require.Len(t, report.Items, 1)
	require.True(t, report.Items[0].Accepted)

	client.mu.Lock()
	calls := client.calls[h.node.UUID]
	client.mu.Unlock()
	require.Len(t, calls, 1)
	require.Len(t, calls[0], 1)
	signal := calls[0][0]
	require.Equal(t, "probe-event", signal.Type)
	require.Equal(t, "wait-room", signal.StepId)
	require.Equal(t, "00000000-0000-0000-0000-000000000352", signal.ActionRunId)
	require.Equal(t, testActionCorrelationToken, signal.CorrelationToken)
	require.Equal(t, h.bot.DesiredStateGeneration, signal.Generation)
	require.JSONEq(t, `{"probe":"ready"}`, signal.PayloadJson)
}

func TestScenarioActionEventService_InjectSignalRejectsMissingActionAndInvalidPayload(t *testing.T) {
	h := newBotActionResultHarness(t)
	client := &fakeActionSignalClient{handler: acceptActionSignals}
	clock := &botLoadFakeClock{now: h.now}
	events := NewScenarioActionEventService(
		h.service, NewBarrierCoordinator(clock), NewActionSignalRouter(h.service, client, clock), nil,
	)
	t.Cleanup(events.Close)

	_, err := events.InjectSignal(
		context.Background(), h.session.ID, h.bot.UUID, "wait-room", "probe-event", []byte(`{}`),
	)
	require.ErrorIs(t, err, ErrActionSignalNotFound)

	_, err = events.InjectSignal(
		context.Background(), h.session.ID, h.bot.UUID, "wait-room", "probe-event", []byte(`not-json`),
	)
	require.Error(t, err)
	require.Empty(t, client.calls)
}

func TestActionResultService_FindWaitingActionByStepRequiresRunningLedger(t *testing.T) {
	h := newBotActionResultHarness(t)
	_, err := h.service.Ingest(context.Background(), h.node.ID, h.session.UUID, h.event("running"))
	require.NoError(t, err)

	waiting, err := h.service.FindWaitingActionByStep(context.Background(), h.session.ID, h.bot.UUID, "wait-room")
	require.NoError(t, err)
	require.NotNil(t, waiting)
	require.Equal(t, h.node.UUID, waiting.ExecutorNodeUUID)
	require.Equal(t, h.bot.DesiredStateGeneration, waiting.Generation)

	_, err = h.service.FindWaitingActionByStep(context.Background(), h.session.ID, h.bot.UUID, "other-step")
	require.NoError(t, err)

	terminal := h.event("succeeded")
	terminal.ObservedAtUnixMs = h.now.Add(time.Second).UnixMilli()
	_, err = h.service.Ingest(context.Background(), h.node.ID, h.session.UUID, terminal)
	require.NoError(t, err)
	waiting, err = h.service.FindWaitingActionByStep(context.Background(), h.session.ID, h.bot.UUID, "wait-room")
	require.NoError(t, err)
	require.Nil(t, waiting)
}
