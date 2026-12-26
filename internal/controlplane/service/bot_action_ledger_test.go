package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestActionResultService_ListActionsFiltersAndRoundTripsResult(t *testing.T) {
	h := newBotActionResultHarness(t)
	ctx := context.Background()

	_, err := h.service.Ingest(ctx, h.node.ID, h.session.UUID, h.event("running"))
	require.NoError(t, err)
	terminal := h.event("succeeded")
	terminal.ObservedAtUnixMs = h.now.Add(time.Second).UnixMilli()
	terminal.ResultJson = `{"eventType":"probe.ready","payload":{"ok":true}}`
	_, err = h.service.Ingest(ctx, h.node.ID, h.session.UUID, terminal)
	require.NoError(t, err)

	page, err := h.service.ListActions(ctx, h.session.ID, BotLoadActionFilter{})
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Total)
	require.Len(t, page.Items, 1)
	item := page.Items[0]
	require.Equal(t, h.bot.UUID, item.BotUUID)
	require.Equal(t, h.bot.Name, item.BotName)
	require.Equal(t, "combat", item.CohortKey)
	require.Equal(t, "wait-room", item.StepID)
	require.Equal(t, string(model.BotLoadActionSucceeded), item.Status)
	require.Equal(t, testActionCorrelationToken, item.CorrelationToken)
	require.JSONEq(t, `{"eventType":"probe.ready","payload":{"ok":true}}`, string(item.Result))

	matches, err := h.service.ListActions(ctx, h.session.ID, BotLoadActionFilter{BotUUID: h.bot.UUID, StepID: "wait-room", Status: "succeeded"})
	require.NoError(t, err)
	require.EqualValues(t, 1, matches.Total)

	empty, err := h.service.ListActions(ctx, h.session.ID, BotLoadActionFilter{BotUUID: h.bot.UUID, StepID: "other-step"})
	require.NoError(t, err)
	require.Zero(t, empty.Total)
	require.Empty(t, empty.Items)
}

func TestActionResultService_ListActionsPaginationKeepsTotal(t *testing.T) {
	h := newBotActionResultHarness(t)
	ctx := context.Background()

	first := h.event("running")
	_, err := h.service.Ingest(ctx, h.node.ID, h.session.UUID, first)
	require.NoError(t, err)
	second := h.event("running")
	second.ActionRunId = "00000000-0000-0000-0000-000000000353"
	second.StepId = "next-step"
	_, err = h.service.Ingest(ctx, h.node.ID, h.session.UUID, second)
	require.NoError(t, err)

	page, err := h.service.ListActions(ctx, h.session.ID, BotLoadActionFilter{Page: 1, PageSize: 1})
	require.NoError(t, err)
	require.EqualValues(t, 2, page.Total)
	require.Len(t, page.Items, 1)
	require.Equal(t, "next-step", page.Items[0].StepID, "按 id 倒序，最新动作在前")
}

func TestActionResultService_ListActionsRejectsUnknownSessionAndUninitialized(t *testing.T) {
	h := newBotActionResultHarness(t)
	_, err := h.service.ListActions(context.Background(), h.session.ID+999, BotLoadActionFilter{})
	require.ErrorIs(t, err, ErrBotStressSessionNotFound)

	var uninitialized *ActionResultService
	_, err = uninitialized.ListActions(context.Background(), 1, BotLoadActionFilter{})
	require.Error(t, err)
}
