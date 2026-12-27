package router

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// CapacityHandler 提供 GitOps 逻辑容量基线接口。
type CapacityHandler struct {
	svc *service.CapacityService
}

// NewCapacityHandler 创建容量基线处理器。
func NewCapacityHandler(svc *service.CapacityService) *CapacityHandler {
	return &CapacityHandler{svc: svc}
}

// Create 创建逻辑容量运行。
func (h *CapacityHandler) Create(c *gin.Context) {
	var req service.CreateCapacityRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		capacityError(c, service.ErrCapacityRunInvalid)
		return
	}
	createdBy := currentUserID(c)
	run, _, err := h.svc.Create(req, createdBy)
	if err != nil {
		capacityError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"runId": run.RunID, "taskId": run.TaskID})
}

// Preview 返回逻辑实例配置预览和 P6 分批清单，不创建真实 Worker 或游戏进程。
func (h *CapacityHandler) Preview(c *gin.Context) {
	var req service.CreateCapacityRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		capacityError(c, service.ErrCapacityRunInvalid)
		return
	}
	manifest, err := h.svc.Preview(req)
	if err != nil {
		capacityError(c, err)
		return
	}
	c.JSON(http.StatusOK, manifest)
}

// InvalidateCache 使逻辑配置预览缓存失效。
func (h *CapacityHandler) InvalidateCache(c *gin.Context) {
	var req struct {
		Reason string `json:"reason"`
	}
	if err := bindOptionalJSON(c, &req); err != nil {
		capacityError(c, service.ErrCapacityRunInvalid)
		return
	}
	c.JSON(http.StatusOK, h.svc.InvalidateCache(strings.TrimSpace(req.Reason)))
}

// Resume 从终态运行中续跑未成功的逻辑实例。
func (h *CapacityHandler) Resume(c *gin.Context) {
	run, _, err := h.svc.Resume(c.Param("id"), currentUserID(c))
	if err != nil {
		capacityError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"runId": run.RunID, "taskId": run.TaskID})
}

// List 列出容量运行。
func (h *CapacityHandler) List(c *gin.Context) {
	res, err := h.svc.List(service.CapacityRunListQuery{State: c.Query("state"), Page: parseQueryInt(c, "page", 1), PageSize: parseQueryInt(c, "pageSize", 20)})
	if err != nil {
		capacityError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Get 查询容量运行详情。
func (h *CapacityHandler) Get(c *gin.Context) {
	run, err := h.svc.Get(c.Param("id"))
	if err != nil {
		capacityError(c, err)
		return
	}
	c.JSON(http.StatusOK, run)
}

// Cancel 取消容量运行。
func (h *CapacityHandler) Cancel(c *gin.Context) {
	var req struct {
		Reason string `json:"reason"`
	}
	if err := bindOptionalJSON(c, &req); err != nil {
		capacityError(c, service.ErrCapacityRunInvalid)
		return
	}
	run, err := h.svc.Cancel(c.Param("id"), strings.TrimSpace(req.Reason))
	if err != nil {
		capacityError(c, err)
		return
	}
	c.JSON(http.StatusOK, run)
}

// Metrics 查询容量指标。
func (h *CapacityHandler) Metrics(c *gin.Context) {
	metrics, err := h.svc.Metrics(c.Param("id"))
	if err != nil {
		capacityError(c, err)
		return
	}
	c.JSON(http.StatusOK, metrics)
}

// Report 导出容量报告。
func (h *CapacityHandler) Report(c *gin.Context) {
	format := strings.ToLower(strings.TrimSpace(c.DefaultQuery("format", "json")))
	if format == "csv" {
		data, err := h.svc.ReportCSV(c.Param("id"))
		if err != nil {
			capacityError(c, err)
			return
		}
		c.Header("Content-Type", "text/csv; charset=utf-8")
		c.Data(http.StatusOK, "text/csv; charset=utf-8", data)
		return
	}
	if format != "json" {
		capacityError(c, service.ErrCapacityRunInvalid)
		return
	}
	report, err := h.svc.Report(c.Param("id"))
	if err != nil {
		capacityError(c, err)
		return
	}
	c.JSON(http.StatusOK, report)
}

// RegisterRoutes 注册容量基线路由。
func (h *CapacityHandler) RegisterRoutes(read, write *gin.RouterGroup) {
	read.POST("/gitops/capacity/preview", h.Preview)
	read.GET("/gitops/capacity/runs", h.List)
	read.GET("/gitops/capacity/runs/:id", h.Get)
	read.GET("/gitops/capacity/runs/:id/metrics", h.Metrics)
	read.GET("/gitops/capacity/runs/:id/report", h.Report)
	write.POST("/gitops/capacity/runs", h.Create)
	write.POST("/gitops/capacity/runs/:id/cancel", h.Cancel)
	write.POST("/gitops/capacity/runs/:id/resume", h.Resume)
	write.POST("/gitops/capacity/cache/invalidate", h.InvalidateCache)
}

func capacityError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrCapacityRunInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": err.Error()})
	case errors.Is(err, service.ErrCapacityRunNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": err.Error()})
	case errors.Is(err, service.ErrCapacityRunTerminal):
		c.JSON(http.StatusConflict, gin.H{"error": "RUN_ALREADY_ACTIVE", "message": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "容量运行处理失败"})
	}
}
