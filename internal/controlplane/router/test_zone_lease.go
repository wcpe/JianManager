package router

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

const leaseHeader = "X-JM-Test-Lease"

func testLeaseError(c *gin.Context, err error) {
	code := service.TestLeaseMessage(err)
	status := http.StatusConflict
	switch {
	case errors.Is(err, service.ErrAgentForbidden):
		status = http.StatusForbidden
	case errors.Is(err, service.ErrTestLeaseInput):
		status = http.StatusBadRequest
	case code == "TEST_LEASE_UNAVAILABLE":
		status = http.StatusServiceUnavailable
	}
	c.JSON(status, gin.H{"error": code})
}

func (h *AgentOpsHandler) testLease(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := parseResourceID(c.Param("id"))
	if err != nil {
		testLeaseError(c, service.ErrTestLeaseInput)
		return
	}
	op := "status"
	var in service.TestLeaseInput
	if c.Request.Method == http.MethodPost {
		op = c.Param("operation")
		if op == "status" || c.Request.ContentLength != 0 && c.ShouldBindJSON(&in) != nil {
			testLeaseError(c, service.ErrTestLeaseInput)
			return
		}
		in.Key = c.GetHeader(leaseHeader)
		if op == "acquire" || op == "recover" {
			in.RecoveryKey = c.GetHeader(service.TestLeaseRecoveryHeader)
		}
	} else {
		in.NamespaceWide = c.Query("namespaceWide") == "true"
	}
	in.ID = uint(id)
	view, err := h.testLeases.Manage(c.Request.Context(), h.principal(c), op, in)
	if err != nil {
		testLeaseError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func registerTestLeaseAdmin(protected *gin.RouterGroup, svc *service.TestLeaseService) {
	group := protected.Group("/gitops/test-leases", func(c *gin.Context) {
		access := getAccess(c)
		if access == nil || access.UserID == 0 || !access.IsPlatformAdmin || middleware.GetUserTokenPrincipal(c) != nil || middleware.GetAgentPrincipal(c) != nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "FORBIDDEN"})
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	group.GET("", func(c *gin.Context) {
		rows, err := svc.Active(c.Request.Context())
		if err != nil {
			testLeaseError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"leases": rows})
	})
	group.POST("/:id/revoke", func(c *gin.Context) {
		var req struct {
			Namespace string `json:"namespace"`
		}
		if c.ShouldBindJSON(&req) != nil {
			testLeaseError(c, service.ErrTestLeaseInput)
			return
		}
		if err := svc.Revoke(c.Request.Context(), getAccess(c).UserID, req.Namespace, c.Param("id")); err != nil {
			testLeaseError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
}
