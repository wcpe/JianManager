package router

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

const probeDiagnosticsSummaryKey = "probeDiagnosticsSummary"

// 只有四个摘要字段可序列化；实例使用规范化后的数字作为审计目标，绝不保留路径原文。
type probeDiagnosticsSummary struct {
	instanceID uint
	Category   string `json:"category"`
	ResultCode string `json:"resultCode"`
	DurationMs int64  `json:"durationMs"`
	Truncated  bool   `json:"truncated"`
}

func probeDiagnosticsAudit(audit *service.AuditService) gin.HandlerFunc {
	return func(c *gin.Context) {
		category := middleware.ProbeDiagnosticsCategory(c)
		if category == "" {
			c.Next()
			return
		}
		started := time.Now()
		c.Header("Cache-Control", "no-store")
		summary := probeDiagnosticsSummary{Category: category, ResultCode: "INTERNAL_ERROR"}
		// 限定为数据库能表示的正整数；非法目标统一记为零，鉴权后再返回参数错误。
		if id, err := strconv.ParseUint(c.Param("id"), 10, strconv.IntSize-1); err == nil {
			summary.instanceID = uint(id)
		}
		c.Set(probeDiagnosticsSummaryKey, &summary)
		defer func() {
			if audit == nil {
				return
			}
			if c.Writer.Status() == http.StatusUnauthorized {
				summary.ResultCode = "UNAUTHORIZED"
			}
			summary.DurationMs = time.Since(started).Milliseconds()
			audit.RecordResultSafe(getUserID(c), "probe.diagnostics", "instance", strconv.FormatUint(uint64(summary.instanceID), 10),
				marshalAuditDetail(summary), "", summary.ResultCode == "OK", "")
		}()
		c.Next()
	}
}

// 目录和实际查询共享同一套附加权限，不能将探针支持的类别视为授权。
func canReadProbeCategory(access *service.UserAccess, category string) bool {
	switch category {
	case "threads", "runtime_plugins":
		return true
	case "player":
		return access.HasNode("player.read")
	case "logs", "evidence":
		return access.HasNode("log.read")
	default:
		return false
	}
}

func probeDiagnosticsHandler(business *service.BusinessService, authz *service.AuthzService) gin.HandlerFunc {
	return func(c *gin.Context) {
		summary := c.MustGet(probeDiagnosticsSummaryKey).(*probeDiagnosticsSummary)
		fail := func(status int, code string) {
			summary.ResultCode = code
			c.AbortWithStatusJSON(status, gin.H{"error": code})
		}
		access := getAccess(c)
		// 自助令牌可通过常规会话链，但即使其持有人是平台管理员也不能查询诊断。
		_, cli := c.Get(middleware.CtxUserTokenPrincipal)
		if cli || middleware.GetAgentPrincipal(c) != nil || !access.HasNode("instance.read") || !access.HasNode("monitor.read") ||
			(summary.Category != "catalog" && !canReadProbeCategory(access, summary.Category)) {
			fail(http.StatusForbidden, "FORBIDDEN")
			return
		}
		if summary.instanceID == 0 {
			fail(http.StatusBadRequest, "INVALID_REQUEST")
			return
		}
		// 沿用实例组判定，但不能像普通详情接口一样把查询故障也归入不可见。
		visible, err := authz.CanAccessInstance(access, summary.instanceID)
		if err != nil {
			fail(http.StatusInternalServerError, "INTERNAL_ERROR")
			return
		}
		if !visible {
			fail(http.StatusNotFound, "NOT_FOUND")
			return
		}
		if c.Request.URL.RawQuery != "" || c.Request.ContentLength > service.ProbeDiagnosticsMaxRequestBytes {
			fail(http.StatusBadRequest, "INVALID_REQUEST")
			return
		}
		// 分块传输没有可信的声明长度，必须在读取时执行同一字节预算。
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, service.ProbeDiagnosticsMaxRequestBytes))
		if err != nil {
			fail(http.StatusBadRequest, "INVALID_REQUEST")
			return
		}
		if summary.Category == "runtime_plugins" {
			if len(body) != 0 {
				fail(http.StatusBadRequest, "INVALID_REQUEST")
				return
			}
			if !canManageInstance(c, authz, summary.instanceID) {
				fail(http.StatusNotFound, "NOT_FOUND")
				return
			}
			list, err := business.RuntimePlugins(c.Request.Context(), summary.instanceID)
			// RPC 等待期间可能已撤销角色或组成员资格，响应前重读当前授权。
			current, accessErr := authz.LoadUserAccess(access.UserID)
			if accessErr != nil || current.AuthVersion != access.AuthVersion ||
				!current.HasNode("instance.read") || !current.HasNode("monitor.read") {
				fail(http.StatusForbidden, "FORBIDDEN")
				return
			}
			managed, accessErr := authz.CanManageInstance(current, summary.instanceID)
			if errors.Is(err, service.ErrInstanceNotFound) || !managed {
				fail(http.StatusNotFound, "NOT_FOUND")
				return
			}
			if err != nil || accessErr != nil {
				fail(http.StatusInternalServerError, "INTERNAL_ERROR")
				return
			}
			summary.ResultCode = "UNAVAILABLE"
			if list.Available {
				summary.ResultCode = "OK"
			}
			c.JSON(http.StatusOK, list)
			return
		}
		result, err := business.ProbeDiagnostics(c.Request.Context(), summary.instanceID, summary.Category, body)
		if err != nil {
			switch {
			case errors.Is(err, service.ErrInvalidBusinessCommand):
				fail(http.StatusBadRequest, "INVALID_REQUEST")
			case errors.Is(err, service.ErrInstanceNotFound):
				fail(http.StatusNotFound, "NOT_FOUND")
			default:
				fail(http.StatusInternalServerError, "INTERNAL_ERROR")
			}
			return
		}
		if result.Available && summary.Category == "catalog" {
			catalog, ok := result.Data.(service.ProbeDiagnosticsCatalog)
			if !ok {
				fail(http.StatusInternalServerError, "INTERNAL_ERROR")
				return
			}
			allowed := make([]string, 0, len(catalog.Categories))
			for _, category := range catalog.Categories {
				if canReadProbeCategory(access, category) {
					allowed = append(allowed, category)
				}
			}
			result.Data = service.ProbeDiagnosticsCatalog{Categories: allowed}
		}
		encoded, err := json.Marshal(result)
		if err != nil || len(encoded) > service.ProbeDiagnosticsMaxResponseBytes {
			fail(http.StatusInternalServerError, "INTERNAL_ERROR")
			return
		}
		summary.ResultCode = "OK"
		if !result.Available {
			summary.ResultCode = result.ReasonCode
		}
		summary.Truncated = result.Truncated
		c.Data(http.StatusOK, "application/json; charset=utf-8", encoded)
	}
}
