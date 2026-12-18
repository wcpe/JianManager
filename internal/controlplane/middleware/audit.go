package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"strings"

	"github.com/gin-gonic/gin"
)

// AuditConfig 审计中间件配置。
type AuditConfig struct {
	// RecordFunc 记录审计日志的回调函数。
	// success/errMsg：操作结果——失败操作也留痕并带错误内容（响应 error body 截断）。
	RecordFunc func(userID uint, action, targetType, targetID, detail, ip string, success bool, errMsg string)
}

// auditBodyCaptureMaxBytes 审计捕获请求体的上限。超过则不缓冲（body 原样留给 handler），
// detail 记「过大未捕获」。发布清单等合法 JSON 一般 < 8 MiB，正常捕获不受影响。
const auditBodyCaptureMaxBytes = 8 << 20 // 8 MiB

// Audit 审计日志中间件，自动记录关键操作（成功与失败都记）。
func Audit(cfg AuditConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 配置源路由单独记录固定字段。在输入校验前禁止捕获任何原始绑定数据。
		if strings.HasPrefix(c.FullPath(), "/api/v1/gitops/") {
			c.Next()
			return
		}
		// 制品目录登记的审计由 handler 以含版本 ID 与登记结果的固定字段精确记录，
		// 中间件再记一条只会得到无业务维度的重复行（与配置源同一取舍）。
		if strings.HasPrefix(c.FullPath(), "/api/v1/artifact-catalog") {
			c.Next()
			return
		}
		// 只记录写操作
		method := c.Request.Method
		if method != "GET" && method != "OPTIONS" && method != "HEAD" {
			// 读取请求体用于审计。
			//
			// 修复（客户端分发「上传过大文件报错」）：文件上传（multipart）与分片流（octet-stream）
			// 绝不缓冲——此前 io.ReadAll 会把整个 2GB 上传体读进内存再回填，小内存机器直接 OOM；
			// 且上传的审计 detail 本就该是文件元数据（handler 自己 recordAudit），不需要请求体。
			// JSON 体超过上限同样跳过缓冲（handler 不受影响，仅 detail 记占位）。
			var body []byte
			ct := c.GetHeader("Content-Type")
			isMultipart := strings.HasPrefix(ct, "multipart/form-data")
			isRawStream := strings.HasPrefix(ct, "application/octet-stream")
			declared := c.Request.ContentLength
			skipCapture := isMultipart || isRawStream || declared > auditBodyCaptureMaxBytes
			if c.Request.Body != nil && !skipCapture {
				var err error
				body, err = io.ReadAll(c.Request.Body)
				if err != nil {
					slog.Warn("读取审计请求体失败", "path", c.Request.URL.Path, "error", err)
				}
				c.Request.Body = io.NopCloser(bytes.NewReader(body))
			}

			// 捕获响应体前段：失败时其 error/message 即审计错误内容。
			w := &respCaptureWriter{ResponseWriter: c.Writer, cap: 512}
			c.Writer = w

			// 执行请求
			c.Next()

			// 记录审计日志
			if cfg.RecordFunc != nil {
				userID, _ := c.Get("userId")
				uid, _ := userID.(uint)

				action := determineActionWithBody(method, c.FullPath(), body)
				// 目标 ID 须从真实请求路径取，c.FullPath() 是 /instances/:id 路由模式，
				// 会把审计目标记成占位符 :id（无法定位具体实例）。
				targetType, targetID := determineTarget(c.Request.URL.Path)

				ip := c.ClientIP()
				detail := sanitizeAuditDetail(body)
				if len(detail) > 1024 {
					detail = detail[:1024] + "..."
				}

				if action != "" {
					status := c.Writer.Status()
					success := status < 400
					errMsg := ""
					if !success {
						errMsg = string(w.buf)
					}
					cfg.RecordFunc(uid, action, targetType, targetID, detail, ip, success, errMsg)
				}
			}
		} else {
			c.Next()
		}
	}
}

// sensitiveAuditKeyFragments 命中即掩蔽的键名片段（小写包含比对）。
// 覆盖 password/newPassword/passwd、secret/apiSecret、token/refreshToken 等命名变体。
var sensitiveAuditKeyFragments = []string{"password", "passwd", "secret", "token"}

// sanitizeAuditDetail 把请求体转成可落库的审计 detail：JSON 体递归掩蔽凭据类字段
// （键名含 password/passwd/secret/token，大小写不敏感）为 "***"；非 JSON / 无敏感键原样返回。
// 审计要回答「谁对什么做了什么」，凭据明文不属该范畴——落库即长期泄漏
// （审计页可见可全量导出），如 PUT /users/:id 重置密码的请求体。
func sanitizeAuditDetail(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return string(body)
	}
	var v interface{}
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return string(body)
	}
	masked, changed := maskSensitiveValues(v)
	if !changed {
		return string(body)
	}
	out, err := json.Marshal(masked)
	if err != nil {
		return string(body)
	}
	return string(out)
}

// maskSensitiveValues 递归掩蔽 map/数组里的敏感键值，返回是否有改动（无改动则保留原文）。
func maskSensitiveValues(v interface{}) (interface{}, bool) {
	switch t := v.(type) {
	case map[string]interface{}:
		changed := false
		for k, val := range t {
			if isSensitiveAuditKey(k) {
				t[k] = "***"
				changed = true
				continue
			}
			// payload 是业务正文（常为内嵌 JSON 字符串）：键级掩蔽无法深入字符串内部，
			// 而业务审计边界本就是「payload 不入审计」——整值掩蔽,既不泄漏嵌套凭据也不越界持有业务数据。
			if strings.EqualFold(k, "payload") {
				t[k] = "***"
				changed = true
				continue
			}
			if nv, c := maskSensitiveValues(val); c {
				t[k] = nv
				changed = true
			}
		}
		return t, changed
	case []interface{}:
		changed := false
		for i, item := range t {
			if nv, c := maskSensitiveValues(item); c {
				t[i] = nv
				changed = true
			}
		}
		return t, changed
	default:
		return v, false
	}
}

func isSensitiveAuditKey(key string) bool {
	k := strings.ToLower(key)
	for _, frag := range sensitiveAuditKeyFragments {
		if strings.Contains(k, frag) {
			return true
		}
	}
	return false
}

// determineAction 从 HTTP 方法和路径推断操作名称。
func determineAction(method, path string) string {
	return determineActionWithBody(method, path, nil)
}

func determineActionWithBody(method, path string, body []byte) string {
	path = strings.TrimPrefix(path, "/api/v1")

	switch {
	case method == "POST" && strings.Contains(path, "/auth/login"):
		return "auth.login"
	case method == "POST" && strings.Contains(path, "/auth/register"):
		return "auth.register"
	case method == "POST" && strings.Contains(path, "/instances") && strings.HasSuffix(path, "/start"):
		return "instance.start"
	case method == "POST" && strings.Contains(path, "/instances") && strings.HasSuffix(path, "/stop"):
		return "instance.stop"
	case method == "POST" && strings.Contains(path, "/instances") && strings.HasSuffix(path, "/restart"):
		return "instance.restart"
	case method == "POST" && strings.Contains(path, "/instances") && strings.HasSuffix(path, "/kill"):
		return "instance.kill"
	case method == "POST" && strings.Contains(path, "/instances") && strings.Contains(path, "/processes/") && strings.HasSuffix(path, "/actions"):
		return determineManagedProcessAction(body)
	case method == "POST" && strings.HasSuffix(path, "/plugins/batch-deploy"):
		return "plugin.batchDeploy"
	case method == "POST" && strings.Contains(path, "/plugins") && strings.HasSuffix(path, "/toggle"):
		return "plugin.toggle"
	case method == "POST" && strings.Contains(path, "/plugins"):
		return "plugin.deploy"
	case method == "DELETE" && strings.Contains(path, "/plugins"):
		return "plugin.delete"
	case method == "POST" && strings.HasSuffix(path, "/instances/batch"):
		// 批量操作：危险操作（批量 kill/stop）留痕，请求体含动作与目标。
		return "instance.batch"
	case method == "POST" && strings.HasSuffix(path, "/instances/probe/update"):
		// 批量探针在线更新：留痕，请求体含 ids/filter 与 restart。
		return "probe.update.batch"
	case method == "POST" && strings.Contains(path, "/instances") && strings.HasSuffix(path, "/probe/update"):
		// 单实例探针在线更新：留痕，含目标实例与 restart。
		return "probe.update"
	case method == "POST" && strings.Contains(path, "/instances") && strings.HasSuffix(path, "/business"):
		// JBIS 业务下发由 BusinessHandler 记录结构化审计(business.read/write/call,含 domain/verb/channel
		// 可索引列);中间件再记一条无业务维度的 business.dispatch 只会制造重复且无法与业务筛选组合,
		// 故不再兜底。
		return ""
	case method == "POST" && strings.Contains(path, "/instances"):
		return "instance.create"
	case method == "PUT" && strings.Contains(path, "/instances"):
		return "instance.update"
	case method == "DELETE" && strings.Contains(path, "/instances"):
		return "instance.delete"
	case method == "POST" && strings.HasSuffix(path, "/users/invitations"):
		return "user.invitation.create"
	case method == "DELETE" && strings.Contains(path, "/users/invitations/"):
		return "user.invitation.revoke"
	case method == "POST" && strings.Contains(path, "/users"):
		return "user.create"
	case method == "PUT" && strings.Contains(path, "/users"):
		return "user.update"
	case method == "DELETE" && strings.Contains(path, "/users"):
		return "user.delete"
	case method == "POST" && strings.Contains(path, "/groups"):
		return "group.create"
	case method == "PUT" && strings.Contains(path, "/groups"):
		return "group.update"
	case method == "DELETE" && strings.Contains(path, "/groups"):
		return "group.delete"
	case method == "POST" && strings.Contains(path, "/files/write"):
		return "file.write"
	case method == "POST" && strings.Contains(path, "/files/chmod"):
		return "file.chmod"
	case method == "POST" && strings.Contains(path, "/fs/chmod"):
		return "node.fs.chmod"
	case method == "DELETE" && strings.Contains(path, "/files"):
		return "file.delete"
	case method == "POST" && strings.Contains(path, "/nodes") && strings.HasSuffix(path, "/maintenance"):
		return "node.maintenance"
	case method == "POST" && strings.Contains(path, "/nodes") && strings.HasSuffix(path, "/drain"):
		return "node.drain"
	case method == "DELETE" && strings.Contains(path, "/nodes"):
		return "node.delete"
	default:
		return ""
	}
}

func determineManagedProcessAction(body []byte) string {
	var req struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &req); err == nil && req.Action == "kill_tree" {
		return "process.kill_tree"
	}
	return "process.terminate"
}

// determineTarget 从路径推断操作目标类型和 ID。
func determineTarget(path string) (targetType, targetID string) {
	path = strings.TrimPrefix(path, "/api/v1")

	switch {
	case strings.HasSuffix(path, "/plugins/batch-deploy"):
		return "plugin", "batch-deploy"
	case strings.Contains(path, "/instances/"):
		return "instance", extractID(path, "/instances/")
	case strings.Contains(path, "/users/"):
		return "user", extractID(path, "/users/")
	case strings.Contains(path, "/groups/"):
		return "group", extractID(path, "/groups/")
	case strings.Contains(path, "/nodes/"):
		return "node", extractID(path, "/nodes/")
	default:
		return "", ""
	}
}

// extractID 从路径中提取 ID。
func extractID(path, prefix string) string {
	idx := strings.Index(path, prefix)
	if idx < 0 {
		return ""
	}
	rest := path[idx+len(prefix):]
	// 取到下一个 / 或末尾
	if slashIdx := strings.Index(rest, "/"); slashIdx >= 0 {
		return rest[:slashIdx]
	}
	return rest
}
