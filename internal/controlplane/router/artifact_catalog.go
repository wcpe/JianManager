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
	nodes   *service.NodeRuntimeService
	audit   *service.AuditService
}

func (h artifactCatalogHandler) registerRoutes(rg *gin.RouterGroup) {
	group := rg.Group("/artifact-catalog", func(c *gin.Context) {
		// 目录跨全部实例，节点运维权限不代表可查看所有资产的使用关系。
		if !middleware.IsPlatformAdmin(c) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
			return
		}
		c.Next()
	})
	group.GET("", h.list)
	group.GET("/assets/:id", h.detail)
	group.POST("", h.register)
	group.POST("/versions/:id/distribute", h.distribute)
}

func (h artifactCatalogHandler) distribute(c *gin.Context) {
	var req struct {
		NodeID uint `json:"nodeId"`
	}
	var code string
	id, err := strconv.ParseUint(c.Param("id"), 10, strconv.IntSize)
	defer func() {
		if h.audit != nil {
			detail := fmt.Sprintf(`{"nodeId":%d}`, req.NodeID)
			h.audit.RecordResultSafe(middleware.GetUserID(c), "artifact_catalog.distribute", "artifact_catalog_version", strconv.FormatUint(id, 10), detail, c.ClientIP(), code == "", code)
		}
	}()
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	if err != nil || id == 0 || decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF || req.NodeID == 0 {
		code = catalogError(c, service.ErrInvalidCatalogRequest)
		return
	}
	result, err := h.catalog.Distribute(c.Request.Context(), h.nodes, uint(id), req.NodeID)
	if err != nil {
		code = catalogError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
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
	var code string
	// 仅审计资产、版本 ID 和登记结果，畸形请求中的路径或多余字段不得进入审计记录。
	defer func() {
		if h.audit != nil {
			detail := fmt.Sprintf(`{"versionId":%d,"created":%t}`, versionID, created)
			h.audit.RecordResultSafe(uid, "artifact_catalog.register", "asset", strconv.FormatUint(uint64(req.AssetID), 10), detail, c.ClientIP(), code == "", code)
		}
	}()
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		code = catalogError(c, service.ErrInvalidCatalogRequest)
		return
	}
	entry, fresh, err := h.catalog.Register(c.Request.Context(), req, uid)
	if err != nil {
		code = catalogError(c, err)
		return
	}
	versionID, created = *entry.ID, fresh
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
	case errors.Is(err, service.ErrNodeOffline):
		status, code = http.StatusServiceUnavailable, "NODE_OFFLINE"
	case errors.Is(err, service.ErrNodeNotFound):
		status, code = http.StatusNotFound, "NODE_NOT_FOUND"
	case errors.Is(err, service.ErrCatalogNodeUnsupported):
		status, code = http.StatusUnprocessableEntity, "NODE_UNSUPPORTED"
	case errors.Is(err, service.ErrCatalogDistribution):
		status, code = http.StatusBadGateway, "DISTRIBUTION_FAILED"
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
