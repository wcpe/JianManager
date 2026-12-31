package router

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// BackupHandler 备份路由处理器。
type BackupHandler struct {
	backupSvc *service.BackupService
	authz     *service.AuthzService
}

func NewBackupHandler(backupSvc *service.BackupService, authz *service.AuthzService) *BackupHandler {
	return &BackupHandler{backupSvc: backupSvc, authz: authz}
}

// backupInstanceID 取备份所属实例 id，用于组隔离。
func (h *BackupHandler) backupInstanceID(backupID uint) (uint, error) {
	b, err := h.backupSvc.GetByID(backupID)
	if err != nil {
		return 0, err
	}
	return b.InstanceID, nil
}

func (h *BackupHandler) List(c *gin.Context) {
	if !requireNodes(c, "backup.read") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	if !canAccessInstance(c, h.authz, id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	backups, err := h.backupSvc.ListByInstance(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	c.JSON(http.StatusOK, backups)
}

type createBackupRequest struct {
	Name string `json:"name" binding:"required"`
	// Incremental 为 true 时创建增量备份，挂到该实例最近一次已完成备份后形成链。
	Incremental bool `json:"incremental"`
	// StorageID 指定远程存储后端；缺省存于节点本地。
	StorageID *uint `json:"storageId"`
}

func (h *BackupHandler) Create(c *gin.Context) {
	if !requireNodes(c, "backup.write") {
		return
	}
	instanceID, err := parseID(c)
	if err != nil {
		return
	}
	if !canAccessInstance(c, h.authz, instanceID) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "实例不存在"})
		return
	}
	var req createBackupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	backup, err := h.backupSvc.CreateWithOptions(instanceID, req.Name, service.CreateOptions{
		Incremental: req.Incremental,
		StorageID:   req.StorageID,
	})
	if err != nil {
		if errors.Is(err, service.ErrBackupInFlight) {
			c.JSON(http.StatusConflict, gin.H{"error": "OPERATION_IN_FLIGHT", "message": err.Error()})
			return
		}
		// 增量缺少基准是可预期的业务错误，回 422 便于前端提示先做全量。
		if errors.Is(err, service.ErrNoFullBaseForIncremental) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "BUSINESS_ERROR", "message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	c.JSON(http.StatusCreated, backup)
}

func (h *BackupHandler) Restore(c *gin.Context) {
	if !requireNodes(c, "backup.write") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	instID, ierr := h.backupInstanceID(id)
	if ierr != nil || !canManageInstance(c, h.authz, instID) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "备份不存在"})
		return
	}
	if err := h.backupSvc.Restore(id); err != nil {
		// 实例进程可能存活时拒绝恢复（避免自动存档覆盖恢复结果/损坏文件树），回 409 提示先停止。
		if errors.Is(err, service.ErrInstanceNotStopped) {
			c.JSON(http.StatusConflict, gin.H{"error": "INSTANCE_NOT_STOPPED", "message": err.Error()})
			return
		}
		// 同实例已有恢复在途：409。没有这道门时两次 POST 会各自启动一个恢复，
		// 同时解包覆盖工作目录。
		if errors.Is(err, service.ErrBackupInFlight) {
			c.JSON(http.StatusConflict, gin.H{"error": "OPERATION_IN_FLIGHT", "message": err.Error()})
			return
		}
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "BUSINESS_ERROR", "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "恢复中"})
}

func (h *BackupHandler) Delete(c *gin.Context) {
	if !requireNodes(c, "backup.write") {
		return
	}
	id, err := parseID(c)
	if err != nil {
		return
	}
	instID, ierr := h.backupInstanceID(id)
	if ierr != nil || !canManageInstance(c, h.authz, instID) {
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND", "message": "备份不存在"})
		return
	}
	if err := h.backupSvc.Delete(id); err != nil {
		if errors.Is(err, service.ErrBackupHasIncrementalChildren) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "BUSINESS_ERROR", "message": err.Error()})
			return
		}
		// 在途备份（创建中/恢复中）：409——可重试的业务态，不是服务故障。
		if errors.Is(err, service.ErrBackupInFlight) {
			c.JSON(http.StatusConflict, gin.H{"error": "OPERATION_IN_FLIGHT", "message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

func (h *BackupHandler) RegisterRoutes(rg *gin.RouterGroup) {
	// 实例级备份路由
	rg.GET("/instances/:id/backups", h.List)
	rg.POST("/instances/:id/backups", h.Create)

	// 备份操作路由
	backups := rg.Group("/backups")
	{
		backups.POST("/:id/restore", h.Restore)
		backups.DELETE("/:id", h.Delete)
	}
}
