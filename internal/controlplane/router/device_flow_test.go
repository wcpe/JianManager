package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/testutil/memdb"
)

func TestDeviceCodeOptionalBody(t *testing.T) {
	db := memdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.DeviceCode{}))
	router := gin.New()
	h := NewDeviceFlowHandler(service.NewDeviceFlowService(db, nil))
	h.RegisterAnonymousRoutes(router.Group("/api/v1"))
	const path = "/api/v1/oauth/device/code"
	for _, body := range []string{"{", `{"deviceLabel":12}`} {
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		require.Equal(t, http.StatusBadRequest, resp.Code)
		var result struct{ Error string }
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &result))
		require.Equal(t, "invalid_request", result.Error)
	}
	var count int64
	require.NoError(t, db.Model(&model.DeviceCode{}).Count(&count).Error)
	require.Zero(t, count)
	for _, body := range []any{nil, gin.H{"deviceLabel": "test-cli"}} {
		resp := makeRequest(router, http.MethodPost, path, body, "")
		require.Equal(t, http.StatusOK, resp.Code)
		var out struct {
			VerificationURI string `json:"verification_uri"`
			Interval        int    `json:"interval"`
			ExpiresIn       int    `json:"expires_in"`
		}
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &out))
		require.NotEmpty(t, out.VerificationURI)
		require.Positive(t, out.Interval)
		require.Greater(t, out.ExpiresIn, out.Interval)
	}
	var saved []model.DeviceCode
	require.NoError(t, db.Select("device_label").Find(&saved).Error)
	require.ElementsMatch(t, []model.DeviceCode{{}, {DeviceLabel: "test-cli"}}, saved)
}

func TestIncompleteAPIRequestsReturnTypedErrors(t *testing.T) {
	router := gin.New()
	h := NewDeviceFlowHandler(nil)
	h.RegisterAnonymousRoutes(router.Group("/api/v1"))
	h.RegisterAuthorizeRoutes(router.Group("/api/v1", func(c *gin.Context) { c.Set(middleware.CtxUserID, uint(1)) }))
	router.POST("/api/v1/diagnostics/http-test", NewDiagnosticsHandler(nil).TestHTTP)
	router.GET("/api/v1/agent/capabilities", new(AgentOpsHandler).Capabilities)
	for _, tc := range []struct {
		method, path, code string
		status             int
	}{
		{http.MethodPost, "oauth/device/token", "invalid_request", http.StatusBadRequest},
		{http.MethodPost, "oauth/device/authorize", "INVALID_REQUEST", http.StatusBadRequest},
		{http.MethodPost, "diagnostics/http-test", "BAD_REQUEST", http.StatusBadRequest},
		{http.MethodGet, "agent/capabilities", "UNAUTHORIZED", http.StatusUnauthorized},
	} {
		t.Run(tc.path, func(t *testing.T) {
			res := makeRequest(router, tc.method, "/api/v1/"+tc.path, gin.H{}, "")
			require.Equal(t, tc.status, res.Code)
			var result struct{ Error string }
			require.NoError(t, json.Unmarshal(res.Body.Bytes(), &result))
			require.Equal(t, tc.code, result.Error)
		})
	}
}
