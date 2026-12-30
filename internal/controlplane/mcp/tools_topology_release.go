package mcp

import (
	"context"
	"errors"

	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

func init() {
	for _, spec := range []struct{ name, action, description string }{
		{"gitops_topology_preview", service.AgentActionGitOpsTopologyPreview, "仅开发模式。预览已验证的 test/dev 命名空间完整拓扑，返回当前版本、目标版本和计划摘要。"},
		{"gitops_topology_apply", service.AgentActionGitOpsTopologyApply, "仅开发模式。按预览摘要发布已验证的 test/dev 拓扑并回读 Beacon，直接执行并留审计。"},
	} {
		fields := map[string]any{
			"manifestId": resourceIDProp("已验证的拓扑发布清单编号"),
			"namespace":  map[string]any{"type": "string", "enum": []string{"test", "dev"}},
		}
		required := []string{"manifestId", "namespace"}
		if spec.action == service.AgentActionGitOpsTopologyApply {
			fields["planDigest"] = map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$", "description": "使用最近一次预览的完整摘要"}
			required = append(required, "planDigest")
		}
		registerToolSpecs(toolSpec{
			Def:    ToolDef{Name: spec.name, Description: spec.description, InputSchema: map[string]any{"type": "object", "properties": fields, "required": required, "additionalProperties": false}},
			Action: spec.action, Exec: execTopologyRelease,
		})
	}
}

func execTopologyRelease(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	if !deps.DevMode || deps.DevTopology == nil || p.TokenID == 0 {
		return toolForbidden(service.ErrAgentForbidden)
	}
	if _, err := service.CanDiscover(p, action); err != nil {
		return toolForbidden(err)
	}
	id, err := requireUintArg(args, "manifestId")
	ns, _ := args["namespace"].(string)
	if err != nil || (ns != "test" && ns != "dev") {
		return toolErr("清单编号或命名空间无效")
	}
	var out any
	switch action {
	case service.AgentActionGitOpsTopologyPreview:
		if len(args) != 2 {
			return toolErr("预览仅接受清单编号和命名空间")
		}
		out, err = deps.DevTopology.Preview(ctx, p, id, ns)
	case service.AgentActionGitOpsTopologyApply:
		digest, _ := args["planDigest"].(string)
		if len(args) != 3 || len(digest) != 64 {
			return toolErr("请提供完整的预览摘要")
		}
		out, err = deps.DevTopology.Apply(ctx, p, id, ns, digest)
	default:
		return toolForbidden(service.ErrAgentForbidden)
	}
	switch {
	case err == nil:
		return toolOK(out)
	case errors.Is(err, service.ErrTestLeaseBusy), errors.Is(err, service.ErrTestLeaseRequired), errors.Is(err, service.ErrTestLeaseReconcile):
		return toolErr(service.TestLeaseMessage(err))
	case errors.Is(err, service.ErrTopologyForbidden):
		return toolForbidden(service.ErrAgentForbidden)
	case errors.Is(err, topology.ErrDrift):
		return toolErr("拓扑或 Git 版本已变化，请重新预览")
	case errors.Is(err, service.ErrTopologyRecord):
		return toolErr("Beacon 已应用，请重新预览并核对发布回执")
	default:
		return toolErr("拓扑未确认，请核对清单、实例状态和 Beacon 回读结果")
	}
}
