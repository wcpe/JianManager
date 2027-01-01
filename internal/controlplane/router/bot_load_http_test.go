package router

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/auditcheck"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type botLoadHTTPWorker struct {
	workerpb.WorkerServiceClient

	mu            sync.Mutex
	ready         bool
	maxBots       int32
	activeBots    int32
	generation    int64
	capacityCalls int
	applyCalls    int
	listCalls     int
	listBots      []*workerpb.BotInfo
	applyErr      error
}

func (w *botLoadHTTPWorker) GetBotCapacity(context.Context, *workerpb.GetBotCapacityRequest, ...grpc.CallOption) (*workerpb.GetBotCapacityResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.capacityCalls++
	return &workerpb.GetBotCapacityResponse{
		Ready: w.ready, MaxBots: w.maxBots, ActiveBots: w.activeBots,
		CapacityGeneration: w.generation, WorkerEpoch: "worker-epoch", BotWorkerVersion: "test",
		ObservedAtUnixMs: time.Now().UnixMilli(), Features: []string{"fleet-v1"},
	}, nil
}

func (w *botLoadHTTPWorker) CreateInstance(context.Context, *workerpb.CreateInstanceRequest, ...grpc.CallOption) (*workerpb.CreateInstanceResponse, error) {
	return &workerpb.CreateInstanceResponse{Success: true}, nil
}

func (w *botLoadHTTPWorker) ListBots(context.Context, *workerpb.ListBotsRequest, ...grpc.CallOption) (*workerpb.ListBotsResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.listCalls++
	return &workerpb.ListBotsResponse{Bots: w.listBots}, nil
}

func (w *botLoadHTTPWorker) ApplyBotBatch(_ context.Context, req *workerpb.ApplyBotBatchRequest, _ ...grpc.CallOption) (*workerpb.ApplyBotBatchResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.applyCalls++
	if w.applyErr != nil {
		return nil, w.applyErr
	}
	results := make([]*workerpb.ApplyBotBatchItemResult, 0, len(req.Assignments))
	for _, assignment := range req.Assignments {
		results = append(results, &workerpb.ApplyBotBatchItemResult{BotUuid: assignment.BotUuid, Accepted: true, Status: "accepted"})
	}
	return &workerpb.ApplyBotBatchResponse{BatchId: req.BatchId, IdempotencyKey: req.IdempotencyKey, Results: results}, nil
}

func (w *botLoadHTTPWorker) counts() (capacity, apply int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.capacityCalls, w.applyCalls
}

func setupBotLoadHTTP(t *testing.T, maxBots int32) (*gorm.DB, *cpgrpc.ClientPool, *botLoadHTTPWorker, httpTestContext) {
	t.Helper()
	db := setupTestDB(t)
	pool := cpgrpc.NewClientPool()
	r := setupTestRouterWithPool(db, pool)
	token := getAdminToken(t, r)
	node := createTestNode(t, db)
	worker := &botLoadHTTPWorker{ready: true, maxBots: maxBots, generation: 7}
	pool.SetWorkerClientForTest(node.UUID, worker)
	groupID := createGroupViaAPI(t, r, token, "bot-load")
	instanceID := createInstanceViaAPI(t, r, token, node.ID, groupID)
	return db, pool, worker, httpTestContext{router: r, token: token, node: node, groupID: groupID, instanceID: instanceID}
}

type httpTestContext struct {
	router     *gin.Engine
	token      string
	node       *model.Node
	groupID    uint
	instanceID uint
}

func createBotLoadSession(t *testing.T, ctx httpTestContext, count int) uint {
	t.Helper()
	w := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions", map[string]any{
		"instanceId": ctx.instanceID,
		"count":      count,
		"behavior":   "idle",
		"namePrefix": "load",
		"config":     map[string]any{"server": "127.0.0.1", "port": 25565, "auth": "offline"},
	}, ctx.token)
	require.Equalf(t, http.StatusCreated, w.Code, "创建压测会话失败: %s", w.Body.String())
	return uint(parseJSON(t, w)["id"].(float64))
}

func preflightBotLoadSession(t *testing.T, ctx httpTestContext, sessionID uint, body map[string]any) map[string]any {
	t.Helper()
	w := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/preflight", body, ctx.token)
	require.Equalf(t, http.StatusOK, w.Code, "预检失败: %s", w.Body.String())
	return parseJSON(t, w)
}

func assertBotLoadStartHasNoRows(t *testing.T, db *gorm.DB, sessionID uint) {
	t.Helper()
	var botCount, batchCount int64
	require.NoError(t, db.Model(&model.Bot{}).Where("stress_session_id = ?", sessionID).Count(&botCount).Error)
	require.NoError(t, db.Model(&model.BotLoadBatch{}).Where("stress_session_id = ?", sessionID).Count(&batchCount).Error)
	assert.Zero(t, botCount)
	assert.Zero(t, batchCount)
}

func TestBotLoadNodes_RoutePermissionIsolationCacheAndRedaction(t *testing.T) {
	db, _, worker, ctx := setupBotLoadHTTP(t, 50)

	missing := makeRequest(ctx.router, http.MethodGet, "/api/v1/bots/load-nodes", nil, ctx.token)
	assert.Equal(t, http.StatusBadRequest, missing.Code)

	for range 2 {
		w := makeRequest(ctx.router, http.MethodGet, "/api/v1/bots/load-nodes?instanceId="+itoa(ctx.instanceID), nil, ctx.token)
		require.Equalf(t, http.StatusOK, w.Code, "容量路由应先于 /bots/:id: %s", w.Body.String())
		body := parseJSON(t, w)
		assert.Equal(t, float64(50), body["totalCapacity"])
		assert.Equal(t, float64(50), body["availableCapacity"])
		require.Len(t, body["items"], 1)
		assert.NotContains(t, w.Body.String(), "host")
		assert.NotContains(t, w.Body.String(), "secret")
	}
	capacityCalls, _ := worker.counts()
	assert.Equal(t, 1, capacityCalls, "15 秒缓存应由 CapacityDirectory 统一折叠")

	memberToken := getMemberToken(t, ctx.router, "reader", "password123")
	forbidden := makeRequest(ctx.router, http.MethodGet, "/api/v1/bots/load-nodes?instanceId="+itoa(ctx.instanceID), nil, memberToken)
	// 默认 member 有 bot.read/instance.read，但不属于该实例组 → 存在性隐藏 404
	assert.Equal(t, http.StatusNotFound, forbidden.Code)

	otherGroup := createGroupViaAPI(t, ctx.router, ctx.token, "other")
	otherInstance := createInstanceViaAPI(t, ctx.router, ctx.token, ctx.node.ID, otherGroup)
	memberID := findUserIDByUsername(t, db, "reader")
	addMemberViaAPI(t, ctx.router, ctx.token, ctx.groupID, memberID, model.GroupMemberRoleMember)
	hidden := makeRequest(ctx.router, http.MethodGet, "/api/v1/bots/load-nodes?instanceId="+itoa(otherInstance), nil, memberToken)
	assert.Equal(t, http.StatusNotFound, hidden.Code)
}

func TestBotStressSessionCreate_AuditsCanonicalAndAliasResultsWithoutCredentials(t *testing.T) {
	db, _, _, ctx := setupBotLoadHTTP(t, 50)
	tests := []struct {
		name       string
		path       string
		count      int
		wantStatus int
		failed     bool
	}{
		{name: "标准端点成功", path: "/api/v1/bots/stress-sessions", count: 1, wantStatus: http.StatusCreated},
		{name: "标准端点失败", path: "/api/v1/bots/stress-sessions", count: 0, wantStatus: http.StatusBadRequest, failed: true},
		{name: "兼容别名成功", path: "/api/v1/bots/stress-test", count: 1, wantStatus: http.StatusCreated},
		{name: "兼容别名失败", path: "/api/v1/bots/stress-test", count: 0, wantStatus: http.StatusBadRequest, failed: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := makeRequest(ctx.router, http.MethodPost, test.path, map[string]any{
				"instanceId": ctx.instanceID,
				"count":      test.count,
				"behavior":   "idle",
				"namePrefix": "audit",
				"config": map[string]any{
					"server": "127.0.0.1", "port": 25565, "auth": "offline",
					"username": "audit-user", "password": "credential-must-not-appear",
				},
			}, ctx.token)
			require.Equal(t, test.wantStatus, w.Code)
		})
	}

	var audits []model.AuditLog
	require.NoError(t, db.Where("action = ?", "bot_load.run.create").Order("id ASC").Find(&audits).Error)
	require.Len(t, audits, len(tests))
	for index, audit := range audits {
		require.Equal(t, tests[index].failed, audit.Failed)
		require.Equal(t, "bot_load_run", audit.TargetType)
		endpoint := "canonical"
		if tests[index].path == "/api/v1/bots/stress-test" {
			endpoint = "alias"
		}
		require.Equal(t, map[string]any{
			"endpoint": endpoint, "instanceId": float64(ctx.instanceID), "targetBots": float64(tests[index].count),
		}, auditcheck.Detail(t, audit.Detail))
		if audit.Failed {
			require.Equal(t, "压测会话参数无效", audit.Error)
		} else {
			require.Empty(t, audit.Error)
		}
	}
}

func TestBotLoadPreflight_ValidationCapacityReadyAndAuditRedaction(t *testing.T) {
	t.Run("请求校验", func(t *testing.T) {
		_, _, _, ctx := setupBotLoadHTTP(t, 50)
		sessionID := createBotLoadSession(t, ctx, 2)
		invalidRate := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/preflight", map[string]any{
			"connectRatePerSecondPerNode": 51,
		}, ctx.token)
		assert.Equal(t, http.StatusBadRequest, invalidRate.Code)

		ids := make([]uint, 257)
		for index := range ids {
			ids[index] = uint(index + 1)
		}
		tooMany := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/preflight", map[string]any{
			"executorNodeIds": ids,
		}, ctx.token)
		assert.Equal(t, http.StatusBadRequest, tooMany.Code)
	})

	t.Run("容量不足仍返回可展示结果", func(t *testing.T) {
		_, _, _, ctx := setupBotLoadHTTP(t, 1)
		sessionID := createBotLoadSession(t, ctx, 2)
		result := preflightBotLoadSession(t, ctx, sessionID, nil)
		assert.Equal(t, false, result["ready"])
		assert.NotContains(t, result, "planToken")
		blockers := result["blockers"].([]any)
		require.NotEmpty(t, blockers)
		assert.Equal(t, "BOT_LOAD_CAPACITY_INSUFFICIENT", blockers[0].(map[string]any)["code"])
	})

	t.Run("节点去重并签发计划且审计脱敏", func(t *testing.T) {
		db, _, _, ctx := setupBotLoadHTTP(t, 50)
		sessionID := createBotLoadSession(t, ctx, 2)
		result := preflightBotLoadSession(t, ctx, sessionID, map[string]any{
			"executorNodeIds": []uint{ctx.node.ID, ctx.node.ID},
		})
		assert.Equal(t, true, result["ready"])
		assert.NotEmpty(t, result["planToken"])
		require.Len(t, result["allocations"], 1)

		var audit model.AuditLog
		require.NoError(t, db.Where("action = ?", "bot_load.run.preflight").Last(&audit).Error)
		require.Equal(t, map[string]any{
			"allocationCount": float64(1), "blockers": []any{}, "connectRatePerSecondPerNode": float64(0),
			"executorNodeCount": float64(1), "ready": true, "targetBots": float64(2),
		}, auditcheck.Detail(t, audit.Detail))
		require.Empty(t, audit.Error)
	})
}

func TestBotStressSessionScenario_CreateDetailAndValidationError(t *testing.T) {
	t.Run("JSON 与 YAML source 保存规范 snapshot 并在详情返回", func(t *testing.T) {
		_, _, _, ctx := setupBotLoadHTTP(t, 10)
		sources := []any{
			validBotLoadScenarioSource(),
			"version: 2\nseed: 20260719\ncohorts:\n  - key: all\n    percent: 100\n    steps:\n      - id: observe\n        type: roam_in_area\n        observationStep: true\n        durationMs: 1000\n        area:\n          type: radius\n          center: {x: 0, y: 64, z: 0}\n          radius: 2\n",
		}
		for index, source := range sources {
			created := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions", map[string]any{
				"instanceId": ctx.instanceID, "count": 2, "namePrefix": "scenario", "scenario": source,
			}, ctx.token)
			require.Equalf(t, http.StatusCreated, created.Code, "source=%d: %s", index, created.Body.String())
			body := parseJSON(t, created)
			require.Equal(t, "scenario_v2", body["behavior"])
			scenario := body["scenario"].(map[string]any)
			require.Equal(t, float64(20260719), scenario["seed"])

			detail := makeRequest(ctx.router, http.MethodGet, "/api/v1/bots/stress-sessions/"+itoa(uint(body["id"].(float64))), nil, ctx.token)
			require.Equal(t, http.StatusOK, detail.Code)
			require.Equal(t, scenario, parseJSON(t, detail)["scenario"])
			require.NotContains(t, detail.Body.String(), "legacyDurationSuccess")
			require.NotContains(t, detail.Body.String(), "legacy_behavior")
		}
	})

	t.Run("非法场景返回422和稳定path message", func(t *testing.T) {
		_, _, _, ctx := setupBotLoadHTTP(t, 10)
		scenario := validBotLoadScenarioSource()
		steps := scenario["cohorts"].([]any)[0].(map[string]any)["steps"].([]any)
		steps[0].(map[string]any)["timeoutMs"] = 99
		created := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions", map[string]any{
			"instanceId": ctx.instanceID, "count": 2, "namePrefix": "invalid", "scenario": scenario,
		}, ctx.token)
		require.Equal(t, http.StatusUnprocessableEntity, created.Code)
		body := parseJSON(t, created)
		require.Equal(t, "BOT_LOAD_SCENARIO_INVALID", body["error"])
		details := body["details"].(map[string]any)
		require.Equal(t, "cohorts[0].steps[0].timeoutMs", details["path"])
		require.Equal(t, "必须在 100..3600000 之间", details["message"])
	})
}

func TestBotStressSessionScenario_CreateInitializesV2AndReportAfterStop(t *testing.T) {
	db, _, _, ctx := setupBotLoadHTTP(t, 10)
	created := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions", map[string]any{
		"instanceId": ctx.instanceID,
		"count":      2,
		"namePrefix": "v2-report",
		"config":     map[string]any{"server": "127.0.0.1", "port": 25565, "auth": "offline"},
		"scenario":   validBotLoadScenarioSource(),
	}, ctx.token)
	require.Equalf(t, http.StatusCreated, created.Code, "创建 V2 场景会话失败: %s", created.Body.String())
	body := parseJSON(t, created)
	require.Equal(t, float64(2), body["schemaVersion"])
	require.Equal(t, "pending", body["runState"])
	require.NotNil(t, body["loadProfile"])
	require.NotNil(t, body["thresholds"])
	sessionID := uint(body["id"].(float64))

	stopped := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/stop",
		map[string]any{"reason": "验收结束"}, ctx.token)
	require.Equalf(t, http.StatusAccepted, stopped.Code, "停止未启动 V2 会话失败: %s", stopped.Body.String())

	var session model.BotStressSession
	require.NoError(t, db.First(&session, sessionID).Error)
	require.Equal(t, 2, session.SchemaVersion)
	require.NotNil(t, session.RunState)
	require.Equal(t, model.BotLoadRunCancelled, *session.RunState)
	require.Equal(t, model.BotStressSessionStopped, session.Status)

	report := makeRequest(ctx.router, http.MethodGet, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/report?format=json", nil, ctx.token)
	require.Equalf(t, http.StatusOK, report.Code, "V2 终态报告导出失败: %s", report.Body.String())
	rep := parseJSON(t, report)
	run := rep["run"].(map[string]any)
	require.Equal(t, float64(2), run["schemaVersion"])
	require.Equal(t, "cancelled", run["runState"])
}

func TestBotStressSessionScenario_CreateUnknownFieldReturns422WithoutSideEffects(t *testing.T) {
	tests := []struct {
		name     string
		scenario any
	}{
		{
			name: "JSON",
			scenario: map[string]any{
				"version": 2, "seed": 7, "extra": true,
				"cohorts": []any{
					map[string]any{
						"key": "all", "percent": 100,
						"steps": []any{map[string]any{
							"id": "observe", "type": "wait", "observationStep": true, "durationMs": 1000,
						}},
					},
				},
			},
		},
		{
			name:     "YAML",
			scenario: "version: 2\nseed: 7\nextra: true\ncohorts:\n  - key: all\n    percent: 100\n    steps:\n      - id: observe\n        type: wait\n        observationStep: true\n        durationMs: 1000\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db, _, worker, ctx := setupBotLoadHTTP(t, 0)
			created := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions", map[string]any{
				"instanceId": ctx.instanceID, "count": 2, "namePrefix": "invalid", "scenario": test.scenario,
			}, ctx.token)
			require.Equal(t, http.StatusUnprocessableEntity, created.Code)
			body := parseJSON(t, created)
			require.Equal(t, "BOT_LOAD_SCENARIO_INVALID", body["error"])
			details := body["details"].(map[string]any)
			require.Equal(t, "extra", details["path"])
			require.Equal(t, "未知字段", details["message"])
			var sessionCount int64
			require.NoError(t, db.Model(&model.BotStressSession{}).Count(&sessionCount).Error)
			require.Zero(t, sessionCount)
			capacityCalls, applyCalls := worker.counts()
			require.Zero(t, capacityCalls)
			require.Zero(t, applyCalls)
		})
	}
}

func TestBotLoadPreflight_InvalidScenarioReturns422BeforeCapacityAndWritesNothing(t *testing.T) {
	db, _, worker, ctx := setupBotLoadHTTP(t, 0)
	sessionID := createBotLoadSession(t, ctx, 2)
	invalid := `{"version":2,"seed":7,"cohorts":[{"key":"all","percent":100,"steps":[{"id":"observe","type":"wait","observationStep":true,"durationMs":1000,"timeoutMs":99}]}]}`
	require.NoError(t, db.Model(&model.BotStressSession{}).Where("id = ?", sessionID).Update("scenario_snapshot", invalid).Error)

	response := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/preflight", nil, ctx.token)
	require.Equal(t, http.StatusUnprocessableEntity, response.Code)
	body := parseJSON(t, response)
	require.Equal(t, "BOT_LOAD_SCENARIO_INVALID", body["error"])
	details := body["details"].(map[string]any)
	require.Equal(t, "cohorts[0].steps[0].timeoutMs", details["path"])
	capacityCalls, applyCalls := worker.counts()
	require.Zero(t, capacityCalls)
	require.Zero(t, applyCalls)
	assertBotLoadStartHasNoRows(t, db, sessionID)

	var session model.BotStressSession
	require.NoError(t, db.First(&session, sessionID).Error)
	require.Empty(t, session.AllocationPlan)
}

func TestBotLoadPreflight_UnknownScenarioFieldReturns422BeforeCapacityAndWritesNothing(t *testing.T) {
	db, _, worker, ctx := setupBotLoadHTTP(t, 0)
	sessionID := createBotLoadSession(t, ctx, 2)
	invalid := `{"version":2,"seed":7,"extra":true,"cohorts":[{"key":"all","percent":100,"steps":[{"id":"observe","type":"wait","observationStep":true,"durationMs":1000}]}]}`
	require.NoError(t, db.Model(&model.BotStressSession{}).Where("id = ?", sessionID).Update("scenario_snapshot", invalid).Error)

	response := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/preflight", nil, ctx.token)
	require.Equal(t, http.StatusUnprocessableEntity, response.Code)
	body := parseJSON(t, response)
	require.Equal(t, "BOT_LOAD_SCENARIO_INVALID", body["error"])
	details := body["details"].(map[string]any)
	require.Equal(t, "extra", details["path"])
	require.Equal(t, "未知字段", details["message"])
	capacityCalls, applyCalls := worker.counts()
	require.Zero(t, capacityCalls)
	require.Zero(t, applyCalls)
	assertBotLoadStartHasNoRows(t, db, sessionID)

	var session model.BotStressSession
	require.NoError(t, db.First(&session, sessionID).Error)
	require.Empty(t, session.AllocationPlan)
}

func validBotLoadScenarioSource() map[string]any {
	return map[string]any{
		"version": 2,
		"seed":    20260719,
		"cohorts": []any{map[string]any{
			"key": "all", "percent": 100,
			"steps": []any{map[string]any{
				"id": "observe", "type": "roam_in_area", "observationStep": true, "durationMs": 1000,
				"area": map[string]any{"type": "radius", "center": map[string]any{"x": 0, "y": 64, "z": 0}, "radius": 2},
			}},
		}},
	}
}

func TestBotLoadStart_TokenCompatibilityAndIdempotency(t *testing.T) {
	t.Run("计划启动返回202且重复不重复派发", func(t *testing.T) {
		db, _, worker, ctx := setupBotLoadHTTP(t, 50)
		sessionID := createBotLoadSession(t, ctx, 2)
		preflight := preflightBotLoadSession(t, ctx, sessionID, nil)
		token := preflight["planToken"].(string)

		for range 2 {
			w := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", map[string]any{"planToken": token}, ctx.token)
			require.Equalf(t, http.StatusAccepted, w.Code, "启动失败: %s", w.Body.String())
			body := parseJSON(t, w)
			assert.Equal(t, "running", body["status"])
			require.Len(t, body["allocations"], 1)
			require.Len(t, body["batches"], 1)
		}
		_, applyCalls := worker.counts()
		assert.Equal(t, 1, applyCalls)
		var fleetBots []model.Bot
		require.NoError(t, db.Where("stress_session_id = ?", sessionID).Order("id ASC").Find(&fleetBots).Error)
		require.Len(t, fleetBots, 2)
		require.NoError(t, db.Model(&model.Bot{}).Where("stress_session_id = ?", sessionID).Update("status", model.BotStatusConnected).Error)
		require.NoError(t, db.Model(&model.BotLoadBatch{}).Where("stress_session_id = ?", sessionID).Update("connected_count", 2).Error)
		worker.mu.Lock()
		worker.listBots = []*workerpb.BotInfo{
			{BotUuid: fleetBots[0].UUID, Status: "disconnected"},
			{BotUuid: fleetBots[1].UUID, Status: "disconnected"},
		}
		worker.mu.Unlock()
		detail := makeRequest(ctx.router, http.MethodGet, "/api/v1/bots/stress-sessions/"+itoa(sessionID), nil, ctx.token)
		require.Equal(t, http.StatusOK, detail.Code)
		detailBody := parseJSON(t, detail)
		batches := detailBody["batches"].([]any)
		require.Len(t, batches, 1)
		assert.Equal(t, float64(2), batches[0].(map[string]any)["connectedCount"])
		assert.Equal(t, float64(2), detailBody["counts"].(map[string]any)["byStatus"].(map[string]any)["connected"])
		worker.mu.Lock()
		assert.Zero(t, worker.listCalls)
		worker.mu.Unlock()
		var botCount, batchCount int64
		require.NoError(t, db.Model(&model.Bot{}).Where("stress_session_id = ?", sessionID).Count(&botCount).Error)
		require.NoError(t, db.Model(&model.BotLoadBatch{}).Where("stress_session_id = ?", sessionID).Count(&batchCount).Error)
		assert.EqualValues(t, 2, botCount)
		assert.EqualValues(t, 1, batchCount)
	})

	t.Run("启动接受后拒绝再次预检且计划不变", func(t *testing.T) {
		db, _, _, ctx := setupBotLoadHTTP(t, 50)
		sessionID := createBotLoadSession(t, ctx, 2)
		preflight := preflightBotLoadSession(t, ctx, sessionID, nil)
		var before model.BotStressSession
		require.NoError(t, db.First(&before, sessionID).Error)

		started := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", map[string]any{"planToken": preflight["planToken"]}, ctx.token)
		require.Equal(t, http.StatusAccepted, started.Code)
		again := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/preflight", map[string]any{
			"connectRatePerSecondPerNode": 50,
		}, ctx.token)
		require.Equal(t, http.StatusConflict, again.Code)
		require.Equal(t, "BOT_LOAD_INVALID_STATE", parseJSON(t, again)["error"])
		var after model.BotStressSession
		require.NoError(t, db.First(&after, sessionID).Error)
		require.Equal(t, before.AllocationPlan, after.AllocationPlan)
	})

	t.Run("篡改令牌返回容量变化", func(t *testing.T) {
		_, _, _, ctx := setupBotLoadHTTP(t, 50)
		sessionID := createBotLoadSession(t, ctx, 2)
		preflight := preflightBotLoadSession(t, ctx, sessionID, nil)
		token := preflight["planToken"].(string) + "x"
		w := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", map[string]any{"planToken": token}, ctx.token)
		assert.Equal(t, http.StatusConflict, w.Code)
		assert.Equal(t, "BOT_LOAD_CAPACITY_CHANGED", parseJSON(t, w)["error"])
		assert.NotContains(t, w.Body.String(), "签名")
	})

	t.Run("即时容量不足返回422且零副作用", func(t *testing.T) {
		db, _, worker, ctx := setupBotLoadHTTP(t, 50)
		sessionID := createBotLoadSession(t, ctx, 2)
		preflight := preflightBotLoadSession(t, ctx, sessionID, nil)
		worker.mu.Lock()
		worker.activeBots = 50
		worker.mu.Unlock()
		w := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", map[string]any{"planToken": preflight["planToken"]}, ctx.token)
		assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
		assert.Equal(t, "BOT_LOAD_CAPACITY_INSUFFICIENT", parseJSON(t, w)["error"])
		assertBotLoadStartHasNoRows(t, db, sessionID)
	})

	t.Run("节点不可用返回503且零副作用", func(t *testing.T) {
		db, _, worker, ctx := setupBotLoadHTTP(t, 50)
		sessionID := createBotLoadSession(t, ctx, 2)
		preflight := preflightBotLoadSession(t, ctx, sessionID, nil)
		worker.mu.Lock()
		worker.ready = false
		worker.mu.Unlock()
		w := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", map[string]any{"planToken": preflight["planToken"]}, ctx.token)
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.Equal(t, "BOT_LOAD_NODE_UNAVAILABLE", parseJSON(t, w)["error"])
		assertBotLoadStartHasNoRows(t, db, sessionID)
	})

	t.Run("旧V1空body内部单节点预检", func(t *testing.T) {
		db, _, _, ctx := setupBotLoadHTTP(t, 50)
		w := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions", map[string]any{
			"instanceId": ctx.instanceID,
			"count":      2,
			"behavior":   "idle",
			"namePrefix": "legacy",
			"config": map[string]any{
				"server": "127.0.0.1", "port": 25565, "version": "1.20.4", "auth": "offline",
				"username": "legacy-user", "password": "legacy-password",
			},
		}, ctx.token)
		require.Equalf(t, http.StatusCreated, w.Code, "创建 V1 会话失败: %s", w.Body.String())
		sessionID := uint(parseJSON(t, w)["id"].(float64))
		w = makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", nil, ctx.token)
		require.Equalf(t, http.StatusAccepted, w.Code, "V1 兼容启动失败: %s", w.Body.String())
		var audit model.AuditLog
		require.NoError(t, db.Where("action = ?", "bot_load.run.start").Last(&audit).Error)
		require.Equal(t, true, auditcheck.Detail(t, audit.Detail)["legacyCompat"])
	})

	t.Run("显式V2字段缺token拒绝", func(t *testing.T) {
		db, _, worker, ctx := setupBotLoadHTTP(t, 50)
		created := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions", map[string]any{
			"instanceId": ctx.instanceID,
			"count":      2,
			"behavior":   "idle",
			"namePrefix": "v2",
			"config": map[string]any{
				"server": "127.0.0.1", "port": 25565, "auth": "offline",
				"scenario": map[string]any{"name": "tower-defense"},
			},
		}, ctx.token)
		require.Equal(t, http.StatusCreated, created.Code)
		sessionID := uint(parseJSON(t, created)["id"].(float64))
		w := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", nil, ctx.token)
		assert.Equal(t, http.StatusConflict, w.Code)
		assert.Equal(t, "BOT_LOAD_CAPACITY_CHANGED", parseJSON(t, w)["error"])
		_, applyCalls := worker.counts()
		assert.Zero(t, applyCalls)
		assertBotLoadStartHasNoRows(t, db, sessionID)
	})

	t.Run("分布式或已有计划缺token拒绝", func(t *testing.T) {
		_, _, _, ctx := setupBotLoadHTTP(t, 100)
		distributedID := createBotLoadSession(t, ctx, 51)
		w := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(distributedID)+"/start", nil, ctx.token)
		assert.Equal(t, http.StatusConflict, w.Code)
		assert.Equal(t, "BOT_LOAD_CAPACITY_CHANGED", parseJSON(t, w)["error"])

		smallID := createBotLoadSession(t, ctx, 2)
		_ = preflightBotLoadSession(t, ctx, smallID, nil)
		w = makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(smallID)+"/start", nil, ctx.token)
		assert.Equal(t, http.StatusConflict, w.Code)
	})
}

// 取消与有序停止共享 Worker 回收流程，但只有显式取消才要求运行中会话以 cancelled 结束。
func TestBotLoadCancel_V2StatesAndAudit(t *testing.T) {
	db, _, worker, ctx := setupBotLoadHTTP(t, 10)
	newRun := func() uint {
		t.Helper()
		created := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions", map[string]any{
			"instanceId": ctx.instanceID, "count": 2, "namePrefix": "cancel-v2",
			"config":   map[string]any{"server": "127.0.0.1", "port": 25565, "auth": "offline"},
			"scenario": validBotLoadScenarioSource(),
		}, ctx.token)
		require.Equal(t, http.StatusCreated, created.Code)
		return uint(parseJSON(t, created)["id"].(float64))
	}
	for _, initial := range []model.BotLoadRunState{model.BotLoadRunPending, model.BotLoadRunRunning} {
		t.Run(string(initial), func(t *testing.T) {
			id := newRun()
			path := "/api/v1/bots/stress-sessions/" + itoa(id) + "/cancel"
			if initial == model.BotLoadRunRunning {
				require.NoError(t, db.Model(&model.BotStressSession{}).Where("id = ?", id).
					Updates(map[string]any{"status": model.BotStressSessionRunning, "run_state": initial}).Error)
			}
			bad := makeRequest(ctx.router, http.MethodPost, path, map[string]any{"reason": strings.Repeat("停", 256)}, ctx.token)
			require.Equal(t, http.StatusBadRequest, bad.Code)
			var before model.BotStressSession
			require.NoError(t, db.First(&before, id).Error)
			require.Equal(t, initial, *before.RunState)
			response := makeRequest(ctx.router, http.MethodPost, path, map[string]any{"reason": "取消本轮"}, ctx.token)
			require.Equal(t, http.StatusAccepted, response.Code)
			body := parseJSON(t, response)
			require.Equal(t, "cancelled", body["runState"])
			require.Equal(t, "aborted", body["verdict"])
			var row model.AuditLog
			require.NoError(t, db.Where("action = ? AND target_id = ?", "bot_load.run.cancel", itoa(id)).Last(&row).Error)
			require.False(t, row.Failed)
			require.Equal(t, float64(4), auditcheck.Detail(t, row.Detail, "reasonLength", "status", "batchCount")["reasonLength"])
			var events int64
			countEvents := func() int64 {
				t.Helper()
				require.NoError(t, db.Model(&model.BotLoadRunEvent{}).Where("stress_session_id = ?", id).Count(&events).Error)
				return events
			}
			first := countEvents()
			require.Positive(t, first)
			retry := makeRequest(ctx.router, http.MethodPost, path, nil, ctx.token)
			require.Equal(t, http.StatusConflict, retry.Code)
			require.Equal(t, first, countEvents(), "终态不能再次取消或创建第二份事件")
		})
	}
	legacy := createBotLoadSession(t, ctx, 1)
	legacyResp := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(legacy)+"/cancel", nil, ctx.token)
	require.Equal(t, http.StatusConflict, legacyResp.Code)
	_, calls := worker.counts()
	require.Zero(t, calls, "未创建 Bot 时不应下发停止指令")
}

func TestBotLoadStop_ReasonAsyncFailureIdempotencyAndAudit(t *testing.T) {
	t.Run("reason长度与不可达节点不伪装stopped", func(t *testing.T) {
		db, _, worker, ctx := setupBotLoadHTTP(t, 50)
		sessionID := createBotLoadSession(t, ctx, 2)
		preflight := preflightBotLoadSession(t, ctx, sessionID, nil)
		start := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", map[string]any{"planToken": preflight["planToken"]}, ctx.token)
		require.Equal(t, http.StatusAccepted, start.Code)

		tooLong := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/stop", map[string]any{"reason": strings.Repeat("停", 256)}, ctx.token)
		assert.Equal(t, http.StatusBadRequest, tooLong.Code)

		worker.mu.Lock()
		worker.applyErr = errors.New("节点不可达")
		worker.mu.Unlock()
		stop := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/stop", map[string]any{"reason": "人工停止"}, ctx.token)
		require.Equalf(t, http.StatusAccepted, stop.Code, "停止失败: %s", stop.Body.String())
		assert.NotEqual(t, "stopped", parseJSON(t, stop)["status"])
		var stopped int64
		require.NoError(t, db.Model(&model.Bot{}).Where("stress_session_id = ? AND status = ?", sessionID, model.BotStatusStopped).Count(&stopped).Error)
		assert.Zero(t, stopped)
		var audit model.AuditLog
		require.NoError(t, db.Where("action = ?", "bot_load.run.stop").Last(&audit).Error)
		require.Equal(t, float64(4), auditcheck.Detail(t, audit.Detail)["reasonLength"])
	})

	t.Run("停止命令已接受时重复调用不重复RPC", func(t *testing.T) {
		_, _, worker, ctx := setupBotLoadHTTP(t, 50)
		sessionID := createBotLoadSession(t, ctx, 2)
		preflight := preflightBotLoadSession(t, ctx, sessionID, nil)
		start := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/start", map[string]any{"planToken": preflight["planToken"]}, ctx.token)
		require.Equal(t, http.StatusAccepted, start.Code)
		for range 2 {
			stop := makeRequest(ctx.router, http.MethodPost, "/api/v1/bots/stress-sessions/"+itoa(sessionID)+"/stop", nil, ctx.token)
			require.Equal(t, http.StatusAccepted, stop.Code)
			assert.NotEqual(t, "stopped", parseJSON(t, stop)["status"], "accepted 仅表示 Worker 接受停止命令")
		}
		_, applyCalls := worker.counts()
		assert.Equal(t, 2, applyCalls, "一次 start + 一次 stop")
	})
}

func TestBotLoadQuickSession(t *testing.T) {
	db, _, worker, ctx := setupBotLoadHTTP(t, 50)
	const base = "/api/v1/bots/stress-sessions"
	post := func(path string, body map[string]any, want int) map[string]any {
		t.Helper()
		w := makeRequest(ctx.router, http.MethodPost, base+path, body, ctx.token)
		require.Equalf(t, want, w.Code, "%s: %s", path, w.Body.String())
		return parseJSON(t, w)
	}
	created := post("", map[string]any{
		"instanceId": ctx.instanceID, "name": "Quick check", "namePrefix": "jm01", "count": 5, "behavior": "idle",
		"config":      map[string]any{"server": "127.0.0.1", "port": 25565, "auth": "offline"},
		"loadProfile": map[string]any{"type": "stable", "targetBots": 5, "rampUpSeconds": 10, "durationSeconds": 60},
	}, http.StatusCreated)
	id := uint(created["id"].(float64))
	path := "/" + itoa(id)
	require.EqualValues(t, 2, created["schemaVersion"])
	post(path+"/start", nil, http.StatusConflict)
	assertBotLoadStartHasNoRows(t, db, id)
	for _, query := range []string{"?instanceId=-1", "?runState=unknown", "?instanceId=0"} {
		w := makeRequest(ctx.router, http.MethodGet, base+query, nil, ctx.token)
		require.Equal(t, http.StatusBadRequest, w.Code)
	}
	list := func(state string) map[string]any {
		t.Helper()
		w := makeRequest(ctx.router, http.MethodGet, base+"?q=Quick&instanceId="+itoa(ctx.instanceID)+"&runState="+state, nil, ctx.token)
		require.Equal(t, http.StatusOK, w.Code)
		res := parseJSON(t, w)
		require.EqualValues(t, 1, res["total"])
		row := res["items"].([]any)[0].(map[string]any)
		require.NotEmpty(t, row["instanceName"])
		return row
	}
	require.Equal(t, "pending", list("waiting")["runState"])
	var plan map[string]any
	for range 2 {
		plan = post(path+"/preflight", nil, http.StatusOK)
		require.Equalf(t, true, plan["ready"], "%v", plan["blockers"])
		require.Equal(t, "ready", list("waiting")["runState"])
		assertBotLoadStartHasNoRows(t, db, id)
	}
	post(path+"/start", map[string]any{"planToken": plan["planToken"]}, http.StatusAccepted)
	require.EqualValues(t, 5, list("active")["count"])
	_, calls := worker.counts()
	require.Equal(t, 1, calls)
	post(path+"/stop", nil, http.StatusAccepted)
}
