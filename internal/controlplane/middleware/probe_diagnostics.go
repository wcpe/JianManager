package middleware

import (
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// ProbeDiagnosticsPath 是会话诊断的路由模板，供路由注册与日志隔离共用。
const ProbeDiagnosticsPath = "/instances/:id/probe/diagnostics"

// RuntimePluginsPath 运行清单与普通磁盘清单使用不同的授权及诊断审计。
const RuntimePluginsPath = "/instances/:id/plugins/runtime"

// ProbeDiagnosticsQueries 返回固定的查询子路径，避免扩大通用审计的豁免范围。
func ProbeDiagnosticsQueries() []string {
	return []string{"threads", "player", "logs", "evidence"}
}

// ProbeDiagnosticsCategory 只认框架已匹配的请求方法与完整模板，不从用户提供的路径提取类别。
func ProbeDiagnosticsCategory(c *gin.Context) string {
	const root = "/api/v1" + ProbeDiagnosticsPath
	switch c.Request.Method {
	case http.MethodGet:
		if c.FullPath() == "/api/v1"+RuntimePluginsPath {
			return "runtime_plugins"
		}
		if c.FullPath() == root {
			return "catalog"
		}
	case http.MethodPost:
		if category, ok := strings.CutPrefix(c.FullPath(), root+"/"); ok && slices.Contains(ProbeDiagnosticsQueries(), category) {
			return category
		}
	}
	return ""
}
