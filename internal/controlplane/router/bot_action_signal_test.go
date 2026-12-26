package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestBotActionSignalHandler_PermissionAndValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newEngine := func(access *service.UserAccess) *gin.Engine {
		engine := gin.New()
		engine.Use(func(c *gin.Context) {
			c.Set(middleware.CtxAccess, access)
			c.Next()
		})
		NewBotActionSignalHandler(nil).RegisterRoutes(engine.Group("/api/v1"))
		return engine
	}
	path := "/api/v1/bots/stress-sessions/1/signals"

	forbidden := newEngine(&service.UserAccess{})
	w := makeRequest(forbidden, http.MethodPost, path, map[string]any{
		"botUuid": "bot-1", "stepId": "wait", "type": "probe",
	}, "")
	require.Equal(t, http.StatusForbidden, w.Code)

	admin := newEngine(&service.UserAccess{IsPlatformAdmin: true})
	w = makeRequest(admin, http.MethodPost, path, map[string]any{
		"botUuid": "", "stepId": "wait", "type": "probe",
	}, "")
	require.Equal(t, http.StatusBadRequest, w.Code)

	req := httptest.NewRequest(http.MethodPost, path,
		strings.NewReader(`{"botUuid":"bot-1","stepId":"wait","type":"probe","payload":not-json}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	admin.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}
