package mcp

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// mcpTextContentMaxBytes 是 MCP 文本正文上限：MCP 只承载小文本，
// 超限内容一律引导走流式传输票据，避免大字节经 JSON-RPC 往返。
const mcpTextContentMaxBytes = 512 * 1024

// ticketGuidance 是超限/二进制场景统一的中文替代路径指引。
const ticketGuidance = "请使用 file_issue_transfer_ticket 申请票据后走流式传输"

// binarySniffBytes 二进制探测采样字节数，与 Worker 索引侧口径一致。
const binarySniffBytes = 8000

// invalidUTF8PercentThreshold 非法 UTF-8 字节占比阈值（百分比），超过即判二进制。
const invalidUTF8PercentThreshold = 30

const (
	// mcpRedactedValue 是 MCP 敏感输出的固定占位符，不能回传部分密钥。
	mcpRedactedValue = "[REDACTED]"
	// 环境变量单值超过此上限时不再尝试保留，避免超大值中遗漏凭据或拖垮响应。
	maxMCPRedactionValueBytes = 64 * 1024
	// 配置/文件正文已经有 MCP 正文上限，此处复用同一上限作为脱敏扫描边界。
	maxMCPRedactionTextBytes = mcpTextContentMaxBytes
)

var (
	// mcpSensitiveKVPattern 覆盖常见的 key=value、key:value、JSON/YAML 内联写法。
	mcpSensitiveKVPattern = regexp.MustCompile(`(?i)(["']?(?:password|passwd|passphrase|secret|token|api[_-]?key|private[_-]?key|jwt|cookie|dsn|credential|authorization|access[_-]?key)["']?\s*[:=]\s*)(["'][^"'\r\n]*["']|[^,\s;}&\]\r\n]+)`)
	// mcpURLCredentialPattern 隐去 URL authority 中的密码段（如 postgres://u:p@host）。
	mcpURLCredentialPattern = regexp.MustCompile(`(?i)(://[^/\s:@]+:)[^@/\s]+(@)`)
	// mcpBearerPattern 隐去常见 HTTP Authorization 凭据。
	mcpBearerPattern = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+`)
	// mcpJWTPattern 隐去未带键名的 JWT 三段式令牌。
	mcpJWTPattern = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`)
	// mcpKnownTokenPattern 覆盖常见提供商令牌，防止它们嵌在普通键值中直接回显。
	mcpKnownTokenPattern = regexp.MustCompile(`(?i)(?:\b(?:sk|pk|rk)-[A-Za-z0-9_-]{16,}|\bgh[pousr]_[A-Za-z0-9]{16,}|\bgithub_pat_[A-Za-z0-9_]{20,}|\bAKIA[0-9A-Z]{16}\b|\bxox[baprs]-[A-Za-z0-9-]{10,})`)
	// mcpPrivateKeyPattern 隐去 PEM 私钥正文，避免仅按键名扫描时漏掉多行内容。
	mcpPrivateKeyPattern = regexp.MustCompile(`(?is)-----BEGIN [^\r\n-]*PRIVATE KEY-----.*?-----END [^\r\n-]*PRIVATE KEY-----`)
)

// isMCPSensitiveKey 判断环境变量或配置字段名是否属于凭据类字段。
func isMCPSensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.Map(func(r rune) rune {
		switch r {
		case '_', '-', '.', '/', ' ', ':':
			return -1
		default:
			return r
		}
	}, strings.TrimSpace(key)))
	for _, marker := range []string{
		"password", "passwd", "passphrase", "secret", "token", "apikey", "privatekey",
		"jwt", "cookie", "dsn", "credential", "authorization", "accesskey", "signingkey",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

// redactMCPText 只替换有明确凭据语义的片段，不对普通配置值做模糊截断。
// 调用方已经执行正文大小校验；这里再次设边界，防止未来新增调用绕过大小闸门。
func redactMCPText(text string) string {
	if text == "" {
		return text
	}
	if len(text) > maxMCPRedactionTextBytes {
		return mcpRedactedValue
	}
	return redactDocument(text)
}

func redactDocument(text string) string {
	text = mcpPrivateKeyPattern.ReplaceAllString(text, mcpRedactedValue)
	text = mcpURLCredentialPattern.ReplaceAllString(text, `${1}`+mcpRedactedValue+`${2}`)
	text = mcpSensitiveKVPattern.ReplaceAllString(text, `${1}`+mcpRedactedValue)
	text = mcpBearerPattern.ReplaceAllString(text, `${1} `+mcpRedactedValue)
	text = mcpKnownTokenPattern.ReplaceAllString(text, mcpRedactedValue)
	text = mcpJWTPattern.ReplaceAllString(text, mcpRedactedValue)
	return text
}

// redactMCPValue 为环境变量单值设独立上限；超限值整体隐藏而非返回前缀。
func redactMCPValue(value string) string {
	if len(value) > maxMCPRedactionValueBytes {
		return mcpRedactedValue
	}
	return redactMCPText(value)
}

// redactMCPEnvMap 复制并脱敏环境变量，不修改 service 返回的原始对象。
func redactMCPEnvMap(env map[string]string) map[string]string {
	if env == nil {
		return nil
	}
	out := make(map[string]string, len(env))
	for key, value := range env {
		if isMCPSensitiveKey(key) {
			out[key] = mcpRedactedValue
			continue
		}
		out[key] = redactMCPValue(value)
	}
	return out
}

// redactMCPConfigFields 依据字段名和字段值同步脱敏表单字段投影。
func redactMCPConfigFields(fields []map[string]any) []map[string]any {
	if fields == nil {
		return nil
	}
	out := make([]map[string]any, 0, len(fields))
	for _, field := range fields {
		copyField := make(map[string]any, len(field))
		for key, value := range field {
			copyField[key] = value
		}
		fieldKey, _ := field["key"].(string)
		if isMCPSensitiveKey(fieldKey) {
			copyField["value"] = mcpRedactedValue
		} else if value, ok := field["value"].(string); ok {
			copyField["value"] = redactMCPValue(value)
		}
		out = append(out, copyField)
	}
	return out
}

// redactMCPAny 递归处理配置校验结果中的自由形态文本，避免错误详情回显凭据。
func redactMCPAny(value any, depth int) any {
	if depth > 8 {
		return mcpRedactedValue
	}
	switch v := value.(type) {
	case string:
		return redactMCPValue(v)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = redactMCPAny(v[i], depth+1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			if isMCPSensitiveKey(key) {
				out[key] = mcpRedactedValue
				continue
			}
			out[key] = redactMCPAny(item, depth+1)
		}
		return out
	default:
		return value
	}
}

// redactMCPConfigReadResult 复制配置读取结果，避免把原文和字段值直接透传给 MCP。
func redactMCPConfigReadResult(result *service.ConfigReadResult) *service.ConfigReadResult {
	if result == nil {
		return nil
	}
	out := *result
	out.Content = redactMCPText(result.Content)
	out.Fields = redactMCPConfigFields(result.Fields)
	if result.Validation != nil {
		out.Validation, _ = redactMCPAny(result.Validation, 0).(map[string]any)
	}
	return &out
}

// redactMCPConfigDiff 复制配置 diff，并覆盖统一 diff 及两侧正文。
func redactMCPConfigDiff(diff *service.ConfigDiff) *service.ConfigDiff {
	if diff == nil {
		return nil
	}
	out := *diff
	out.UnifiedDiff = redactMCPText(diff.UnifiedDiff)
	out.FromContent = redactMCPText(diff.FromContent)
	out.ToContent = redactMCPText(diff.ToContent)
	return &out
}

// redactMCPConfigVersions 仅处理版本元数据中可能由调用者填写的说明字段。
func redactMCPConfigVersions(versions []service.ConfigVersion) []service.ConfigVersion {
	if versions == nil {
		return nil
	}
	out := make([]service.ConfigVersion, len(versions))
	copy(out, versions)
	for i := range out {
		out[i].Message = redactMCPText(out[i].Message)
	}
	return out
}

// redactMCPFileVersionDiff 复制文件 diff，文件版本服务只返回统一 diff 文本。
func redactMCPFileVersionDiff(diff *service.FileVersionDiff) *service.FileVersionDiff {
	if diff == nil {
		return nil
	}
	out := *diff
	out.UnifiedDiff = maskFileText(redactMCPText(diff.UnifiedDiff))
	return &out
}

// callContentTool 内容运维域统一入口：按域依次尝试，未命中返回 handled=false。
func callContentTool(deps ToolDeps, p *service.AgentPrincipal, name, action string, args map[string]any) (ToolResult, bool) {
	if res, ok := callFileTool(deps, p, name, action, args); ok {
		return res, true
	}
	if res, ok := callConfigTool(deps, p, name, action, args); ok {
		return res, true
	}
	if res, ok := callPluginTool(deps, p, name, action, args); ok {
		return res, true
	}
	return callSecretTool(deps, p, name, action, args)
}

// requireTextWithinLimit 校验入参文本不超过 MCP 正文上限。
func requireTextWithinLimit(field, content string) error {
	if len(content) > mcpTextContentMaxBytes {
		return fmt.Errorf("%s 超过 512KiB 上限（当前 %d 字节），%s", field, len(content), ticketGuidance)
	}
	return nil
}

// buildReadTextResult 把读到的原始字节转为 MCP 文本结果：
// 二进制或超限一律拒绝并引导票据，绝不返回截断/损坏内容。
func buildReadTextResult(path string, content []byte) ToolResult {
	if restrictedContentPath(path) {
		return toolErr("TEXT_UNAVAILABLE")
	}
	if looksBinaryContent(content) {
		return toolErr("文件 " + path + " 检测为二进制，无法以文本返回，" + ticketGuidance)
	}
	if len(content) > mcpTextContentMaxBytes {
		return toolErr(fmt.Sprintf("文件 %s 内容超过 512KiB 上限（当前 %d 字节），%s", path, len(content), ticketGuidance))
	}
	return toolOK(map[string]any{"path": path, "size": len(content), "content": maskFileText(string(content))})
}

// looksBinaryContent 判定内容是否为二进制：含 NUL 或非法 UTF-8 占比超阈值。
// 与 Worker 索引侧判定同口径；仅采样首部，避免大文件全量扫描。
func looksBinaryContent(content []byte) bool {
	sample := content
	if len(sample) > binarySniffBytes {
		sample = sample[:binarySniffBytes]
	}
	if len(sample) == 0 {
		return false
	}
	for _, b := range sample {
		if b == 0 {
			return true
		}
	}
	invalid, total := countInvalidUTF8(sample)
	return total > 0 && invalid*100/total > invalidUTF8PercentThreshold
}

// countInvalidUTF8 统计采样中的非法 UTF-8 rune 数与总 rune 数。
func countInvalidUTF8(sample []byte) (invalid, total int) {
	for len(sample) > 0 {
		r, size := utf8.DecodeRune(sample)
		if r == utf8.RuneError && size == 1 {
			invalid++
		}
		total++
		sample = sample[size:]
	}
	return invalid, total
}

// requireExactConfirm 危险操作的服务端精确确认（§2.4）。
// 该函数刻意保持独立无依赖，便于与的 RequiresConfirm 目录机制收敛为一份。
func requireExactConfirm(field, expected, got string) error {
	if strings.TrimSpace(got) == "" {
		return fmt.Errorf("危险操作需显式确认：请提供 %s 且与目标完全一致", field)
	}
	if got != expected {
		return fmt.Errorf("%s 与目标不一致，已拒绝执行", field)
	}
	return nil
}

// authorizeInstanceTool 内容域工具统一的实例授权入口：目标由 CP 可信数据解析。
func authorizeInstanceTool(deps ToolDeps, p *service.AgentPrincipal, action string, args map[string]any) (uint, *ToolResult) {
	id, err := requireID(args)
	if err != nil {
		res := toolErr(err.Error())
		return 0, &res
	}
	if deps.Agent == nil {
		res := toolErr("策略服务不可用")
		return 0, &res
	}
	if _, _, aerr := deps.Agent.AuthorizeInstanceAction(p, action, id); aerr != nil {
		res := toolForbidden(aerr)
		return 0, &res
	}
	return id, nil
}

// requireStringArg 取必填字符串参数。
func requireStringArg(args map[string]any, key string) (string, error) {
	v, ok := args[key]
	if !ok {
		return "", fmt.Errorf("缺少必填参数 %s", key)
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("参数 %s 须为字符串", key)
	}
	return s, nil
}

// optionalStringArg 取可选字符串参数；缺省返回空串。
func optionalStringArg(args map[string]any, key string) (string, error) {
	if _, ok := args[key]; !ok {
		return "", nil
	}
	return requireStringArg(args, key)
}

// optionalBoolArg 取可选布尔参数；缺省返回 false。
func optionalBoolArg(args map[string]any, key string) (bool, error) {
	v, ok := args[key]
	if !ok {
		return false, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("参数 %s 须为布尔值", key)
	}
	return b, nil
}

// stringMapArg 取必填的「字符串→字符串」映射参数（如配置字段补丁）。
func stringMapArg(args map[string]any, key string) (map[string]string, error) {
	v, ok := args[key]
	if !ok {
		return nil, fmt.Errorf("缺少必填参数 %s", key)
	}
	raw, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("参数 %s 须为对象", key)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("参数 %s 不能为空", key)
	}
	out := make(map[string]string, len(raw))
	for k, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("参数 %s.%s 须为字符串", key, k)
		}
		out[k] = s
	}
	return out, nil
}

// optionalUintArg 取可选正整数参数；缺省返回 0。
func optionalUintArg(args map[string]any, key string) (uint, error) {
	v, ok := args[key]
	if !ok {
		return 0, nil
	}
	n, err := toUint(v)
	if err != nil {
		return 0, fmt.Errorf("参数 %s 无效: %w", key, err)
	}
	return n, nil
}

// instancePathSchema 生成「实例 ID + 路径」类工具的 InputSchema。
func instancePathSchema(pathDesc string, pathRequired bool, extra map[string]any, required ...string) map[string]any {
	props := map[string]any{
		"id":   resourceIDProp("实例 ID"),
		"path": map[string]any{"type": "string", "description": pathDesc},
	}
	for k, v := range extra {
		props[k] = v
	}
	req := []string{"id"}
	if pathRequired {
		req = append(req, "path")
	}
	req = append(req, required...)
	return map[string]any{"type": "object", "properties": props, "required": req}
}

// stringProp/numberProp 定义见 tools_bot_schema.go（397/398 共享 schema 小工具）。
