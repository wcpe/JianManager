package gitops

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// TestSamplingDriftPreservesLastReading 失败只能改变结论，不能以失败时刻冒充上一次成功读取时刻。
func TestSamplingDriftPreservesLastReading(t *testing.T) {
	s, inst, w := samplingFixture(t)
	row := samplingExpectation(t, s.db, inst.ID, importPath)
	id, err := s.SampleDrift(t.Context(), 7, inst.ID)
	require.NoError(t, err)
	require.Equal(t, inst.ID, id)
	ok := samplingResult(t, s.db, row)
	require.Equal(t, DriftStateChecked, ok.State)
	require.Equal(t, row.ExpectedHash, ok.ActualHash)
	require.NotNil(t, ok.SampledAt)
	for _, tc := range []struct {
		reason string
		action func(*workerpb.SampleGitOpsConfigResponse) error
	}{
		{"invalid_digest", func(out *workerpb.SampleGitOpsConfigResponse) error {
			out.Files[0].Sha256 = strings.Repeat("A", 64)
			return nil
		}},
		{"missing", func(out *workerpb.SampleGitOpsConfigResponse) error { out.Files = nil; return nil }},
		{"source_changed", func(out *workerpb.SampleGitOpsConfigResponse) error { out.ErrorCode = "SOURCE_CHANGED"; return nil }},
		{"timeout", func(*workerpb.SampleGitOpsConfigResponse) error { return context.DeadlineExceeded }},
	} {
		w.reply = func(_ context.Context, req *workerpb.SampleGitOpsConfigRequest, out *workerpb.SampleGitOpsConfigResponse) error {
			require.False(t, req.IncludeContent)
			require.Equal(t, []string{importPath}, req.Paths)
			return tc.action(out)
		}
		_, err = s.SampleDrift(t.Context(), 7, inst.ID)
		require.Error(t, err)
		bad := samplingResult(t, s.db, row)
		require.Equal(t, DriftStateUnknown, bad.State)
		require.Equal(t, tc.reason, bad.Reason)
		require.Equal(t, ok.ActualHash, bad.ActualHash)
		require.Equal(t, ok.SampledAt, bad.SampledAt)
	}
	w.reply = nil
	w.files[importPath] = "motd=changed"
	_, err = s.SampleDrift(t.Context(), 7, inst.ID)
	require.NoError(t, err)
	require.Equal(t, DriftStateMismatch, samplingResult(t, s.db, row).State)
}

// TestSamplingDriftCAS 采样进行时变更期望，迟到的读取既不能重设期望，也不能写入新的判定。
func TestSamplingDriftCAS(t *testing.T) {
	s, inst, w := samplingFixture(t)
	row := samplingExpectation(t, s.db, inst.ID, importPath)
	w.reply = func(_ context.Context, _ *workerpb.SampleGitOpsConfigRequest, _ *workerpb.SampleGitOpsConfigResponse) error {
		row.SourceRevision = "new"
		return s.db.Model(&row).Update("source_revision", row.SourceRevision).Error
	}
	_, err := s.SampleDrift(t.Context(), 7, inst.ID)
	require.ErrorIs(t, err, ErrSourceChanged)
	got := samplingResult(t, s.db, row)
	require.Equal(t, DriftStateUnknown, got.State)
	require.Equal(t, "not_sampled", got.Reason)
	require.Empty(t, got.ActualHash)
	require.Nil(t, got.SampledAt)
}

// TestSamplingProjectedStateBeforePagination 先按最新代次和时效降级，再过滤、计算游标，保留范围内的完整页。
func TestSamplingProjectedStateBeforePagination(t *testing.T) {
	s, inst, w := samplingFixture(t)
	rows := make([]model.GitOpsDrift, 0, 202)
	for i := 0; i < 202; i++ {
		name := fmt.Sprintf("config/%03d.yml", i)
		w.files[name] = "a: 1"
		rows = append(rows, model.GitOpsDrift{OwnerID: 7, InstanceID: inst.ID, Path: name, Environment: "dev", SourceRevision: importCommit, SourceType: ImportSourceFlatGit, State: DriftStateUnknown, ExpectedHash: importSum(w.files[name])})
	}
	require.NoError(t, s.db.CreateInBatches(&rows, 32).Error)
	_, err := s.SampleDrift(t.Context(), 7, inst.ID)
	require.NoError(t, err)
	old := time.Now().Add(-time.Hour)
	require.NoError(t, s.db.Model(&model.GitOpsDrift{}).Where("id <= ?", rows[99].ID).Update("sampled_at", old).Error)
	require.NoError(t, s.db.Model(&rows[100]).Update("sampled_at", nil).Error)
	page := func(state, cursor string, n int) ([]DriftResponse, string) {
		t.Helper()
		items, next, err := s.ListDriftScoped(t.Context(), 7, 0, state, "dev", cursor, []uint{inst.ID})
		require.NoError(t, err)
		require.Len(t, items, n)
		for _, item := range items {
			require.Equal(t, state, item.State)
			require.True(t, item.Safety["contentOmitted"])
		}
		return items, next
	}
	first, next := page(DriftStateChecked, "", 100)
	require.Equal(t, rows[101].ID, first[0].ID)
	require.Equal(t, fmt.Sprint(rows[200].ID), next)
	_, next = page(DriftStateChecked, next, 1)
	require.Empty(t, next)
	first, next = page(DriftStateUnknown, "", 100)
	require.Equal(t, "stale", first[0].Reason)
	last, next := page(DriftStateUnknown, next, 1)
	require.Equal(t, "not_sampled", last[0].Reason)
	require.Empty(t, next)
	w.generation = importSum("restart")
	page(DriftStateChecked, "", 0)
	last, _ = page(DriftStateUnknown, fmt.Sprint(rows[200].ID), 1)
	require.Equal(t, "restarted", last[0].Reason)
	s.pool.Disconnect("node-uuid")
	page(DriftStateChecked, "", 0)
	last, _ = page(DriftStateUnknown, fmt.Sprint(rows[200].ID), 1)
	require.Equal(t, "offline", last[0].Reason)
	require.Less(t, w.probe.Load(), int32(10))
}

// TestSamplingRestartInFlight 即使节点返回成功，控制面已经观察到的实例换代也必须先于结果落库。
func TestSamplingRestartInFlight(t *testing.T) {
	s, inst, w := samplingFixture(t)
	row := samplingExpectation(t, s.db, inst.ID, importPath)
	w.reply = func(_ context.Context, _ *workerpb.SampleGitOpsConfigRequest, _ *workerpb.SampleGitOpsConfigResponse) error {
		return s.db.Model(&inst).Updates(map[string]any{"status": model.InstanceStatusRunning, "started_at": time.Now().UTC()}).Error
	}
	_, err := s.SampleDrift(t.Context(), 7, inst.ID)
	require.ErrorIs(t, err, ErrSourceChanged)
	got := samplingResult(t, s.db, row)
	require.Equal(t, DriftStateUnknown, got.State)
	require.Equal(t, "restarted", got.Reason)
	require.Nil(t, got.SampledAt)
}

// TestSamplingPeriodicRecovery 用调度器的时间输入验证断开、退避、恢复和遗留运行批次的收敛。
func TestSamplingPeriodicRecovery(t *testing.T) {
	s, inst, w := samplingFixture(t)
	row := samplingExpectation(t, s.db, inst.ID, importPath)
	running := model.GitOpsCollection{ID: "previous", OwnerID: 7, State: "running", StartedAt: time.Now().UTC().Add(-time.Hour)}
	require.NoError(t, s.db.Create(&running).Error)
	s.pool.Disconnect("node-uuid")
	require.ErrorIs(t, s.sampleDue(t.Context()), ErrWorkerUnavailable)
	got := samplingResult(t, s.db, row)
	require.Equal(t, DriftStateUnknown, got.State)
	require.Equal(t, "offline", got.Reason)
	require.Nil(t, got.SampledAt)
	require.NoError(t, s.db.First(&running, "id = ?", running.ID).Error)
	require.Equal(t, ImportStateFailed, running.State)
	require.NotNil(t, running.FinishedAt)
	s.pool.SetWorkerClientForTest("node-uuid", w)
	require.NoError(t, s.sampleDue(t.Context()))
	require.Zero(t, w.calls.Load())
	later := time.Now().UTC().Add(samplePeriod + time.Second)
	due, err := (repository{s.db}).dueTargets(later)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.NoError(t, s.sampleDrift(t.Context(), 7, inst.ID, &later))
	require.Equal(t, DriftStateChecked, samplingResult(t, s.db, row).State)
}

// TestSamplingRoundLimit 对超出单批容量的实例，后续轮次仍须按期补齐。
func TestSamplingRoundLimit(t *testing.T) {
	s, inst, w := samplingFixture(t)
	for i := 0; i < sampleRoundLimit+1; i++ {
		other := model.Instance{Name: fmt.Sprintf("source-%d", i), NodeID: inst.NodeID}
		require.NoError(t, s.db.Create(&other).Error)
		samplingExpectation(t, s.db, other.ID, importPath)
	}
	require.NoError(t, s.sampleDue(t.Context()))
	require.EqualValues(t, sampleRoundLimit, w.calls.Load())
	require.NoError(t, s.sampleDue(t.Context()))
	require.EqualValues(t, sampleRoundLimit+1, w.calls.Load())
}

// TestSamplingSchedulerAndStop 自动调度只采集到期实例；停止时取消已有读取并等账本收尾。
func TestSamplingSchedulerAndStop(t *testing.T) {
	s, inst, w := samplingFixture(t)
	row := samplingExpectation(t, s.db, inst.ID, importPath)
	require.NoError(t, s.sampleDue(t.Context()))
	require.Equal(t, DriftStateChecked, samplingResult(t, s.db, row).State)
	before := w.calls.Load()
	require.NoError(t, s.sampleDue(t.Context()))
	require.Equal(t, before, w.calls.Load())
	require.NoError(t, s.db.Model(&row).UpdateColumn("sampled_at", time.Now().Add(-time.Hour)).Error)
	entered := make(chan struct{})
	w.reply = func(ctx context.Context, _ *workerpb.SampleGitOpsConfigRequest, _ *workerpb.SampleGitOpsConfigResponse) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
	s.StartSampling()
	s.StartSampling()
	t.Cleanup(s.StopSampling)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("未处理到期样本")
	}
	_, err := s.SampleDrift(t.Context(), 7, inst.ID)
	require.ErrorIs(t, err, ErrCollectionInProgress)
	s.StopSampling()
	s.StopSampling()
	got := samplingResult(t, s.db, row)
	require.Equal(t, DriftStateUnknown, got.State)
	require.Equal(t, "cancelled", got.Reason)
}
