package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

type testTopologySource map[uint]topology.Manifest

func (s testTopologySource) GetVisible(_ context.Context, actor, id uint) (*model.ReleaseManifest, error) {
	m, ok := s[id]
	if !ok || actor != 7 {
		return nil, gitops.ErrNotFound
	}
	digest, err := m.CanonicalDigest()
	if err != nil {
		return nil, err
	}
	return &model.ReleaseManifest{ID: id, CreatedBy: actor, State: gitops.ManifestStateVerified, Environment: m.Metadata.Environment, Digest: digest, SourceCommit: digest[:40]}, nil
}

func (s testTopologySource) LoadTopology(ctx context.Context, actor, id uint) (topology.Manifest, error) {
	_, err := s.GetVisible(ctx, actor, id)
	return s[id], err
}

// 只模拟远端 Git 内容和 Beacon。票据、权限、执行回执和回滚历史均使用实际服务。
type topologyApprovalFixture struct {
	svc      *TopologyReleaseService
	executor *ApprovalExecutor
	source   testTopologySource
	current  atomic.Pointer[topology.Current]
	writes   atomic.Int32
}

func newTopologyApprovalFixture(t *testing.T) *topologyApprovalFixture {
	t.Helper()
	db := newApprovalTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.RoleTemplate{}, &model.RolePermission{}, &model.UserRoleBinding{}, &model.UserPermissionOverride{},
		&model.Node{}, &model.Instance{}, &model.ReleaseManifestTargetSnapshot{}, &model.TopologyPublication{}))
	for id, name := range map[uint]string{7: "operator", 8: "approver"} {
		require.NoError(t, db.Create(&model.User{ID: id, Username: name, Role: model.RolePlatformAdmin, Status: model.UserStatusActive}).Error)
	}
	node := model.Node{UUID: "node", Name: "node", Host: "127.0.0.1", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	inst := model.Instance{UUID: "paper", Name: "sample-green", NodeID: node.ID, Role: model.InstanceRoleBackend, Status: model.InstanceStatusRunning, Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect}
	require.NoError(t, db.Create(&inst).Error)
	f := &topologyApprovalFixture{source: testTopologySource{}}
	for id, group := range map[uint]string{1: "east", 2: "west"} {
		m, err := topology.ParseYAML([]byte(`apiVersion: beacon.wcpe.dev/v1alpha1
kind: BeaconTopology
metadata: {name: test-routing, namespace: test, environment: test}
spec:
  physical:
    clusters:
      - code: main
        regions:
          - code: region-1
            zones: [{code: zone-1, stableId: zone-1}]
  virtual:
    routeGroups: [{code: ` + group + `, zoneRefs: [zone-1]}]
  servers:
    - serverId: sample-green
      instanceRef: sample-green
      kind: backend
      serviceRole: lobby
      agentRole: bukkit
      zoneRef: zone-1
      desiredState: active
`))
		require.NoError(t, err)
		f.source[id] = m
		require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: id, TargetID: inst.ID, InstanceRevision: uint64(inst.UpdatedAt.UnixNano()), Authorized: true}).Error)
	}
	f.current.Store(&topology.Current{NamespaceID: 42, Namespace: "test", Consistent: true})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state := f.current.Load()
		if r.Header.Get("Authorization") != "Bearer bk_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /admin/v2/topology/current?namespace=test":
			_ = json.NewEncoder(w).Encode(state)
		case "POST /admin/v2/topology/apply":
			f.writes.Add(1)
			var in topology.ApplyRequest
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.NamespaceID != state.NamespaceID || in.ExpectedRevision != state.Revision || in.ExpectedDigest != state.ManifestDigest || in.Revision != state.Revision+1 {
				w.WriteHeader(http.StatusConflict)
				return
			}
			f.current.Store(&topology.Current{NamespaceID: in.NamespaceID, Namespace: state.Namespace, Consistent: true, Revision: in.Revision, ManifestDigest: in.ManifestDigest, SourceCommit: in.SourceCommit, Manifest: &in.Manifest})
			_ = json.NewEncoder(w).Encode(f.current.Load())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client, err := topology.NewClient(server.URL, "bk_test", server.Client)
	require.NoError(t, err)
	approvals := NewApprovalService(db)
	f.svc = NewTopologyReleaseService(db, f.source, approvals, NewAuthzService(db), client, []string{"test"})
	f.executor = NewApprovalExecutor(db, approvals, nil)
	f.svc.Register(f.executor)
	return f
}

func (f *topologyApprovalFixture) submit(t *testing.T, id uint, op string) *model.ApprovalTicket {
	t.Helper()
	ctx := t.Context()
	p, err := f.svc.Preview(ctx, 7, id, op)
	require.NoError(t, err)
	ticket, created, err := f.svc.Submit(ctx, 7, id, op, p.PlanDigest, "测试拓扑发布")
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, model.ApprovalStatusPending, ticket.Status)
	require.Equal(t, "gitops.topology."+op, ticket.Action)
	return ticket
}

func (f *topologyApprovalFixture) approve(t *testing.T, ticket *model.ApprovalTicket) {
	t.Helper()
	ctx := t.Context()
	_, err := f.svc.approvals.Decide(ctx, DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 7, Approve: true, ActorCanSelfDecide: true})
	require.ErrorIs(t, err, ErrApprovalSelfDecision)
	decision, err := f.svc.approvals.Decide(ctx, DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 8, Approve: true})
	require.NoError(t, err)
	require.Equal(t, model.ApprovalStatusExecuting, decision.Status)
}

func TestTopologyApprovalApplyHistoryAndRollback(t *testing.T) {
	f := newTopologyApprovalFixture(t)
	ctx := t.Context()
	_, err := f.svc.Preview(ctx, 7, 1, "rollback")
	require.ErrorIs(t, err, ErrTopologyHistory)
	_, _, err = f.svc.Submit(ctx, 7, 1, "apply", strings.Repeat("0", 64), "版本不符")
	require.ErrorIs(t, err, topology.ErrDrift)
	for i, step := range []struct {
		id uint
		op string
	}{{1, "apply"}, {2, "apply"}, {1, "rollback"}} {
		ticket := f.submit(t, step.id, step.op)
		f.approve(t, ticket)
		require.Equal(t, int32(i), f.writes.Load())
		require.NoError(t, f.executor.Execute(ctx, ticket.ID))
		require.ErrorIs(t, f.executor.Execute(ctx, ticket.ID), ErrApprovalNotPending)
		require.Equal(t, int32(i+1), f.writes.Load())
		require.Equal(t, uint64(i+1), f.current.Load().Revision)
		require.Equal(t, f.source[step.id], *f.current.Load().Manifest)
		var persisted model.ApprovalTicket
		require.NoError(t, f.svc.db.First(&persisted, ticket.ID).Error)
		require.Equal(t, model.ApprovalStatusSucceeded, persisted.Status)
		var publication model.TopologyPublication
		require.NoError(t, json.Unmarshal([]byte(persisted.ResultJSON), &publication))
		require.NotNil(t, publication.ApprovalID)
		require.Equal(t, ticket.ID, *publication.ApprovalID)
		require.Nil(t, publication.AgentTokenID)
		require.Equal(t, step.id, publication.ManifestID)
		require.Equal(t, step.op, publication.Operation)
		require.Equal(t, uint64(i+1), publication.Revision)
	}
	var history []model.TopologyPublication
	require.NoError(t, f.svc.db.Order("revision").Find(&history).Error)
	require.Len(t, history, 3)
	require.Equal(t, history[0].SourceCommit, history[2].SourceCommit)
	require.Equal(t, history[0].ManifestDigest, history[2].ManifestDigest)
	require.NotEqual(t, history[0].ManifestDigest, history[1].ManifestDigest)
}

func TestTopologyApprovalExpiryAndRevalidation(t *testing.T) {
	t.Run("过期不执行", func(t *testing.T) {
		f := newTopologyApprovalFixture(t)
		ticket := f.submit(t, 1, "apply")
		f.svc.approvals.now = func() time.Time { return ticket.ExpiresAt.Add(time.Second) }
		_, err := f.svc.approvals.Decide(t.Context(), DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 8, Approve: true})
		require.ErrorIs(t, err, ErrApprovalExpired)
		require.ErrorIs(t, f.executor.Execute(t.Context(), ticket.ID), ErrApprovalNotPending)
		require.Zero(t, f.writes.Load())
	})
	for _, tc := range []struct {
		name   string
		want   error
		change func(*testing.T, *topologyApprovalFixture)
	}{
		{"Beacon 基线变更", topology.ErrDrift, func(t *testing.T, f *topologyApprovalFixture) {
			other := f.source[2]
			digest, err := other.CanonicalDigest()
			require.NoError(t, err)
			f.current.Store(&topology.Current{Namespace: "test", NamespaceID: 42, Revision: 1, SourceCommit: digest[:40], ManifestDigest: digest, Manifest: &other, Consistent: true})
		}},
		{"清单内容变更", topology.ErrDrift, func(_ *testing.T, f *topologyApprovalFixture) { f.source[1] = f.source[2] }},
		{"命名空间停用", ErrTopologyForbidden, func(_ *testing.T, f *topologyApprovalFixture) { f.svc.namespaces = []string{"dev"} }},
		{"审批人被禁用", ErrTopologyForbidden, func(t *testing.T, f *topologyApprovalFixture) {
			require.NoError(t, f.svc.db.Model(&model.User{}).Where("id = ?", 8).Update("status", model.UserStatusDisabled).Error)
		}},
		{"申请人被禁用", ErrTopologyForbidden, func(t *testing.T, f *topologyApprovalFixture) {
			require.NoError(t, f.svc.db.Model(&model.User{}).Where("id = ?", 7).Update("status", model.UserStatusDisabled).Error)
		}},
		{"实例身份变更", gitops.ErrInputChanged, func(t *testing.T, f *topologyApprovalFixture) {
			require.NoError(t, f.svc.db.Model(&model.Instance{}).Where("name = ?", "sample-green").UpdateColumn("role", model.InstanceRoleProxy).Error)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTopologyApprovalFixture(t)
			ticket := f.submit(t, 1, "apply")
			f.approve(t, ticket)
			tc.change(t, f)
			require.ErrorIs(t, f.executor.Execute(t.Context(), ticket.ID), tc.want)
			require.Zero(t, f.writes.Load())
			var count int64
			require.NoError(t, f.svc.db.Model(&model.TopologyPublication{}).Count(&count).Error)
			require.Zero(t, count)
			var failed model.ApprovalTicket
			require.NoError(t, f.svc.db.First(&failed, ticket.ID).Error)
			require.Equal(t, model.ApprovalStatusFailed, failed.Status)
		})
	}
}

func TestTopologyApprovalReconcilesMissingReceiptWithoutWrite(t *testing.T) {
	f := newTopologyApprovalFixture(t)
	ctx := t.Context()
	first := f.submit(t, 1, "apply")
	f.approve(t, first)
	require.NoError(t, f.executor.Execute(ctx, first.ID))
	require.NoError(t, f.svc.db.Where("approval_id = ?", first.ID).Delete(&model.TopologyPublication{}).Error)
	p, err := f.svc.Preview(ctx, 7, 1, "apply")
	require.NoError(t, err)
	require.True(t, p.AlreadyApplied)
	require.Equal(t, p.Plan.ExpectedRevision, p.Plan.Revision)
	reconcile := f.submit(t, 1, "apply")
	f.approve(t, reconcile)
	require.NoError(t, f.executor.Execute(ctx, reconcile.ID))
	require.Equal(t, int32(1), f.writes.Load())
	var restored model.TopologyPublication
	require.NoError(t, f.svc.db.Where("approval_id = ?", reconcile.ID).First(&restored).Error)
	require.Equal(t, uint64(1), restored.Revision)
}

func TestTopologyApprovalReviewerRecomputesDiff(t *testing.T) {
	f := newTopologyApprovalFixture(t)
	ticket := f.submit(t, 1, "apply")
	preview, err := f.svc.Review(t.Context(), 8, ticket.ID)
	require.NoError(t, err)
	require.Equal(t, "test", preview.Plan.Namespace)
	require.Equal(t, "environments/test/topology.yaml", preview.Plan.SourcePath)
	require.Len(t, preview.Changes, 1)
	_, err = f.svc.approvals.Decide(t.Context(), DecideApprovalParams{TicketID: ticket.ID, ActorUserID: 8, ActorIsUserToken: true, Approve: true})
	require.ErrorIs(t, err, ErrApprovalAgentCannotDecide)
	f.current.Store(&topology.Current{NamespaceID: 43, Namespace: "test", Consistent: true})
	_, err = f.svc.Review(t.Context(), 8, ticket.ID)
	require.ErrorIs(t, err, topology.ErrDrift)
	require.Zero(t, f.writes.Load())
}

func TestDevTopologyAgentPublishesWithTokenAudit(t *testing.T) {
	f := newTopologyApprovalFixture(t)
	ctx := t.Context()
	db := f.svc.db
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.GitOpsSource{}, &model.AgentToken{}))
	var inst model.Instance
	require.NoError(t, db.First(&inst).Error)
	require.NoError(t, db.Model(&inst).Updates(map[string]any{"tags": `["namespace:test","environment:test"]`, "work_dir": "runtime/test", "server_port": 25565}).Error)
	require.NoError(t, db.Model(&model.ReleaseManifestTargetSnapshot{}).Where("target_id = ?", inst.ID).Update("instance_revision", uint64(inst.UpdatedAt.UnixNano())).Error)
	const actor = 7
	token := &model.AgentToken{ID: 21, CreatedBy: actor, Name: "integration", PolicyVersion: AgentPolicyVersionV2, Capabilities: `["instance.read","instance.write"]`, ScopedNodeIDs: "[1]", ExpiresAt: time.Now().Add(time.Hour)}
	require.NoError(t, db.Create(token).Error)
	principal, err := NewAgentTokenService(db).PrincipalByID(token.ID)
	require.NoError(t, err)
	require.Nil(t, NewDevTopologyPublisher(f.svc, false))
	dev := NewDevTopologyPublisher(f.svc, true)
	source := model.GitOpsSource{ID: 1, GitOpsBinding: model.GitOpsBinding{Revision: 2, Enabled: true}, Tree: strings.Repeat("a", 40)}
	require.NoError(t, db.Create(&source).Error)
	for _, id := range []uint{1, 2} {
		m, err := f.source.GetVisible(ctx, actor, id)
		require.NoError(t, err)
		m.ArtifactLockID = "topology-config-" + strings.Repeat("b", 64)
		m.SourceTree, m.Revision = source.Tree, source.Revision
		require.NoError(t, db.Create(m).Error)
		require.NoError(t, db.Model(&source).Update("commit_sha", m.SourceCommit).Error)
		for _, ns := range []string{"prod", "gateway", "dev", ""} {
			_, err := dev.Preview(ctx, principal, id, ns)
			require.ErrorIs(t, err, ErrTopologyForbidden)
		}
		limited := *principal
		limited.ScopedNodeIDs = []uint{1234}
		_, err = dev.Preview(ctx, &limited, id, "test")
		require.ErrorIs(t, err, ErrTopologyForbidden)
		preview, err := dev.Preview(ctx, principal, id, "test")
		require.NoError(t, err)
		limited = *principal
		limited.Capabilities = []string{AgentCapabilityInstanceRead}
		_, err = dev.Apply(ctx, &limited, id, "test", preview.PlanDigest)
		require.ErrorIs(t, err, ErrTopologyForbidden)
		_, err = dev.Apply(ctx, principal, id, "test", strings.Repeat("0", 64))
		require.ErrorIs(t, err, topology.ErrDrift)
		require.Equal(t, int32(id-1), f.writes.Load())
		pub, err := dev.Apply(ctx, principal, id, "test", preview.PlanDigest)
		require.NoError(t, err)
		require.Positive(t, pub.ID)
		require.Nil(t, pub.ApprovalID)
		require.Equal(t, token.ID, *pub.AgentTokenID)
		require.Equal(t, uint64(id), pub.Revision)
		after, err := dev.Preview(ctx, principal, id, "test")
		require.NoError(t, err)
		require.True(t, after.AlreadyApplied)
		again, err := dev.Apply(ctx, principal, id, "test", after.PlanDigest)
		require.NoError(t, err)
		require.Equal(t, pub.ID, again.ID)
		require.Equal(t, int32(id), f.writes.Load())
	}
	var count int64
	require.NoError(t, db.Model(&model.ApprovalTicket{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Model(token).Update("revoked", true).Error)
	_, err = dev.Preview(ctx, principal, 2, "test")
	require.ErrorIs(t, err, ErrTopologyForbidden)
}
