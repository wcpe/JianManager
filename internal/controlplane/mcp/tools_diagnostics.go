package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// FR-611 排查只读工具：只接收有界筛选参数，输出由 AgentDiagnosticsService 固定投影。
func init() {
	registerToolSpecs(
		toolSpec{
			Def: ToolDef{
				Name:        "node_health_list",
				Description: "列出调用者有权范围内的节点健康摘要，不返回节点密钥或原始错误",
				InputSchema: diagnosticsNodeHealthSchema(),
			},
			Action: service.AgentActionNodeHealthList,
			Exec:   execNodeHealthList,
		},
		toolSpec{
			Def: ToolDef{
				Name:        "instance_health_list",
				Description: "列出调用者有权范围内的实例健康摘要，不返回命令、日志或探针原文",
				InputSchema: diagnosticsInstanceHealthSchema(),
			},
			Action: service.AgentActionInstanceHealthList,
			Exec:   execInstanceHealthList,
		},
		toolSpec{
			Def: ToolDef{
				Name:        "instance_problem_summary",
				Description: "查看一个有权实例的固定分类问题摘要，可按需联合任务和告警摘要",
				InputSchema: diagnosticsProblemSchema(),
			},
			Action: service.AgentActionInstanceProblemSummary,
			Exec:   execInstanceProblemSummary,
		},
	)
}

func diagnosticsNodeHealthSchema() map[string]any {
	return objectSchema(map[string]any{
		"nodeIds": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "maxItems": 100},
		"status":  map[string]any{"type": "string", "enum": []string{"all", "online", "offline", "maintenance", "unknown"}},
		"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
	}, nil)
}

func diagnosticsInstanceHealthSchema() map[string]any {
	return objectSchema(map[string]any{
		"instanceIds": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "maxItems": 100},
		"nodeIds":     map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "maxItems": 100},
		"status":      map[string]any{"type": "string", "enum": []string{"all", "running", "stopped", "starting", "stopping", "crashed", "damaged", "unknown"}},
		"limit":       map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
	}, nil)
}

func diagnosticsProblemSchema() map[string]any {
	return objectSchema(map[string]any{
		"instanceId":    map[string]any{"type": "integer", "minimum": 1},
		"window":        map[string]any{"type": "string", "enum": []string{"1h", "6h", "24h", "7d"}},
		"includeTasks":  map[string]any{"type": "boolean"},
		"includeAlerts": map[string]any{"type": "boolean"},
		"taskLimit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 20},
		"alertLimit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 20},
	}, []string{"instanceId"})
}

func execNodeHealthList(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	if _, err := service.CanDiscover(p, action); err != nil {
		return toolForbidden(err)
	}
	if deps.Diagnostics == nil {
		return toolErr("排查服务不可用")
	}
	req, err := parseNodeHealthRequest(args)
	if err != nil {
		return toolErr(err.Error())
	}
	out, err := deps.Diagnostics.NodeHealthListForPrincipal(p, req)
	if err != nil {
		return diagnosticsServiceError(err)
	}
	return toolOK(out)
}

func execInstanceHealthList(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	if _, err := service.CanDiscover(p, action); err != nil {
		return toolForbidden(err)
	}
	if deps.Diagnostics == nil {
		return toolErr("排查服务不可用")
	}
	req, err := parseInstanceHealthRequest(args)
	if err != nil {
		return toolErr(err.Error())
	}
	out, err := deps.Diagnostics.InstanceHealthListForPrincipal(p, req)
	if err != nil {
		return diagnosticsServiceError(err)
	}
	return toolOK(out)
}

func execInstanceProblemSummary(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	if _, err := service.CanDiscover(p, action); err != nil {
		return toolForbidden(err)
	}
	if deps.Diagnostics == nil {
		return toolErr("排查服务不可用")
	}
	req, err := parseProblemSummaryRequest(args)
	if err != nil {
		return toolErr(err.Error())
	}
	out, err := deps.Diagnostics.InstanceProblemSummaryForPrincipal(p, req)
	if err != nil {
		return diagnosticsServiceError(err)
	}
	return toolOK(out)
}

func parseNodeHealthRequest(args map[string]any) (service.NodeHealthListRequest, error) {
	nodeIDs, err := diagnosticsUintList(args, "nodeIds")
	if err != nil {
		return service.NodeHealthListRequest{}, err
	}
	status, err := diagnosticsEnum(args, "status", "all", map[string]bool{"all": true, "online": true, "offline": true, "maintenance": true, "unknown": true})
	if err != nil {
		return service.NodeHealthListRequest{}, err
	}
	limit, err := diagnosticsLimit(args, "limit", 50, 100)
	if err != nil {
		return service.NodeHealthListRequest{}, err
	}
	return service.NodeHealthListRequest{NodeIDs: nodeIDs, Status: status, Limit: limit}, nil
}

func parseInstanceHealthRequest(args map[string]any) (service.InstanceHealthListRequest, error) {
	instanceIDs, err := diagnosticsUintList(args, "instanceIds")
	if err != nil {
		return service.InstanceHealthListRequest{}, err
	}
	nodeIDs, err := diagnosticsUintList(args, "nodeIds")
	if err != nil {
		return service.InstanceHealthListRequest{}, err
	}
	status, err := diagnosticsEnum(args, "status", "all", map[string]bool{"all": true, "running": true, "stopped": true, "starting": true, "stopping": true, "crashed": true, "damaged": true, "unknown": true})
	if err != nil {
		return service.InstanceHealthListRequest{}, err
	}
	limit, err := diagnosticsLimit(args, "limit", 50, 100)
	if err != nil {
		return service.InstanceHealthListRequest{}, err
	}
	return service.InstanceHealthListRequest{InstanceIDs: instanceIDs, NodeIDs: nodeIDs, Status: status, Limit: limit}, nil
}

func parseProblemSummaryRequest(args map[string]any) (service.InstanceProblemSummaryRequest, error) {
	instanceID, ok := diagnosticsUint(args["instanceId"])
	if !ok || instanceID == 0 {
		return service.InstanceProblemSummaryRequest{}, errors.New("缺少或无效参数 instanceId")
	}
	window, err := diagnosticsEnum(args, "window", "24h", map[string]bool{"1h": true, "6h": true, "24h": true, "7d": true})
	if err != nil {
		return service.InstanceProblemSummaryRequest{}, err
	}
	includeTasks, err := diagnosticsBool(args, "includeTasks", false)
	if err != nil {
		return service.InstanceProblemSummaryRequest{}, err
	}
	includeAlerts, err := diagnosticsBool(args, "includeAlerts", false)
	if err != nil {
		return service.InstanceProblemSummaryRequest{}, err
	}
	taskLimit, err := diagnosticsLimit(args, "taskLimit", 10, 20)
	if err != nil {
		return service.InstanceProblemSummaryRequest{}, err
	}
	alertLimit, err := diagnosticsLimit(args, "alertLimit", 10, 20)
	if err != nil {
		return service.InstanceProblemSummaryRequest{}, err
	}
	return service.InstanceProblemSummaryRequest{InstanceID: instanceID, Window: window, IncludeTasks: includeTasks, IncludeAlerts: includeAlerts, TaskLimit: taskLimit, AlertLimit: alertLimit}, nil
}

func diagnosticsUintList(args map[string]any, key string) ([]uint, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		if typed, ok := raw.([]uint); ok {
			items = make([]any, len(typed))
			for i, value := range typed {
				items[i] = value
			}
		} else {
			return nil, fmt.Errorf("参数 %s 必须是数组", key)
		}
	}
	if len(items) > 100 {
		return nil, fmt.Errorf("参数 %s 最多 100 个目标", key)
	}
	out := make([]uint, 0, len(items))
	seen := make(map[uint]struct{}, len(items))
	for _, item := range items {
		id, ok := diagnosticsUint(item)
		if !ok || id == 0 {
			return nil, fmt.Errorf("参数 %s 含无效 ID", key)
		}
		if _, exists := seen[id]; exists {
			return nil, fmt.Errorf("参数 %s 不得包含重复 ID", key)
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func diagnosticsUint(value any) (uint, bool) {
	switch n := value.(type) {
	case uint:
		return n, true
	case uint64:
		if n > 0 && n <= uint64(^uint(0)) {
			return uint(n), true
		}
	case int:
		if n > 0 {
			return uint(n), true
		}
	case int64:
		if n > 0 && uint64(n) <= uint64(^uint(0)) {
			return uint(n), true
		}
	case float64:
		if n > 0 && n <= math.MaxUint64 && math.Trunc(n) == n {
			return uint(n), true
		}
	case json.Number:
		v, err := n.Int64()
		if err == nil && v > 0 {
			return uint(v), true
		}
	}
	return 0, false
}

func diagnosticsEnum(args map[string]any, key, dflt string, allowed map[string]bool) (string, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return dflt, nil
	}
	value, ok := raw.(string)
	value = strings.TrimSpace(value)
	if !ok || !allowed[value] {
		return "", fmt.Errorf("参数 %s 无效", key)
	}
	return value, nil
}

func diagnosticsBool(args map[string]any, key string, dflt bool) (bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return dflt, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("参数 %s 必须是布尔值", key)
	}
	return value, nil
}

func diagnosticsLimit(args map[string]any, key string, dflt, max int) (int, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return dflt, nil
	}
	value, ok := diagnosticsUint(raw)
	if !ok || value < 1 || value > uint(max) {
		return 0, fmt.Errorf("参数 %s 范围必须为 1-%d", key, max)
	}
	return int(value), nil
}

func diagnosticsServiceError(err error) ToolResult {
	if errors.Is(err, service.ErrAgentForbidden) || errors.Is(err, service.ErrAssistantForbidden) {
		return toolErr("能力/scope 不足或操作被拒绝")
	}
	return toolErr("排查查询失败")
}
