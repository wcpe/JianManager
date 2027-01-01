package mcp

import (
	"context"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func init() {
	registerToolSpecs(
		toolSpec{Def: ToolDef{Name: "maintenance_propose", Description: "提议启停或重启，必须由运维人员从面板接手。仅创建意向，不改动实例。重试使用同一请求标识。", InputSchema: map[string]any{
			"type": "object", "properties": map[string]any{"id": resourceIDProp("实例编号"), "operation": map[string]any{"type": "string", "enum": []string{"start", "stop", "restart"}}, "requestKey": map[string]any{"type": "string", "minLength": 8, "maxLength": 64}}, "required": []string{"id", "operation", "requestKey"}, "additionalProperties": false,
		}}, Action: service.AgentActionMaintenancePropose, Exec: maintenanceTool},
		toolSpec{Def: ToolDef{Name: "maintenance_status", Description: "查询本授权身份提交的维护提议、接手结果和关联执行状态。", InputSchema: idSchema("实例编号")}, Action: service.AgentActionMaintenanceStatus, Exec: maintenanceTool},
		toolSpec{
			Def: ToolDef{
				Name:        "gitops_release_propose",
				Description: "提议在 test 发布本人工作区已提交版本，或按本人历史发布单提议联动回退。仅创建待接手提议，不写入实例。",
				InputSchema: map[string]any{
					"type": "object", "properties": map[string]any{
						"id":          resourceIDProp("实例编号"),
						"operation":   map[string]any{"type": "string", "enum": []string{"test", "rollback"}},
						"requestKey":  map[string]any{"type": "string", "minLength": 8, "maxLength": 64},
						"workspaceId": resourceIDProp("测试发布的个人工作区编号"),
						"commit":      map[string]any{"type": "string", "pattern": "^[0-9a-f]{40}$"},
						"parentId":    resourceIDProp("回退的原发布单编号"),
					},
					"required": []string{"id", "operation", "requestKey"}, "additionalProperties": false,
				},
			},
			Action: service.AgentActionReleasePropose, Exec: maintenanceTool,
		},
		toolSpec{Def: ToolDef{Name: "gitops_release_status", Description: "查询本人发起的实例发布及回退状态，不返回配置正文。", InputSchema: idSchema("实例编号")}, Action: service.AgentActionReleaseStatus, Exec: maintenanceTool},
	)
}
func maintenanceTool(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, e := requireID(args)
	if e != nil || deps.Agent == nil || deps.ReleaseDesk == nil || p == nil || p.ActAsUserID == 0 {
		return toolErr("UNAVAILABLE")
	}
	_, i, e := deps.Agent.AuthorizeInstanceAction(p, action, id)
	if e != nil {
		return toolForbidden(e)
	}
	var item any
	switch action {
	case service.AgentActionMaintenancePropose:
		item, e = deps.ReleaseDesk.ProposeMaintenance(ctx, p, i, stringArg(args, "operation"), stringArg(args, "requestKey"))
	case service.AgentActionMaintenanceStatus:
		item, e = deps.ReleaseDesk.Maintenance(ctx, id, p)
	case service.AgentActionReleasePropose:
		workspace, a := optionalUintArg(args, "workspaceId")
		parent, b := optionalUintArg(args, "parentId")
		if a != nil || b != nil {
			return toolErr("INVALID_REQUEST")
		}
		item, e = deps.ReleaseDesk.ProposeRelease(ctx, p, i, stringArg(args, "requestKey"), service.DeskRequest{
			Target: id, Kind: stringArg(args, "operation"), WorkspaceID: workspace, Commit: stringArg(args, "commit"), ParentID: parent,
		})
	case service.AgentActionReleaseStatus:
		item, e = deps.ReleaseDesk.ReleaseSummaries(ctx, p.ActAsUserID, id)
	default:
		return toolErr("UNAVAILABLE")
	}
	if e != nil {
		return toolErr("REQUEST_BLOCKED")
	}
	return toolOK(item)
}
