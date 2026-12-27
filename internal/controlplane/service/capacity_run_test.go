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
	svc := NewCapacityService(newCapacityRunTestDB(t), nil)
	run, _, err := svc.Create(CreateCapacityRunRequest{LogicalInstances: 100, Scenario: "cancel", Parameters: map[string]any{
		"concurrency": 2, "delayMs": 20,
	}}, 1)
	require.NoError(t, err)
	time.Sleep(10 * time.Millisecond)
	_, err = svc.Cancel(run.RunID, "预算超限")
	require.NoError(t, err)
	finished := waitCapacityRun(t, svc, run.RunID)
	require.Equal(t, model.CapacityRunCancelled, finished.State)
	require.Equal(t, "预算超限", finished.CancelReason)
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
