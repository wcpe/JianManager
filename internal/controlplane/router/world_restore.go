package router

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

type worldRestoreHandler struct {
	svc   *service.WorldRestoreService
	authz *service.AuthzService
}

func (h worldRestoreHandler) register(rg *gin.RouterGroup) {
	group := rg.Group("/instances/:id/world-backups")
	group.GET("/snapshots", h.scoped("backup.read", h.snapshots))
	group.POST("/restore-preflight", h.scoped("backup.restore", h.preflight))
	group.POST("/restores", h.scoped("backup.restore", h.start))
	group.GET("/restores", h.scoped("backup.read", h.runs))
	group.GET("/restores/:runId", h.scopedRun("backup.read", h.detail))
	group.POST("/restores/:runId/cancel", h.scopedRun("backup.restore", h.cancel))
	group.POST("/restores/:runId/retry", h.scopedRun("backup.restore", h.retry))
}

func (h worldRestoreHandler) scoped(node string, fn func(*gin.Context, uint)) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !requireNodes(c, node) {
			return
		}
		id, err := parseID(c)
		if err != nil {
			return
		}
		if !canAccessInstance(c, h.authz, id) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND"})
			return
		}
		fn(c, id)
	}
}

func (h worldRestoreHandler) scopedRun(node string, fn func(*gin.Context, uint, string)) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !requireNodes(c, node) {
			return
		}
		id, err := parseID(c)
		if err != nil {
			return
		}
		runID := c.Param("runId")
		if _, err := uuid.Parse(runID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
			return
		}
		if !canAccessInstance(c, h.authz, id) {
			c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND"})
			return
		}
		fn(c, id, runID)
	}
}

func (h worldRestoreHandler) snapshots(c *gin.Context, id uint) {
	page, e1 := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, e2 := strconv.Atoi(c.DefaultQuery("pageSize", "20"))
	if e1 != nil || e2 != nil || page < 1 || size < 1 || size > 100 || page-1 > math.MaxInt/size {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	var from, to *time.Time
	if value := c.Query("from"); value != "" {
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
			return
		}
		parsed = parsed.UTC()
		from = &parsed
	}
	if value := c.Query("to"); value != "" {
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
			return
		}
		parsed = parsed.UTC()
		to = &parsed
	}
	result, err := h.svc.ListSnapshotsWithRange(id, page, size, from, to)
	if err != nil {
		restoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h worldRestoreHandler) preflight(c *gin.Context, id uint) {
	var in service.WorldRestorePreflightInput
	if c.ShouldBindJSON(&in) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	result, err := h.svc.Preflight(id, in)
	if err != nil {
		restoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h worldRestoreHandler) start(c *gin.Context, id uint) {
	var in service.WorldRestoreRequest
	if c.ShouldBindJSON(&in) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	result, err := h.svc.Start(id, getAccess(c).UserID, in)
	if err != nil {
		restoreError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, result)
}

func (h worldRestoreHandler) runs(c *gin.Context, id uint) {
	page, e1 := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, e2 := strconv.Atoi(c.DefaultQuery("pageSize", "20"))
	state := c.Query("state")
	if e1 != nil || e2 != nil || page < 1 || size < 1 || size > 100 || (state != "" && !validRestoreState(state)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	result, err := h.svc.ListRuns(id, page, size, state)
	if err != nil {
		restoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h worldRestoreHandler) detail(c *gin.Context, id uint, runID string) {
	result, err := h.svc.GetRun(id, runID)
	if err != nil {
		restoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
func (h worldRestoreHandler) cancel(c *gin.Context, id uint, runID string) {
	if err := h.svc.Cancel(id, runID); err != nil {
		restoreError(c, err)
		return
	}
	run, err := h.svc.GetRun(id, runID)
	if err != nil {
		restoreError(c, err)
		return
	}
	c.JSON(http.StatusOK, run)
}
func (h worldRestoreHandler) retry(c *gin.Context, id uint, runID string) {
	var in struct {
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if c.ShouldBindJSON(&in) != nil || in.IdempotencyKey == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	result, err := h.svc.Retry(id, getAccess(c).UserID, runID, in.IdempotencyKey)
	if err != nil {
		restoreError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, result)
}

func validRestoreState(state string) bool {
	switch state {
	case "pending", "validating", "restoring", "trial_starting", "succeeded", "failed", "cancelled", "canceled":
		return true
	default:
		return false
	}
}

func restoreError(c *gin.Context, err error) {
	status, code := http.StatusInternalServerError, "INTERNAL_ERROR"
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, service.ErrRestoreSnapshotNotFound):
		status, code = http.StatusNotFound, "NOT_FOUND"
	case errors.Is(err, service.ErrRestoreInvalidRequest):
		status, code = http.StatusBadRequest, "INVALID_REQUEST"
	case errors.Is(err, service.ErrRestoreInvalidPath):
		status, code = http.StatusUnprocessableEntity, "PATH_NOT_ALLOWED"
	case errors.Is(err, service.ErrRestorePreflightExpired):
		status, code = http.StatusConflict, "PREFLIGHT_EXPIRED"
	case errors.Is(err, service.ErrRestoreInProgress):
		status, code = http.StatusConflict, "RESTORE_IN_PROGRESS"
	case errors.Is(err, service.ErrRestoreRunNotCancelable), errors.Is(err, service.ErrRestoreRunNotRetryable):
		status, code = http.StatusConflict, "INVALID_STATE"
	}
	c.JSON(status, gin.H{"error": code})
}
