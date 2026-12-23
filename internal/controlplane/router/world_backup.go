package router

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

type worldBackupHandler struct {
	svc   *service.WorldBackupService
	authz *service.AuthzService
}

func (h worldBackupHandler) register(rg *gin.RouterGroup) {
	group := rg.Group("/instances/:id/world-backups")
	group.GET("/policy", h.scoped("backup.read", h.policy))
	group.GET("/runs", h.scoped("backup.read", h.runs))
	group.GET("/runs/:runId", h.scoped("backup.read", h.run))
	group.PUT("/policy", h.scoped("backup.write", h.putPolicy))
	group.POST("/runs", h.scoped("backup.write", h.start))
}

func (h worldBackupHandler) scoped(node string, fn func(*gin.Context, uint)) gin.HandlerFunc {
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

func (h worldBackupHandler) policy(c *gin.Context, id uint) {
	p, err := h.svc.GetPolicy(id)
	if err != nil {
		worldBackupError(c, err)
		return
	}
	if p != nil && !getAccess(c).IsPlatformAdmin {
		p.PasswordEnv = ""
	}
	c.JSON(http.StatusOK, p)
}

func (h worldBackupHandler) putPolicy(c *gin.Context, id uint) {
	access := getAccess(c)
	if !access.IsPlatformAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		return
	}
	var in service.WorldBackupPolicyInput
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	p, err := h.svc.PutPolicy(id, in, access.UserID)
	if err != nil {
		worldBackupError(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

func (h worldBackupHandler) start(c *gin.Context, id uint) {
	ticket, err := h.svc.Run(id, getAccess(c).UserID)
	if err != nil {
		worldBackupError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, ticket)
}

func (h worldBackupHandler) runs(c *gin.Context, id uint) {
	page, e1 := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, e2 := strconv.Atoi(c.DefaultQuery("pageSize", "20"))
	state := c.Query("state")
	if e1 != nil || e2 != nil || page < 1 || size < 1 || size > 100 || page-1 > math.MaxInt/size || (state != "" && !validWorldBackupState(state)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	result, err := h.svc.ListRuns(id, page, size, state)
	if err != nil {
		worldBackupError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h worldBackupHandler) run(c *gin.Context, id uint) {
	runID := c.Param("runId")
	if _, err := uuid.Parse(runID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	run, err := h.svc.GetRun(id, runID)
	if err != nil {
		worldBackupError(c, err)
		return
	}
	c.JSON(http.StatusOK, run)
}

func validWorldBackupState(state string) bool {
	switch state {
	case "pending", "running", "succeeded", "failed", "interrupted":
		return true
	default:
		return false
	}
}

func worldBackupError(c *gin.Context, err error) {
	status, code := http.StatusInternalServerError, "INTERNAL_ERROR"
	switch {
	case errors.Is(err, service.ErrInstanceNotFound), errors.Is(err, gorm.ErrRecordNotFound):
		status, code = http.StatusNotFound, "NOT_FOUND"
	case errors.Is(err, service.ErrInvalidWorldPolicy):
		status, code = http.StatusUnprocessableEntity, "INVALID_POLICY"
	case errors.Is(err, service.ErrRetentionConfirmRequired):
		status, code = http.StatusUnprocessableEntity, "RETENTION_CONFIRM_REQUIRED"
	case errors.Is(err, service.ErrWorldPolicyChanged):
		status, code = http.StatusConflict, "POLICY_CHANGED"
	case errors.Is(err, service.ErrInstanceNotStopped):
		status, code = http.StatusConflict, "INSTANCE_NOT_STOPPED"
	case errors.Is(err, service.ErrBackupInFlight):
		status, code = http.StatusConflict, "BACKUP_IN_PROGRESS"
	}
	c.JSON(status, gin.H{"error": code})
}
