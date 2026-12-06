package service

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestAssistantPrincipalNodeReadDoesNotInheritInstances OAuth/助手身份的节点可见性
// 必须使用真实节点记录，且不得借节点 scope 扩大实例权限。
func TestAssistantPrincipalNodeReadDoesNotInheritInstances(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.RoleTemplate{}, &model.RolePermission{},
		&model.UserRoleBinding{}, &model.UserPermissionOverride{},
		&model.Node{}, &model.Instance{}, &model.Group{}, &model.GroupMember{}, &model.GroupInstance{},
	))

	user := model.User{Username: "oauth-node-user", Password: "x", Role: model.RoleMember, Status: model.UserStatusActive}
	require.NoError(t, db.Create(&user).Error)
	perm := NewPermissionService(db)
	role, err := perm.CreateRole("node-viewer", "", []string{"node.read"})
	require.NoError(t, err)
	require.NoError(t, perm.BindUserRole(user.ID, role.ID))

	node := model.Node{UUID: "node-uuid-1", Name: "worker-01", Host: "127.0.0.1", GRPCPort: 19090, WSPort: 19091, Secret: "secret"}
	require.NoError(t, db.Create(&node).Error)
	instance := model.Instance{UUID: "inst-uuid-1", NodeID: node.ID, Name: "not-in-user-group", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect}
	require.NoError(t, db.Create(&instance).Error)

	p, err := AssistantPrincipalForOwner(NewAuthzService(db), user.ID)
	require.NoError(t, err)
	require.NotNil(t, p)
	require.Contains(t, p.ScopedNodeIDs, node.ID, "node.read 权限必须解析到真实节点 worker-01")
	require.NotContains(t, p.ScopedInstanceIDs, instance.ID, "节点可见性不得反向授予实例访问")
	require.True(t, p.NodeScopeNoInstanceInheritance, "用户委托身份必须关闭节点 scope 继承实例")
	require.False(t, principalCanAccessInstance(p, instance.ID, node.ID), "执行授权不得借节点 scope 扩大到实例")
}
