package router

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestTopologyReleaseRoutesRejectTokensAndOverrides(t *testing.T) {
	r := gin.New()
	access := &service.UserAccess{UserID: 7, Nodes: map[string]struct{}{"release.read": {}, "release.write": {}}}
	token := false
	group := r.Group("/api/v1", func(c *gin.Context) {
		c.Set(middleware.CtxUserID, access.UserID)
		c.Set(middleware.CtxAccess, access)
		if token {
			c.Set(middleware.CtxUserTokenPrincipal, &service.UserTokenPrincipal{})
		}
		c.Next()
	})
	registerTopologyRelease(group, nil, nil)
	for _, op := range []string{"preview", "apply", "rollback"} {
		path := "/api/v1/gitops/manifests/1/topology/" + op
		body := map[string]any{"namespaceId": 9, "revision": 2}
		access.IsPlatformAdmin = false
		require.Equal(t, http.StatusForbidden, makeRequest(r, "POST", path, body, "").Code)
		access.IsPlatformAdmin = true
		token = true
		require.Equal(t, http.StatusForbidden, makeRequest(r, "POST", path, body, "").Code)
		token = false
		require.Equal(t, http.StatusBadRequest, makeRequest(r, "POST", path, body, "").Code)
	}
}

func TestTopologyLockRequiresAllowedNamespaceAndAdminSession(t *testing.T) {
	r := gin.New()
	access := &service.UserAccess{UserID: 7, Nodes: map[string]struct{}{"release.read": {}, "release.write": {}}}
	token := false
	group := r.Group("/api/v1", func(c *gin.Context) {
		c.Set(middleware.CtxUserID, access.UserID)
		c.Set(middleware.CtxAccess, access)
		if token {
			c.Set(middleware.CtxUserTokenPrincipal, &service.UserTokenPrincipal{})
		}
		c.Next()
	})
	registerTopologyLock(group, service.NewTopologyReleaseService(nil, nil, nil, nil, nil, []string{"sandbox"}), nil, nil, nil)
	path := "/api/v1/gitops/topology/locks"
	request := func(b map[string]any) int { return makeRequest(r, "POST", path, b, "").Code }
	allowed := map[string]any{"environment": "sandbox"}
	require.Equal(t, http.StatusForbidden, request(allowed))
	access.IsPlatformAdmin = true
	require.Equal(t, http.StatusForbidden, request(map[string]any{"environment": "other"}))
	require.Equal(t, http.StatusBadRequest, request(map[string]any{"environment": "sandbox", "entries": []string{"extra"}}))
	token = true
	require.Equal(t, http.StatusForbidden, request(allowed))
}
