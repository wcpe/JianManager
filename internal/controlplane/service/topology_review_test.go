package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestTopologyAdminReviewExactTicket(t *testing.T) {
	f := newTopologyApprovalFixture(t)
	ticket := f.submit(t, 1, "apply")
	preview, err := f.svc.Review(t.Context(), 7, ticket.ID)
	require.NoError(t, err)
	grant := config.TopologyAdminReview{TicketID: ticket.ID, Namespace: "test", PlanDigest: preview.PlanDigest}
	params := DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 7, Approve: true, ActorCanSelfDecide: true}
	apply := func(in DecideApprovalParams) error { _, err := f.svc.approvals.Decide(t.Context(), in); return err }
	for _, wrong := range []config.TopologyAdminReview{
		{TicketID: ticket.ID + 1, Namespace: "test", PlanDigest: grant.PlanDigest},
		{TicketID: ticket.ID, Namespace: "dev", PlanDigest: grant.PlanDigest},
		{TicketID: ticket.ID, Namespace: "prod", PlanDigest: grant.PlanDigest},
		{TicketID: ticket.ID, Namespace: "test", PlanDigest: strings.Repeat("0", 64)},
	} {
		f.svc.ConfigureAdminReviews([]config.TopologyAdminReview{wrong})
		require.ErrorIs(t, apply(params), ErrApprovalSelfDecision)
	}
	f.svc.ConfigureAdminReviews([]config.TopologyAdminReview{grant})
	blocked := params
	blocked.ActorIsAgent = true
	require.ErrorIs(t, apply(blocked), ErrApprovalAgentCannotDecide)
	blocked = params
	blocked.ActorIsUserToken = true
	require.ErrorIs(t, apply(blocked), ErrApprovalAgentCannotDecide)
	blocked = params
	blocked.ActorCanSelfDecide = false
	require.ErrorIs(t, apply(blocked), ErrApprovalSelfDecision)
	require.NoError(t, apply(params))
	require.NoError(t, f.executor.Execute(t.Context(), ticket.ID))
	require.Equal(t, int32(1), f.writes.Load())
	require.ErrorIs(t, apply(params), ErrApprovalNotPending)
	second := f.submit(t, 2, "apply")
	p2, err := f.svc.Review(t.Context(), 7, second.ID)
	require.NoError(t, err)
	f.svc.ConfigureAdminReviews([]config.TopologyAdminReview{{TicketID: second.ID, Namespace: "test", PlanDigest: p2.PlanDigest}})
	params.TicketID = second.ID
	require.ErrorIs(t, apply(params), ErrApprovalSelfDecision)
}

func TestTopologyAdminReviewRevocationBeforeExecution(t *testing.T) {
	f := newTopologyApprovalFixture(t)
	ticket := f.submit(t, 1, "apply")
	p, err := f.svc.Review(t.Context(), 7, ticket.ID)
	require.NoError(t, err)
	f.svc.ConfigureAdminReviews([]config.TopologyAdminReview{{TicketID: ticket.ID, Namespace: "test", PlanDigest: p.PlanDigest}})
	_, err = f.svc.approvals.Decide(t.Context(), DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 7, Approve: true, ActorCanSelfDecide: true})
	require.NoError(t, err)
	f.svc.ConfigureAdminReviews(nil)
	require.Error(t, f.executor.Execute(t.Context(), ticket.ID))
	require.Zero(t, f.writes.Load())
	require.NoError(t, f.svc.db.Model(&model.User{}).Where("id = ?", 7).Update("role", model.RoleMember).Error)
	f.svc.ConfigureAdminReviews([]config.TopologyAdminReview{{TicketID: ticket.ID, Namespace: "test", PlanDigest: p.PlanDigest}})
	require.False(t, f.svc.canReviewOwn(ticket))
}
