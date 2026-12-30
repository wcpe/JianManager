package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

func routingFixture(t *testing.T) (*TestLeaseService, *AgentPrincipal, TopologyPlan, topology.Manifest) {
	t.Helper()
	s, p := newTestLeaseDB(t)
	s.endpoints = map[string]string{"dev": "local"}
	require.NoError(t, s.db.AutoMigrate(&model.TopologyPublication{}))
	for id, name := range map[uint]string{1: "north", 2: "north-game", 3: "south", 4: "entrance", 6: "sign-in"} {
		require.NoError(t, s.db.Model(&model.Instance{}).Where("id = ?", id).Update("name", name).Error)
	}
	m := topology.Manifest{Metadata: topology.Metadata{Namespace: "dev"}}
	zones := []topology.Zone{{Code: "first", StableID: "z1"}, {Code: "second", StableID: "z2"}}
	m.Spec.Physical.Clusters = []topology.Cluster{{Regions: []topology.Region{{Zones: zones}}}}
	m.Spec.Virtual.RouteGroups = []topology.RouteGroup{{Code: "united", ZoneRefs: []string{"first", "second"}}}
	m.Spec.Servers = []topology.Server{
		{InstanceRef: "north", ZoneRef: "first"}, {InstanceRef: "north-game", ZoneRef: "first"}, {InstanceRef: "south", ZoneRef: "second"},
		{InstanceRef: "entrance", Kind: "proxy"}, {InstanceRef: "sign-in", ServiceRole: "login"},
	}
	return s, p, TopologyPlan{Namespace: "dev", EndpointDigest: "local"}, m
}

func TestLeaseRoutingMergeSplitRestartAndOldKeys(t *testing.T) {
	s, p, plan, m := routingFixture(t)
	ctx := context.Background()
	old, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	_, err = s.prepareRouting(ctx, plan, m, nil)
	require.ErrorIs(t, err, ErrTestLeaseBusy)
	_, err = s.Manage(ctx, p, "release", TestLeaseInput{ID: 1, Key: old.Key})
	require.NoError(t, err)
	op, err := s.prepareRouting(ctx, plan, m, nil)
	require.NoError(t, err)
	_, err = s.prepareRouting(ctx, plan, m, nil)
	require.ErrorIs(t, err, ErrTestLeaseBusy)
	require.NoError(t, op.finish(s.db))
	// 用另一个控制面进程读取同一数据库，验证进程内没有第二套真源。
	next := NewTestLeaseService(s.db)
	next.endpoints = s.endpoints
	first, err := next.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	require.Equal(t, "route:united", first.Zone)
	_, err = s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 3})
	require.ErrorIs(t, err, ErrTestLeaseBusy)
	for _, id := range []uint{4, 6} {
		_, err = s.Begin(ctx, p, AgentActionInstanceRestart, []uint{id}, first.Key)
		require.ErrorIs(t, err, ErrTestLeaseScope)
	}
	c, err := s.Begin(ctx, p, AgentActionInstanceBatch, []uint{1, 2, 3}, first.Key)
	require.NoError(t, err)
	c.Done()
	_, err = s.Manage(ctx, p, "release", TestLeaseInput{ID: 1, Key: first.Key})
	require.NoError(t, err)
	m.Spec.Virtual.RouteGroups = []topology.RouteGroup{{Code: "north", ZoneRefs: []string{"first"}}, {Code: "south", ZoneRefs: []string{"second"}}}
	op, err = s.prepareRouting(ctx, plan, m, nil)
	require.NoError(t, err)
	require.NoError(t, op.finish(s.db))
	for id, zone := range map[uint]string{1: "z1", 3: "z2"} {
		grant, err := next.Manage(ctx, p, "acquire", TestLeaseInput{ID: id})
		require.NoError(t, err)
		require.Equal(t, zone, grant.Zone)
		_, err = s.Begin(ctx, p, AgentActionInstanceRestart, []uint{id}, first.Key)
		require.ErrorIs(t, err, ErrTestLeaseLost)
	}
}

func TestLeaseRoutingLostReceiptRequiresReadback(t *testing.T) {
	s, p, plan, m := routingFixture(t)
	ctx := context.Background()
	require.NoError(t, s.db.Create(&model.TopologyPublication{Namespace: "dev", EndpointDigest: "local", Revision: 1}).Error)
	status, err := s.Manage(ctx, p, "status", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	require.True(t, status.ReconcileRequired)
	_, err = s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1})
	require.ErrorIs(t, err, ErrTestLeaseReconcile)
	grant, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1, NamespaceWide: true})
	require.NoError(t, err)
	_, err = s.Begin(ctx, p, AgentActionInstanceRestart, []uint{1}, grant.Key)
	require.ErrorIs(t, err, ErrTestLeaseReconcile)
	_, err = s.prepareRouting(ctx, plan, m, p)
	require.ErrorIs(t, err, ErrTestLeaseBusy)
	c, err := s.Begin(ctx, p, AgentActionGitOpsTopologyApply, []uint{1, 2, 3}, grant.Key)
	require.NoError(t, err)
	defer c.Done()
	op, err := s.prepareRouting(c.DispatchContext(ctx), plan, m, p)
	require.NoError(t, err)
	failure := errors.New("force rollback")
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := op.finish(tx); err != nil {
			return err
		}
		return failure
	})
	require.ErrorIs(t, err, failure)
	op.allowRetry()
	status, err = s.Manage(ctx, p, "status", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	require.True(t, status.ReconcileRequired)
	retry, err := s.prepareRouting(c.DispatchContext(ctx), plan, m, p)
	require.NoError(t, err)
	require.ErrorIs(t, op.finish(s.db), ErrTestLeaseReconcile)
	require.NoError(t, retry.finish(s.db))
	status, err = s.Manage(ctx, p, "status", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	require.False(t, status.ReconcileRequired)
	require.Equal(t, "route:united", status.Zone)
}

func TestLeaseRoutingProcessFailureRecovery(t *testing.T) {
	s, p, plan, m := routingFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	s.now = func() time.Time { return now }
	original, err := s.prepareRouting(ctx, plan, m, nil)
	require.NoError(t, err)
	now = now.Add(3 * time.Minute)
	_, err = s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1})
	require.ErrorIs(t, err, ErrTestLeaseReconcile)
	replacement, err := s.prepareRouting(ctx, plan, m, nil)
	require.NoError(t, err)
	original.allowRetry()
	require.ErrorIs(t, original.finish(s.db), ErrTestLeaseReconcile)
	require.NoError(t, replacement.finish(s.db))
	var row model.TestLeaseNamespace
	require.NoError(t, s.db.First(&row).Error)
	require.Empty(t, row.PublishingID)
	require.Nil(t, row.PublishingUntil)
}

func TestLeaseRoutingFollowsApprovedPublishAndRollback(t *testing.T) {
	f := newTopologyApprovalFixture(t)
	db := f.svc.db
	require.NoError(t, db.AutoMigrate(&model.TestLeaseNamespace{}, &model.TestZoneLease{}, &model.TestLeaseEvent{}))
	leases := NewTestLeaseService(db)
	f.svc.SetTestLeases(leases)
	var inst model.Instance
	require.NoError(t, db.First(&inst).Error)
	require.NoError(t, db.Model(&inst).UpdateColumn("tags", `["namespace:test","environment:test","zone:legacy"]`).Error)
	for id, m := range f.source {
		region := &m.Spec.Physical.Clusters[0].Regions[0]
		region.Zones = append(region.Zones, topology.Zone{Code: "zone-2", StableID: "zone-2"})
		if id == 1 {
			m.Spec.Virtual.RouteGroups = append(m.Spec.Virtual.RouteGroups, topology.RouteGroup{Code: "other", ZoneRefs: []string{"zone-2"}})
		} else {
			m.Spec.Virtual.RouteGroups[0].ZoneRefs = append(m.Spec.Virtual.RouteGroups[0].ZoneRefs, "zone-2")
		}
		f.source[id] = m
	}
	ctx := t.Context()
	p := &AgentPrincipal{TokenID: 1, PolicyVersion: AgentPolicyVersionV2, Capabilities: []string{AgentCapabilityInstanceRead, AgentCapabilityInstanceLife}, ScopedInstanceIDs: []uint{inst.ID}}
	for _, step := range []struct {
		id                uint
		op, before, after string
	}{{1, "apply", "legacy", "zone-1"}, {2, "apply", "zone-1", "route:west"}, {1, "rollback", "route:west", "zone-1"}} {
		ticket := f.submit(t, step.id, step.op)
		f.approve(t, ticket)
		read := func() string {
			status, err := leases.Manage(ctx, p, "status", TestLeaseInput{ID: inst.ID})
			require.NoError(t, err)
			require.False(t, status.ReconcileRequired)
			return status.Zone
		}
		require.Equal(t, step.before, read())
		require.NoError(t, f.executor.Execute(ctx, ticket.ID))
		require.Equal(t, step.after, read())
	}
	require.Equal(t, int32(3), f.writes.Load())
}

func TestLeaseRoutingBlocksPublicationUntilTestFinishes(t *testing.T) {
	f := newTopologyApprovalFixture(t)
	db := f.svc.db
	require.NoError(t, db.AutoMigrate(&model.TestLeaseNamespace{}, &model.TestZoneLease{}, &model.TestLeaseEvent{}))
	f.svc.SetTestLeases(NewTestLeaseService(db))
	require.NoError(t, db.Create(&model.TestZoneLease{Namespace: "test", Zone: "other", LeaseID: "example", ExpiresAt: time.Now().Add(time.Minute)}).Error)
	ticket := f.submit(t, 1, "apply")
	f.approve(t, ticket)
	require.ErrorIs(t, f.executor.Execute(t.Context(), ticket.ID), ErrTestLeaseBusy)
	require.Zero(t, f.writes.Load())
}
