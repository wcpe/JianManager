package router

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

type artifactCatalogHandler struct {
	catalog *service.ArtifactCatalogService
	audit   *service.AuditService
}

func (h artifactCatalogHandler) registerRoutes(rg *gin.RouterGroup) {
	group := rg.Group("/artifact-catalog", func(c *gin.Context) {
		// 目录跨全部实例，节点运维权限不代表可查看所有资产的使用关系。
		if !middleware.IsPlatformAdmin(c) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		}
	})
	group.GET("", h.list)
	group.GET("/assets/:id", h.detail)
	group.POST("", h.register)
}

func (h artifactCatalogHandler) list(c *gin.Context) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, sizeErr := strconv.Atoi(c.DefaultQuery("pageSize", "20"))
	if err != nil || sizeErr != nil || page < 1 || size < 1 {
		catalogError(c, service.ErrInvalidCatalogRequest)
		return
	}
	result, err := h.catalog.List(c.Request.Context(), service.CatalogFilter{Type: service.AssetType(c.Query("type")), Keyword: c.Query("keyword"), State: c.Query("state"), Page: page, PageSize: size})
	if err != nil {
		catalogError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h artifactCatalogHandler) detail(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, strconv.IntSize)
	if err != nil || id == 0 {
		catalogError(c, service.ErrInvalidCatalogRequest)
		return
	}
	result, err := h.catalog.Detail(c.Request.Context(), uint(id))
	if err != nil {
		catalogError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h artifactCatalogHandler) register(c *gin.Context) {
	var req service.CatalogRegister
	uid := middleware.GetUserID(c)
	var versionID uint
	var created bool
	// 审计只记录固定说明和业务码，默认按内部失败记账，避免异常中断时误记成功。
	code, reason := "INTERNAL_ERROR", "制品版本登记失败"
	defer func() {
		if h.audit != nil {
			detail := fmt.Sprintf(`{"versionId":%d,"created":%t}`, versionID, created)
			if code != "" {
				detail = fmt.Sprintf(`{"versionId":%d,"created":%t,"reason":%q}`, versionID, created, code)
			}
			h.audit.RecordResultSafe(uid, "artifact_catalog.register", "asset", strconv.FormatUint(uint64(req.AssetID), 10), detail, c.ClientIP(), code == "", reason)
		}
	}()
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		code, reason = catalogError(c, service.ErrInvalidCatalogRequest), "请求格式不符合登记契约"
		return
	}
	entry, fresh, err := h.catalog.Register(c.Request.Context(), req, uid)
	if err != nil {
		code = catalogError(c, err)
		switch {
		case errors.Is(err, service.ErrInvalidCatalogRequest):
			reason = "登记参数不符合约定"
		case errors.Is(err, service.ErrAssetNotFound):
			reason = "关联资产不存在"
		case errors.Is(err, service.ErrCatalogVersionConflict):
			reason = "该版本身份已绑定其他摘要"
		case errors.Is(err, service.ErrCatalogAssetType):
			reason = "关联资产类型不匹配"
		case errors.Is(err, service.ErrCatalogAssetUnavailable):
			reason = "关联资产存储状态或文件不可用"
		case errors.Is(err, service.ErrChecksumMismatch):
			reason = "资产记录或实际文件摘要不匹配"
		}
		return
	}
	versionID, created, code = *entry.ID, fresh, ""
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, entry)
}

func catalogError(c *gin.Context, err error) string {
	status, code := http.StatusInternalServerError, "INTERNAL_ERROR"
	switch {
	case errors.Is(err, service.ErrInvalidCatalogRequest):
		status, code = http.StatusBadRequest, "INVALID_REQUEST"
	case errors.Is(err, service.ErrAssetNotFound):
		status, code = http.StatusNotFound, "ASSET_NOT_FOUND"
	case errors.Is(err, service.ErrCatalogVersionConflict):
		status, code = http.StatusConflict, "VERSION_CONFLICT"
	case errors.Is(err, service.ErrCatalogAssetType):
		status, code = http.StatusUnprocessableEntity, "ASSET_TYPE_MISMATCH"
	case errors.Is(err, service.ErrCatalogAssetUnavailable):
		status, code = http.StatusUnprocessableEntity, "ASSET_UNAVAILABLE"
	case errors.Is(err, service.ErrChecksumMismatch):
		status, code = http.StatusUnprocessableEntity, "CHECKSUM_MISMATCH"
	}
	c.JSON(status, gin.H{"error": code})
	return code
}
