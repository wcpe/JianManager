package router

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestInstanceUpdatePortHTTP(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	inst := model.Instance{NodeID: 1, Name: "port-change", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDaemon, Status: model.InstanceStatusStopped, StartCommand: "java -jar paper.jar"}
	require.NoError(t, db.Create(&inst).Error)
	path := "/api/v1/instances/" + itoa(inst.ID)
	body := map[string]any{"serverPort": 20093, "queryPort": 20093}
	require.NotEqual(t, http.StatusOK, makeRequest(r, "PUT", path, body, "").Code)
	w := makeRequest(r, "PUT", path, body, token)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got := parseJSON(t, w)
	require.Equal(t, float64(20093), got["serverPort"])
	require.Equal(t, float64(20093), got["queryPort"])
	require.Equal(t, 400, makeRequest(r, "PUT", path, map[string]any{"serverPort": 0}, token).Code)
	require.NoError(t, db.Model(&inst).Update("status", "RUNNING").Error)
	require.Equal(t, 409, makeRequest(r, "PUT", path, body, token).Code)
}
