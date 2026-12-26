package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestComputeBotLoadFinalize_ShortDurationCountsCompleteSampleWindows(t *testing.T) {
	startedAt := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	endedAt := startedAt.Add(8 * time.Second)
	stage := 0
	sess := &model.BotStressSession{
		BotCount: 1, StartedAt: &startedAt, EndedAt: &endedAt, CurrentStage: &stage,
	}
	profile := &BotLoadProfile{Type: "stable", Stable: &BotLoadProfileStable{
		Type: "stable", TargetBots: 1, DurationSeconds: 10,
	}}
	thresholds := DefaultBotLoadThresholds()
	samples := []model.BotLoadMetricSample{{
		SampledAt: startedAt.Add(5 * time.Second), StageIndex: 0,
		CountsJSON:   `{"connected":1,"planned":1}`,
		ExecutorJSON: `[{"nodeId":1,"health":"ready"}]`,
	}}

	result := computeBotLoadFinalize(sess, profile, &thresholds, samples, nil, nil, nil, botLoadFinalizeOptions{})

	require.Equal(t, model.BotLoadVerdictPassed, result.Verdict)
	require.NotNil(t, result.MaxStableBots)
	require.Equal(t, 1, *result.MaxStableBots)
	var reportSummary struct {
		ExpectedSamples int `json:"expectedSamples"`
		Samples         int `json:"samples"`
	}
	require.NoError(t, json.Unmarshal([]byte(result.ReportSummary), &reportSummary))
	require.Equal(t, 1, reportSummary.ExpectedSamples)
	require.Equal(t, 1, reportSummary.Samples)
}

func TestComputeBotLoadFinalize_MissingSampleWindowStillFails(t *testing.T) {
	startedAt := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	endedAt := startedAt.Add(12 * time.Second)
	stage := 0
	sess := &model.BotStressSession{
		BotCount: 1, StartedAt: &startedAt, EndedAt: &endedAt, CurrentStage: &stage,
	}
	profile := &BotLoadProfile{Type: "stable", Stable: &BotLoadProfileStable{
		Type: "stable", TargetBots: 1, DurationSeconds: 20,
	}}
	thresholds := DefaultBotLoadThresholds()
	samples := []model.BotLoadMetricSample{{
		SampledAt: startedAt.Add(5 * time.Second), StageIndex: 0,
		CountsJSON:   `{"connected":1,"planned":1}`,
		ExecutorJSON: `[{"nodeId":1,"health":"ready"}]`,
	}}

	result := computeBotLoadFinalize(sess, profile, &thresholds, samples, nil, nil, nil, botLoadFinalizeOptions{})

	require.Equal(t, model.BotLoadVerdictFailed, result.Verdict)
	reasons := make(map[BotLoadVerdictReasonKey]BotLoadVerdictReason, len(result.Reasons))
	for _, reason := range result.Reasons {
		reasons[reason.Key] = reason
	}
	coverage := reasons[ReasonSampleCoverageRate]
	require.Equal(t, VerdictReasonFail, coverage.State)
	require.Equal(t, 0.5, coverage.Actual)
}

func TestComputeBotLoadFinalize_IgnoresInitialConnectRampForOnlineRate(t *testing.T) {
	startedAt := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	endedAt := startedAt.Add(12 * time.Second)
	stage := 0
	sess := &model.BotStressSession{
		BotCount: 10, StartedAt: &startedAt, EndedAt: &endedAt, CurrentStage: &stage,
	}
	profile := &BotLoadProfile{Type: "stable", Stable: &BotLoadProfileStable{
		Type: "stable", TargetBots: 10, DurationSeconds: 60,
	}}
	thresholds := DefaultBotLoadThresholds()
	samples := []model.BotLoadMetricSample{
		{
			SampledAt: startedAt.Add(1 * time.Second), StageIndex: 0,
			CountsJSON:   `{"connected":5,"connecting":5,"planned":10,"total":10}`,
			ExecutorJSON: `[{"nodeId":1,"health":"ready"}]`,
		},
		{
			SampledAt: startedAt.Add(6 * time.Second), StageIndex: 0,
			CountsJSON:   `{"connected":10,"planned":10,"total":10}`,
			ExecutorJSON: `[{"nodeId":1,"health":"ready"}]`,
		},
		{
			SampledAt: startedAt.Add(11 * time.Second), StageIndex: 0,
			CountsJSON:   `{"connected":10,"planned":10,"total":10}`,
			ExecutorJSON: `[{"nodeId":1,"health":"ready"}]`,
		},
	}

	result := computeBotLoadFinalize(sess, profile, &thresholds, samples, nil, nil, nil, botLoadFinalizeOptions{})

	require.Equal(t, model.BotLoadVerdictPassed, result.Verdict)
	reasons := make(map[BotLoadVerdictReasonKey]BotLoadVerdictReason, len(result.Reasons))
	for _, reason := range result.Reasons {
		reasons[reason.Key] = reason
	}
	require.Equal(t, VerdictReasonPass, reasons[ReasonOnlineRate].State)
	require.Equal(t, 1.0, reasons[ReasonOnlineRate].Actual)
}

func TestComputeBotLoadFinalize_OnlineDropAfterSettleStillFails(t *testing.T) {
	startedAt := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	endedAt := startedAt.Add(12 * time.Second)
	stage := 0
	sess := &model.BotStressSession{
		BotCount: 10, StartedAt: &startedAt, EndedAt: &endedAt, CurrentStage: &stage,
	}
	profile := &BotLoadProfile{Type: "stable", Stable: &BotLoadProfileStable{
		Type: "stable", TargetBots: 10, DurationSeconds: 60,
	}}
	thresholds := DefaultBotLoadThresholds()
	samples := []model.BotLoadMetricSample{
		{
			SampledAt: startedAt.Add(1 * time.Second), StageIndex: 0,
			CountsJSON:   `{"connected":5,"connecting":5,"planned":10,"total":10}`,
			ExecutorJSON: `[{"nodeId":1,"health":"ready"}]`,
		},
		{
			SampledAt: startedAt.Add(6 * time.Second), StageIndex: 0,
			CountsJSON:   `{"connected":10,"planned":10,"total":10}`,
			ExecutorJSON: `[{"nodeId":1,"health":"ready"}]`,
		},
		{
			SampledAt: startedAt.Add(11 * time.Second), StageIndex: 0,
			CountsJSON:   `{"connected":9,"disconnected":1,"planned":10,"total":10}`,
			ExecutorJSON: `[{"nodeId":1,"health":"ready"}]`,
		},
	}

	result := computeBotLoadFinalize(sess, profile, &thresholds, samples, nil, nil, nil, botLoadFinalizeOptions{})

	require.Equal(t, model.BotLoadVerdictFailed, result.Verdict)
	for _, reason := range result.Reasons {
		if reason.Key == ReasonOnlineRate {
			require.Equal(t, VerdictReasonFail, reason.State)
			require.InDelta(t, 0.9, reason.Actual, 0.001)
			return
		}
	}
	t.Fatalf("缺少 online_rate 判定理由: %+v", result.Reasons)
}

func TestComputeBotLoadFinalize_AbortedAndForcedFailurePrecedence(t *testing.T) {
	startedAt := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	endedAt := startedAt.Add(6 * time.Second)
	stage := 0
	sess := &model.BotStressSession{
		BotCount: 1, StartedAt: &startedAt, EndedAt: &endedAt, CurrentStage: &stage,
	}
	profile := &BotLoadProfile{Type: "stable", Stable: &BotLoadProfileStable{
		Type: "stable", TargetBots: 1, DurationSeconds: 10,
	}}
	thresholds := DefaultBotLoadThresholds()
	samples := []model.BotLoadMetricSample{{
		SampledAt: startedAt.Add(5 * time.Second), StageIndex: 0,
		CountsJSON:   `{"connected":1,"planned":1}`,
		ExecutorJSON: `[{"nodeId":1,"health":"ready"}]`,
	}}

	aborted := computeBotLoadFinalize(sess, profile, &thresholds, samples, nil, nil, nil, botLoadFinalizeOptions{Aborted: true})
	require.Equal(t, model.BotLoadVerdictAborted, aborted.Verdict)

	forced := computeBotLoadFinalize(sess, profile, &thresholds, samples, nil, nil, nil, botLoadFinalizeOptions{ForceFailed: true})
	require.Equal(t, model.BotLoadVerdictFailed, forced.Verdict)
}
