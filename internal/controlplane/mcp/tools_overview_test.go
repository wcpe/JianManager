package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func newOverviewTools(t *testing.T) (*gorm.DB, ToolDeps, *service.AgentPrincipal) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:mcp_overview_"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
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
	return db, deps, p
}

func TestOverviewTools_FixedSummaries(t *testing.T) {
	db, deps, p := newOverviewTools(t)
	created := time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC)
	task := model.Task{
		TaskID: "1ba8698b-45ac-46d2-b331-b319aadd201f", InstanceID: p.ScopedInstanceIDs[0], CreatedBy: p.ActAsUserID,
		Kind: model.TaskKindBackupCreate, State: model.TaskStateRunning, Progress: 42, CreatedAt: created,
		Title: "用户填写的标题", Detail: "任务详情", Error: "内部异常", Result: "任务结果",
	}
	require.NoError(t, db.Create(&task).Error)
	rule := model.AlertRule{Name: "用户定义的规则", TargetType: "instance", TargetID: &task.InstanceID}
	require.NoError(t, db.Create(&rule).Error)
	event := model.AlertEvent{TargetID: task.InstanceID, RuleID: rule.ID, Level: model.AlertLevelCritical, Message: "用户填写的正文", FiredAt: created}
	require.NoError(t, db.Create(&event).Error)

	t.Run("任务", func(t *testing.T) {
		res := CallTool(context.Background(), deps, p, "list_tasks", map[string]any{"state": "running"})
		require.False(t, res.IsError, "%+v", res)
		require.JSONEq(t, fmt.Sprintf(`[{"id":%d,"taskId":%q,"kind":"backup_create","state":"running","title":"创建备份","progress":42,"createdAt":"2026-03-02T01:00:00Z"}]`, task.ID, task.TaskID), res.Content[0].Text)
	})
	t.Run("告警", func(t *testing.T) {
		res := CallTool(context.Background(), deps, p, "list_alerts", map[string]any{"level": "critical"})
		require.False(t, res.IsError, "%+v", res)
		require.JSONEq(t, fmt.Sprintf(`[{"id":%d,"level":"critical","rule":"rule:%d","targetType":"instance","targetId":"%d","message":"未解决告警","createdAt":"2026-03-02T01:00:00Z"}]`, event.ID, rule.ID, event.TargetID), res.Content[0].Text)
	})
}

func TestOverviewTools_BoundedEnumsAndCounts(t *testing.T) {
	db, deps, p := newOverviewTools(t)
	p.TokenID = 0
	var tasks []model.Task
	for i := range 53 {
		tasks = append(tasks, model.Task{
			TaskID: fmt.Sprintf("原文-%d", i), Kind: "原文类型", State: model.TaskState(fmt.Sprintf("原文状态-%d", i)), Progress: 180,
		})
	}
	require.NoError(t, db.Create(&tasks).Error)
	require.NoError(t, db.Create(&[]model.Instance{
		{UUID: "unknown-1", Name: "unknown-1", Status: "原文甲"}, {UUID: "unknown-2", Name: "unknown-2", Status: "原文乙"},
	}).Error)
	rule := model.AlertRule{Name: "原文规则", TargetType: "原文目标"}
	require.NoError(t, db.Create(&rule).Error)
	require.NoError(t, db.Create(&model.AlertEvent{RuleID: rule.ID, Level: "原文级别", Message: "原文正文"}).Error)
	for _, name := range []string{"list_tasks", "list_alerts", "system_overview"} {
		t.Run(name, func(t *testing.T) {
			var args map[string]any
			if name != "system_overview" {
				args = map[string]any{"limit": 200}
			}
			res := CallTool(context.Background(), deps, p, name, args)
			require.False(t, res.IsError, "%+v", res)
			text := res.Content[0].Text
			require.NotContains(t, text, "原文")
			switch name {
			case "list_tasks":
				var out []service.AssistantTaskBrief
				require.NoError(t, json.Unmarshal([]byte(text), &out))
				require.Len(t, out, 50)
				require.Equal(t, "unknown", out[0].Kind)
				require.Equal(t, "unknown", out[0].State)
				require.Equal(t, 100, out[0].Progress)
			case "list_alerts":
				var out []service.AssistantAlertBrief
				require.NoError(t, json.Unmarshal([]byte(text), &out))
				require.Len(t, out, 1)
				require.Equal(t, "unknown", out[0].Level)
				require.Equal(t, "unknown", out[0].TargetType)
			case "system_overview":
				var out service.AssistantSystemOverview
				require.NoError(t, json.Unmarshal([]byte(text), &out))
				require.Equal(t, map[string]int{"unknown": 53}, out.TaskStateCounts)
				require.Equal(t, map[string]int{"RUNNING": 1, "UNKNOWN": 2}, out.InstanceStates)
			}
		})
	}
}

func TestOverviewTools_FixedQueryErrors(t *testing.T) {
	db, deps, p := newOverviewTools(t)
	failed := db.Session(&gorm.Session{NewDB: true})
	require.Error(t, failed.AddError(errors.New("模拟存储层异常正文")))
	for _, name := range []string{"cluster_overview", "list_tasks", "list_alerts", "system_overview"} {
		t.Run(name, func(t *testing.T) {
			missing := *p
			missing.ActAsUserID++
			require.Equal(t, toolForbidden(service.ErrAgentForbidden), CallTool(context.Background(), deps, &missing, name, nil))
			for _, authDB := range []*gorm.DB{db, failed} {
				broken := ToolDeps{AssistantOverview: service.NewAssistantOverviewService(failed, service.NewAuthzService(authDB))}
				res := CallTool(context.Background(), broken, p, name, nil)
				require.Equal(t, toolErr("概览查询失败"), res)
			}
		})
	}
}

func TestOverviewTools_AgentTokenUsesActAsUserID(t *testing.T) {
	_, deps, p := newOverviewTools(t)
	for _, name := range []string{"cluster_overview", "list_tasks", "list_alerts", "system_overview"} {
		res := CallTool(context.Background(), deps, p, name, nil)
		require.False(t, res.IsError, "%s 不应因无法确定调用者身份失败: %+v", name, res)
	}
}

func TestAssistantOwnerOf_PreservesLegacyAssistantName(t *testing.T) {
	require.Equal(t, uint(42), assistantOwnerOf(&service.AgentPrincipal{Name: "assistant:42"}))
	require.Equal(t, uint(7), assistantOwnerOf(&service.AgentPrincipal{ActAsUserID: 7, Name: "oauth:client"}))
}
