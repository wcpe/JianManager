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

func TestTestLeaseHTTPRecover(t *testing.T) {
	db, _, ops, inst, _ := newAgentApprovalTestEnv(t)
	require.NoError(t, db.AutoMigrate(&model.AgentToken{}, &model.TestLeaseNamespace{}, &model.TestZoneLease{}, &model.TestLeaseEvent{}))
	require.NoError(t, db.Model(inst).Update("tags", `["environment:test","namespace:test","zone:a"]`).Error)
	agent := service.NewAgentTokenService(db)
	tok, plain, err := agent.Issue(service.IssueAgentTokenRequest{Name: "fixture", CreatedBy: 1, PolicyVersion: service.AgentPolicyVersionV2,
		ScopedInstanceIDs: []uint{inst.ID}, CapabilitiesProvided: true, Capabilities: []string{service.AgentCapabilityInstanceLife, service.AgentCapabilityInstanceRead}})
	require.NoError(t, err)
	ops.testLeases = service.NewTestLeaseService(db)
	engine := gin.New()
	ops.RegisterOpsRoutes(engine.Group("/api/v1", middleware.AgentAuth(agent)))
	proof := strings.Repeat("bd", 32)
	post := func(op, body, key string, expected int) service.TestLeaseView {
		t.Helper()
		url := "/api/v1/agent/instances/" + itoa(inst.ID) + "/test-lease/" + op
		r := httptest.NewRequest(http.MethodPost, url, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+plain)
		r.Header.Set(service.TestLeaseRecoveryHeader, key)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		require.Equal(t, expected, w.Code)
		require.NotContains(t, w.Body.String(), proof)
		var v service.TestLeaseView
		if expected == http.StatusOK {
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &v))
		}
		return v
	}
	post("acquire", "{}", "short", http.StatusBadRequest)
	grant := post("acquire", "{}", proof, http.StatusOK)
	body := `{"leaseId":"` + grant.LeaseID + `"}`
	post("recover", body, "", http.StatusConflict)
	post("recover", `{"leaseId":"`+grant.LeaseID+`","ttlSeconds":7200}`, proof, http.StatusBadRequest)
	next := post("recover", body, proof, http.StatusOK)
	require.Len(t, next.Key, 64)
	require.NotEqual(t, grant.Key, next.Key)
	post("recover", body, proof, http.StatusConflict)
	require.NoError(t, agent.Revoke(tok.ID))
	post("recover", body, proof, http.StatusUnauthorized)
}
