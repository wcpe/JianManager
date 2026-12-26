package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type managementPingClient struct {
	workerpb.WorkerServiceClient
	requests []bool
}

func (c *managementPingClient) GetVersion(_ context.Context, req *workerpb.GetVersionRequest, _ ...grpc.CallOption) (*workerpb.GetVersionResponse, error) {
	c.requests = append(c.requests, req.GetIncludeManagement())
	return &workerpb.GetVersionResponse{
		Version: "test", Management: &workerpb.WorkerManagement{Expected: "systemd", Source: "session", Unit: "example.service", Check: "mismatch", Active: "failed", Autostart: "enabled"},
	}, nil
}

func TestDiagnosticsManagementRequiresExplicitRequest(t *testing.T) {
	db := setupTestDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	n := &model.Node{Name: "diagnostic", UUID: "diagnostic", Status: model.NodeStatusOnline, LastHeartbeat: &now}
	require.NoError(t, db.Create(n).Error)
	worker := &managementPingClient{}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(n.UUID, worker)
	server := gin.New()
	NewDiagnosticsHandler(service.NewDiagnosticsService(db, pool)).RegisterRoutes(server.Group("/"))
	ping := func(query string) map[string]any {
		w := httptest.NewRecorder()
		server.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/nodes/"+itoa(n.ID)+"/ping"+query, nil))
		require.Equal(t, http.StatusOK, w.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, true, body["alive"])
		return body
	}
	basic := ping("")
	require.NotContains(t, basic, "management")
	require.NotContains(t, basic, "lastHeartbeat")
	body := ping("?includeManagement=true")
	require.Equal(t, now.Format(time.RFC3339), body["lastHeartbeat"])
	require.Equal(t, map[string]any{"expected": "systemd", "source": "session", "unit": "example.service", "check": "mismatch", "active": "failed", "autostart": "enabled"}, body["management"])
	require.Equal(t, []bool{false, true}, worker.requests)
}
