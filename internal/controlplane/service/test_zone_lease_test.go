package service

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newTestLeaseDB(t *testing.T) (*TestLeaseService, *AgentPrincipal) {
	t.Helper()
	db := setupAgentTokenDB(t)
	require.NoError(t, db.AutoMigrate(&model.Instance{}, &model.TestZoneLease{}, &model.TestLeaseNamespace{}, &model.TestLeaseEvent{}, &model.ReleaseManifestTargetSnapshot{}))
	for i, tags := range []string{
		`["environment:dev","namespace:dev","zone:one"]`, `["environment:dev","namespace:dev","zone:one"]`,
		`["environment:dev","namespace:dev","zone:two"]`, `["environment:dev","namespace:dev","zone:one","role:proxy"]`,
		`["environment:test","namespace:test"]`, `["environment:dev","namespace:dev","zone:one"]`,
		`["environment:dev","namespace:test"]`, `["unmanaged"]`, `["environment:dev","namespace:dev","zone:one","zone:two"]`,
	} {
		inst := model.Instance{ID: uint(i + 1), Name: "fixture", NodeID: 2, UUID: uuid.NewString(), Tags: tags}
		if i == 5 {
			inst.Name = "example-login-a"
		}
		require.NoError(t, db.Create(&inst).Error)
	}
	tokenSvc := NewAgentTokenService(db)
	tok, _, err := tokenSvc.Issue(IssueAgentTokenRequest{Name: "session", CreatedBy: 1, PolicyVersion: AgentPolicyVersionV2, ScopedNodeIDs: []uint{2},
		CapabilitiesProvided: true, Capabilities: []string{AgentCapabilityInstanceRead, AgentCapabilityInstanceLife, AgentCapabilityInstanceWrite, AgentCapabilityConfigWrite, AgentCapabilityInstanceContent, AgentCapabilityNodeOperate}})
	require.NoError(t, err)
	p, err := tokenSvc.PrincipalByID(tok.ID)
	require.NoError(t, err)
	return NewTestLeaseService(db), p
}

func TestTestLeaseZoneExclusionAndSharedEntrances(t *testing.T) {
	s, p := newTestLeaseDB(t)
	ctx := context.Background()
	_, err := s.Begin(ctx, p, AgentActionInstanceRestart, []uint{1}, "")
	require.ErrorIs(t, err, ErrTestLeaseRequired)
	own, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	require.Len(t, own.Key, 64)
	for _, id := range []uint{1, 2, 4, 6} {
		view, err := s.Manage(ctx, p, "status", TestLeaseInput{ID: id})
		require.NoError(t, err)
		require.True(t, view.Occupied)
		require.Empty(t, view.Key)
		_, err = s.Manage(ctx, p, "acquire", TestLeaseInput{ID: id})
		require.ErrorIs(t, err, ErrTestLeaseBusy)
	}
	for _, id := range []uint{3, 5} {
		_, err = s.Manage(ctx, p, "acquire", TestLeaseInput{ID: id})
		require.NoError(t, err)
	}
	for _, ids := range [][]uint{{1, 3}, {1, 4}, {1, 5}, {1, 6}, {1, 8}} {
		_, err = s.Begin(ctx, p, AgentActionInstanceBatch, ids, own.Key)
		require.ErrorIs(t, err, ErrTestLeaseScope)
	}
	other := *p
	other.TokenID++
	_, err = s.Begin(ctx, &other, AgentActionInstanceRestart, []uint{2}, own.Key)
	require.ErrorIs(t, err, ErrTestLeaseLost)
	_, err = s.Manage(ctx, p, "release", TestLeaseInput{ID: 1, Key: "wrong"})
	require.ErrorIs(t, err, ErrTestLeaseLost)
	c, err := s.Begin(ctx, p, AgentActionInstanceBatch, []uint{1, 2}, own.Key)
	require.NoError(t, err)
	_, err = s.Begin(ctx, p, AgentActionInstanceRestart, []uint{2}, own.Key)
	require.ErrorIs(t, err, ErrTestLeaseBusy)
	_, err = s.Manage(ctx, p, "release", TestLeaseInput{ID: 1, Key: own.Key})
	require.ErrorIs(t, err, ErrTestLeaseBusy)
	require.ErrorIs(t, s.Revoke(ctx, 9, "dev", own.LeaseID), ErrTestLeaseBusy)
	c.Done()
	_, err = s.Manage(ctx, p, "release", TestLeaseInput{ID: 2, Key: own.Key})
	require.NoError(t, err)
	_, err = s.Begin(ctx, p, AgentActionConfigWriteText, []uint{1}, own.Key)
	require.ErrorIs(t, err, ErrTestLeaseLost)
	var events []model.TestLeaseEvent
	require.NoError(t, s.db.Find(&events).Error)
	require.Len(t, events, 6)
	var denial model.TestLeaseEvent
	require.NoError(t, s.db.Where("action = ? AND lease_id = ?", "revoke_denied", own.LeaseID).First(&denial).Error)
	require.Equal(t, uint(9), denial.ActorID)
	raw, err := json.Marshal(events)
	require.NoError(t, err)
	require.NotContains(t, string(raw), own.Key)
}

func TestTestLeaseConcurrentClaimsAcrossServices(t *testing.T) {
	s, p := newTestLeaseDB(t)
	ctx := context.Background()
	start := make(chan struct{})
	results := make(chan error, 16)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := NewTestLeaseService(s.db).Manage(ctx, p, "acquire", TestLeaseInput{ID: uint(1 + i%2), NamespaceWide: i%3 == 0})
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
			continue
		}
		require.ErrorIs(t, err, ErrTestLeaseBusy)
	}
	require.Equal(t, 1, wins)
}

func TestTestLeaseExpiryApprovalAndManualRevocation(t *testing.T) {
	s, p := newTestLeaseDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	s.now = func() time.Time { return now }
	a, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1, TTLSeconds: 60})
	require.NoError(t, err)
	now = now.Add(45 * time.Second)
	renewed, err := s.Manage(ctx, p, "renew", TestLeaseInput{ID: 1, TTLSeconds: 60, Key: a.Key})
	require.NoError(t, err)
	require.Empty(t, renewed.Key)
	require.True(t, renewed.ExpiresAt.After(*a.ExpiresAt))
	c, err := s.Begin(ctx, p, AgentActionInstanceStop, []uint{1}, a.Key)
	require.NoError(t, err)
	raw, err := json.Marshal(c.BindApproval(map[string]any{"id": 1}))
	require.NoError(t, err)
	require.NotContains(t, string(raw), a.Key)
	c.Done()
	var frozen map[string]any
	require.NoError(t, json.Unmarshal(raw, &frozen))
	actorRef := strconv.Itoa(int(p.TokenID))
	ticket := &model.ApprovalTicket{TokenID: actorRef, ApplicantKind: model.ApprovalApplicantAgent, Action: "instance_stop"}
	c, err = s.beginApproved(ctx, ticket, frozen)
	require.NoError(t, err)
	now = now.Add(61 * time.Second)
	_, err = s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1})
	require.ErrorIs(t, err, ErrTestLeaseBusy)
	c.Done()
	_, err = s.Manage(ctx, p, "renew", TestLeaseInput{ID: 1, Key: a.Key})
	require.ErrorIs(t, err, ErrTestLeaseLost)
	b, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1, NamespaceWide: true})
	require.NoError(t, err)
	require.NotEqual(t, a.LeaseID, b.LeaseID)
	_, err = s.beginApproved(ctx, ticket, frozen)
	require.ErrorIs(t, err, ErrTestLeaseLost)
	_, err = s.BeginUpload(ctx, &AgentTransferClaims{TokenID: p.TokenID, InstanceID: 1}, a.Key)
	require.ErrorIs(t, err, ErrTestLeaseLost)
	c, err = s.Begin(ctx, p, AgentActionInstanceBatch, []uint{1, 2, 3, 4, 6}, b.Key)
	require.NoError(t, err)
	c.Done()
	require.NoError(t, s.Revoke(ctx, 7, "dev", b.LeaseID))
	rows, err := s.Active(ctx)
	require.NoError(t, err)
	require.Empty(t, rows)
	var evt model.TestLeaseEvent
	require.NoError(t, s.db.Where("action = ?", "revoke").First(&evt).Error)
	require.Equal(t, uint(7), evt.ActorID)
}

func TestTestLeaseScopeAndAuthorization(t *testing.T) {
	s, p := newTestLeaseDB(t)
	ctx := context.Background()
	for _, id := range []uint{7, 8, 9} {
		_, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: id})
		require.ErrorIs(t, err, ErrTestLeaseScope)
	}
	claim, err := s.Begin(ctx, p, AgentActionInstanceStart, []uint{8}, "")
	require.NoError(t, err)
	require.Nil(t, claim)
	read := *p
	read.Capabilities = []string{AgentCapabilityInstanceRead}
	_, err = s.Manage(ctx, &read, "acquire", TestLeaseInput{ID: 1})
	require.ErrorIs(t, err, ErrAgentForbidden)
	_, err = s.Manage(ctx, &read, "status", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	for _, ttl := range []int{-1, 59, 7201} {
		_, err = s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1, TTLSeconds: ttl})
		require.ErrorIs(t, err, ErrTestLeaseInput)
	}
	tags := []string{"ordinary"}
	require.ErrorIs(t, s.CheckLeaseUpdate(ctx, p, AgentActionInstanceUpdateTags, 1, UpdateInstanceFields{Tags: &tags}), ErrTestLeaseScope)
	require.ErrorIs(t, s.CheckDrain(ctx, p, 2), ErrTestLeaseScope)
	p.ScopedNodeIDs = nil
	p.ScopedInstanceIDs = []uint{1}
	own, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	_, err = s.Begin(ctx, p, AgentActionInstanceBatch, []uint{1, 2}, own.Key)
	require.ErrorIs(t, err, ErrAgentForbidden)
}

func TestTestLeaseTopologyAndLegacyApprovals(t *testing.T) {
	s, p := newTestLeaseDB(t)
	ctx := context.Background()
	for _, target := range []uint{1, 2} {
		require.NoError(t, s.db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: 1, TargetID: target}).Error)
	}
	local, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	_, err = s.BeginTopology(ctx, p, 1, "dev", local.Key)
	require.ErrorIs(t, err, ErrTestLeaseScope)
	_, err = s.Manage(ctx, p, "release", TestLeaseInput{ID: 1, Key: local.Key})
	require.NoError(t, err)
	wide, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1, NamespaceWide: true})
	require.NoError(t, err)
	_, err = s.BeginTopology(ctx, p, 1, "test", wide.Key)
	require.ErrorIs(t, err, ErrAgentForbidden)
	c, err := s.BeginTopology(ctx, p, 1, "dev", wide.Key)
	require.NoError(t, err)
	c.Done()
	_, err = s.beginApproved(ctx, &model.ApprovalTicket{TargetID: "8", TargetType: AgentResourceInstance, Action: "instance_batch", ApplicantKind: model.ApprovalApplicantAgent}, map[string]any{"ids": []uint{8, 1}})
	require.ErrorIs(t, err, ErrTestLeaseRequired)
}

func TestTestLeaseExplicitNamespaceRequiresFullScope(t *testing.T) {
	s, p := newTestLeaseDB(t)
	p.ScopedNodeIDs = nil
	p.ScopedInstanceIDs = []uint{1, 2}
	ctx := context.Background()
	for _, op := range []string{"status", "acquire"} {
		_, err := s.Manage(ctx, p, op, TestLeaseInput{ID: 1, NamespaceWide: true})
		require.ErrorIs(t, err, ErrAgentForbidden)
	}
	a, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	require.Equal(t, "one", a.Zone)
}

func TestTestLeaseWideRenewRechecksScopeButAllowsRelease(t *testing.T) {
	s, p := newTestLeaseDB(t)
	ctx := context.Background()
	wide := TestLeaseInput{ID: 1, NamespaceWide: true}
	grant, err := s.Manage(ctx, p, "acquire", wide)
	require.NoError(t, err)
	wide.Key = grant.Key
	p.ScopedNodeIDs = nil
	p.ScopedInstanceIDs = []uint{1, 2}
	_, err = s.Manage(ctx, p, "renew", wide)
	require.ErrorIs(t, err, ErrAgentForbidden)
	_, err = s.Manage(ctx, p, "release", wide)
	require.NoError(t, err)
	active, err := s.Active(ctx)
	require.NoError(t, err)
	require.Empty(t, active)
}
