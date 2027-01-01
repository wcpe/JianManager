package mcp

import (
	"context"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func init() {
	for _, item := range []struct{ name, action, description string }{
		{"service_window_request", service.AgentActionWindowPlan, "提议专用测试入口维护。两端必须已授权。仅创建待复核单，不下发关服或断开玩家。"},
		{"service_window_status", service.AgentActionWindowStatus, "查看维护单、排空人数、快照、联动发布与开放状态。"},
	} {
		registerToolSpecs(toolSpec{Def: ToolDef{Name: item.name, Description: item.description, InputSchema: map[string]any{
			"type": "object", "properties": map[string]any{"id": resourceIDProp("受管后端"), "gateway": resourceIDProp("专用代理")},
			"required": []string{"id", "gateway"}, "additionalProperties": false,
		}}, Action: item.action, Exec: windowTool})
	}
}
func windowTool(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, a := requireID(args)
	edge, b := requireUintArg(args, "gateway")
	if a != nil || b != nil || p == nil || p.ActAsUserID == 0 || deps.ReleaseDesk == nil || deps.Agent == nil {
		return toolErr("INVALID_REQUEST")
	}
	for _, n := range []uint{id, edge} {
		if _, _, e := deps.Agent.AuthorizeInstanceAction(p, action, n); e != nil {
			return toolForbidden(e)
		}
	}
	var v service.WindowView
	var e error
	if action == service.AgentActionWindowPlan {
		v, e = deps.ReleaseDesk.PlanWindow(ctx, p.ActAsUserID, service.WindowInput{Target: id, Gateway: edge, Reason: "Scheduled test maintenance"}, true)
	} else {
		v, e = deps.ReleaseDesk.Window(ctx, p.ActAsUserID, id)
	}
	if e != nil || v.GatewayID != edge {
		return toolErr("WINDOW_UNAVAILABLE")
	}
	return toolOK(map[string]any{"id": v.ID, "state": v.State, "revision": v.Revision, "busy": v.Busy, "blocked": v.Blocked,
		"fresh": v.Fresh, "online": v.Online, "edgeOnline": v.EdgeOnline, "denied": v.Denied, "joined": v.Joined, "snapshotId": v.SnapshotID, "rollable": v.Rollable,
		"restored": v.Restored, "restorePoint": v.RestorePoint, "orderId": v.OrderID, "failure": v.Failure})
}
