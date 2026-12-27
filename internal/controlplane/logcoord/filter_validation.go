package logcoord

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxFilterExpressionBytes 是 LogsQL 过滤表达式的长度上限。
//
// 用途：拒绝明显异常的巨型表达式，避免把解析成本转嫁给 Worker 的 VictoriaLogs。
// 8KB 足够表达任意现实的排查条件（数百个 OR 项），但对「用超长表达式拖慢查询」
// 这类滥用形成硬边界。
const MaxFilterExpressionBytes = 8 * 1024

// ValidateFilterExpression 校验 LogsQL 过滤表达式的**框架**是否可安全拼接。
//
// 本函数刻意不重新实现 LogsQL 语义，只校验「结构性框架」：引号/括号/区间是否
// 配对、是否含管道与注释、是否含控制字符、是否超长。理由是真正的语义由
// VictoriaLogs 解析，我们只需要保证一件事——**它不会破坏我们拼接的边界**。
//
// 安全模型（重要，修改前必读）：
//
//   - 调用方一律把用户表达式用圆括号包裹后再与结构化条件 AND，形如
//     `(<user>) AND level:ERROR AND log_source_id:"inst:339"`。
//   - 圆括号包裹 + 本函数保证的引号/括号配对，使得用户表达式无法「闭合外层括号
//     再追加 OR 条件」，因此**只能收窄**结果集，不可能扩大。
//   - 授权目标（log_source_id selector）必须由服务端在独立字段里传给 Worker，
//     绝不能作为可被用户输入影响的字符串片段拼接——那是更彻底的隔离。
//   - 禁止管道（|）与注释（#、//、/*）：它们能让过滤条件变成带副作用的查询语句，
//     且统计/导出应走专门的 Stats/Facets/Export 通道，而不是这里。
//
// 返回错误时调用方必须拒绝整个查询，不得退化为「忽略 filter 继续查」——
// 静默忽略会让调用方以为过滤生效，从而误判「没有这类日志」。
func ValidateFilterExpression(expression string) error {
	if len(expression) > MaxFilterExpressionBytes {
		return fmt.Errorf("LogsQL 过滤表达式超过 %d 字节，请缩短条件", MaxFilterExpressionBytes)
	}
	if !utf8.ValidString(expression) {
		return fmt.Errorf("LogsQL 过滤表达式不是有效 UTF-8")
	}
	type group struct {
		open  byte
		comma bool
	}
	var groups []group
	var quote byte
	for i := 0; i < len(expression); i++ {
		ch := expression[i]
		if ch < 0x20 && ch != '\t' && ch != '\n' && ch != '\r' {
			return fmt.Errorf("LogsQL 过滤表达式含不支持的控制字符")
		}
		if quote != 0 {
			if ch == '\\' && quote != '`' && i+1 < len(expression) {
				// 转义序列属于引号内的字面量，不参与结构判定。
				i++
				if expression[i] < 0x20 && expression[i] != '\t' && expression[i] != '\n' && expression[i] != '\r' {
					return fmt.Errorf("LogsQL 过滤表达式含不支持的控制字符")
				}
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'', '`':
			quote = ch
		case '|':
			return fmt.Errorf("此入口仅支持 LogsQL 过滤条件，不支持管道；统计请使用聚合通道")
		case '#':
			return fmt.Errorf("LogsQL 过滤条件不支持注释；请把 # 放在引号内")
		case '/':
			if i+1 < len(expression) && (expression[i+1] == '/' || expression[i+1] == '*') {
				return fmt.Errorf("LogsQL 过滤条件不支持注释；请把文本放在引号内")
			}
		case '(', '[', '{':
			if len(groups) >= 64 {
				return fmt.Errorf("LogsQL 括号嵌套超过 64 层")
			}
			groups = append(groups, group{open: ch})
		case ',':
			if len(groups) > 0 {
				groups[len(groups)-1].comma = true
			}
		case ')', ']', '}':
			if len(groups) == 0 {
				return fmt.Errorf("LogsQL 括号不配对")
			}
			last := groups[len(groups)-1]
			matched := (last.open == '(' && ch == ')') || (last.open == '[' && ch == ']') || (last.open == '{' && ch == '}')
			// LogsQL 区间允许混合开闭：[min,max) 与 (min,max] 都合法。
			if last.comma && ((last.open == '[' && ch == ')') || (last.open == '(' && ch == ']')) {
				matched = true
			}
			if !matched {
				return fmt.Errorf("LogsQL 括号不配对")
			}
			groups = groups[:len(groups)-1]
		}
	}
	if quote != 0 {
		return fmt.Errorf("LogsQL 引号不配对")
	}
	if len(groups) > 0 {
		return fmt.Errorf("LogsQL 括号不配对")
	}
	return nil
}

// CombineFilterWithScope 把已校验的用户表达式与结构化条件用 AND 组合。
//
// 用户表达式一律加圆括号包裹，确保其内部的 OR/NOT 不会越出自身范围去影响
// 授权条件（例如 `a OR b` 若不包裹，会变成 `a OR b AND log_source_id:"inst:1"`，
// 使 `a` 逃出目标约束）。这是「filter 只能收窄」这条安全性质的具体实现点。
//
// 两者皆空时返回空串（表示不加额外过滤）。
func CombineFilterWithScope(expression string, structuredTerms ...string) string {
	terms := make([]string, 0, len(structuredTerms)+1)
	if trimmed := strings.TrimSpace(expression); trimmed != "" {
		terms = append(terms, "("+trimmed+")")
	}
	for _, term := range structuredTerms {
		if trimmed := strings.TrimSpace(term); trimmed != "" {
			terms = append(terms, trimmed)
		}
	}
	return strings.Join(terms, " AND ")
}
