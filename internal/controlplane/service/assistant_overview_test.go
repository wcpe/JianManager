package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newAssistantOverviewTestDB(t *testing.T) (*gorm.DB, *AuthzService) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:assistant_overview_"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.RoleTemplate{}, &model.RolePermission{},
		&model.UserRoleBinding{}, &model.UserPermissionOverride{},
		&model.Group{}, &model.GroupMember{}, &model.GroupInstance{},
		&model.Node{}, &model.Instance{}, &model.Task{},
		&model.AlertRule{}, &model.AlertEvent{},
	))
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db, NewAuthzService(db)
}

func TestAssistantOverview_AgentTokenUsesOwnerAndScopeIntersection(t *testing.T) {
	db, authz := newAssistantOverviewTestDB(t)
	owner := model.User{Username: "overview-owner", Password: "x", Role: model.RolePlatformAdmin, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&owner).Error)
	nodeOne := model.Node{UUID: "overview-node-1", Name: "node-1", Status: model.NodeStatusOnline}
	nodeTwo := model.Node{UUID: "overview-node-2", Name: "node-2", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&nodeOne).Error)
	require.NoError(t, db.Create(&nodeTwo).Error)
	instanceOne := model.Instance{UUID: "overview-instance-1", NodeID: nodeOne.ID, Name: "instance-1", Status: model.InstanceStatusRunning}
	instanceTwo := model.Instance{UUID: "overview-instance-2", NodeID: nodeTwo.ID, Name: "instance-2", Status: model.InstanceStatusCrashed}
	require.NoError(t, db.Create(&instanceOne).Error)
	require.NoError(t, db.Create(&instanceTwo).Error)

	p := &AgentPrincipal{
		TokenID:           9,
		ActAsUserID:       owner.ID,
		PolicyVersion:     AgentPolicyVersionV2,
		ScopedInstanceIDs: []uint{instanceOne.ID},
	}
	out, err := NewAssistantOverviewService(db, authz).ClusterOverviewForPrincipal(p)
	require.NoError(t, err)
	require.NotNil(t, out)
	require.True(t, out.Scoped)
	require.Equal(t, 1, out.NodeCount)
	require.Equal(t, 1, out.InstanceCount)
	require.Equal(t, 1, out.RunningInstanceCount)
	require.Equal(t, 0, out.CrashedInstanceCount)

	nodeScoped := &AgentPrincipal{
		TokenID:       10,
		ActAsUserID:   owner.ID,
		PolicyVersion: AgentPolicyVersionV2,
		ScopedNodeIDs: []uint{nodeTwo.ID},
	}
	nodeOut, err := NewAssistantOverviewService(db, authz).ClusterOverviewForPrincipal(nodeScoped)
	require.NoError(t, err)
	require.Equal(t, 1, nodeOut.InstanceCount, "仅节点 scope 应继承该节点实例")
	require.Equal(t, 0, nodeOut.RunningInstanceCount)
	require.Equal(t, 1, nodeOut.CrashedInstanceCount)
}

func TestAssistantOverview_SystemOverviewReturnsScopedAggregates(t *testing.T) {
	db, authz := newAssistantOverviewTestDB(t)
	owner := model.User{Username: "overview-system-owner", Password: "x", Role: model.RolePlatformAdmin, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&owner).Error)
	node := model.Node{UUID: "overview-system-node", Name: "node-system", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	visible := model.Instance{UUID: "overview-system-visible", NodeID: node.ID, Name: "visible", Status: model.InstanceStatusRunning}
	hidden := model.Instance{UUID: "overview-system-hidden", NodeID: node.ID, Name: "hidden", Status: model.InstanceStatusStopped}
	require.NoError(t, db.Create(&visible).Error)
	require.NoError(t, db.Create(&hidden).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: "overview-task-visible", State: model.TaskStateRunning, Title: "visible", InstanceID: visible.ID, CreatedBy: owner.ID}).Error)
	require.NoError(t, db.Create(&model.Task{TaskID: "overview-task-hidden", State: model.TaskStateFailed, Title: "hidden", InstanceID: hidden.ID, CreatedBy: owner.ID}).Error)
	ruleVisible := model.AlertRule{UUID: "overview-rule-visible", Name: "visible-rule", TargetType: "instance", TargetID: &visible.ID}
	ruleHidden := model.AlertRule{UUID: "overview-rule-hidden", Name: "hidden-rule", TargetType: "instance", TargetID: &hidden.ID}
	require.NoError(t, db.Create(&ruleVisible).Error)
	require.NoError(t, db.Create(&ruleHidden).Error)
	require.NoError(t, db.Create(&model.AlertEvent{RuleID: ruleVisible.ID, TargetID: visible.ID, Level: model.AlertLevelCritical, Message: "visible", FiredAt: time.Now()}).Error)
	require.NoError(t, db.Create(&model.AlertEvent{RuleID: ruleHidden.ID, TargetID: hidden.ID, Level: model.AlertLevelCritical, Message: "hidden", FiredAt: time.Now()}).Error)

	p := &AgentPrincipal{TokenID: 10, ActAsUserID: owner.ID, PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{visible.ID}}
	out, err := NewAssistantOverviewService(db, authz).SystemOverviewForPrincipal(p)
	require.NoError(t, err)
	require.NotNil(t, out)
	require.Equal(t, 1, out.InstanceCount)
	require.Equal(t, 1, out.AlertCount)
	require.Equal(t, 1, out.TaskCount)
	require.Equal(t, 1, out.TaskStateCounts[string(model.TaskStateRunning)])
	require.Equal(t, 0, out.TaskStateCounts[string(model.TaskStateFailed)])
}

func TestAssistantOverview_ResourceIntersection(t *testing.T) {
	db, authz := newAssistantOverviewTestDB(t)
	svc := NewAssistantOverviewService(db, authz)
	owner := model.User{Username: "viewer", Password: "x", Role: model.RoleGroupViewer}
	admin := model.User{Username: "admin", Password: "x", Role: model.RolePlatformAdmin}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, db.Create(&model.UserPermissionOverride{UserID: owner.ID, Node: "node.read", Effect: model.OverrideAllow}).Error)
	// 节点名称可以恰好与另一个节点的数字标识相同，目标匹配只认主键。
	require.NoError(t, db.Create(&[]model.Node{{ID: 10, UUID: "n1", Name: "one"}, {ID: 20, UUID: "n2", Name: "10"}}).Error)
	require.NoError(t, db.Create(&[]model.Instance{
		{ID: 101, UUID: "i1", NodeID: 10, Name: "one"},
		{ID: 102, UUID: "i2", NodeID: 20, Name: "two"},
		{ID: 103, UUID: "i3", NodeID: 20, Name: "other-group"},
	}).Error)
	group := model.Group{Name: "visible"}
	require.NoError(t, db.Create(&group).Error)
	require.NoError(t, db.Create(&model.GroupMember{UserID: owner.ID, GroupID: group.ID}).Error)
	require.NoError(t, db.Create(&[]model.GroupInstance{{GroupID: group.ID, InstanceID: 101}, {GroupID: group.ID, InstanceID: 102}}).Error)
	require.NoError(t, db.Create(&[]model.Task{
		{ID: 1, TaskID: "i1", NodeID: 10, InstanceID: 101, CreatedBy: owner.ID},
		{ID: 2, TaskID: "i2", NodeID: 20, InstanceID: 102, CreatedBy: owner.ID},
		{ID: 3, TaskID: "i3", NodeID: 20, InstanceID: 103, CreatedBy: owner.ID},
		{ID: 4, TaskID: "n1", NodeID: 10, CreatedBy: owner.ID},
		{ID: 5, TaskID: "n2", NodeID: 20, CreatedBy: owner.ID},
		{ID: 6, TaskID: "other-owner", NodeID: 20, InstanceID: 102, CreatedBy: admin.ID},
		{ID: 7, TaskID: "unbound", CreatedBy: owner.ID},
	}).Error)
	require.NoError(t, db.Create(&[]model.AlertRule{
		{ID: 1, UUID: "instance-rule", TargetType: "instance"},
		{ID: 2, UUID: "node-rule", TargetType: "node"},
	}).Error)
	require.NoError(t, db.Create(&[]model.AlertEvent{
		{ID: 1, RuleID: 1, TargetID: 101}, {ID: 2, RuleID: 1, TargetID: 102}, {ID: 3, RuleID: 1, TargetID: 103},
		{ID: 4, RuleID: 2, TargetID: 10}, {ID: 5, RuleID: 2, TargetID: 20}, {ID: 6, RuleID: 2, TargetID: 20, Resolved: true},
	}).Error)

	mixed := AgentPrincipal{TokenID: 1, ActAsUserID: owner.ID, PolicyVersion: AgentPolicyVersionV2, ScopedInstanceIDs: []uint{101}, ScopedNodeIDs: []uint{20}}
	legacy := mixed
	legacy.PolicyVersion = AgentPolicyVersionV1
	nodeOnly := AgentPrincipal{TokenID: 2, ActAsUserID: admin.ID, PolicyVersion: AgentPolicyVersionV1, ScopedNodeIDs: []uint{20}}
	noInherit := nodeOnly
	noInherit.PolicyVersion, noInherit.NodeScopeNoInstanceInheritance = AgentPolicyVersionV2, true
	adminToken := nodeOnly
	adminToken.PolicyVersion = AgentPolicyVersionV2
	for _, tc := range []struct {
		name      string
		principal AgentPrincipal
		instances int
		tasks     []uint
		alerts    []uint
	}{
		{"节点和实例先并再交用户组", mixed, 2, []uint{1, 2, 5}, []uint{1, 2, 5}},
		{"旧策略仅显式实例", legacy, 1, []uint{1, 5}, []uint{1, 5}},
		{"旧策略仅节点", nodeOnly, 0, []uint{5}, []uint{5}},
		{"关闭节点继承", noInherit, 0, []uint{5}, []uint{5}},
		{"管理员令牌仍受范围限制", adminToken, 2, []uint{2, 3, 5, 6}, []uint{2, 3, 5}},
		{"空范围不回退全量", AgentPrincipal{ActAsUserID: admin.ID, TokenID: 3, PolicyVersion: AgentPolicyVersionV2}, 0, nil, nil},
		{"委托按实时用户范围", AgentPrincipal{ActAsUserID: owner.ID, Name: "oauth:app", ScopedInstanceIDs: []uint{103}}, 2, []uint{1, 2, 4, 5, 7}, []uint{1, 2, 4, 5}},
		{"旧助手管理员", AgentPrincipal{Name: fmt.Sprintf("assistant:%d", admin.ID)}, 3, []uint{1, 2, 3, 4, 5, 6, 7}, []uint{1, 2, 3, 4, 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tasks, err := svc.ListTasksForPrincipal(&tc.principal, 10, "")
			require.NoError(t, err)
			var taskIDs, alertIDs []uint
			for _, task := range tasks {
				taskIDs = append(taskIDs, task.ID)
			}
			require.ElementsMatch(t, tc.tasks, taskIDs)
			alerts, err := svc.ListAlertsForPrincipal(&tc.principal, 10, "")
			require.NoError(t, err)
			for _, alert := range alerts {
				alertIDs = append(alertIDs, alert.ID)
			}
			require.ElementsMatch(t, tc.alerts, alertIDs)
			out, err := svc.SystemOverviewForPrincipal(&tc.principal)
			require.NoError(t, err)
			require.Equal(t, tc.instances, out.InstanceCount)
			require.Equal(t, len(tc.tasks), out.TaskCount)
			require.Equal(t, len(tc.alerts), out.AlertCount)
			require.Equal(t, tc.principal.TokenID != 0 || tc.principal.ActAsUserID == owner.ID, out.Scoped)
		})
	}

	require.NoError(t, db.Create(&model.UserPermissionOverride{UserID: owner.ID, Node: "instance.read", Effect: model.OverrideDeny}).Error)
	tasks, err := svc.ListTasksForPrincipal(&mixed, 10, "")
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Equal(t, uint(5), tasks[0].ID)
	alerts, err := svc.ListAlertsForPrincipal(&mixed, 10, "")
	require.NoError(t, err)
	require.Len(t, alerts, 1)
	require.Equal(t, uint(5), alerts[0].ID)
	_, err = svc.ClusterOverviewForPrincipal(&mixed)
	require.ErrorIs(t, err, ErrAssistantForbidden)
	_, err = svc.SystemOverviewForPrincipal(&mixed)
	require.ErrorIs(t, err, ErrAssistantForbidden)
}

func TestRequireOverviewPermissionSeparatesTaskAndAlertRead(t *testing.T) {
	limited := &overviewAccess{access: &UserAccess{Nodes: map[string]struct{}{"instance.read": {}}}}
	require.Error(t, requireOverviewPermission(limited, "task.read"))
	require.Error(t, requireOverviewPermission(limited, "alert.read"))
	limited.access.Nodes["task.read"] = struct{}{}
	require.NoError(t, requireOverviewPermission(limited, "task.read"))
	require.Error(t, requireOverviewPermission(limited, "alert.read"))
	admin := &overviewAccess{access: &UserAccess{IsPlatformAdmin: true}}
	require.NoError(t, requireOverviewPermission(admin, "task.read"))
}

func TestAssistantOverview_DeniesTaskAndAlertWithoutDedicatedPermissions(t *testing.T) {
	overview := NewAssistantOverviewService(nil, nil)
	limited := &overviewAccess{access: &UserAccess{Nodes: map[string]struct{}{"instance.read": {}}}}
	_, err := overview.listTasks(limited, 10, "")
	require.Error(t, err)
	_, err = overview.listAlerts(limited, 10, "")
	require.Error(t, err)
	_, err = overview.systemOverview(limited)
	require.Error(t, err)
}
