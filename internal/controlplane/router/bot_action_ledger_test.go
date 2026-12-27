package router

import (
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestBotStressSession_ActionsLedgerHTTP(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)
	groupID := createGroupViaAPI(t, r, token, "g-actions")
	instanceID := createInstanceViaAPI(t, r, token, node.ID, groupID)

	session := &model.BotStressSession{
		InstanceID: instanceID, Name: "actions-run", NamePrefix: "a", BotCount: 1,
		Status: model.BotStressSessionRunning, Config: `{}`,
	}
	require.NoError(t, db.Create(session).Error)
	bot := &model.Bot{
		UUID: "bot-actions-1", InstanceID: instanceID, StressSessionID: &session.ID,
		Name: "actions-001", Status: model.BotStatusConnected, DesiredStateGeneration: 1,
		CohortKey: "probe", Config: `{}`, Behavior: "idle",
	}
	require.NoError(t, db.Create(bot).Error)
	started := time.Now().UTC().Add(-time.Minute)
	rows := []model.BotLoadActionResult{
		{
			StressSessionID: session.ID, BotID: bot.ID, CohortKey: "probe", StepID: "probe",
			ActionRunID: "00000000-0000-0000-0000-000000000901", Attempt: 1,
			Status: model.BotLoadActionSucceeded, DurationMS: 12, CorrelationToken: "corr-1",
			StartedAt: started, ResultJSON: `{"eventType":"probe.ready","payload":{"ok":true}}`,
		},
		{
			StressSessionID: session.ID, BotID: bot.ID, CohortKey: "probe", StepID: "observe",
			ActionRunID: "00000000-0000-0000-0000-000000000902", Attempt: 1,
			Status: model.BotLoadActionRunning, StartedAt: started.Add(time.Second),
		},
	}
	require.NoError(t, db.Create(&rows).Error)

	path := "/api/v1/bots/stress-sessions/" + itoa(session.ID) + "/actions"
	w := makeRequest(r, http.MethodGet, path, nil, token)
	require.Equalf(t, http.StatusOK, w.Code, "动作账本查询失败: %s", w.Body.String())
	page := parseJSON(t, w)
	assert.Equal(t, float64(2), page["total"])
	items := page["items"].([]any)
	require.Len(t, items, 2)
	latest := items[0].(map[string]any)
	assert.Equal(t, "observe", latest["stepId"], "按 id 倒序，最新动作在前")
	assert.Equal(t, bot.UUID, latest["botUuid"])
	assert.Equal(t, bot.Name, latest["botName"])

	w = makeRequest(r, http.MethodGet, path+"?stepId=probe&status=succeeded", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	filtered := parseJSON(t, w)
	assert.Equal(t, float64(1), filtered["total"])
	item := filtered["items"].([]any)[0].(map[string]any)
	assert.Equal(t, "corr-1", item["correlationToken"])
	assert.Equal(t, map[string]any{"eventType": "probe.ready", "payload": map[string]any{"ok": true}}, item["result"])

	w = makeRequest(r, http.MethodGet, "/api/v1/bots/stress-sessions/999999/actions", nil, token)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestBotStressSession_ActionsLedgerDisabledAndForbidden(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newEngine := func(access *service.UserAccess, actions *service.ActionResultService) *gin.Engine {
		engine := gin.New()
		engine.Use(func(c *gin.Context) {
			c.Set(middleware.CtxAccess, access)
			c.Next()
		})
		h := &BotStressSessionHandler{actions: actions}
		h.RegisterRoutes(engine.Group("/api/v1"))
		return engine
	}
	path := "/api/v1/bots/stress-sessions/1/actions"

	disabled := newEngine(&service.UserAccess{IsPlatformAdmin: true}, nil)
	w := makeRequest(disabled, http.MethodGet, path, nil, "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	db := setupTestDB(t)
	forbidden := newEngine(&service.UserAccess{}, service.NewActionResultService(db, nil))
	w = makeRequest(forbidden, http.MethodGet, path, nil, "")
	assert.Equal(t, http.StatusForbidden, w.Code)
}
