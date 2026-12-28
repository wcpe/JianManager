package router

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestMissingResourceResponse(t *testing.T) {
	r := setupTestRouter(setupTestDB(t))
	token := loginTestAdmin(t, r)
	missing := func(method, path string, body any) {
		t.Helper()
		t.Run(method+" "+path, func(t *testing.T) {
			w := makeRequest(r, method, "/api/v1"+path, body, token)
			require.Equal(t, http.StatusNotFound, w.Code)
			require.Equal(t, "NOT_FOUND", parseJSON(t, w)["error"])
		})
	}
	const order = "/config-deliveries/98765432"
	for _, suffix := range []string{"", "/targets", "/impact", "/observe"} {
		missing(http.MethodGet, order+suffix, nil)
	}
	missing(http.MethodDelete, order, nil)
	missing(http.MethodPut, order, map[string]any{})
	for _, action := range []string{"submit", "approve", "start", "pause", "resume", "cancel", "rollback"} {
		missing(http.MethodPost, order+"/"+action, map[string]any{})
	}
	missing(http.MethodGet, "/managed-matrix/instances/98765432", nil)
	for _, action := range []string{"start", "release", "pause", "resume", "cancel", "targets"} {
		missing(http.MethodPost, "/managed-pushes/98765432/"+action, map[string]any{})
	}
}

func TestMissingResourceDockerNode(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := loginTestAdmin(t, r)
	check := func(method, path string, body any, status int, code string) {
		t.Helper()
		t.Run(method+" "+path, func(t *testing.T) {
			w := makeRequest(r, method, "/api/v1"+path, body, token)
			require.Equal(t, status, w.Code)
			require.Equal(t, code, parseJSON(t, w)["error"])
		})
	}
	// 未注册的节点、已登记但未连接的节点应能由客户端区分。
	node := createTestNode(t, db)
	for _, op := range []struct{ method, path string }{
		{http.MethodGet, "/images"},
		{http.MethodPost, "/images/pull"},
		{http.MethodPost, "/images/remove"},
		{http.MethodPost, "/check"},
	} {
		var body any
		if op.method == http.MethodPost {
			body = map[string]string{"image": "example.invalid/fixture:v1"}
		}
		check(op.method, "/nodes/98765432/docker"+op.path, body, http.StatusNotFound, "NOT_FOUND")
		check(op.method, fmt.Sprintf("/nodes/%d/docker%s", node.ID, op.path), body, http.StatusServiceUnavailable, "NODE_OFFLINE")
	}
}

func TestManagedPushStartRejectsInactiveSessions(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := loginTestAdmin(t, r)
	for i, state := range []model.ManagedPushSessionStatus{model.ManagedPushPaused, model.ManagedPushAwaitingRelease, model.ManagedPushCompleted, model.ManagedPushFailed, model.ManagedPushCancelled} {
		t.Run(string(state), func(t *testing.T) {
			session := model.ManagedPushSession{Status: state, ConfigVersion: int64(i + 1), ValuesJSON: "{}"}
			require.NoError(t, db.Create(&session).Error)
			path := fmt.Sprintf("/api/v1/managed-pushes/%d", session.ID)
			w := makeRequest(r, http.MethodPost, path+"/start", nil, token)
			require.Equal(t, http.StatusConflict, w.Code)
			require.Equal(t, "PUSH_STATE_INVALID", parseJSON(t, w)["error"])
			// 已存在的会话允许读取空目标列表，且不改变会话状态。
			w = makeRequest(r, http.MethodPost, path+"/targets", nil, token)
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, float64(0), parseJSON(t, w)["total"])
			var actual model.ManagedPushSession
			require.NoError(t, db.First(&actual, session.ID).Error)
			require.Equal(t, state, actual.Status)
		})
	}
}
