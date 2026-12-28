package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
	"gorm.io/gorm"
)

type retryFakeDispatcher struct {
	calls int
	last  *workerpb.ApplyBotBatchRequest
}

type blockingRetryDispatcher struct {
	retryFakeDispatcher
	started   chan struct{}
	release   chan struct{}
	startOnce sync.Once
}

func (d *blockingRetryDispatcher) ApplyBotBatch(ctx context.Context, nodeUUID string, request *workerpb.ApplyBotBatchRequest) (*workerpb.ApplyBotBatchResponse, error) {
	d.startOnce.Do(func() { close(d.started) })
	select {
	case <-d.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return d.retryFakeDispatcher.ApplyBotBatch(ctx, nodeUUID, request)
}

type steppingBotLoadClock struct {
	now   time.Time
	step  time.Duration
	calls int
	onNow func(call int)
}

func (c *steppingBotLoadClock) Now() time.Time {
	current := c.now
	c.now = c.now.Add(c.step)
	c.calls++
	if c.onNow != nil {
		c.onNow(c.calls)
	}
	return current
}

func (d *retryFakeDispatcher) ApplyBotCommandSchedules(context.Context, string, *workerpb.ApplyBotCommandSchedulesRequest) (*workerpb.ApplyBotCommandSchedulesResponse, error) {
	return &workerpb.ApplyBotCommandSchedulesResponse{}, nil
}

func (d *retryFakeDispatcher) CancelBotCommandSchedules(context.Context, string, *workerpb.CancelBotCommandSchedulesRequest) (*workerpb.CancelBotCommandSchedulesResponse, error) {
	return &workerpb.CancelBotCommandSchedulesResponse{}, nil
}

func (d *retryFakeDispatcher) ReleaseBotCommandSchedules(context.Context, string, *workerpb.ReleaseBotCommandSchedulesRequest) (*workerpb.ReleaseBotCommandSchedulesResponse, error) {
	return &workerpb.ReleaseBotCommandSchedulesResponse{}, nil
}

func (d *retryFakeDispatcher) ApplyBotBatch(_ context.Context, _ string, request *workerpb.ApplyBotBatchRequest) (*workerpb.ApplyBotBatchResponse, error) {
	d.calls++
	d.last = request
	results := make([]*workerpb.ApplyBotBatchItemResult, 0, len(request.Assignments))
	for _, a := range request.Assignments {
		results = append(results, &workerpb.ApplyBotBatchItemResult{
			BotUuid: a.BotUuid, Accepted: true, Status: "accepted",
		})
	}
	return &workerpb.ApplyBotBatchResponse{
		BatchId: request.BatchId, IdempotencyKey: request.IdempotencyKey, Results: results,
	}, nil
}

func newRetryHarness(t *testing.T) (*BotLoadExecutionService, *gorm.DB, *model.BotStressSession, *model.Bot, *model.Node, *retryFakeDispatcher) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "retry.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(
		&model.Node{}, &model.Instance{}, &model.BotStressSession{}, &model.BotLoadBatch{},
		&model.Bot{}, &model.AuditLog{}, &model.User{},
	))
	// AuditLog.UserID NOT NULL，幂等审计 UserID=0 需要兼容；部分库允许 0。
	node := &model.Node{Name: "n1", Host: "127.0.0.1", Secret: "s", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	instance := &model.Instance{
		NodeID: node.ID, Name: "i", Type: model.InstanceTypeMinecraftJava,
		ProcessType: model.ProcessTypeDirect, WorkDir: "var/servers/i", StartCommand: "java",
	}
	require.NoError(t, db.Create(instance).Error)
	session := &model.BotStressSession{
		InstanceID: instance.ID, Name: "load", NamePrefix: "load", BotCount: 1,
		Status: model.BotStressSessionRunning, Config: `{"server":"127.0.0.1","port":25565}`,
	}
	require.NoError(t, db.Create(session).Error)
	executorID := node.ID
	bot := &model.Bot{
		InstanceID: instance.ID, StressSessionID: &session.ID, ExecutorNodeID: &executorID,
		Name: "load-001", Status: model.BotStatusError, DesiredState: model.BotDesiredRunning,
		DesiredStateGeneration: 2, ConfigHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		LastError: "RUNTIME_MISSING", Config: session.Config,
	}
	require.NoError(t, db.Create(bot).Error)

	dispatcher := &retryFakeDispatcher{}
	svc := NewBotLoadExecutionService(db, nil, nil, nil, dispatcher, BotLoadGoroutineRunner{}, botFleetTestClock{now: time.Now().UTC()})
	return svc, db, session, bot, node, dispatcher
}

func TestBotLoadSessionLockSerializesSessionCriticalSections(t *testing.T) {
	svc := NewBotLoadExecutionService(nil, nil, nil, nil, nil, BotLoadGoroutineRunner{}, nil)
	unlock := svc.lockBotLoadSession("session-1")
	acquired := make(chan struct{})
	go func() {
		secondUnlock := svc.lockBotLoadSession("session-1")
		close(acquired)
		secondUnlock()
	}()

	select {
	case <-acquired:
		t.Fatal("同会话临界区在持锁期间被并发进入")
	case <-time.After(20 * time.Millisecond):
	}
	unlock()
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("释放锁后同会话临界区仍无法进入")
	}
}

func TestRetryFailed_BumpsGenerationAndDispatches(t *testing.T) {
	svc, db, session, bot, _, dispatcher := newRetryHarness(t)
	reqID := uuid.NewString()
	result, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: reqID})
	require.NoError(t, err)
	require.Equal(t, 1, result.Requested)
	require.Equal(t, 1, result.Accepted)
	require.Equal(t, 1, dispatcher.calls)
	require.NotNil(t, dispatcher.last)
	require.Equal(t, "running", dispatcher.last.Assignments[0].DesiredState)
	require.Equal(t, int64(3), dispatcher.last.Assignments[0].Generation)

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, int64(3), loaded.DesiredStateGeneration)
	require.Equal(t, model.BotDesiredRunning, loaded.DesiredState)
	require.Empty(t, loaded.LastError)
	require.Equal(t, model.BotStatusPending, loaded.Status)
}

func TestRetryFailed_IdempotentReplayReturnsFirstResult(t *testing.T) {
	_, db, session, _, _, _ := newRetryHarness(t)
	dispatcher := &blockingRetryDispatcher{started: make(chan struct{}), release: make(chan struct{})}
	svc := NewBotLoadExecutionService(db, nil, nil, nil, dispatcher, BotLoadGoroutineRunner{}, botFleetTestClock{now: time.Now().UTC()})
	reqID := uuid.NewString()
	type outcome struct {
		result *BotLoadRetryResult
		err    error
	}
	firstCh := make(chan outcome, 1)
	secondCh := make(chan outcome, 1)
	go func() {
		result, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: reqID})
		firstCh <- outcome{result: result, err: err}
	}()
	<-dispatcher.started
	go func() {
		result, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: reqID})
		secondCh <- outcome{result: result, err: err}
	}()

	deadline := time.Now().Add(time.Second)
	for {
		svc.taskMu.Lock()
		lock := svc.sessionLocks[session.UUID]
		refs := 0
		if lock != nil {
			refs = lock.refs
		}
		svc.taskMu.Unlock()
		if refs >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("重放请求没有进入同会话锁等待")
		}
		time.Sleep(time.Millisecond)
	}
	close(dispatcher.release)

	first := <-firstCh
	second := <-secondCh
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	require.Equal(t, 1, first.result.Accepted)
	require.Equal(t, first.result.Accepted, second.result.Accepted, "同 requestId 重放必须返回首次回执")
	require.Equal(t, first.result.Requested, second.result.Requested)
	require.Equal(t, 1, dispatcher.calls)
}

func TestRetryFailed_IdempotentSameRequestID(t *testing.T) {
	svc, db, session, bot, _, dispatcher := newRetryHarness(t)
	// AuditLog 需要合法 user 行时可能失败；若 UserID=0 无 FK 约束 SQLite 可通过。
	reqID := uuid.NewString()
	first, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: reqID})
	require.NoError(t, err)
	require.Equal(t, 1, first.Accepted)

	// 手动把 generation 再 +1 模拟外部变更；幂等应直接返回不 dispatch。
	require.NoError(t, db.Model(bot).Update("desired_state_generation", 99).Error)
	second, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: reqID})
	require.NoError(t, err)
	require.Equal(t, first.Accepted, second.Accepted)
	require.Equal(t, 1, dispatcher.calls) // 不再次 dispatch

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, int64(99), loaded.DesiredStateGeneration)
}

func TestRetryFailed_RebuildsScenarioAssignmentAndResumeStep(t *testing.T) {
	svc, db, session, bot, node, dispatcher := newRetryHarness(t)
	startedAt := time.Now().UTC().Add(-time.Minute)
	connectAt := startedAt.Add(time.Second)
	scenario, err := ParseScenarioV2([]byte(`{"version":2,"seed":7,"cohorts":[{"key":"all","percent":100,"steps":[{"id":"step-1","type":"roam_in_area","observationStep":true,"durationMs":600000,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":2}}]}]}`))
	require.NoError(t, err)
	snapshot, err := CanonicalScenarioSnapshot(scenario, false)
	require.NoError(t, err)
	batch := &model.BotLoadBatch{StressSessionID: session.ID, Ordinal: 1, State: model.BotLoadBatchRunning, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1}
	require.NoError(t, db.Create(batch).Error)
	plan := BotLoadAllocationPlan{RunID: session.ID, RunUUID: session.UUID, TargetBots: 1, Allocations: []BotLoadAllocation{{BatchID: batch.UUID, Ordinal: 1, ExecutorNodeID: node.ID, ExecutorNodeUUID: node.UUID, ExecutorNodeName: node.Name, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1, IdempotencyKey: "idem"}}}
	rawPlan, err := json.Marshal(plan)
	require.NoError(t, err)
	require.NoError(t, db.Model(session).Updates(map[string]any{"scenario_snapshot": snapshot, "allocation_plan": string(rawPlan), "started_at": startedAt}).Error)
	require.NoError(t, db.Model(bot).Updates(map[string]any{"uuid": stableBotLoadUUID(session.UUID + "|bot|1"), "load_batch_id": batch.ID, "cohort_key": "all"}).Error)
	session.ScenarioSnapshot = snapshot
	session.StartedAt = &startedAt

	result, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: uuid.NewString(), FromStepID: "step-1"})
	require.NoError(t, err)
	require.Equal(t, 1, result.Accepted)
	assignment := dispatcher.last.Assignments[0]
	require.NotEmpty(t, assignment.ScenarioJson)
	require.Equal(t, "step-1", assignment.ResumeStepId)
	var envelope struct {
		BotOrdinal int `json:"botOrdinal"`
		Scenario   struct {
			Key string `json:"key"`
		} `json:"scenario"`
	}
	require.NoError(t, json.Unmarshal([]byte(assignment.ScenarioJson), &envelope))
	require.Equal(t, 1, envelope.BotOrdinal)
	require.Equal(t, "all", envelope.Scenario.Key)
}

func TestRetryFailed_UsesPersistedCurrentStepWhenFromStepMissing(t *testing.T) {
	svc, db, session, bot, _, dispatcher := newRetryHarness(t)
	require.NoError(t, db.Model(bot).Update("current_step_id", "step-7").Error)

	result, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: uuid.NewString()})
	require.NoError(t, err)
	require.Equal(t, 1, result.Accepted)
	require.Equal(t, "step-7", dispatcher.last.Assignments[0].ResumeStepId)
}

func TestRetryFailed_SkipsExpiredScenarioInsteadOfAccepting(t *testing.T) {
	svc, db, session, bot, node, dispatcher := newRetryHarness(t)
	startedAt := time.Now().UTC().Add(-time.Minute)
	connectAt := startedAt.Add(time.Second)
	scenario, err := ParseScenarioV2([]byte(`{"version":2,"seed":7,"cohorts":[{"key":"all","percent":100,"steps":[{"id":"step-1","type":"roam_in_area","observationStep":true,"durationMs":1000,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":2}}]}]}`))
	require.NoError(t, err)
	snapshot, err := CanonicalScenarioSnapshot(scenario, false)
	require.NoError(t, err)
	batch := &model.BotLoadBatch{StressSessionID: session.ID, Ordinal: 1, State: model.BotLoadBatchRunning, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1}
	require.NoError(t, db.Create(batch).Error)
	plan := BotLoadAllocationPlan{RunID: session.ID, RunUUID: session.UUID, TargetBots: 1, Allocations: []BotLoadAllocation{{BatchID: batch.UUID, Ordinal: 1, ExecutorNodeID: node.ID, ExecutorNodeUUID: node.UUID, ExecutorNodeName: node.Name, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1, IdempotencyKey: "idem"}}}
	rawPlan, err := json.Marshal(plan)
	require.NoError(t, err)
	require.NoError(t, db.Model(session).Updates(map[string]any{"scenario_snapshot": snapshot, "allocation_plan": string(rawPlan), "started_at": startedAt}).Error)
	require.NoError(t, db.Model(bot).Updates(map[string]any{"uuid": stableBotLoadUUID(session.UUID + "|bot|1"), "load_batch_id": batch.ID, "cohort_key": "all"}).Error)
	session.ScenarioSnapshot = snapshot
	session.StartedAt = &startedAt

	result, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: uuid.NewString()})
	require.NoError(t, err)
	require.Equal(t, 0, result.Accepted)
	require.Equal(t, 1, result.Skipped)
	require.Zero(t, dispatcher.calls)
	require.NotEmpty(t, result.Errors)
	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, model.BotStatusError, loaded.Status, "过期跳过重试不能伪造 stopped 执行结果")
	require.Equal(t, int64(2), loaded.DesiredStateGeneration, "过期跳过重试不得递增期望代次")
	require.Equal(t, model.BotDesiredStopped, loaded.DesiredState, "过期场景必须落停止意图，reconcile 才不会补发 running assignment")
	require.Empty(t, loaded.ErrorCode, "未发起新尝试时不得覆盖原错误码")
	require.Equal(t, "RUNTIME_MISSING", loaded.LastError, "未发起新尝试时不得覆盖原失败原因")

	count, _, err := svc.prepareStopIntent(context.Background(), session.ID, "test", BotLoadIntentStop)
	require.NoError(t, err)
	require.Equal(t, int64(1), count, "status 非 stopped 才会纳入停止派发，避免 Worker 运行时隐形占容量")
	require.NoError(t, svc.persistStopBatchResult(context.Background(), []botLoadDispatchItem{{bot: loaded, accepted: true}}))
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, "RUNTIME_MISSING", loaded.LastError, "停止成功不得抹掉原失败原因")
	require.Empty(t, loaded.StopError, "Worker 已接受停止时不得残留停止派发错误")
	require.NoError(t, svc.finishStopSession(context.Background(), session.ID))
	require.NoError(t, db.First(&session, session.ID).Error)
	require.Equal(t, "waiting_runtime", botLoadStopIntentState(session.LastError), "原失败原因不得被当成停止派发失败")
}

func TestRetryFailed_MidDispatchExpiredRestoresFailureState(t *testing.T) {
	_, db, session, bot, node, dispatcher := newRetryHarness(t)
	base := time.Now().UTC()
	clock := &steppingBotLoadClock{now: base, step: 2 * time.Minute}
	svc := NewBotLoadExecutionService(db, nil, nil, nil, dispatcher, BotLoadGoroutineRunner{}, clock)
	startedAt := base.Add(-time.Minute)
	connectAt := startedAt.Add(time.Second)
	scenario, err := ParseScenarioV2([]byte(`{"version":2,"seed":7,"cohorts":[{"key":"all","percent":100,"steps":[{"id":"step-1","type":"roam_in_area","observationStep":true,"durationMs":120000,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":2}}]}]}`))
	require.NoError(t, err)
	snapshot, err := CanonicalScenarioSnapshot(scenario, false)
	require.NoError(t, err)
	batch := &model.BotLoadBatch{StressSessionID: session.ID, Ordinal: 1, State: model.BotLoadBatchRunning, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1}
	require.NoError(t, db.Create(batch).Error)
	plan := BotLoadAllocationPlan{RunID: session.ID, RunUUID: session.UUID, TargetBots: 1, Allocations: []BotLoadAllocation{{BatchID: batch.UUID, Ordinal: 1, ExecutorNodeID: node.ID, ExecutorNodeUUID: node.UUID, ExecutorNodeName: node.Name, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1, IdempotencyKey: "idem"}}}
	rawPlan, err := json.Marshal(plan)
	require.NoError(t, err)
	require.NoError(t, db.Model(session).Updates(map[string]any{"scenario_snapshot": snapshot, "allocation_plan": string(rawPlan), "started_at": startedAt}).Error)
	require.NoError(t, db.Model(bot).Updates(map[string]any{"uuid": stableBotLoadUUID(session.UUID + "|bot|1"), "load_batch_id": batch.ID, "cohort_key": "all", "error_code": "runtime_missing"}).Error)
	session.ScenarioSnapshot = snapshot
	session.StartedAt = &startedAt

	result, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: uuid.NewString()})
	require.NoError(t, err)
	require.Equal(t, 0, result.Accepted)
	require.Equal(t, 1, result.Skipped)
	require.Zero(t, dispatcher.calls)

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, model.BotStatusError, loaded.Status, "派发前场景已过期时必须恢复原失败状态，不能遗留 pending")
	require.Equal(t, model.BotDesiredStopped, loaded.DesiredState)
	require.Equal(t, int64(3), loaded.DesiredStateGeneration, "代次已递增后只能保持新代次，不能回滚")
	require.Equal(t, "runtime_missing", loaded.ErrorCode, "派发前过期不得清空原错误码")
	require.Equal(t, "RUNTIME_MISSING", loaded.LastError, "派发前过期不得清空原失败原因")
}

func TestRetryFailed_RequestCancelStillCompensatesExpiredBot(t *testing.T) {
	_, db, session, bot, node, dispatcher := newRetryHarness(t)
	base := time.Now().UTC()
	clock := &steppingBotLoadClock{now: base, step: 2 * time.Minute}
	svc := NewBotLoadExecutionService(db, nil, nil, nil, dispatcher, BotLoadGoroutineRunner{}, clock)
	startedAt := base.Add(-time.Minute)
	connectAt := startedAt.Add(time.Second)
	scenario, err := ParseScenarioV2([]byte(`{"version":2,"seed":7,"cohorts":[{"key":"all","percent":100,"steps":[{"id":"step-1","type":"roam_in_area","observationStep":true,"durationMs":120000,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":2}}]}]}`))
	require.NoError(t, err)
	snapshot, err := CanonicalScenarioSnapshot(scenario, false)
	require.NoError(t, err)
	batch := &model.BotLoadBatch{StressSessionID: session.ID, Ordinal: 1, State: model.BotLoadBatchRunning, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1}
	require.NoError(t, db.Create(batch).Error)
	plan := BotLoadAllocationPlan{RunID: session.ID, RunUUID: session.UUID, TargetBots: 1, Allocations: []BotLoadAllocation{{BatchID: batch.UUID, Ordinal: 1, ExecutorNodeID: node.ID, ExecutorNodeUUID: node.UUID, ExecutorNodeName: node.Name, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1, IdempotencyKey: "idem"}}}
	rawPlan, err := json.Marshal(plan)
	require.NoError(t, err)
	require.NoError(t, db.Model(session).Updates(map[string]any{"scenario_snapshot": snapshot, "allocation_plan": string(rawPlan), "started_at": startedAt}).Error)
	require.NoError(t, db.Model(bot).Updates(map[string]any{"uuid": stableBotLoadUUID(session.UUID + "|bot|1"), "load_batch_id": batch.ID, "cohort_key": "all", "error_code": "runtime_missing"}).Error)
	session.ScenarioSnapshot = snapshot
	session.StartedAt = &startedAt
	ctx, cancel := context.WithCancel(context.Background())
	clock.onNow = func(call int) {
		if call == 2 {
			cancel()
		}
	}

	_, _ = svc.RetryFailed(ctx, session.ID, BotLoadRetryRequest{RequestID: uuid.NewString()})

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, model.BotDesiredStopped, loaded.DesiredState, "请求取消不得回滚过期补偿停止意图")
	require.Equal(t, model.BotStatusError, loaded.Status, "请求取消不得把 Bot 遗留为 pending")
	require.Equal(t, "runtime_missing", loaded.ErrorCode)
	require.Equal(t, "RUNTIME_MISSING", loaded.LastError)
}

func TestRetryFailed_MidDispatchExpiredDoesNotOverwriteNewRuntimeState(t *testing.T) {
	_, db, session, bot, node, dispatcher := newRetryHarness(t)
	base := time.Now().UTC()
	clock := &steppingBotLoadClock{now: base, step: 2 * time.Minute}
	svc := NewBotLoadExecutionService(db, nil, nil, nil, dispatcher, BotLoadGoroutineRunner{}, clock)
	startedAt := base.Add(-time.Minute)
	connectAt := startedAt.Add(time.Second)
	scenario, err := ParseScenarioV2([]byte(`{"version":2,"seed":7,"cohorts":[{"key":"all","percent":100,"steps":[{"id":"step-1","type":"roam_in_area","observationStep":true,"durationMs":120000,"area":{"type":"radius","center":{"x":0,"y":64,"z":0},"radius":2}}]}]}`))
	require.NoError(t, err)
	snapshot, err := CanonicalScenarioSnapshot(scenario, false)
	require.NoError(t, err)
	batch := &model.BotLoadBatch{StressSessionID: session.ID, Ordinal: 1, State: model.BotLoadBatchRunning, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1}
	require.NoError(t, db.Create(batch).Error)
	plan := BotLoadAllocationPlan{RunID: session.ID, RunUUID: session.UUID, TargetBots: 1, Allocations: []BotLoadAllocation{{BatchID: batch.UUID, Ordinal: 1, ExecutorNodeID: node.ID, ExecutorNodeUUID: node.UUID, ExecutorNodeName: node.Name, PlannedCount: 1, ConnectStartAt: connectAt, ConnectIntervalMS: 1, IdempotencyKey: "idem"}}}
	rawPlan, err := json.Marshal(plan)
	require.NoError(t, err)
	require.NoError(t, db.Model(session).Updates(map[string]any{"scenario_snapshot": snapshot, "allocation_plan": string(rawPlan), "started_at": startedAt}).Error)
	require.NoError(t, db.Model(bot).Updates(map[string]any{"uuid": stableBotLoadUUID(session.UUID + "|bot|1"), "load_batch_id": batch.ID, "cohort_key": "all", "error_code": "runtime_missing"}).Error)
	session.ScenarioSnapshot = snapshot
	session.StartedAt = &startedAt
	clock.onNow = func(call int) {
		if call == 2 {
			require.NoError(t, db.Model(&model.Bot{}).Where("id = ?", bot.ID).Updates(map[string]any{"status": model.BotStatusConnected}).Error)
		}
	}

	result, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: uuid.NewString()})
	require.NoError(t, err)
	require.Equal(t, 0, result.Accepted)
	require.Equal(t, 1, result.Skipped)

	var loaded model.Bot
	require.NoError(t, db.First(&loaded, bot.ID).Error)
	require.Equal(t, model.BotDesiredStopped, loaded.DesiredState)
	require.Equal(t, model.BotStatusConnected, loaded.Status, "过期回写不得覆盖 Worker 刚上报的新运行状态")
}

func TestRetryFailed_ErrorCodeFilteringAndSuccessTerminalExclusion(t *testing.T) {
	svc, db, session, bot, _, dispatcher := newRetryHarness(t)
	require.NoError(t, db.Model(bot).Updates(map[string]any{"error_code": "reconnect_exhausted", "last_error": "network unstable"}).Error)
	success := &model.Bot{InstanceID: bot.InstanceID, StressSessionID: &session.ID, ExecutorNodeID: bot.ExecutorNodeID, Name: "done", Status: model.BotStatusDisconnected, DesiredState: model.BotDesiredRunning, ErrorCode: "scenario_completed", ConfigHash: bot.ConfigHash, Config: bot.Config}
	require.NoError(t, db.Create(success).Error)

	result, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: uuid.NewString(), ErrorCodes: []string{"reconnect_exhausted"}})
	require.NoError(t, err)
	require.Equal(t, 1, result.Requested)
	require.Equal(t, 1, result.Accepted)
	require.Len(t, dispatcher.last.Assignments, 1)
	require.Equal(t, bot.UUID, dispatcher.last.Assignments[0].BotUuid)
}

func TestRetryFailed_RejectsInvalidState(t *testing.T) {
	svc, db, session, _, _, _ := newRetryHarness(t)
	require.NoError(t, db.Model(session).Update("status", model.BotStressSessionStopped).Error)
	_, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: uuid.NewString()})
	require.ErrorIs(t, err, ErrBotLoadInvalidState)
}

func TestRetryFailed_RequiresUUIDRequestID(t *testing.T) {
	svc, _, session, _, _, _ := newRetryHarness(t)
	_, err := svc.RetryFailed(context.Background(), session.ID, BotLoadRetryRequest{RequestID: "not-uuid"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "UUID")
}
