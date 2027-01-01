package mcp

import (
	"context"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func init() {
	for _, write := range []bool{false, true} {
		props := map[string]any{"id": resourceIDProp("已有代理实例 ID"), "platform": map[string]any{"type": "string", "enum": []string{"bungeecord", "velocity"}, "description": "实际代理平台"}}
		required := []string{"id", "platform"}
		name, action, desc := "probe_proxy_status", service.AgentActionProxyProbeStatus, "检查已有 BC 或 Velocity 的 ServerProbe 插件、磁盘托管身份与当前桥连接，返回不透明 revision。"
		if write {
			name, action, desc = "probe_proxy_enroll", service.AgentActionProxyProbeEnroll, "给已有 BC 或 Velocity 代理接入或补发 ServerProbe 托管身份。先检查版本，写入后由调用者另行通过 JM 重启并复核连接。"
			props["mode"] = map[string]any{"type": "string", "enum": []string{"attach", "reissue"}, "description": "attach 只补缺，reissue 显式补发"}
			props["expectedRevision"] = stringProp("最近一次 probe_proxy_status 返回的 revision")
			props["confirmInstanceName"] = stringProp("精确确认目标实例名")
			required = append(required, "mode", "expectedRevision", "confirmInstanceName")
		}
		allToolSpecs = append(allToolSpecs, toolSpec{Def: ToolDef{Name: name, Description: desc, InputSchema: map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}}, Action: action, Exec: execProxyProbe})
	}
}

func execProxyProbe(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, err := requireID(args)
	if err != nil {
		return toolErr(err.Error())
	}
	if deps.Agent == nil || deps.ProbeUpdate == nil {
		return toolErr("代理探针管理服务未装配")
	}
	_, inst, err := deps.Agent.AuthorizeInstanceAction(p, action, id)
	if err != nil {
		return toolForbidden(err)
	}
	write := action == service.AgentActionProxyProbeEnroll
	if write {
		confirm, _ := args["confirmInstanceName"].(string)
		if err = requireExactConfirm("confirmInstanceName", inst.Name, confirm); err != nil {
			return toolErr(err.Error())
		}
	}
	op, err := service.ParseProxyProbeOperation(args, write)
	if err != nil {
		return toolErr(err.Error())
	}
	state, err := deps.ProbeUpdate.ManageProxyProbe(ctx, inst.ID, inst.NodeID, inst.UUID, inst.Name, op)
	if err != nil {
		return toolErr(err.Error())
	}
	return toolOK(state)
}
