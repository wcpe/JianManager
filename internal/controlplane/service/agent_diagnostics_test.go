package service

import (
	"fmt"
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
		&model.Task{}, &model.AlertRule{}, &model.AlertEvent{}, &model.InstanceCrashSnapshot{}, &model.InstanceCrashStat{},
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

func TestAgentDiagnosticsNodeMaintenanceWithinScope(t *testing.T) {
	svc, db := newAgentDiagnosticsTestService(t)
	now := time.Now().UTC()
	require.NoError(t, db.Create(&[]model.Node{
		{ID: 1, UUID: "node-1", Name: "正常", Status: model.NodeStatusOnline, LastHeartbeat: &now},
		{ID: 2, UUID: "node-2", Name: "维护", Status: model.NodeStatusOnline, LastHeartbeat: &now, Maintenance: true},
		{ID: 3, UUID: "node-3", Name: "域外维护", Status: model.NodeStatusOnline, LastHeartbeat: &now, Maintenance: true},
	}).Error)
	p := &AgentPrincipal{ActAsUserID: 1, TokenID: 1, PolicyVersion: AgentPolicyVersionV2, ScopedNodeIDs: []uint{1, 2}, Capabilities: []string{AgentCapabilityObservabilityRead}}
	for _, tc := range []struct {
		status string
		want   map[uint]bool
	}{
		{"all", map[uint]bool{1: false, 2: true}},
		{"maintenance", map[uint]bool{2: true}},
	} {
		t.Run(tc.status, func(t *testing.T) {
			got, err := svc.NodeHealthListForPrincipalAt(p, NodeHealthListRequest{Status: tc.status}, now)
			require.NoError(t, err)
			require.Len(t, got.Nodes, len(tc.want))
			flags := make(map[uint]bool)
			for _, node := range got.Nodes {
				flags[node.ID] = node.Maintenance
			}
			require.Equal(t, tc.want, flags)
		})
	}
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

func newDiagnosticsProblemFixture(t *testing.T, count int) (*AgentDiagnosticsService, time.Time) {
	t.Helper()
	svc, db := newAgentDiagnosticsTestService(t)
	now := time.Now().UTC()
	require.NoError(t, db.Create(&model.Node{ID: 1, UUID: "node-1", Name: "n1", Status: model.NodeStatusOnline, LastHeartbeat: &now}).Error)
	require.NoError(t, db.Create(&model.Instance{ID: 11, UUID: "inst-11", NodeID: 1, Name: "i11", Status: model.InstanceStatusRunning}).Error)
	tasks := make([]model.Task, count)
	alerts := make([]model.AlertEvent, count)
	for i := range tasks {
		tasks[i] = model.Task{TaskID: fmt.Sprintf("task-%d", i), NodeID: 1, InstanceID: 11, Kind: model.TaskKindProvision, State: model.TaskStateFailed, UpdatedAt: now}
		alerts[i] = model.AlertEvent{RuleID: uint(i + 1), TargetID: 11, FiredAt: now}
	}
	require.NoError(t, db.Create(&tasks).Error)
	require.NoError(t, db.Create(&alerts).Error)
	return svc, now
}

func TestAgentDiagnosticsAdminTokenOptionalCapabilities(t *testing.T) {
	svc, now := newDiagnosticsProblemFixture(t, 1)
	options := []struct {
		name          string
		tasks, alerts bool
	}{
		{"none", false, false}, {"tasks", true, false}, {"alerts", false, true}, {"both", true, true},
	}
	for _, grant := range options {
		p := &AgentPrincipal{ActAsUserID: 1, TokenID: 1, PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{11}, Capabilities: []string{AgentCapabilityObservabilityRead}}
		if grant.tasks {
			p.Capabilities = append(p.Capabilities, AgentCapabilityTaskRead)
		}
		if grant.alerts {
			p.Capabilities = append(p.Capabilities, AgentCapabilityAlertRead)
		}
		for _, request := range options {
			t.Run("grant_"+grant.name+"/request_"+request.name, func(t *testing.T) {
				req := InstanceProblemSummaryRequest{InstanceID: 11, IncludeTasks: request.tasks, IncludeAlerts: request.alerts, TaskLimit: 1, AlertLimit: 1}
				got, err := svc.InstanceProblemSummaryForPrincipalAt(p, req, now)
				if (request.tasks && !grant.tasks) || (request.alerts && !grant.alerts) {
					require.ErrorIs(t, err, ErrAgentForbidden)
					require.Nil(t, got)
					return
				}
				require.NoError(t, err)
				require.NotNil(t, got)
				require.Equal(t, request.tasks, len(got.Tasks) > 0)
				require.Equal(t, request.alerts, len(got.Alerts) > 0)
			})
		}
	}
}

func TestAgentDiagnosticsProblemLimitIndependentOfDetails(t *testing.T) {
	svc, now := newDiagnosticsProblemFixture(t, 20)
	p := &AgentPrincipal{ActAsUserID: 1, TokenID: 1, PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{11}, Capabilities: []string{AgentCapabilityObservabilityRead, AgentCapabilityTaskRead, AgentCapabilityAlertRead}}
	// 二十个失败任务恰好填满问题列表，未解决告警再追加一个聚合问题。
	for _, tc := range []struct {
		name      string
		alerts    int
		truncated bool
	}{
		{"exact", 0, false}, {"overflow", 20, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := InstanceProblemSummaryRequest{InstanceID: 11, IncludeTasks: true, IncludeAlerts: tc.alerts > 0, TaskLimit: 20, AlertLimit: 20}
			got, err := svc.InstanceProblemSummaryForPrincipalAt(p, req, now)
			require.NoError(t, err)
			require.Len(t, got.Tasks, 20)
			require.Len(t, got.Alerts, tc.alerts)
			require.Len(t, got.Problems, 20)
			require.Equal(t, tc.truncated, got.Truncated)
		})
	}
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
