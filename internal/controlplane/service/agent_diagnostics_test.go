package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newAgentDiagnosticsTestService(t *testing.T) (*AgentDiagnosticsService, *gorm.DB) {
	t.Helper()
	metric := newMetricSvc(t)
	db := metric.db
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.RoleTemplate{}, &model.RolePermission{}, &model.UserRoleBinding{}, &model.UserPermissionOverride{},
		&model.Node{}, &model.Instance{}, &model.Group{}, &model.GroupMember{}, &model.GroupInstance{},
		&model.Task{}, &model.AlertRule{}, &model.AlertEvent{}, &model.InstanceCrashSnapshot{},
	))
	owner := model.User{Username: "diagnostics-admin-" + t.Name(), Password: "x", Role: model.RolePlatformAdmin, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&owner).Error)
	obs := NewPlatformObservabilityService(db)
	crash := NewCrashSnapshotService(db)
	return NewAgentDiagnosticsService(db, NewAuthzService(db), obs, crash), db
}

func TestAgentDiagnosticsNodeHealthListProjectsHealthWallAndScope(t *testing.T) {
	svc, db := newAgentDiagnosticsTestService(t)
	now := time.Now().UTC()
	require.NoError(t, db.Create(&[]model.Node{
		{ID: 1, UUID: "node-1", Name: "可见节点", Status: model.NodeStatusOnline, LastHeartbeat: &now, CPUUsage: 0.25},
		{ID: 2, UUID: "node-2", Name: "不可见节点", Status: model.NodeStatusOffline},
	}).Error)
	p := &AgentPrincipal{ActAsUserID: 1, TokenID: 1, PolicyVersion: AgentPolicyVersionV2, ScopedNodeIDs: []uint{1}, Capabilities: []string{AgentCapabilityObservabilityRead}}
	got, err := svc.NodeHealthListForPrincipal(p, NodeHealthListRequest{Status: "all", Limit: 100})
	require.NoError(t, err)
	require.Len(t, got.Nodes, 1)
	require.Equal(t, uint(1), got.Nodes[0].ID)
	require.Equal(t, "可见节点", got.Nodes[0].Name)
	require.True(t, got.Nodes[0].Available)
}

func TestAgentDiagnosticsRejectsMissingCapabilityAndExplicitOutOfScope(t *testing.T) {
	svc, db := newAgentDiagnosticsTestService(t)
	now := time.Now().UTC()
	require.NoError(t, db.Create(&model.Node{ID: 7, UUID: "node-7", Name: "n7", Status: model.NodeStatusOnline, LastHeartbeat: &now}).Error)
	_, err := svc.NodeHealthListForPrincipal(&AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedNodeIDs: []uint{7}}, NodeHealthListRequest{})
	require.ErrorIs(t, err, ErrAgentForbidden)
	_, err = svc.NodeHealthListForPrincipal(&AgentPrincipal{PolicyVersion: AgentPolicyVersionV2, ScopedNodeIDs: []uint{7}, Capabilities: []string{AgentCapabilityObservabilityRead}}, NodeHealthListRequest{NodeIDs: []uint{8}})
	require.ErrorIs(t, err, ErrAgentForbidden)
}

func TestAgentDiagnosticsInstanceProblemSummaryRequiresOptionalRBAC(t *testing.T) {
	svc, db := newAgentDiagnosticsTestService(t)
	now := time.Now().UTC()
	require.NoError(t, db.Create(&model.Node{ID: 1, UUID: "node-1", Name: "n1", Status: model.NodeStatusOnline, LastHeartbeat: &now}).Error)
	require.NoError(t, db.Create(&model.Instance{ID: 11, UUID: "inst-11", NodeID: 1, Name: "i11", Status: model.InstanceStatusRunning}).Error)
	p := &AgentPrincipal{ActAsUserID: 1, TokenID: 1, PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{11}, Capabilities: []string{AgentCapabilityObservabilityRead, AgentCapabilityTaskRead, AgentCapabilityAlertRead}}
	got, err := svc.InstanceProblemSummaryForPrincipal(p, InstanceProblemSummaryRequest{InstanceID: 11, IncludeTasks: true, IncludeAlerts: true, TaskLimit: 20, AlertLimit: 20})
	require.NoError(t, err)
	require.LessOrEqual(t, len(got.Problems), 20)
	require.Empty(t, got.Tasks)
	require.Empty(t, got.Alerts)
}

func TestAgentDiagnosticsBoundsAndUnavailablePointers(t *testing.T) {
	svc, db := newAgentDiagnosticsTestService(t)
	require.NoError(t, db.Create(&model.Node{ID: 1, UUID: "node-1", Name: "offline", Status: model.NodeStatusOffline}).Error)
	p := &AgentPrincipal{ActAsUserID: 1, TokenID: 1, PolicyVersion: AgentPolicyVersionV2, ScopedNodeIDs: []uint{1}, Capabilities: []string{AgentCapabilityObservabilityRead}}
	_, err := svc.NodeHealthListForPrincipal(p, NodeHealthListRequest{Limit: 101})
	require.Error(t, err)
	got, err := svc.NodeHealthListForPrincipal(p, NodeHealthListRequest{Limit: 100})
	require.NoError(t, err)
	require.Len(t, got.Nodes, 1)
	require.False(t, got.Nodes[0].Available)
}
