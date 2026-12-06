package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestRequireUserTokenCapabilityDeniedWhenTokenLacksFineGrainedCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set(middleware.CtxAccess, &service.UserAccess{Nodes: map[string]struct{}{"instance.operate": {}}})
	c.Set(middleware.CtxUserTokenPrincipal, &service.UserTokenPrincipal{
		Capabilities:           []string{service.AgentCapabilityInstanceLife},
		CapabilitiesRestricted: true,
	})

	require.False(t, requireUserTokenCapability(c, service.AgentCapabilityInstanceCommand))
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestRequireUserTokenCapabilityAllowsJWTAndMatchingToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set(middleware.CtxAccess, &service.UserAccess{Nodes: map[string]struct{}{"instance.operate": {}}})
	require.True(t, requireUserTokenCapability(c, service.AgentCapabilityInstanceCommand), "JWT 不受用户令牌能力复核影响")

	c.Set(middleware.CtxUserTokenPrincipal, &service.UserTokenPrincipal{
		Capabilities:           []string{service.AgentCapabilityInstanceCommand},
		CapabilitiesRestricted: true,
	})
	require.True(t, requireUserTokenCapability(c, service.AgentCapabilityInstanceCommand))
}
