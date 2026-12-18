package router

import (
	"fmt"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/logcoord"

	"github.com/gin-gonic/gin"
)

// HTTP 过滤表达式仅作过滤用途。VL 负责解析完整语法；本文件的职责是保证
// 用户表达式与结构化条件拼接后不会越出授权边界（详见 logcoord 的校验实现）。

func federationFilter(c *gin.Context) (string, error) {
	advanced := parseBoolParam(c.Query("advanced"))
	expression := strings.TrimSpace(c.Query("keyword"))
	source := strings.ToLower(strings.TrimSpace(c.Query("source")))
	if advanced {
		if expression != "" {
			return "", fmt.Errorf("高级模式请只使用 logsQL，不要同时提供 keyword")
		}
		if c.Query("view") == "platform" || (source != "" && source != "instance") {
			return "", fmt.Errorf("高级 LogsQL 仅适用于实例日志；平台与节点日志请使用文本查询")
		}
		expression = strings.TrimSpace(c.Query("logsQL"))
		if expression == "" {
			return "", fmt.Errorf("高级 LogsQL 不能为空；查询全部实例日志请使用 *")
		}
		// Even administrators cannot accidentally query node process logs through
		// the instance-only workbench. Target authorization is still separate.
		source = "instance"
	} else if c.Query("logsQL") != "" {
		return "", fmt.Errorf("logsQL 需要显式启用 advanced 模式")
	}
	if err := validateLogFilterExpression(expression); err != nil {
		return "", err
	}

	terms := make([]string, 0, 2)
	if level := strings.ToLower(strings.TrimSpace(c.Query("level"))); isFederationLevel(level) {
		terms = append(terms, "level:"+strings.ToUpper(level))
	}
	if prefix, ok := federationSourcePrefix(source); ok {
		terms = append(terms, `log_source_id:"`+prefix+`"`)
	}
	if len(terms) == 0 {
		return expression, nil
	}
	joined := strings.Join(terms, " AND ")
	if expression == "" {
		return joined, nil
	}
	return "(" + expression + ") AND " + joined, nil
}

// validateLogFilterExpression 委托给 logcoord.ValidateFilterExpression。
//
// 校验逻辑只在 logcoord 里维护一份：MCP 与 HTTP 两个入口都必须用同一套框架校验，
// 否则两条路径会出现安全口径分叉（一个入口拦下的表达式从另一个入口能进来）。
// 语义细节与安全模型见 logcoord.ValidateFilterExpression 的文档注释。
func validateLogFilterExpression(expression string) error {
	return logcoord.ValidateFilterExpression(expression)
}
