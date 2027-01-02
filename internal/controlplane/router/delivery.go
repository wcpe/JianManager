package router

import (
	"encoding/json"
	"errors"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

// DeliveryHandler 是 P6 GitOps 交付看板的最小 HTTP 适配层。
type DeliveryHandler struct {
	svc  *service.DeliveryService
	auth *service.AuthzService
}

func NewDeliveryHandler(svc *service.DeliveryService, auth *service.AuthzService) *DeliveryHandler {
	return &DeliveryHandler{svc: svc, auth: auth}
}

func (h *DeliveryHandler) RegisterRoutes(rg *gin.RouterGroup, read, write, reclaim gin.HandlerFunc) {
	g := rg.Group("/gitops")
	if read != nil {
		g.Use(read)
	}
	g.GET("/deliveries", h.List)
	g.GET("/deliveries/:id", h.Get)
	g.GET("/deliveries/:id/targets", h.Targets)
	g.GET("/deliveries/:id/steps", h.Steps)
	g.GET("/deliveries/:id/events", h.Events)
	g.GET("/reclaims/:id", h.Reclaim)
	if write != nil {
		g.POST("/deliveries", write, h.Create)
		g.POST("/deliveries/:id/approve", write, h.Approve)
		g.POST("/deliveries/:id/pause", write, h.Pause)
		g.POST("/deliveries/:id/resume", write, h.Resume)
	}
	if reclaim != nil {
		g.POST("/reclaims/preview", reclaim, h.ReclaimPreview)
		g.POST("/reclaims", reclaim, h.ConfirmReclaim)
	}
	// 兼容看板侧使用的资源化路径。
	if write != nil {
		g.POST("/deliveries/:id/reclaim-preview", write, h.ReclaimPreviewForDelivery)
		g.POST("/deliveries/:id/reclaim-confirm", write, h.ConfirmReclaim)
	}
}

// 核对证据可能来自包含其它实例的批次。仅不限范围的管理员可见引用编号。
func showEvidenceIDs(c *gin.Context) bool {
	a := getAccess(c)
	return a != nil && a.IsPlatformAdmin && a.TokenScopedNodeIDs == nil && a.TokenScopedInstanceIDs == nil && middleware.GetAgentPrincipal(c) == nil && middleware.GetUserTokenPrincipal(c) == nil
}

func projectDeliveryEvidence(c *gin.Context, b *model.DeliveryBatch) {
	if b.JarReceipt != "" {
		var r model.JarReceipt
		if json.Unmarshal([]byte(b.JarReceipt), &r) != nil || !gitops.VerifiedJarReceipt(*b, r.TargetID) {
			b.JarReceipt = ""
		}
	}
	if b.Verification != nil && len(b.Verification.EvidenceBatches) > 0 && !showEvidenceIDs(c) {
		proof := *b.Verification
		proof.EvidenceBatches = nil
		proof.EvidenceRestricted = true
		b.Verification = &proof
	}
}

func (h *DeliveryHandler) List(c *gin.Context) {
	ids, restricted, ok := h.scope(c)
	if !ok {
		return
	}
	rows, total, err := h.svc.ListVisible(c.Query("state"), c.Query("manifestId"), deliveryQueryInt(c, "page", 1), deliveryQueryInt(c, "pageSize", 20), ids, restricted)
	if err != nil {
		h.err(c, err)
		return
	}
	for i := range rows {
		projectDeliveryEvidence(c, &rows[i])
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

func (h *DeliveryHandler) Create(c *gin.Context) {
	var in service.DeliveryInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	if h.auth == nil || getAccess(c) == nil {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		return
	}
	for _, id := range in.TargetIDs {
		if allowed, e := h.auth.CanManageInstance(getAccess(c), id); e != nil || !allowed {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
			return
		}
	}
	if in.JarLockID != "" || in.JarLockDigest != "" {
		if !canCreateArtifactLock(getAccess(c)) || middleware.GetAgentPrincipal(c) != nil || middleware.GetUserTokenPrincipal(c) != nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
			return
		}
	}
	row, reused, err := h.svc.Create(in, currentUserID(c))
	if err != nil {
		h.err(c, err)
		return
	}
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	if !reused && row.State == model.DeliveryBatchPending {
		go func(id uint) {
			if err := h.svc.Execute(id); err != nil {
				// 失败已写入目标和事件状态，HTTP 请求不能伪造成功。
			}
		}(row.ID)
	}
	projectDeliveryEvidence(c, row)
	c.JSON(status, row)
}

func (h *DeliveryHandler) Approve(c *gin.Context) {
	access := getAccess(c)
	if access == nil || !access.Can("approval.decide") || middleware.GetAgentPrincipal(c) != nil || middleware.GetUserTokenPrincipal(c) != nil {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
		return
	}
	id, ok := h.visibleID(c)
	if !ok {
		return
	}
	var body struct {
		Revision uint64 `json:"revision"`
		Comment  string `json:"comment"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	row, err := h.svc.Approve(id, body.Revision, body.Comment, currentUserID(c))
	if err != nil {
		h.err(c, err)
		return
	}
	go func() { _ = h.svc.Execute(id) }()
	c.JSON(http.StatusOK, row)
}

func (h *DeliveryHandler) Events(c *gin.Context) {
	id, ok := h.visibleID(c)
	if !ok {
		return
	}
	rows, next, err := h.svc.Events(id, c.Query("cursor"), deliveryQueryInt(c, "limit", 50))
	if err != nil {
		h.err(c, err)
		return
	}
	var cursor any
	if next != "" {
		cursor = next
	}
	if !showEvidenceIDs(c) {
		for i := range rows {
			switch rows[i].Kind {
			case "delivery.historical_readback", "delivery.superseded", "delivery.runtime_verified":
				rows[i].Payload = ""
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "nextCursor": cursor})
}

func (h *DeliveryHandler) Reclaim(c *gin.Context) {
	id, ok := parseDeliveryID(c)
	if !ok {
		return
	}
	row, err := h.svc.Reclaim(id)
	if err != nil {
		h.err(c, err)
		return
	}
	c.JSON(http.StatusOK, row)
}

func (h *DeliveryHandler) Get(c *gin.Context) {
	id, ok := h.visibleID(c)
	if !ok {
		return
	}
	row, err := h.svc.Get(id)
	if err != nil {
		h.err(c, err)
		return
	}
	projectDeliveryEvidence(c, row)
	c.JSON(http.StatusOK, row)
}

func (h *DeliveryHandler) Targets(c *gin.Context) {
	id, ok := h.visibleID(c)
	if !ok {
		return
	}
	rows, total, err := h.svc.Targets(id, c.Query("state"), deliveryQueryInt(c, "page", 1), deliveryQueryInt(c, "pageSize", 50))
	if err != nil {
		h.err(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows, "total": total})
}

func (h *DeliveryHandler) Steps(c *gin.Context) {
	id, ok := h.visibleID(c)
	if !ok {
		return
	}
	targetID := uint(deliveryQueryInt(c, "targetId", 0))
	rows, err := h.svc.Steps(id, targetID)
	if err != nil {
		h.err(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rows})
}

func (h *DeliveryHandler) Pause(c *gin.Context) {
	id, ok := h.visibleID(c)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&body)
	row, err := h.svc.Pause(id, body.Reason)
	if err != nil {
		h.err(c, err)
		return
	}
	c.JSON(http.StatusOK, row)
}

func (h *DeliveryHandler) Resume(c *gin.Context) {
	id, ok := h.visibleID(c)
	if !ok {
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	_ = c.ShouldBindJSON(&body)
	row, err := h.svc.Resume(id, body.Mode)
	if err != nil {
		h.err(c, err)
		return
	}
	c.JSON(http.StatusAccepted, row)
}

func (h *DeliveryHandler) ReclaimPreview(c *gin.Context) {
	var body struct {
		ManifestID string `json:"manifestId"`
		TargetID   uint   `json:"targetId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	row, err := h.svc.ReclaimPreview(body.ManifestID, body.TargetID)
	if err != nil {
		h.err(c, err)
		return
	}
	if !row.Eligible {
		c.JSON(http.StatusUnprocessableEntity, row)
		return
	}
	c.JSON(http.StatusOK, row)
}

func (h *DeliveryHandler) ReclaimPreviewForDelivery(c *gin.Context) {
	id, ok := h.visibleID(c)
	if !ok {
		return
	}
	batch, err := h.svc.Get(id)
	if err != nil {
		h.err(c, err)
		return
	}
	var body struct {
		TargetID uint `json:"targetId"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	row, err := h.svc.ReclaimPreview(batch.ManifestID, body.TargetID)
	if err != nil {
		h.err(c, err)
		return
	}
	c.JSON(http.StatusOK, row)
}

func (h *DeliveryHandler) ConfirmReclaim(c *gin.Context) {
	var body struct {
		PreviewID      string `json:"previewId"`
		Confirm        string `json:"confirm"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return
	}
	row, err := h.svc.ConfirmReclaim(body.PreviewID, body.Confirm, body.IdempotencyKey, currentUserID(c))
	if err != nil {
		h.err(c, err)
		return
	}
	c.JSON(http.StatusAccepted, row)
}

func parseDeliveryID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST"})
		return 0, false
	}
	return uint(id), true
}
func deliveryQueryInt(c *gin.Context, key string, fallback int) int {
	n, err := strconv.Atoi(c.DefaultQuery(key, strconv.Itoa(fallback)))
	if err != nil || n < 0 {
		return fallback
	}
	return n
}
func (h *DeliveryHandler) err(c *gin.Context, err error) {
	status := http.StatusUnprocessableEntity
	code := "BUSINESS_ERROR"
	switch {
	case errors.Is(err, service.ErrDeliveryBatchNotFound):
		status = http.StatusNotFound
		code = "NOT_FOUND"
	case errors.Is(err, service.ErrDeliveryBatchInvalid):
		status = http.StatusBadRequest
		code = "INVALID_REQUEST"
	case errors.Is(err, service.ErrDeliveryBatchState):
		status = http.StatusConflict
		code = "STATE_CONFLICT"
	case errors.Is(err, service.ErrDeliveryReclaimNotEligible):
		status = http.StatusUnprocessableEntity
		code = "RECLAIM_NOT_ELIGIBLE"
	case errors.Is(err, service.ErrDeliveryManifestNotFound):
		status = http.StatusNotFound
		code = "NOT_FOUND"
	case errors.Is(err, service.ErrDeliveryManifestChanged):
		status = http.StatusConflict
		code = "MANIFEST_CHANGED"
	case errors.Is(err, service.ErrDeliveryApprovalRequired):
		status = http.StatusConflict
		code = "APPROVAL_REQUIRED"
	case errors.Is(err, service.ErrDeliveryApprovalStale):
		status = http.StatusConflict
		code = "APPROVAL_STALE"
	case errors.Is(err, service.ErrDeliveryExecutionMissing):
		status = http.StatusBadGateway
		code = "WORKER_UNAVAILABLE"
	}
	c.JSON(status, gin.H{"error": code, "message": strings.TrimSpace(err.Error())})
}

func (h *DeliveryHandler) scope(c *gin.Context) ([]uint, bool, bool) {
	if a := getAccess(c); a != nil && h.auth != nil {
		ids, restricted, e := h.auth.DeliveryScope(a)
		if e == nil {
			return ids, restricted, true
		}
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
	return nil, true, false
}

func (h *DeliveryHandler) visibleID(c *gin.Context) (uint, bool) {
	id, ok := parseDeliveryID(c)
	if !ok {
		return 0, false
	}
	ids, restricted, ok := h.scope(c)
	if !ok {
		return 0, false
	}
	if restricted && !h.svc.BatchVisible(id, ids, true) {
		h.err(c, service.ErrDeliveryBatchNotFound)
		return 0, false
	}
	return id, true
}
