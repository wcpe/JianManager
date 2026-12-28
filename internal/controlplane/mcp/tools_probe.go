package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// probeToolSpecs 定义 ServerProbe 的两个只读诊断入口。
// 托管模式通过 Worker 的反向桥访问探针；探针清单只用于发现，不能授予权限。
var probeToolSpecs = []toolSpec{
	{
		Def: ToolDef{
			Name: "probe_tools",
			Description: "列出实例 ServerProbe 当前支持且获准经此入口调用的只读诊断工具。" +
				"返回的工具名可传给 probe_diagnose。",
			InputSchema: idSchema("实例 ID"),
		},
		Action: service.AgentActionProbeDiagnose,
		Exec:   execProbeTools,
	},
	{
		Def: ToolDef{
			Name: "probe_diagnose",
			Description: "调用实例 ServerProbe 已获准的诊断工具，例如 server_status、thread_top、thread_dump、" +
				"plugin_list、plugin_cpu、log_tail、player_lookup，以及 arthas 全族（execute / watch / trace / " +
				"stack / monitor / profiler / task_* / redefine / retransform / revert / ognl / tt）与火焰图" +
				"（flamegraph_start / stop / view）。先用 probe_tools 查询当前可用名称。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":     resourceIDProp("实例 ID"),
					"tool":   stringProp("探针工具名，如 server_status / thread_top / arthas_trace"),
					"params": map[string]any{"type": "object", "description": "可选：传给该工具的参数对象"},
				},
				"required": []string{"id", "tool"},
			},
		},
		Action: service.AgentActionProbeDiagnose,
		Exec:   execProbeDiagnose,
	},
}

func init() {
	allToolSpecs = append(allToolSpecs, probeToolSpecs...)
}

// probeRPC 经已授权的专用探针调用取回 JSON-RPC result。
func probeRPC(deps ToolDeps, invoke func(*service.BusinessService) (*service.BusinessResult, error)) (json.RawMessage, error) {
	if deps.Business == nil {
		return nil, fmt.Errorf("业务下发服务不可用")
	}
	res, err := invoke(deps.Business)
	if err != nil {
		return nil, err
	}
	if !res.Available {
		msg := res.Error
		if msg == "" {
			msg = "探针不可用（桥未连接或探针未部署）"
		}
		// 用 errors.New 而不是 fmt.Errorf("%s", msg)：msg 来自探针，可能含 % 等格式字符，
		// 拼进格式化串会变成不可预期的输出。
		return nil, errors.New(msg)
	}
	// res.Output 是探针回的整条 JSON-RPC 响应；取出 error 与 result。
	blob, err := json.Marshal(res.Output)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(blob, &resp); err != nil {
		return nil, fmt.Errorf("探针响应无法解析: %w", err)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("探针返回错误 %d: %s", resp.Error.Code, resp.Error.Message)
	}
	return resp.Result, nil
}

// unwrapProbeResult 把探针 tools/call 的 MCP 结果形状拆到内层文本。
//
// 探针与 CP 都是 MCP 端点，自然回的都是 `{content:[{type:text,text:...}]}`。
// 直接透传会形成 content→content→content 的套娃，调用方（模型）要自己拆两层才看到数据。
func unwrapProbeResult(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var wrapped struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil || len(wrapped.Content) == 0 {
		return raw
	}
	// 只在「整个 result 就是一层 MCP content」时拆；否则可能是别的形状。
	inner := wrapped.Content[0].Text
	if inner == "" {
		return raw
	}
	// 内层是 JSON 就规范化成 JSON，否则包成字符串。
	if json.Valid([]byte(inner)) {
		return json.RawMessage(inner)
	}
	b, err := json.Marshal(inner)
	if err != nil {
		return raw
	}
	return b
}

// execProbeTools 列出探针实际返回且已通过只读策略的工具。
func execProbeTools(ctx context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	id, ok := argUint(args, "id")
	if !ok {
		return toolErr("缺少参数 id（实例 ID）")
	}
	// 实例级授权必须显式做。
	//
	// callRegisteredTool 只在 ConfirmField 非空（destructive 工具）时才调
	// authorizeDestructiveTarget；只读工具没有任何统一授权。其他只读工具
	// （agent_get_instance 等）都是在各自 case 里显式调 CanDiscover。
	// 漏掉这一步 = 任意 token 都能读任意实例，跨 scope 越权。
	if res, ok := authorizeProbeTarget(deps, p, action, id); !ok {
		return res
	}
	res, err := probeRPC(deps, func(biz *service.BusinessService) (*service.BusinessResult, error) {
		return biz.ProbeTools(id)
	})
	if err != nil {
		return toolErr(err.Error())
	}
	// 开发模式下门禁整体失效，清单过滤同步放开——否则工具放行了但 Agent 看不见它们。
	filtered, err := filterProbeTools(res, deps.DevMode)
	if err != nil {
		return toolErr(err.Error())
	}
	return toolOK(filtered)
}

// filterProbeTools 保留允许项的原始定义；空交集也返回工具数组，方便客户端区分查询失败。
// devMode 下不做过滤：与 probe_diagnose 的免门禁保持一致，否则清单与实际可调性自相矛盾。
func filterProbeTools(raw json.RawMessage, devMode bool) (map[string][]json.RawMessage, error) {
	var result struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Tools == nil {
		return nil, errors.New("探针工具清单格式无效")
	}
	filtered := make([]json.RawMessage, 0, len(result.Tools))
	for _, entry := range result.Tools {
		var fields map[string]json.RawMessage
		var name string
		if json.Unmarshal(entry, &fields) == nil && json.Unmarshal(fields["name"], &name) == nil &&
			(devMode || service.IsReadOnlyProbeDiagnostic(name)) {
			filtered = append(filtered, entry)
		}
	}
	return map[string][]json.RawMessage{"tools": filtered}, nil
}

// authorizeProbeTarget 对探针代理工具做实例级授权。
//
// 返回 (拒绝结果, false) 表示应直接返回拒绝；(零值, true) 表示放行。
//
// 注意：只传 InstanceID 不够。`principalCanAccessInstance` 的节点分支要求
// `nodeID != 0` 才能命中——而 V2 Token 大量使用「节点 scope 覆盖其下全部实例」的写法。
// 因此必须把实例所属的 nodeID 一并带上，否则节点-scope 的 token 会被误拒。
func authorizeProbeTarget(deps ToolDeps, p *service.AgentPrincipal, action string, instanceID uint) (ToolResult, bool) {
	if p == nil {
		return toolErr("需要有效的 Agent Token"), false
	}
	target := service.AgentTrustedTarget{
		ResourceType: service.AgentResourceInstance,
		InstanceID:   instanceID,
	}
	// 查实例所属节点，供节点 scope 判定。
	//
	// 只在必要时查：实例 scope 直接命中就无需 DB（高频诊断调用下每次多一次查库是白费的）。
	// 而节点 scope 的 token 才需要拿到 nodeID 才能命中 principalCanAccessInstance 的节点分支。
	if !agentScopeHasInstance(p, instanceID) && deps.Instance != nil {
		if inst, err := deps.Instance.GetByID(instanceID); err == nil && inst != nil {
			target.NodeID = inst.NodeID
		}
	}
	if _, err := service.Authorize(p, action, target); err != nil {
		return toolForbidden(err), false
	}
	return ToolResult{}, true
}

// agentScopeHasInstance 报告 Token 的实例 scope 是否直接包含该 id。
func agentScopeHasInstance(p *service.AgentPrincipal, instanceID uint) bool {
	if p == nil {
		return false
	}
	for _, id := range p.ScopedInstanceIDs {
		if id == instanceID {
			return true
		}
	}
	return false
}

// execProbeDiagnose 仅代理通过实例授权和只读策略的探针调用。
func execProbeDiagnose(_ context.Context, deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) ToolResult {
	return execProbeDiagnoseWith(deps, p, action, args, func(id uint, name string, params map[string]any) (json.RawMessage, error) {
		return probeRPC(deps, func(biz *service.BusinessService) (*service.BusinessResult, error) {
			return biz.ProbeDiagnose(id, name, params)
		})
	})
}

func execProbeDiagnoseWith(deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any,
	invoke func(uint, string, map[string]any) (json.RawMessage, error),
) ToolResult {
	id, ok := argUint(args, "id")
	if !ok {
		return toolErr("缺少参数 id（实例 ID）")
	}
	tool, _ := args["tool"].(string)
	if strings.TrimSpace(tool) == "" {
		return toolErr("缺少参数 tool（探针工具名，可先用 probe_tools 获取）")
	}
	var toolArgs map[string]any
	switch v := args["params"].(type) {
	case map[string]any:
		toolArgs = v
	case nil:
		toolArgs = map[string]any{}
	default:
		return toolErr("params 必须是对象")
	}
	// 与 probe_tools 同一道实例级授权（见 authorizeProbeTarget 的说明）。
	if res, ok := authorizeProbeTarget(deps, p, action, id); !ok {
		return res
	}
	// 开发模式（server.dev_mode）下整个门禁失效：server_command / arthas 全族均可下发。
	// 适用场景是受控开发/排障环境；生产配置不得开启。
	if !deps.DevMode {
		if denial := service.ProbeInvocationDenial(tool, toolArgs); denial != "" {
			return toolErr(denial)
		}
	}
	res, err := invoke(id, tool, toolArgs)
	if err != nil {
		return toolErr(err.Error())
	}
	// 探针工具错误不是诊断数据；不把其正文用作错误分类。
	var status *struct {
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(res, &status) != nil || status == nil {
		return toolErr("探针诊断响应格式无效")
	}
	if status.IsError {
		return toolErr("探针诊断失败")
	}
	return toolOK(unwrapProbeResult(res))
}

// probeAuditErrorCode 将诊断专用入口的失败归为固定码，不从工具输出推断原因。
func probeAuditErrorCode(toolName string) string {
	switch toolName {
	case "probe_diagnose":
		return "PROBE_DIAGNOSE_FAILED"
	case "probe_tools":
		return "PROBE_TOOLS_FAILED"
	default:
		return ""
	}
}

// argUint 从参数里取一个正整数（JSON 解出来是 float64）。
func argUint(args map[string]any, key string) (uint, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if n <= 0 {
			return 0, false
		}
		return uint(n), true
	case int:
		if n <= 0 {
			return 0, false
		}
		return uint(n), true
	}
	return 0, false
}
