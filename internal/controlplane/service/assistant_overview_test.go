package service

import (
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
