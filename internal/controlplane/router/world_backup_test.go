package router

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestWorldBackupRoutes(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	admin := getAdminToken(t, r)
	group := createGroupViaAPI(t, r, admin, "世界备份测试组")
	id := createInstanceViaAPI(t, r, admin, createTestNode(t, db).ID, group)
	authz, users := service.NewAuthzService(db), service.NewUserService(db)
	reader := gateUserToken(t, r, db, authz, users, "worldreader", []string{"backup.read"}, group)
	writer := gateUserToken(t, r, db, authz, users, "worldwriter", []string{"backup.write"}, group)
	other := gateUserToken(t, r, db, authz, users, "worldoutsider", []string{"backup.read", "backup.write"}, createGroupViaAPI(t, r, admin, "其他组"))
	st := model.BackupStorage{Name: "world", Type: model.BackupStorageS3, Endpoint: "storage.example.org", Bucket: "private-backups", Prefix: "servers", AccessKeyEnv: "${WORLD_TEST_ACCESS}", SecretKeyEnv: "${WORLD_TEST_SECRET}"}
	require.NoError(t, db.Create(&st).Error)
	input := map[string]any{"revision": 0, "enabled": false, "storageId": st.ID, "worldDirs": []string{"custom"}, "pluginDirs": []string{"plugins/Example/data"}, "passwordEnv": "JM_WORLD_BACKUP_TEST", "intervalMinutes": 15, "keepLast": 2, "confirmRetention": false}
	base := "/api/v1/instances/" + itoa(id) + "/world-backups"
	request := func(method, path, token string, body any, status int) map[string]any {
		t.Helper()
		w := makeRequest(r, method, base+path, body, token)
		require.Equal(t, status, w.Code, "%s %s: %s", method, path, w.Body.String())
		if w.Body.String() == "null" {
			return nil
		}
		return parseJSON(t, w)
	}
	const get, put, post = http.MethodGet, http.MethodPut, http.MethodPost
	require.Nil(t, request(get, "/policy", reader, nil, 200))
	request(get, "/policy", "", nil, 401)
	request(get, "/policy", writer, nil, 403)
	request(get, "/runs", other, nil, 404)
	request(post, "/runs", other, nil, 404)
	request(post, "/runs", reader, nil, 403)
	request(put, "/policy", writer, input, 403)
	request(post, "/runs", admin, nil, 404)
	require.Equal(t, "RETENTION_CONFIRM_REQUIRED", request(put, "/policy", admin, input, 422)["error"])
	input["confirmRetention"] = true
	policy := request(put, "/policy", admin, input, 200)
	require.Equal(t, float64(1), policy["revision"])
	require.Equal(t, "JM_WORLD_BACKUP_TEST", policy["passwordEnv"])
	require.NotContains(t, policy, "confirmRetention")
	require.NotContains(t, policy, "location")
	require.Nil(t, policy["nextRunAt"])
	require.Equal(t, "", request(get, "/policy", reader, nil, 200)["passwordEnv"])
	require.Equal(t, "POLICY_CHANGED", request(put, "/policy", admin, input, 409)["error"])
	for _, q := range []string{"?page=0", "?pageSize=101", "?page=oops", "?pageSize=-1"} {
		require.Equal(t, "INVALID_REQUEST", request(get, "/runs"+q, reader, nil, 400)["error"])
	}
	for _, state := range []model.InstanceStatus{model.InstanceStatusRunning, model.InstanceStatusCrashed, "UNKNOWN"} {
		require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", id).Update("status", state).Error)
		require.Equal(t, "INSTANCE_NOT_STOPPED", request(post, "/runs", writer, nil, 409)["error"])
	}
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", id).Update("status", model.InstanceStatusStopped).Error)
	created := request(post, "/runs", writer, nil, 202)
	require.NotEmpty(t, created["taskId"])
	require.NotEmpty(t, created["runId"])
	require.Eventually(t, func() bool {
		page := request(get, "/runs", reader, nil, 200)
		require.Equal(t, float64(1), page["page"])
		require.Equal(t, float64(20), page["pageSize"])
		row := page["items"].([]any)[0].(map[string]any)
		require.Equal(t, created["runId"], row["runId"])
		require.Equal(t, created["taskId"], row["taskId"])
		require.NotContains(t, row, "repositoryId")
		require.NotContains(t, row, "location")
		return row["state"] == "failed" && row["errorCode"] == "NODE_OFFLINE"
	}, 3*time.Second, 10*time.Millisecond)
	filtered := request(get, "/runs?state=failed", reader, nil, 200)
	require.Equal(t, float64(1), filtered["total"])
	detail := request(get, "/runs/"+created["runId"].(string), reader, nil, 200)
	require.Equal(t, created["runId"], detail["runId"])
	request(get, "/runs?state=bogus", reader, nil, 400)
	request(get, "/runs/not-a-uuid", reader, nil, 400)
}
