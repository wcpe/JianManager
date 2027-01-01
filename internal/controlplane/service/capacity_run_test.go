package service

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func newCapacityRunTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.CapacityRun{}, &model.CapacityMetricSample{}))
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	return db
}

func waitCapacityRun(t *testing.T, svc *CapacityService, id string) *model.CapacityRun {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		run, err := svc.Get(id)
		require.NoError(t, err)
		if run.State.IsTerminal() {
			return run
		}
		time.Sleep(10 * time.Millisecond)
	}
	run, _ := svc.Get(id)
	t.Fatalf("容量运行未在期限内结束，状态=%s", run.State)
	return nil
}

func TestCapacityServiceLogicalRunMetricsAndIdempotency(t *testing.T) {
	svc := NewCapacityService(newCapacityRunTestDB(t), nil)
	req := CreateCapacityRunRequest{LogicalInstances: 24, Scenario: "preview", Parameters: map[string]any{
		"concurrency": 4, "queryBytesPerInstance": 10, "transferBytesPerInstance": 20,
	}}
	first, reused, err := svc.Create(req, 1)
	require.NoError(t, err)
	require.False(t, reused)
	second, reused, err := svc.Create(req, 1)
	require.NoError(t, err)
	require.True(t, reused)
	require.Equal(t, first.RunID, second.RunID)

	run := waitCapacityRun(t, svc, first.RunID)
	require.Equal(t, model.CapacityRunCompleted, run.State)
	metrics, err := svc.Metrics(first.RunID)
	require.NoError(t, err)
	require.Equal(t, "logical", metrics.Dimension)
	require.Equal(t, int64(24), metrics.QueryCount)
	require.Equal(t, int64(480), metrics.TransferBytes)
	require.GreaterOrEqual(t, metrics.Preview.P99, float64(0))
}

func TestCapacityServiceCancel(t *testing.T) {
	db := newCapacityRunTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Notification{}))
	tasks := NewTaskService(db)
	tasks.SetNotificationService(NewNotificationService(db))
	svc := NewCapacityService(db, tasks)
	run, _, err := svc.Create(CreateCapacityRunRequest{LogicalInstances: 100, Scenario: "cancel", Parameters: map[string]any{
		"concurrency": 2, "delayMs": 20,
	}}, 1)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		current, e := svc.Get(run.RunID)
		return e == nil && current.State == model.CapacityRunRunning
	}, 3*time.Second, time.Millisecond)
	_, err = svc.Cancel(run.RunID, "预算超限")
	require.NoError(t, err)
	svc.mu.Lock()
	stopped := svc.active[run.RunID] == nil
	svc.mu.Unlock()
	require.True(t, stopped)
	finished := waitCapacityRun(t, svc, run.RunID)
	require.Equal(t, model.CapacityRunCancelled, finished.State)
	require.Equal(t, "预算超限", finished.CancelReason)
	require.NotNil(t, finished.FinishedAt)
	svc.finishFailed(run, "delayed", 0, 1, 1)
	again, e := svc.Get(run.RunID)
	require.NoError(t, e)
	require.Equal(t, model.CapacityRunCancelled, again.State)
	require.Equal(t, finished.CancelReason, again.CancelReason)
	var task model.Task
	require.NoError(t, db.Where("task_id=?", run.TaskID).First(&task).Error)
	require.Equal(t, model.TaskStateCanceled, task.State)
	require.True(t, task.CancelRequested)
	_, e = svc.Cancel(run.RunID, "second")
	require.ErrorIs(t, e, ErrCapacityRunTerminal)
	var notices []model.Notification
	require.NoError(t, db.Where("task_id=?", run.TaskID).Find(&notices).Error)
	require.Len(t, notices, 1)
	require.Equal(t, model.NotificationLevelInfo, notices[0].Level)
}

func TestCapacityServiceResumeReusesCompletedLogicalInstances(t *testing.T) {
	svc := NewCapacityService(newCapacityRunTestDB(t), nil)
	first, _, err := svc.Create(CreateCapacityRunRequest{LogicalInstances: 8, Scenario: "resume", Parameters: map[string]any{
		"concurrency": 2, "failEvery": 3,
	}}, 1)
	require.NoError(t, err)
	finished := waitCapacityRun(t, svc, first.RunID)
	require.Equal(t, model.CapacityRunFailed, finished.State)
	resumed, _, err := svc.Resume(first.RunID, 1)
	require.NoError(t, err)
	resumedFinished := waitCapacityRun(t, svc, resumed.RunID)
	require.Equal(t, model.CapacityRunFailed, resumedFinished.State)
	require.GreaterOrEqual(t, resumedFinished.Succeeded, finished.Succeeded)
}

func TestCapacityServiceFailureIsolation(t *testing.T) {
	svc := NewCapacityService(newCapacityRunTestDB(t), nil)
	run, _, err := svc.Create(CreateCapacityRunRequest{LogicalInstances: 10, Scenario: "failure-isolation", Parameters: map[string]any{
		"concurrency": 2, "failEvery": 3,
	}}, 1)
	require.NoError(t, err)
	finished := waitCapacityRun(t, svc, run.RunID)
	require.Equal(t, model.CapacityRunFailed, finished.State)
	require.Equal(t, 7, finished.Succeeded)
	require.Equal(t, 3, finished.Failed)
	metrics, err := svc.Metrics(run.RunID)
	require.NoError(t, err)
	require.Equal(t, 3, metrics.ErrorCount)
}

func TestCapacityServicePreviewCacheManifestAndInvalidation(t *testing.T) {
	svc := NewCapacityService(newCapacityRunTestDB(t), nil)
	req := CreateCapacityRunRequest{LogicalInstances: 120, Scenario: "preview", Parameters: map[string]any{"batchSize": 10}}
	first, err := svc.Preview(req)
	require.NoError(t, err)
	require.Len(t, first.Items, 120)
	require.Len(t, first.Batches, 12)
	require.False(t, first.CacheHit)
	second, err := svc.Preview(req)
	require.NoError(t, err)
	require.True(t, second.CacheHit)
	require.Equal(t, first.Revision, second.Revision)
	invalidated := svc.InvalidateCache("配置修订")
	require.True(t, invalidated["invalidated"].(bool))
	third, err := svc.Preview(req)
	require.NoError(t, err)
	require.False(t, third.CacheHit)
	require.NotEqual(t, first.Revision, third.Revision)
}

func TestCapacityServiceBudgetAndRealObservationBoundary(t *testing.T) {
	svc := NewCapacityService(newCapacityRunTestDB(t), nil)
	run, _, err := svc.Create(CreateCapacityRunRequest{LogicalInstances: 20, Scenario: "budget", Parameters: map[string]any{
		"concurrency": 4, "memoryBytesPerInstance": 1024, "maxMemoryBytes": 1024,
	}}, 1)
	require.NoError(t, err)
	finished := waitCapacityRun(t, svc, run.RunID)
	require.Equal(t, model.CapacityRunFailed, finished.State)
	require.Contains(t, finished.LastError, "容量预算超限")
	budgetMetrics, err := svc.Metrics(run.RunID)
	require.NoError(t, err)
	require.True(t, budgetMetrics.BudgetExceeded)
	observed, err := svc.RecordRealObservation(run.RunID, CapacityRealObservation{Available: true, WorkerIDs: []string{"w1", "w2"}, WorkerCount: 2, Connected: 18, Source: "readonly-worker-snapshot"})
	require.NoError(t, err)
	require.Equal(t, string(CapacityDimensionReal), observed.Dimension)
	metrics, err := svc.Metrics(run.RunID)
	require.NoError(t, err)
	require.NotNil(t, metrics.RealObservation)
	require.Equal(t, 2, metrics.RealObservation.WorkerCount)
	report, err := svc.ReportCSV(run.RunID)
	require.NoError(t, err)
	require.Contains(t, string(report), "workerConcurrency")
	require.Contains(t, string(report), "budgetExceeded")
}

func TestCapacityTaskCancelBeforeStart(t *testing.T) {
	db := newCapacityRunTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	tasks := NewTaskService(db)
	svc := NewCapacityService(db, tasks)
	run := model.CapacityRun{RunID: "unit", TaskID: "job", IdemKey: "unit", State: model.CapacityRunPending}
	require.NoError(t, db.Create(&run).Error)
	_, e := tasks.CreateTask(run.TaskID, 0, model.TaskKindCapacityRun, "sample", "", 7)
	require.NoError(t, e)
	require.NoError(t, tasks.Cancel(nil, run.TaskID))
	svc.execute(run.ID)
	row, e := svc.Get(run.RunID)
	require.NoError(t, e)
	require.Equal(t, model.CapacityRunCancelled, row.State)
	require.Equal(t, "用户取消", row.CancelReason)
	require.Nil(t, row.StartedAt)
	require.ErrorIs(t, tasks.Cancel(nil, run.TaskID), ErrTaskAlreadyTerminal)
}

func TestCapacityLegacyCancel(t *testing.T) {
	for _, state := range []model.TaskState{"", model.TaskStateCanceled, model.TaskStateSucceeded} {
		t.Run(string(state), func(t *testing.T) {
			db := newCapacityRunTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.Task{}))
			svc := NewCapacityService(db, NewTaskService(db))
			row := model.CapacityRun{RunID: "legacy", TaskID: "job", IdemKey: "legacy", State: model.CapacityRunRunning}
			require.NoError(t, db.Create(&row).Error)
			if state != "" {
				require.NoError(t, db.Create(&model.Task{TaskID: row.TaskID, Kind: model.TaskKindCapacityRun, State: state}).Error)
			}
			_, e := svc.Cancel(row.RunID, "stopped")
			if state == model.TaskStateSucceeded {
				require.ErrorIs(t, e, ErrTaskAlreadyTerminal)
				return
			}
			require.NoError(t, e)
			saved, e := svc.Get(row.RunID)
			require.NoError(t, e)
			require.Equal(t, model.CapacityRunCancelled, saved.State)
		})
	}
}

func TestCapacityResumeWaitsForCompletedIndexes(t *testing.T) {
	db := newCapacityRunTestDB(t)
	svc := NewCapacityService(db, nil)
	prev := model.CapacityRun{RunID: "previous", TaskID: "job", IdemKey: "previous", State: model.CapacityRunCancelled, Scenario: "sample", Parameters: "{}", LogicalInstances: 3}
	require.NoError(t, db.Create(&prev).Error)
	active := &capacityExecution{done: make(chan struct{})}
	svc.active[prev.RunID] = active
	result := make(chan *model.CapacityRun, 1)
	go func() { next, _, _ := svc.Resume(prev.RunID, 1); result <- next }()
	select {
	case <-result:
		t.Fatal("不能在旧结果保存前续跑")
	case <-time.After(20 * time.Millisecond):
	}
	svc.persistCapacityResults(&prev, []int{0, 2})
	svc.finishCancelled(&prev, 2, 0, 0)
	close(active.done)
	var next *model.CapacityRun
	select {
	case next = <-result:
	case <-time.After(3 * time.Second):
		t.Fatal("续跑超时")
	}
	require.NotNil(t, next)
	final := waitCapacityRun(t, svc, next.RunID)
	require.Equal(t, 3, final.Succeeded)
	var sample model.CapacityMetricSample
	require.NoError(t, db.Where("capacity_run_id=?", next.ID).Take(&sample).Error)
	require.EqualValues(t, 1, sample.QueryCount)
}
