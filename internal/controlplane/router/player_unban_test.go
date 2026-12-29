package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/testutil/memdb"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type playerUnbanClient struct {
	workerpb.WorkerServiceClient
	targets []string
}

func (w *playerUnbanClient) SendPluginCommand(_ context.Context, req *workerpb.SendPluginCommandRequest, _ ...grpc.CallOption) (*workerpb.SendPluginCommandResponse, error) {
	w.targets = append(w.targets, req.InstanceUuid)
	return &workerpb.SendPluginCommandResponse{Success: true, RequestId: req.Command.RequestId, Outcome: "receipt"}, nil
}

func TestPlayerUnbanRecordAndNativeAreExclusive(t *testing.T) {
	db := memdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Node{}, &model.Instance{}, &model.BanRecord{}))
	node := model.Node{Name: "node", UUID: "node-1"}
	require.NoError(t, db.Create(&node).Error)
	inst := model.Instance{Name: "one", NodeID: node.ID, UUID: "instance-1", Role: model.InstanceRoleBackend, Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(&inst).Error)
	user := model.User{Username: "admin", Role: model.RolePlatformAdmin}
	require.NoError(t, db.Create(&user).Error)
	record := model.BanRecord{PlayerName: "Example", Scope: model.BanScopeInstance, ScopeID: inst.ID, TargetUUIDs: []string{inst.UUID}, Active: true, OperatorID: user.ID}
	require.NoError(t, db.Create(&record).Error)
	worker := &playerUnbanClient{}
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(node.UUID, worker)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set(middleware.CtxAccess, &service.UserAccess{IsPlatformAdmin: true}) })
	NewPlayerHandler(service.NewPlayerService(db, pool), nil, service.NewAuthzService(db), nil).RegisterRoutes(r.Group(""))
	post := func(body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/players/Example/unban", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = -1
		r.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		return w
	}
	for _, bad := range []string{"", `{}`, `{"instanceId":1}`, `{"recordUuid":"  "}`, `{"native":true,"recordUuid":"other"}`, `{"native":true,"instanceId":1,"networkId":2}`, `{"native":true`, `{"native":true}{}`, `{"native":true,"instnceId":1}`} {
		post(bad, http.StatusBadRequest)
	}
	post(`{"recordUuid":"missing"}`, http.StatusNotFound)
	require.Empty(t, worker.targets)
	body := `{"recordUuid":"` + record.UUID + `"}`
	post(body, http.StatusOK)
	response := post(body, http.StatusOK)
	var result service.PlayerActionResult
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.AlreadyUnbanned)
	require.Equal(t, []string{inst.UUID}, worker.targets)
	post(`{"native":true,"instanceId":1}`, http.StatusOK)
	require.Equal(t, []string{inst.UUID, inst.UUID}, worker.targets)
}
