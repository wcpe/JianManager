package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func init() {
	for _, spec := range []struct{ name, action string }{
		{"operations_capabilities", service.AgentActionOpsInventory}, {"operations_preview", service.AgentActionOpsPreview},
		{"operations_advance", service.AgentActionOpsAdvance}, {"operations_request", service.AgentActionOpsRequest}, {"operations_status", service.AgentActionOpsStatus},
	} {
		d, _ := service.DescribeAgentAction(spec.action)
		props := map[string]any{"id": resourceIDProp("首个目标实例")}
		required := []string{"id"}
		switch spec.action {
		case service.AgentActionOpsPreview, service.AgentActionOpsRequest:
			props["kind"] = map[string]any{"type": "string", "enum": []string{"drain", "retire"}}
			for _, k := range []string{"targets", "gateways"} {
				props[k] = map[string]any{"type": "array", "items": resourceIDProp("实例编号"), "uniqueItems": true, "maxItems": 12}
			}
			props["reason"] = stringProp("脱敏变更理由")
			props["refuge"] = resourceIDProp("接收玩家的后端")
			required = append(required, "reason", "kind", "targets")
			if spec.action == service.AgentActionOpsRequest {
				props["digest"] = stringProp("预检返回的完整摘要")
				required = append(required, "digest")
			}
		case service.AgentActionOpsAdvance:
			props["step"] = map[string]any{"type": "string", "enum": []string{"hold", "move", "notice", "stop", "backup", "start", "archive"}}
			props["revision"] = resourceIDProp("最新单据修订")
			props["digest"] = stringProp("预检摘要")
			props["confirmation"] = stringProp("按回执顺序输入所有成员名，逗号分隔")
			required = append(required, "step", "revision", "digest", "confirmation")
			fallthrough
		case service.AgentActionOpsStatus:
			props["operationId"] = resourceIDProp("维护单号")
			required = append(required, "operationId")
		}
		registerToolSpecs(toolSpec{Def: ToolDef{Name: spec.name, Description: d.Summary, InputSchema: map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}}, Action: spec.action, Exec: operationTool})
	}
}

// InstanceCatalog evaluates both discovery and per-instance policy. Tools
// scoped to node and global resources use their own checks. Bot targets
// require a separate resource identity.
func InstanceCatalog(deps ToolDeps, p *service.AgentPrincipal, id uint, dev bool) []AccessTool {
	rows := PolicyCatalog(deps.PrivateAccess, dev)
	visible := map[string]bool{}
	for _, d := range toolsForDeployment(p, dev) {
		visible[d.Name] = true
	}
	var nodeID uint
	if deps.Agent != nil {
		if _, inst, e := deps.Agent.AuthorizeInstanceAction(p, service.AgentActionOpsInventory, id); e == nil && inst != nil {
			nodeID = inst.NodeID
		}
	}
	for j, r := range rows {
		rows[j].Allowed = false
		action, ok := toolActionByName(r.Name)
		if !ok || !r.Allowed {
			continue
		}
		if !visible[r.Name] || deps.Agent == nil {
			rows[j].Restriction = "grant"
			continue
		}
		if !principalToolAllowed(deps, p, action, map[string]any{"id": float64(id)}, false) {
			rows[j].Restriction = "policy"
			continue
		}
		rows[j].Restriction = "resource"
		if nodeID == 0 {
			continue
		}
		var e error
		switch r.Scope {
		case service.AgentResourceInstance:
			_, _, e = deps.Agent.AuthorizeInstanceAction(p, action, id)
		case service.AgentResourceNode:
			_, e = deps.Agent.AuthorizeNodeAction(p, action, nodeID)
		case service.AgentResourceNone:
			_, e = service.Authorize(p, action, service.AgentTrustedTarget{})
		default:
			rows[j].Restriction = "other"
			continue
		}
		if e == nil {
			rows[j].Allowed = true
			rows[j].Restriction = ""
		}
	}
	return rows
}

func operationTool(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, e := requireID(args)
	if e != nil || deps.Agent == nil || p == nil || p.ActAsUserID == 0 {
		return toolErr("FORBIDDEN")
	}
	allowed := func(i uint) bool { _, _, e := deps.Agent.AuthorizeInstanceAction(p, action, i); return e == nil }
	if !allowed(id) {
		return toolErr("FORBIDDEN")
	}
	if action == service.AgentActionOpsInventory {
		items := []AccessTool{}
		for _, r := range InstanceCatalog(deps, p, id, deps.DevMode && deps.DevTopology != nil) {
			if r.Allowed {
				items = append(items, r)
			}
		}
		return toolOK(map[string]any{"instance": id, "items": items, "requiresHuman": []string{"review", "release_execute", "reopen", "detach", "policy", "archive_execute", "purge_archive"}})
	}
	s := deps.ReleaseDesk
	if s == nil {
		return toolErr("UNAVAILABLE")
	}
	var view service.OperationView
	if action == service.AgentActionOpsStatus || action == service.AgentActionOpsAdvance {
		n, err := requireUintArg(args, "operationId")
		if err != nil {
			return toolErr("INVALID_REQUEST")
		}
		if action == service.AgentActionOpsAdvance {
			view, e = s.OperationScope(ctx, p.ActAsUserID, n)
		} else {
			view, e = s.Operation(ctx, p.ActAsUserID, n)
		}
		if e != nil || id != view.TargetID {
			return toolErr("FORBIDDEN")
		}
		for _, row := range view.Members {
			if !allowed(row.ID) {
				return toolErr("FORBIDDEN")
			}
		}
		if action == service.AgentActionOpsAdvance {
			rev, err := requireUintArg(args, "revision")
			if err != nil || p.TokenID == 0 || !view.Delegated || view.AgentToken != p.TokenID || deps.TestLeases == nil || deps.PrivateAccess == nil || deps.PrivateAccess.MCPMode() != "controlled" {
				return toolErr("NOT_DELEGATED")
			}
			for _, m := range view.Members {
				if _, _, err = deps.Agent.AuthorizeInstanceAction(p, service.AgentActionOpsRequest, m.ID); err != nil {
					return toolErr("FORBIDDEN")
				}
			}
			view, e = s.ActOperation(ctx, p.ActAsUserID, n, stringArg(args, "step"), service.OperationInput{Revision: uint64(rev), AgentToken: p.TokenID, Digest: stringArg(args, "digest"), Confirmation: stringArg(args, "confirmation")})
			if e != nil {
				return toolErr("OPERATION_BLOCKED")
			}
		}
	} else {
		var in struct {
			ID uint `json:"id"`
			service.OperationInput
		}
		data, _ := json.Marshal(args)
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || len(in.Targets) == 0 || in.Targets[0] != id || in.Delegate || in.Revision != 0 || in.Confirmation != "" || p.TokenID == 0 {
			return toolErr("INVALID_REQUEST")
		}
		for _, list := range [][]uint{in.Targets, in.Gateways} {
			for _, n := range list {
				if !allowed(n) {
					return toolErr("FORBIDDEN")
				}
			}
		}
		if in.Refuge > 0 && !allowed(in.Refuge) {
			return toolErr("FORBIDDEN")
		}
		in.AgentToken = p.TokenID
		view, e = s.PreviewOperation(ctx, p.ActAsUserID, in.OperationInput, action == service.AgentActionOpsRequest)
		if e != nil {
			return toolErr("OPERATION_BLOCKED")
		}
	}
	return toolOK(map[string]any{"id": view.ID, "kind": view.Kind, "revision": view.Revision, "state": view.State, "digest": view.Digest, "blockers": view.Blockers, "members": view.Members, "delegated": view.Delegated, "busy": view.Busy, "failure": view.Failure})
}
