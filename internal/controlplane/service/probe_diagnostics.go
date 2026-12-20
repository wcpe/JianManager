package service

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const (
	// ProbeDiagnosticsMaxRequestBytes 约束原始请求体，避免解码或去空白后绕过限制。
	ProbeDiagnosticsMaxRequestBytes = 4 << 10
	// ProbeDiagnosticsMaxResponseBytes 包含最终面向浏览器的响应信封。
	ProbeDiagnosticsMaxResponseBytes = 256 << 10

	// 探针返回的是尚未裁剪的双层 JSON，需容纳整页日志和线程，不能沿用浏览器上限。
	maxDiagnosticReceiptBytes = 8 << 20
	diagnosticTimeout         = "TIMEOUT"
	diagnosticDisconnected    = "PROBE_DISCONNECTED"
	diagnosticUpstream        = "UPSTREAM_ERROR"
	diagnosticUnavailable     = "UNAVAILABLE"
	diagnosticUnsupported     = "UNSUPPORTED_TOOL"
)

// ProbeDiagnosticsResult 只携带投影后的读数，软降级时不保留任何上游正文或异常。
type ProbeDiagnosticsResult struct {
	Available   bool   `json:"available"`
	ReasonCode  string `json:"reasonCode"`
	Data        any    `json:"data"`
	CollectedAt string `json:"collectedAt"`
	Truncated   bool   `json:"truncated"`
}

// ProbeDiagnosticsCatalog 仅反映探针支持的类别，返回会话前仍须按用户权限取交集。
type ProbeDiagnosticsCatalog struct {
	Categories []string `json:"categories"`
}

type diagnosticsQuery struct {
	tool             string
	limit            int
	threadID         *int64
	name             string
	keyword          string
	offset           int64
	sinceMs, untilMs int64
	direction        string
}

// ProbeDiagnostics 在一次查询的总预算内完成寻址和只读请求。此入口不依赖开发模式或外部工具策略。
func (s *BusinessService) ProbeDiagnostics(ctx context.Context, instanceID uint, category string, body []byte) (ProbeDiagnosticsResult, error) {
	query, ok := parseDiagnosticsQuery(category, body)
	if instanceID == 0 || !ok {
		return ProbeDiagnosticsResult{}, ErrInvalidBusinessCommand
	}
	ctx, cancel := context.WithTimeout(ctx, businessDispatchTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return diagnosticFailure(diagnosticTimeout), nil
	}
	inst, node, target, err := s.resolveTarget(ctx, instanceID, probeRPCDomain, probeRPCAction, true)
	switch {
	case ctx.Err() != nil:
		return diagnosticFailure(diagnosticTimeout), nil
	case err != nil:
		return ProbeDiagnosticsResult{}, err
	case inst.Status != model.InstanceStatusRunning:
		return diagnosticFailure("INSTANCE_STOPPED"), nil
	case inst.ProbePort <= 0:
		return diagnosticFailure("PROBE_NOT_DEPLOYED"), nil
	case target.Error != "":
		return diagnosticFailure(diagnosticDisconnected), nil
	}
	call := func(tool string, args, out any) string {
		if ctx.Err() != nil {
			return diagnosticTimeout
		}
		method := "tools/list"
		var params map[string]any
		if tool != "" {
			method = "tools/call"
			params = map[string]any{"name": tool, "arguments": args}
		}
		payload, err := marshalProbeRPC(method, params)
		if err != nil {
			return diagnosticUpstream
		}
		// 每页使用独立的回执，避免上一页的成功状态或正文进入失败分支。
		result := *target
		reply := s.sendToProbe(ctx, inst, node, &result, payload, businessDispatchTimeout, nil)
		if ctx.Err() != nil {
			return diagnosticTimeout
		}
		return decodeDiagnosticReply(reply, tool, out)
	}
	var result ProbeDiagnosticsResult
	switch query.tool {
	case "":
		result = diagnosticsCatalog(call)
	case "thread_top", "thread_dump", "thread_deadlocks":
		result = query.threads(call)
	case "player_lookup":
		result = query.player(call)
	case "log_tail", "log_search":
		result = query.logs(call)
	case "network_forensics_query":
		result = query.evidence(call)
	default:
		return ProbeDiagnosticsResult{}, ErrInvalidBusinessCommand
	}
	if ctx.Err() != nil {
		return diagnosticFailure(diagnosticTimeout), nil
	}
	return result, nil
}

type diagnosticsRPC func(tool string, args, out any) string

func diagnosticFailure(reason string) ProbeDiagnosticsResult {
	return ProbeDiagnosticsResult{ReasonCode: reason, CollectedAt: time.Now().UTC().Format(time.RFC3339)}
}

func diagnosticSuccess(data any, truncated bool) ProbeDiagnosticsResult {
	r := ProbeDiagnosticsResult{Available: true, Data: data, CollectedAt: time.Now().UTC().Format(time.RFC3339), Truncated: truncated}
	// 各投影按行数和字段长度预先裁剪；仍以包含 JSON 转义的完整编码作为最后一道检查。
	if buf, err := json.Marshal(r); err != nil || len(buf) > ProbeDiagnosticsMaxResponseBytes {
		return diagnosticFailure(diagnosticUpstream)
	}
	return r
}

func parseDiagnosticsQuery(category string, body []byte) (diagnosticsQuery, bool) {
	q := diagnosticsQuery{limit: 50}
	if len(body) > ProbeDiagnosticsMaxRequestBytes {
		return q, false
	}
	var mode string
	switch category {
	case "catalog":
		return q, len(body) == 0
	case "threads":
		if !decodeDiagnosticFields(body, map[string]any{"mode": &mode, "limit": &q.limit, "threadId": &q.threadID}) ||
			(q.threadID != nil && (*q.threadID <= 0 || mode != "dump")) {
			return q, false
		}
		switch mode {
		case "top":
			q.tool = "thread_top"
		case "dump":
			q.tool = "thread_dump"
		case "deadlocks":
			q.tool = "thread_deadlocks"
		default:
			return q, false
		}
	case "player":
		if !decodeDiagnosticFields(body, map[string]any{"name": &q.name}) || utf8.RuneCountInString(q.name) > 64 {
			return q, false
		}
		q.tool, q.name = "player_lookup", strings.TrimSpace(q.name)
		return q, q.name != ""
	case "logs":
		var keyword *string
		var offset *int64
		if !decodeDiagnosticFields(body, map[string]any{"mode": &mode, "limit": &q.limit, "query": &keyword, "offset": &offset}) {
			return q, false
		}
		switch mode {
		case "tail":
			if offset != nil || keyword != nil {
				return q, false
			}
			q.tool = "log_tail"
		case "search":
			if keyword == nil || utf8.RuneCountInString(*keyword) > 256 || strings.TrimSpace(*keyword) == "" {
				return q, false
			}
			q.tool, q.keyword = "log_search", strings.TrimSpace(*keyword)
			if offset != nil {
				q.offset = *offset
			}
			if q.offset < 0 {
				return q, false
			}
		default:
			return q, false
		}
	case "evidence":
		var direction *string
		if !decodeDiagnosticFields(body, map[string]any{"sinceMs": &q.sinceMs, "untilMs": &q.untilMs, "direction": &direction, "limit": &q.limit}) ||
			q.sinceMs <= 0 || q.untilMs <= q.sinceMs || q.untilMs-q.sinceMs > time.Hour.Milliseconds() {
			return q, false
		}
		if direction != nil {
			if *direction != "INGRESS" && *direction != "EGRESS" {
				return q, false
			}
			q.direction = *direction
		}
		q.tool = "network_forensics_query"
	default:
		return q, false
	}
	return q, q.limit >= 1 && q.limit <= 200
}

// 标准结构体解码允许大小写别名、重复键覆盖和 null 代替基本类型；这里逐键只绑定一次到指定类型。
func decodeDiagnosticFields(body []byte, fields map[string]any) bool {
	if !utf8.Valid(body) || !json.Valid(body) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] == nil {
			return false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil || bytes.Equal(value, []byte("null")) || json.Unmarshal(value, fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	return true
}

func decodeDiagnosticReply(result *BusinessResult, tool string, out any) string {
	if !result.Available {
		switch result.Error {
		case "探针未连接", "节点未连接", "本节点未启用插件桥":
			return diagnosticDisconnected
		case "探针指令执行超时", businessTimeoutMessage:
			return diagnosticTimeout
		case "未知治理动作:mcp", "本平台未实现治理执行", "代理端不支持治理动作:mcp(请对后端子服执行)":
			return diagnosticUnsupported
		}
		return diagnosticUpstream
	}
	var rpc struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Error   *struct {
			Code    int
			Message string
		} `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	if len(result.Output) > maxDiagnosticReceiptBytes || json.Unmarshal(result.Output, &rpc) != nil || rpc.JSONRPC != "2.0" || rpc.ID != 1 {
		return diagnosticUpstream
	}
	if rpc.Error != nil {
		if rpc.Error.Code == -32601 || (rpc.Error.Code == -32602 && rpc.Error.Message == "未找到 MCP 工具："+tool) {
			return diagnosticUnsupported
		}
		return diagnosticUpstream
	}
	data := rpc.Result
	if tool != "" {
		// 目录是直接的对象，调用结果则封装在唯一的文本项中。绝不把错误文本当作成功响应。
		var result struct {
			IsError bool
			Content []struct{ Type, Text string }
		}
		if json.Unmarshal(data, &result) != nil || result.IsError || len(result.Content) != 1 || result.Content[0].Type != "text" {
			return diagnosticUpstream
		}
		data = []byte(result.Content[0].Text)
		var state struct{ Available *bool }
		if json.Unmarshal(data, &state) != nil {
			return diagnosticUpstream
		}
		if state.Available != nil && !*state.Available {
			return diagnosticUnavailable
		}
	}
	if json.Unmarshal(data, out) != nil {
		return diagnosticUpstream
	}
	return ""
}

func diagnosticsCatalog(call diagnosticsRPC) ProbeDiagnosticsResult {
	var result struct {
		IsError bool
		Tools   []struct{ Name string }
	}
	if reason := call("", nil, &result); reason != "" {
		return diagnosticFailure(reason)
	}
	if result.IsError || result.Tools == nil {
		return diagnosticFailure(diagnosticUpstream)
	}
	seen := make(map[string]bool)
	for _, tool := range result.Tools {
		if tool.Name == "" {
			return diagnosticFailure(diagnosticUpstream)
		}
		seen[tool.Name] = true
	}
	catalog := ProbeDiagnosticsCatalog{Categories: []string{}}
	if seen["thread_top"] || seen["thread_dump"] || seen["thread_deadlocks"] {
		catalog.Categories = append(catalog.Categories, "threads")
	}
	if seen["player_lookup"] {
		catalog.Categories = append(catalog.Categories, "player")
	}
	if seen["log_tail"] || seen["log_search"] {
		catalog.Categories = append(catalog.Categories, "logs")
	}
	if seen["network_forensics_query"] {
		catalog.Categories = append(catalog.Categories, "evidence")
	}
	return diagnosticSuccess(catalog, false)
}
