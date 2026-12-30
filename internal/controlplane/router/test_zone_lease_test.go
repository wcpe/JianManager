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
)

func TestTestLeaseHTTPAndAdminRevoke(t *testing.T) {
	db, _, ops, inst, p := newAgentApprovalTestEnv(t)
	require.NoError(t, db.AutoMigrate(&model.TestLeaseNamespace{}, &model.TestZoneLease{}, &model.TestLeaseEvent{}))
	require.NoError(t, db.Model(inst).Update("tags", `["environment:test","namespace:test"]`).Error)
	p.PolicyVersion = service.AgentPolicyVersionV2
	p.Capabilities = []string{service.AgentCapabilityInstanceLife, service.AgentCapabilityInstanceRead}
	ops.testLeases = service.NewTestLeaseService(db)
	engine := gin.New()
	ops.RegisterOpsRoutes(engine.Group("", func(c *gin.Context) { c.Set(middleware.CtxAgentPrincipal, p) }))
	admin := &service.UserAccess{UserID: 9}
	registerTestLeaseAdmin(engine.Group("", func(c *gin.Context) { c.Set(middleware.CtxAccess, admin) }), ops.testLeases)
	req := func(method, path, body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set(leaseHeader, key)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	path := "/agent/instances/" + itoa(inst.ID)
	require.Equal(t, http.StatusConflict, req("POST", path+"/restart", "", "").Code)
	held := req("POST", path+"/test-lease/acquire", "{}", "")
	require.Equal(t, http.StatusOK, held.Code)
	require.Equal(t, "no-store", held.Header().Get("Cache-Control"))
	var grant service.TestLeaseView
	require.NoError(t, json.Unmarshal(held.Body.Bytes(), &grant))
	require.Len(t, grant.Key, 64)
	require.Equal(t, http.StatusAccepted, req("POST", path+"/stop", "", grant.Key).Code)
	var ticket model.ApprovalTicket
	require.NoError(t, db.First(&ticket).Error)
	require.NotContains(t, ticket.PayloadFrozen, grant.Key)
	require.Contains(t, ticket.PayloadFrozen, grant.LeaseID)
	adminPath := "/gitops/test-leases"
	revoke := adminPath + "/" + grant.LeaseID + "/revoke"
	require.Equal(t, http.StatusForbidden, req("POST", revoke, `{"namespace":"test"}`, "").Code)
	admin.IsPlatformAdmin = true
	list := req("GET", adminPath, "", "")
	require.Equal(t, http.StatusOK, list.Code)
	require.NotContains(t, list.Body.String(), grant.Key)
	require.Contains(t, list.Body.String(), grant.LeaseID)
	require.Equal(t, http.StatusNoContent, req("POST", revoke, `{"namespace":"test"}`, "").Code)
	require.Equal(t, http.StatusConflict, req("POST", path+"/stop", "", grant.Key).Code)
}
