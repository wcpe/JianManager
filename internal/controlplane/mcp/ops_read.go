package mcp

import (
	"context"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func init() {
	for _, op := range []struct{ name, action string }{{"schedule_status", service.AgentActionOpsSchedule}, {"onboarding_status", service.AgentActionOpsGuide}, {"onboarding_inventory", service.AgentActionOpsInventoryFiles}, {"gitops_order_diff", service.AgentActionOpsReleaseDiff}} {
		d, _ := service.DescribeAgentAction(op.action)
		props := map[string]any{"id": resourceIDProp("实例编号")}
		required := []string{"id"}
		if op.action == service.AgentActionOpsReleaseDiff {
			props["orderId"] = resourceIDProp("发布单号")
			required = append(required, "orderId")
		}
		registerToolSpecs(toolSpec{Def: ToolDef{Name: op.name, Description: d.Summary, InputSchema: map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}}, Action: op.action, Exec: opsRead})
	}
}
func opsRead(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, e := requireID(args)
	if e != nil || deps.Agent == nil || p == nil || p.ActAsUserID == 0 || deps.ReleaseDesk == nil {
		return toolErr("UNAVAILABLE")
	}
	if _, _, e = deps.Agent.AuthorizeInstanceAction(p, action, id); e != nil {
		return toolErr("FORBIDDEN")
	}
	var out any
	s := deps.ReleaseDesk
	switch action {
	case service.AgentActionOpsSchedule:
		out, e = s.ScheduleSummary(ctx, p.ActAsUserID, id)
	case service.AgentActionOpsGuide:
		v, err := s.Progress(ctx, p.ActAsUserID, id)
		e = err
		v.Source = ""
		out = v
	case service.AgentActionOpsInventoryFiles:
		out, e = s.Inventory(ctx, p.ActAsUserID, id)
	case service.AgentActionOpsReleaseDiff:
		oid, err := requireUintArg(args, "orderId")
		if err != nil {
			return toolErr("INVALID_REQUEST")
		}
		v, err := s.Detail(ctx, p.ActAsUserID, oid)
		if err != nil || v.OwnerID != p.ActAsUserID || v.InstanceID != id {
			return toolErr("FORBIDDEN")
		}
		files := []map[string]any{}
		for _, f := range v.Files {
			files = append(files, map[string]any{"path": f.Path, "before": f.Before.SHA256, "after": f.After.SHA256, "changed": f.Before.SHA256 != f.After.SHA256, "jar": f.After.Jar != nil || f.Before.Jar != nil})
		}
		out = map[string]any{"id": v.ID, "state": v.State, "files": files, "verified": v.VerifiedAt != nil, "needsSync": v.NeedsSync}
	default:
		return toolErr("FORBIDDEN")
	}
	if e != nil {
		return toolErr("UNAVAILABLE")
	}
	return toolOK(out)
}
