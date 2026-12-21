package mcp

import (
	"context"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestOverviewTools_AgentTokenUsesActAsUserID(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:mcp_overview_"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Node{}, &model.Instance{}, &model.Task{}, &model.AlertRule{}, &model.AlertEvent{}, &model.RoleTemplate{}, &model.RolePermission{}, &model.UserRoleBinding{}, &model.UserPermissionOverride{}, &model.Group{}, &model.GroupMember{}, &model.GroupInstance{}))
	owner := model.User{Username: "mcp-overview-owner", Password: "x", Role: model.RolePlatformAdmin, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&owner).Error)
	node := model.Node{UUID: "mcp-overview-node", Name: "mcp-node", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(&node).Error)
	instance := model.Instance{UUID: "mcp-overview-instance", NodeID: node.ID, Name: "mcp-instance", Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(&instance).Error)

	p := &service.AgentPrincipal{
		TokenID:           11,
		ActAsUserID:       owner.ID,
		PolicyVersion:     service.AgentPolicyVersionV2,
		Capabilities:      []string{service.AgentCapabilityInstanceRead, service.AgentCapabilityTaskRead, service.AgentCapabilityAlertRead, service.AgentCapabilitySystemRead},
		ScopedInstanceIDs: []uint{instance.ID},
	}
	deps := ToolDeps{AssistantOverview: service.NewAssistantOverviewService(db, service.NewAuthzService(db))}
	for _, name := range []string{"cluster_overview", "list_tasks", "list_alerts", "system_overview"} {
		res := CallTool(context.Background(), deps, p, name, nil)
		require.False(t, res.IsError, "%s 不应因无法确定调用者身份失败: %+v", name, res)
	}
}

func TestAssistantOwnerOf_PreservesLegacyAssistantName(t *testing.T) {
	require.Equal(t, uint(42), assistantOwnerOf(&service.AgentPrincipal{Name: "assistant:42"}))
	require.Equal(t, uint(7), assistantOwnerOf(&service.AgentPrincipal{ActAsUserID: 7, Name: "oauth:client"}))
}
