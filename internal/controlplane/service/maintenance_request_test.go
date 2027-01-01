package service

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"strings"
	"testing"
	"time"
)

func TestHandoffOnlyFreezesOrder(t *testing.T) {
	s, d, _ := newDesk(t)
	require.NoError(t, s.db.AutoMigrate(&model.MaintenanceRequest{}, &model.AgentToken{}))
	a := &AgentPrincipal{TokenID: 3, ActAsUserID: 7}
	require.NoError(t, s.db.Create(&model.AgentToken{ID: 3, ExpiresAt: time.Now().Add(time.Hour)}).Error)
	ctx := t.Context()
	i, _, e := s.target(7, 2, false)
	require.NoError(t, e)
	r, e := s.ProposeMaintenance(ctx, a, i, "stop", "request-001")
	require.NoError(t, e)
	clone, e := s.ProposeMaintenance(ctx, a, i, "stop", "request-001")
	require.NoError(t, e)
	require.Equal(t, r.ID, clone.ID)
	_, e = s.ProposeMaintenance(ctx, a, i, "restart", "request-001")
	require.ErrorIs(t, e, gitops.ErrInputChanged)
	other, e := s.Maintenance(ctx, i.ID, &AgentPrincipal{TokenID: 4, ActAsUserID: 7})
	require.NoError(t, e)
	require.Empty(t, other)
	pending, e := s.PendingMaintenance(ctx, 7, 2)
	require.NoError(t, e)
	require.Len(t, pending, 1)
	in := Takeover{RequestID: r.ID, Kind: "stop", Action: "accept", Reason: "test operation"}
	_, e = s.TakeMaintenance(ctx, 8, 2, in)
	require.Error(t, e)
	taken, e := s.TakeMaintenance(ctx, 7, 2, in)
	require.NoError(t, e)
	require.NotZero(t, taken.OrderID)
	require.Equal(t, "ready", taken.OrderState)
	_, e = s.TakeMaintenance(ctx, 7, 2, in)
	require.Error(t, e)
	require.Empty(t, d.actions)
	order, e := s.Detail(ctx, 7, taken.OrderID)
	require.NoError(t, e)
	_, e = s.Act(ctx, 7, order.ID, "execute", DeskAction{Digest: order.Digest, Confirmation: "wrong"})
	require.Error(t, e)
	require.Empty(t, d.actions)
	_, e = s.Act(ctx, 7, order.ID, "execute", DeskAction{Digest: order.Digest, Confirmation: i.Name})
	require.NoError(t, e)
	state, e := s.Maintenance(ctx, i.ID, a)
	require.NoError(t, e)
	require.Equal(t, "stopped", state[0].OrderState)
	require.False(t, state[0].HasRunReceipt)
}
func TestHandoffRevocationAndBinding(t *testing.T) {
	s, d, _ := newDesk(t)
	require.NoError(t, s.db.AutoMigrate(&model.MaintenanceRequest{}, &model.AgentToken{}))
	a := &AgentPrincipal{TokenID: 3, ActAsUserID: 7}
	require.NoError(t, s.db.Create(&model.AgentToken{ID: 3, Revoked: true, ExpiresAt: time.Now().Add(time.Hour)}).Error)
	ctx := t.Context()
	i, _, _ := s.target(7, 2, false)
	r, e := s.ProposeMaintenance(ctx, a, i, "stop", "request-002")
	require.NoError(t, e)
	in := Takeover{RequestID: r.ID, Kind: "stop", Action: "accept", Reason: "test operation"}
	_, e = s.TakeMaintenance(ctx, 7, 2, in)
	require.ErrorIs(t, e, gitops.ErrForbidden)
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id=?", 2).Update("node_id", 2).Error)
	_, e = s.TakeMaintenance(ctx, 7, 2, in)
	require.ErrorIs(t, e, gitops.ErrInputChanged)
	in.Action = "reject"
	done, e := s.TakeMaintenance(ctx, 7, 2, in)
	require.NoError(t, e)
	require.Equal(t, "rejected", done.State)
	require.Empty(t, d.actions)
}

func TestReleaseProposalAndJointRevert(t *testing.T) {
	s, d, _ := newDesk(t)
	require.NoError(t, s.db.AutoMigrate(&model.MaintenanceRequest{}, &model.AgentToken{}))
	ctx := t.Context()
	p := &AgentPrincipal{ActAsUserID: 7, TokenID: 3}
	require.NoError(t, s.db.Create(&model.AgentToken{ID: 3, ExpiresAt: time.Now().Add(time.Hour)}).Error)
	i, _, err := s.target(7, 2, false)
	require.NoError(t, err)
	original := d.values["velocity.toml"]
	jarPath := "plugins/Example.jar"
	jar := func(version string) DeskJar {
		return DeskJar{Plugin: "Example", Version: version, SHA256: gitops.ManifestDigest([]byte(version))}
	}
	v1, v2 := jar("1.0"), jar("1.1")
	d.values[jarPath] = deskValue{SHA256: v1.SHA256, Jar: &v1}
	artifact, err := json.Marshal(v2)
	require.NoError(t, err)
	b, err := json.Marshal(map[string]string{repoConfig("test", i.Name, "velocity.toml"): "show-max-players = 51", repoJar("test", i.Name, jarPath): string(artifact)})
	require.NoError(t, err)
	c := model.GitOpsWorkspaceCommit{WorkspaceID: 3, Commit: strings.Repeat("a", 40), Tree: strings.Repeat("b", 40), AuthorID: 7, ChangedFiles: string(b), SnapshotDigest: gitops.ManifestDigest(b)}
	require.NoError(t, s.db.Create(&c).Error)
	input := DeskRequest{Target: 2, Kind: "test", WorkspaceID: 3, Commit: c.Commit}
	r, err := s.ProposeRelease(ctx, p, i, "qa-snapshot", input)
	require.NoError(t, err)
	other := input
	other.Commit = strings.Repeat("c", 40)
	_, err = s.ProposeRelease(ctx, p, i, "qa-snapshot", other)
	require.Error(t, err)
	require.Empty(t, d.actions)
	_, err = s.ProposeRelease(ctx, p, i, "qa-bypass", DeskRequest{Target: 2, Kind: "emergency"})
	require.Error(t, err)
	execute := func(row MaintenanceView) uint {
		t.Helper()
		before := len(d.actions)
		taken, e := s.TakeMaintenance(ctx, 7, i.ID, Takeover{RequestID: row.ID, Action: "accept", Kind: row.Kind, Reason: "verify release"})
		require.NoError(t, e)
		require.Len(t, d.actions, before)
		detail, e := s.Detail(ctx, 7, taken.OrderID)
		require.NoError(t, e)
		require.Len(t, detail.Files, 2)
		done, e := s.Act(ctx, 7, taken.OrderID, "execute", DeskAction{Digest: detail.Digest, Confirmation: i.Name})
		require.NoError(t, e)
		require.Equal(t, "verified", done.State)
		return done.ID
	}
	orderID := execute(r)
	require.Equal(t, v2.SHA256, d.values[jarPath].SHA256)
	require.NotEqual(t, original.SHA256, d.values["velocity.toml"].SHA256)
	rollback := DeskRequest{Target: 2, Kind: "rollback", ParentID: orderID}
	_, err = s.ProposeRelease(ctx, p, i, "qa-snapshot", rollback)
	require.Error(t, err)
	reverse, err := s.ProposeRelease(ctx, p, i, "qa-restore", rollback)
	require.NoError(t, err)
	execute(reverse)
	require.Equal(t, v1.SHA256, d.values[jarPath].SHA256)
	require.Equal(t, original.SHA256, d.values["velocity.toml"].SHA256)
}
