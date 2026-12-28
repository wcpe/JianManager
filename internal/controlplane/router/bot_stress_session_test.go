package router

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
)

const routerStressOrchestrationYAML = `loop: true
staggerMs: 500
phases:
  - durationSec: 60
    behavior: idle
  - durationSec: 90
    behavior: custom
    steps:
      - type: wait
        durationMs: 1000
`

func TestBotStressSession_Flow(t *testing.T) {
	_, _, _, ctx := setupBotLoadHTTP(t, 50)
	r := ctx.router
	token := ctx.token
	inst := ctx.instanceID

	body := map[string]interface{}{
		"instanceId": inst,
		"count":      2,
		"behavior":   "idle",
		"namePrefix": "load",
		"config":     map[string]interface{}{"server": "127.0.0.1", "port": 25565},
	}
	w := makeRequest(r, "POST", "/api/v1/bots/stress-sessions", body, token)
	require.Equalf(t, http.StatusCreated, w.Code, "创建压测会话失败: %s", w.Body.String())
	created := parseJSON(t, w)
	sessionID := uint(created["id"].(float64))
	assert.Equal(t, "pending", created["status"])

	w = makeRequest(r, "POST", "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", nil, token)
	require.Equalf(t, http.StatusAccepted, w.Code, "启动压测会话失败: %s", w.Body.String())
	started := parseJSON(t, w)
	assert.Equal(t, "running", started["status"])
	counts := started["counts"].(map[string]interface{})
	assert.Equal(t, float64(2), counts["total"])

	w = makeRequest(r, "GET", "/api/v1/bots/stress-sessions", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	list := parseJSON(t, w)
	items := list["items"].([]interface{})
	require.Len(t, items, 1)
	item := items[0].(map[string]interface{})
	assert.Equal(t, "running", item["status"])

	w = makeRequest(r, "POST", "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/stop", nil, token)
	require.Equalf(t, http.StatusAccepted, w.Code, "停止压测会话失败: %s", w.Body.String())
	stopping := parseJSON(t, w)
	assert.Equal(t, "running", stopping["status"], "accepted 仅表示 Worker 接受停止命令")
	stoppingCounts := stopping["counts"].(map[string]interface{})
	byStatus := stoppingCounts["byStatus"].(map[string]interface{})
	assert.Equal(t, float64(2), byStatus[string(model.BotStatusConnecting)])
	assert.NotContains(t, byStatus, string(model.BotStatusStopped))
}

// TestBotStressSession_ReportAndStream：终态报告 HTTP + 最小 SSE 首帧。
func TestBotStressSession_ReportAndStream(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	inst := createInstanceViaAPI(t, r, token, 1, createGroupViaAPI(t, r, token, "g-report"))

	// 直接落库 V2 终态会话（报告仅 schemaVersion=2 且终态可导出）。
	runState := model.BotLoadRunCompleted
	verdict := model.BotLoadVerdictPassed
	maxStable := 3
	sess := &model.BotStressSession{
		InstanceID: inst, Name: "report-run", NamePrefix: "r", BotCount: 3,
		Status: model.BotStressSessionStopped, SchemaVersion: 2,
		RunState: &runState, Verdict: &verdict, MaxStableBots: &maxStable,
		Config:         `{"server":"127.0.0.1","port":25565}`,
		FailureSummary: `{"command_send_failed":1}`,
		ReportSummary:  "ok",
	}
	require.NoError(t, db.Create(sess).Error)

	// 非终态拒绝
	pendingState := model.BotLoadRunRunning
	pending := &model.BotStressSession{
		InstanceID: inst, Name: "pending-run", NamePrefix: "p", BotCount: 1,
		Status: model.BotStressSessionRunning, SchemaVersion: 2, RunState: &pendingState,
		Config: `{"server":"127.0.0.1","port":25565}`,
	}
	require.NoError(t, db.Create(pending).Error)
	w := makeRequest(r, "GET", "/api/v1/bots/stress-sessions/"+itoa(pending.ID)+"/report?format=json", nil, token)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "BOT_LOAD_REPORT_NOT_READY", parseJSON(t, w)["error"])

	// JSON 报告
	w = makeRequest(r, "GET", "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/report?format=json", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	rep := parseJSON(t, w)
	run := rep["run"].(map[string]any)
	assert.Equal(t, float64(sess.ID), run["id"])
	assert.Equal(t, "completed", run["runState"])
	assert.Equal(t, "passed", run["verdict"])
	assert.Contains(t, rep["disclaimer"].(string), "bot.chat")

	// CSV 报告
	w = makeRequest(r, "GET", "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/report?format=csv", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/csv")
	assert.Contains(t, w.Body.String(), "section,run_uuid,stage_index")
	assert.Contains(t, w.Body.String(), sess.UUID)

	// SSE：读取到完整 complete 帧后关闭请求，服务退出后再由 fixture 清理数据库。
	headers, body := readBotStressSessionSSE(t, r, "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/stream", token, "event: complete")
	assert.Contains(t, headers.Get("Content-Type"), "text/event-stream")
	assert.Contains(t, body, "event: connected")
	assert.Contains(t, body, "event: init")
	assert.Contains(t, body, "event: counts")
	assert.Contains(t, body, "event: complete")
	assert.Contains(t, body, `"runState":"completed"`)
}

func TestBotStressSession_ReportFormatHeadersAndAudit(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	inst := createInstanceViaAPI(t, r, token, 1, createGroupViaAPI(t, r, token, "g-report-http"))
	runState := model.BotLoadRunCompleted
	verdict := model.BotLoadVerdictPassed
	maxStable := 1
	sess := &model.BotStressSession{
		InstanceID: inst, Name: "report-http", NamePrefix: "r", BotCount: 1,
		Status: model.BotStressSessionStopped, SchemaVersion: 2,
		RunState: &runState, Verdict: &verdict, MaxStableBots: &maxStable,
		Config: `{"server":"127.0.0.1","port":25565}`, FailureSummary: `{}`,
	}
	require.NoError(t, db.Create(sess).Error)

	for _, path := range []string{
		"/api/v1/bots/stress-sessions/" + itoa(sess.ID) + "/report",
		"/api/v1/bots/stress-sessions/" + itoa(sess.ID) + "/report?format=xml",
	} {
		w := makeRequest(r, http.MethodGet, path, nil, token)
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, "INVALID_REQUEST", parseJSON(t, w)["error"])
	}

	jsonResp := makeRequest(r, http.MethodGet, "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/report?format=json", nil, token)
	require.Equal(t, http.StatusOK, jsonResp.Code)
	assert.Contains(t, jsonResp.Header().Get("Content-Type"), "application/json")
	assert.Equal(t, `attachment; filename="bot-load-`+sess.UUID+`.json"`, jsonResp.Header().Get("Content-Disposition"))

	csvResp := makeRequest(r, http.MethodGet, "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/report?format=csv", nil, token)
	require.Equal(t, http.StatusOK, csvResp.Code)
	assert.Contains(t, csvResp.Header().Get("Content-Type"), "text/csv")
	assert.Equal(t, `attachment; filename="bot-load-`+sess.UUID+`.csv"`, csvResp.Header().Get("Content-Disposition"))
	assert.Equal(t, []byte{0xEF, 0xBB, 0xBF}, csvResp.Body.Bytes()[:3])

	var audits []model.AuditLog
	require.NoError(t, db.Where("action = ? AND target_id = ?", "bot_load.report.export", itoa(sess.ID)).
		Order("id ASC").Find(&audits).Error)
	require.Len(t, audits, 2)
	require.Equal(t, "json", auditcheck.Detail(t, audits[0].Detail)["format"])
	require.Equal(t, "csv", auditcheck.Detail(t, audits[1].Detail)["format"])
	assert.False(t, audits[0].Failed)
	assert.False(t, audits[1].Failed)

	// 非终态导出失败需写审计并返回 409。
	runningState := model.BotLoadRunRunning
	running := &model.BotStressSession{
		InstanceID: inst, Name: "report-http-running", NamePrefix: "p", BotCount: 1,
		Status: model.BotStressSessionRunning, SchemaVersion: 2, RunState: &runningState,
		Config: `{"server":"127.0.0.1","port":25565}`, FailureSummary: `{}`,
	}
	require.NoError(t, db.Create(running).Error)
	notReady := makeRequest(r, http.MethodGet, "/api/v1/bots/stress-sessions/"+itoa(running.ID)+"/report?format=json", nil, token)
	assert.Equal(t, http.StatusConflict, notReady.Code)
	assert.Equal(t, "BOT_LOAD_REPORT_NOT_READY", parseJSON(t, notReady)["error"])
	var failedAudit model.AuditLog
	require.NoError(t, db.Where("action = ? AND target_id = ?", "bot_load.report.export", itoa(running.ID)).
		Last(&failedAudit).Error)
	assert.True(t, failedAudit.Failed)
}

// TestBotStressSession_Metrics：5s 样本可读。
func TestBotStressSession_Metrics(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	inst := createInstanceViaAPI(t, r, token, 1, createGroupViaAPI(t, r, token, "g-metric"))
	runState := model.BotLoadRunRunning
	stage := 0
	sess := &model.BotStressSession{
		InstanceID: inst, Name: "metric-run", NamePrefix: "m", BotCount: 1,
		Status: model.BotStressSessionRunning, SchemaVersion: 2, RunState: &runState, CurrentStage: &stage,
		Config: `{"server":"127.0.0.1","port":25565}`,
	}
	require.NoError(t, db.Create(sess).Error)
	ts := time.Date(2026, 7, 25, 5, 0, 0, 0, time.UTC)
	require.NoError(t, db.Create(&model.BotLoadMetricSample{
		StressSessionID: sess.ID, SampledAt: ts, StageIndex: 0,
		CountsJSON: `{"planned":1,"total":1,"connected":1}`, CommandJSON: `{"sent":1}`,
		BarrierJSON: `{}`, ExecutorJSON: `[]`, LatencyJSON: `{}`, ErrorsJSON: `{}`,
	}).Error)

	w := makeRequest(r, "GET", "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/metrics?resolution=raw", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	body := parseJSON(t, w)
	assert.Equal(t, "raw", body["resolution"])
	items, ok := body["items"].([]interface{})
	require.True(t, ok)
	require.Len(t, items, 1)
	first := items[0].(map[string]interface{})
	counts := first["counts"].(map[string]interface{})
	assert.Equal(t, float64(1), counts["connected"])
}

// TestBotStressSession_FailuresAndEvents：失败/事件投影端点。
func TestBotStressSession_FailuresAndEvents(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	inst := createInstanceViaAPI(t, r, token, 1, createGroupViaAPI(t, r, token, "g-proj"))
	runState := model.BotLoadRunRunning
	sess := &model.BotStressSession{
		InstanceID: inst, Name: "proj-run", NamePrefix: "p", BotCount: 1,
		Status: model.BotStressSessionRunning, SchemaVersion: 2, RunState: &runState,
		Config: `{"server":"127.0.0.1","port":25565}`,
	}
	require.NoError(t, db.Create(sess).Error)
	bot := &model.Bot{
		UUID: "bot-proj-http", InstanceID: inst, StressSessionID: &sess.ID,
		Name: "b1", Status: model.BotStatusError, Config: `{}`, Behavior: "idle",
	}
	require.NoError(t, db.Create(bot).Error)
	ended := time.Date(2026, 7, 25, 8, 0, 0, 0, time.UTC)
	require.NoError(t, db.Create(&model.BotLoadActionResult{
		StressSessionID: sess.ID, BotID: bot.ID, CohortKey: "all", StepID: "s1",
		ActionRunID: "00000000-0000-4000-8000-0000000000c1", Attempt: 1,
		Status: model.BotLoadActionFailed, ErrorCode: "ACTION_TARGET_NOT_FOUND", Message: "x",
		StartedAt: ended, EndedAt: &ended,
	}).Error)
	require.NoError(t, db.Create(&model.BotLoadRunEvent{
		StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventRunState,
		OccurredAt: ended, PayloadJSON: `{"runState":"running"}`,
	}).Error)

	w := makeRequest(r, "GET", "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/failures", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	fb := parseJSON(t, w)
	assert.Equal(t, float64(1), fb["total"])
	items := fb["items"].([]interface{})
	require.Len(t, items, 1)
	assert.Equal(t, "scenario", items[0].(map[string]interface{})["category"])

	w = makeRequest(r, "GET", "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/events", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	eb := parseJSON(t, w)
	assert.Equal(t, float64(1), eb["total"])
	assert.NotEqual(t, "0", eb["snapshotEventId"])
	assert.Equal(t, "run-state", eb["items"].([]interface{})[0].(map[string]interface{})["type"])
}

// TestBotStressSession_Bots：bots 列表投影。
func TestBotStressSession_Bots(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	inst := createInstanceViaAPI(t, r, token, 1, createGroupViaAPI(t, r, token, "g-bots"))
	sess := &model.BotStressSession{
		InstanceID: inst, Name: "bots-run", NamePrefix: "b", BotCount: 1,
		Status: model.BotStressSessionRunning, SchemaVersion: 2,
		Config: `{"server":"127.0.0.1","port":25565}`,
	}
	require.NoError(t, db.Create(sess).Error)
	require.NoError(t, db.Create(&model.Bot{
		UUID: "bot-list-1", InstanceID: inst, StressSessionID: &sess.ID,
		Name: "b-001", Status: model.BotStatusConnected, Config: `{}`, Behavior: "idle",
	}).Error)

	w := makeRequest(r, "GET", "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/bots", nil, token)
	require.Equal(t, http.StatusOK, w.Code)
	body := parseJSON(t, w)
	assert.Equal(t, float64(1), body["total"])
	items := body["items"].([]interface{})
	require.Len(t, items, 1)
	assert.Equal(t, "connected", items[0].(map[string]interface{})["status"])
}

// TestBotStressSession_StreamHistoryAndEvents：SSE 推送 history 帧（run_events 投影）。
func TestBotStressSession_StreamHistoryAndEvents(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	inst := createInstanceViaAPI(t, r, token, 1, createGroupViaAPI(t, r, token, "g-hist"))
	runState := model.BotLoadRunRunning
	sess := &model.BotStressSession{
		InstanceID: inst, Name: "hist-run", NamePrefix: "h", BotCount: 1,
		Status: model.BotStressSessionRunning, SchemaVersion: 2, RunState: &runState,
		Config: `{"server":"127.0.0.1","port":25565}`,
	}
	require.NoError(t, db.Create(sess).Error)
	require.NoError(t, db.Create(&model.BotLoadRunEvent{
		StressSessionID: sess.ID, RunUUID: sess.UUID, Type: model.BotLoadRunEventRunState,
		OccurredAt: time.Now().UTC(), PayloadJSON: `{"runState":"running"}`,
	}).Error)

	_, body := readBotStressSessionSSE(t, r, "/api/v1/bots/stress-sessions/"+itoa(sess.ID)+"/stream", token, "event: history")
	assert.Contains(t, body, "event: history")
	assert.Contains(t, body, `"type":"run-state"`)
}

// readBotStressSessionSSE 通过真实 HTTP 连接读取完整 SSE 帧。
// ResponseRecorder 的 Header/Body 不能与 handler 并发读写；网络响应把两侧隔离，
// 请求 deadline 约束等待，关闭 body 并取消请求后 Server.Close 等待 handler 退出。
func readBotStressSessionSSE(t *testing.T, handler http.Handler, path, token, until string) (http.Header, string) {
	t.Helper()
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var body strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		body.WriteString(line)
		body.WriteByte('\n')
		// 空行终结一帧，不能只读到 event 行就关闭连接、漏掉对应 data。
		if line == "" && strings.Contains(body.String(), until) {
			return resp.Header.Clone(), body.String()
		}
	}
	require.NoError(t, scanner.Err(), "等待 SSE 帧 %q 失败，已读: %s", until, body.String())
	t.Fatalf("SSE 在目标帧 %q 到达前关闭，已读: %s", until, body.String())
	return nil, ""
}

func TestBotStressSession_GetDetailReturnsOrchestration(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	inst := createInstanceViaAPI(t, r, token, 1, createGroupViaAPI(t, r, token, "g"))

	w := makeRequest(r, "POST", "/api/v1/bots/stress-sessions", map[string]interface{}{
		"instanceId":        inst,
		"count":             2,
		"namePrefix":        "load",
		"orchestrationYaml": routerStressOrchestrationYAML,
	}, token)
	require.Equalf(t, http.StatusCreated, w.Code, "创建压测会话失败: %s", w.Body.String())
	created := parseJSON(t, w)
	sessionID := uint(created["id"].(float64))
	assert.Equal(t, "idle", created["behavior"])

	w = makeRequest(r, "GET", "/api/v1/bots/stress-sessions/"+itoa(sessionID), nil, token)
	require.Equalf(t, http.StatusOK, w.Code, "查询压测会话失败: %s", w.Body.String())
	detail := parseJSON(t, w)
	assert.Equal(t, routerStressOrchestrationYAML, detail["orchestrationYaml"])
	summary := detail["orchestrationSummary"].(map[string]interface{})
	assert.Equal(t, true, summary["enabled"])
	assert.Equal(t, float64(2), summary["phaseCount"])
}

func TestBotStressSession_GetLegacyDetailRedactsInternalScenarioFields(t *testing.T) {
	_, _, _, ctx := setupBotLoadHTTP(t, 50)
	legacyYAML := "phases:\n  - durationSec: 10\n    behavior: custom\n    steps:\n      - type: attack\n"
	created := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions", map[string]interface{}{
		"instanceId": ctx.instanceID, "count": 1, "namePrefix": "legacy", "orchestrationYaml": legacyYAML,
	}, ctx.token)
	require.Equalf(t, http.StatusCreated, created.Code, "创建 legacy 会话失败: %s", created.Body.String())
	createdBody := parseJSON(t, created)
	sessionID := uint(createdBody["id"].(float64))

	detail := makeRequest(ctx.router, http.MethodGet, "/api/v1/bots/stress-sessions/"+itoa(sessionID), nil, ctx.token)
	require.Equalf(t, http.StatusOK, detail.Code, "查询 legacy 会话失败: %s", detail.Body.String())
	body := parseJSON(t, detail)
	assert.NotContains(t, body, "scenario")
	assert.Equal(t, "custom", body["behavior"])
	assert.Equal(t, legacyYAML, body["orchestrationYaml"])
	assert.Contains(t, body, "orchestrationSummary")
	assert.NotContains(t, detail.Body.String(), "legacyDurationSuccess")
	assert.NotContains(t, detail.Body.String(), "legacy_behavior")
}

func TestBotStressSession_CreateValidation(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	token := getAdminToken(t, r)
	createTestNode(t, db)
	inst := createInstanceViaAPI(t, r, token, 1, createGroupViaAPI(t, r, token, "g"))

	w := makeRequest(r, "POST", "/api/v1/bots/stress-sessions", map[string]interface{}{
		"instanceId": inst,
		"count":      0,
		"behavior":   "idle",
		"namePrefix": "load",
	}, token)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestBotStressSession_CrossGroupIsolation(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	adminToken := getAdminToken(t, r)
	createTestNode(t, db)

	groupA := createGroupViaAPI(t, r, adminToken, "组A")
	groupB := createGroupViaAPI(t, r, adminToken, "组B")
	instA := createInstanceViaAPI(t, r, adminToken, 1, groupA)
	instB := createInstanceViaAPI(t, r, adminToken, 1, groupB)

	aliceToken := getMemberToken(t, r, "alice", "password123")
	aliceID := findUserIDByUsername(t, db, "alice")
	addMemberViaAPI(t, r, adminToken, groupA, aliceID, model.GroupMemberRoleMember)

	for _, inst := range []uint{instA, instB} {
		w := makeRequest(r, "POST", "/api/v1/bots/stress-sessions", map[string]interface{}{
			"instanceId": inst,
			"count":      1,
			"behavior":   "idle",
			"namePrefix": "load",
		}, adminToken)
		require.Equal(t, http.StatusCreated, w.Code)
	}

	w := makeRequest(r, "POST", "/api/v1/bots/stress-sessions", map[string]interface{}{
		"instanceId": instB,
		"count":      1,
		"behavior":   "idle",
		"namePrefix": "load",
	}, aliceToken)
	assert.Equal(t, http.StatusForbidden, w.Code)

	w = makeRequest(r, "GET", "/api/v1/bots/stress-sessions", nil, aliceToken)
	require.Equal(t, http.StatusOK, w.Code)
	list := parseJSON(t, w)
	items := list["items"].([]interface{})
	require.Len(t, items, 1)
	item := items[0].(map[string]interface{})
	assert.Equal(t, float64(instA), item["instanceId"])
}
