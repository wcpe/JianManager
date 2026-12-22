package mcp

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// 概览类只读工具。
//
// 这些能力只返回聚合值或有界摘要，并统一交给 AssistantOverviewService 做用户 RBAC
// 与 principal 资源 scope 的交集过滤。MCP 层不再从 Name 猜测普通 Agent Token 的用户。
func init() {
	registerToolSpecs(
		toolSpec{
			Def: ToolDef{
				Name:        "cluster_overview",
				Description: "查看集群概览：节点在线数、实例状态分布。只返回聚合值，不返回逐台明细；资源水位请用 node_get_metrics。",
				InputSchema: emptySchema(),
			},
			Action: service.AgentActionClusterOverview,
			Exec:   execClusterOverview,
		},
		toolSpec{
			Def: ToolDef{
				Name:        "list_tasks",
				Description: "列出按创建者和资源范围收敛的最近任务摘要。可用返回的 taskId 查询详情，task_get 需另行授权。",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"limit": map[string]any{"type": "number", "description": "返回条数上限，默认 10，最大 50"},
						"state": map[string]any{"type": "string", "description": "按状态过滤，如 running / succeeded / failed；留空表示不限"},
					},
				},
			},
			Action: service.AgentActionListTasksBrief,
			Exec:   execListTasksBrief,
		},
		toolSpec{
			Def: ToolDef{
				Name:        "list_alerts",
				Description: "按时间倒序列出当前用户可见的未解决告警，可按级别过滤。仅返回规则编号与固定摘要，不含告警原文。",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"limit": map[string]any{"type": "number", "description": "返回条数上限，默认 10，最大 50"},
						"level": map[string]any{"type": "string", "description": "按级别过滤：info / warn / critical；留空表示不限"},
					},
				},
			},
			Action: service.AgentActionListAlertsBrief,
			Exec:   execListAlertsBrief,
		},
		toolSpec{
			Def: ToolDef{
				Name:        "system_overview",
				Description: "查看系统总览：节点、实例状态、未解决告警和任务的有界聚合；不返回逐台明细、日志、命令、环境变量或玩家信息。",
				InputSchema: emptySchema(),
			},
			Action: service.AgentActionSystemOverview,
			Exec:   execSystemOverview,
		},
	)
}

// assistantOwnerOf 保留历史测试与调用兼容，实际解析统一委托给 AgentPrincipal。
func assistantOwnerOf(p *service.AgentPrincipal) uint {
	if p == nil {
		return 0
	}
	return p.SubjectUserID()
}

// 所有概览只投影固定错误，避免把底层查询或鉴权异常交给模型。
func overviewResult(out any, err error) ToolResult {
	if errors.Is(err, service.ErrAssistantForbidden) {
		return toolForbidden(service.ErrAgentForbidden)
	}
	if err != nil {
		return toolErr("概览查询失败")
	}
	return toolOK(out)
}

// execClusterOverview 集群概览（聚合值，不含逐台明细）。
func execClusterOverview(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, _ map[string]any) ToolResult {
	if _, err := service.CanDiscover(p, action); err != nil {
		return toolForbidden(err)
	}
	if deps.AssistantOverview == nil {
		return toolErr("概览查询服务不可用")
	}
	return overviewResult(deps.AssistantOverview.ClusterOverviewForPrincipal(p))
}

// execListTasksBrief 任务摘要列表（按创建者、RBAC 和资源 scope 收敛）。
func execListTasksBrief(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	if _, err := service.CanDiscover(p, action); err != nil {
		return toolForbidden(err)
	}
	if deps.AssistantOverview == nil {
		return toolErr("概览查询服务不可用")
	}
	limit := intArgClamped(args, "limit", 10, 50)
	return overviewResult(deps.AssistantOverview.ListTasksForPrincipal(p, limit, strings.TrimSpace(stringArg(args, "state"))))
}

// execListAlertsBrief 未解决告警摘要列表。
func execListAlertsBrief(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	if _, err := service.CanDiscover(p, action); err != nil {
		return toolForbidden(err)
	}
	if deps.AssistantOverview == nil {
		return toolErr("概览查询服务不可用")
	}
	limit := intArgClamped(args, "limit", 10, 50)
	return overviewResult(deps.AssistantOverview.ListAlertsForPrincipal(p, limit, strings.TrimSpace(stringArg(args, "level"))))
}

// execSystemOverview 系统总览（仅聚合，不返回目标明细）。
func execSystemOverview(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, _ map[string]any) ToolResult {
	if _, err := service.CanDiscover(p, action); err != nil {
		return toolForbidden(err)
	}
	if deps.AssistantOverview == nil {
		return toolErr("概览查询服务不可用")
	}
	return overviewResult(deps.AssistantOverview.SystemOverviewForPrincipal(p))
}

// intArgClamped 读整数参数并夹到 [1, max]；缺省用 dflt。
func intArgClamped(args map[string]any, key string, dflt, max int) int {
	raw, ok := args[key]
	if !ok || raw == nil {
		return dflt
	}
	var v int
	switch n := raw.(type) {
	case float64:
		v = int(n)
	case int:
		v = n
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			v = parsed
		} else {
			return dflt
		}
	default:
		return dflt
	}
	if v <= 0 {
		return dflt
	}
	if v > max {
		return max
	}
	return v
}
