package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// botLoadFinalizeOptions 控制终态判定的边界条件。
type botLoadFinalizeOptions struct {
	// Aborted 表示运行被人工停止或取消，即使阈值未失败也记 aborted。
	Aborted bool
	// ForceFailed 表示运行终态本身失败（如停止收敛失败），verdict 不得为 passed。
	ForceFailed bool
}

// botLoadFinalizeResult 是终态判定计算并落库后的结果。
type botLoadFinalizeResult struct {
	Verdict        model.BotLoadVerdict
	MaxStableBots  *int
	Reasons        []BotLoadVerdictReason
	FailureSummary map[string]int
	ReportSummary  string
}

// FinalizeBotLoadRun 计算并持久化终态判定（verdict / maxStableBots / 理由 / 失败摘要）。
func FinalizeBotLoadRun(ctx context.Context, db *gorm.DB, intents *BotLoadRunIntentService, sessionID uint, opts botLoadFinalizeOptions) (*botLoadFinalizeResult, error) {
	if db == nil {
		return nil, errors.New("数据库未初始化")
	}
	var sess model.BotStressSession
	if err := db.WithContext(ctx).First(&sess, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBotStressSessionNotFound
		}
		return nil, fmt.Errorf("查询待判定会话失败: %w", err)
	}
	profile, err := DecodeSessionProfile(&sess)
	if err != nil || profile == nil {
		fallback := defaultFinalizeProfile(sess.BotCount)
		profile = fallback
	}
	thresholds, err := DecodeSessionThresholds(&sess)
	if err != nil || thresholds == nil {
		value := DefaultBotLoadThresholds()
		thresholds = &value
	}
	var samples []model.BotLoadMetricSample
	if err := db.WithContext(ctx).Where("stress_session_id = ?", sessionID).Order("sampled_at ASC").Find(&samples).Error; err != nil {
		return nil, fmt.Errorf("查询指标样本失败: %w", err)
	}
	var actions []model.BotLoadActionResult
	if err := db.WithContext(ctx).Where("stress_session_id = ? AND step_id <> ?", sessionID, ScenarioCompleteStepID).Find(&actions).Error; err != nil {
		return nil, fmt.Errorf("查询动作结果失败: %w", err)
	}
	var bots []model.Bot
	if err := db.WithContext(ctx).Where("stress_session_id = ?", sessionID).Find(&bots).Error; err != nil {
		return nil, fmt.Errorf("查询运行 Bot 失败: %w", err)
	}
	var checkpoints []model.BotLoadCommandCheckpoint
	if strings.TrimSpace(sess.CommandScheduleSnap) != "" {
		if err := db.WithContext(ctx).Where("stress_session_id = ?", sessionID).Find(&checkpoints).Error; err != nil {
			return nil, fmt.Errorf("查询命令检查点失败: %w", err)
		}
	}
	res := computeBotLoadFinalize(&sess, profile, thresholds, samples, actions, bots, checkpoints, opts)
	if intents != nil {
		if err := intents.PersistVerdict(ctx, sessionID, res.Verdict, res.MaxStableBots, res.ReportSummary, res.FailureSummary, res.Reasons...); err != nil {
			return nil, fmt.Errorf("持久化终态判定失败: %w", err)
		}
	}
	return res, nil
}

func defaultFinalizeProfile(count int) *BotLoadProfile {
	if count < 1 {
		count = 1
	}
	return &BotLoadProfile{Type: "stable", Stable: &BotLoadProfileStable{
		Type: "stable", TargetBots: count, DurationSeconds: 60,
	}}
}

func computeBotLoadFinalize(
	sess *model.BotStressSession,
	profile *BotLoadProfile,
	thresholds *BotLoadThresholds,
	samples []model.BotLoadMetricSample,
	actions []model.BotLoadActionResult,
	bots []model.Bot,
	checkpoints []model.BotLoadCommandCheckpoint,
	opts botLoadFinalizeOptions,
) *botLoadFinalizeResult {
	stageIndex := 0
	if sess != nil && sess.CurrentStage != nil && *sess.CurrentStage >= 0 {
		stageIndex = *sess.CurrentStage
	}
	runTarget := 0
	if sess != nil {
		runTarget = sess.BotCount
	}
	stageTarget := runTarget
	var plan *ProfileRunPlan
	if profile != nil {
		if value, err := PlanLoadProfile(profile, time.Now().UTC()); err == nil {
			plan = value
			if plan.MaxTargetBots > runTarget {
				runTarget = plan.MaxTargetBots
			}
			if len(plan.Stages) > 0 {
				idx := stageIndex
				if idx >= len(plan.Stages) {
					idx = len(plan.Stages) - 1
				}
				if idx >= 0 && plan.Stages[idx].TargetBots > 0 {
					stageTarget = plan.Stages[idx].TargetBots
				}
			}
		}
	}
	if stageTarget <= 0 {
		stageTarget = runTarget
	}
	if stageTarget <= 0 {
		stageTarget = 1
	}
	expectedBots := stageTarget

	hasCommand := sess != nil && strings.TrimSpace(sess.CommandScheduleSnap) != ""
	hasBarrier := ProfileHasBarrier(profile) ||
		(sess != nil && sessionScenarioHasBarrier(sess.ScenarioSnapshot))

	failureSummary := EmptyFailureSummary()
	scenarioFailed := 0
	scenarioSucceeded := 0
	scenarioCancelled := 0
	for _, action := range actions {
		switch action.Status {
		case model.BotLoadActionSucceeded:
			scenarioSucceeded++
			continue
		case model.BotLoadActionFailed, model.BotLoadActionTimedOut:
			scenarioFailed++
		case model.BotLoadActionCancelled:
			if action.ErrorCode == "" || action.ErrorCode == ActionErrorCancelled {
				scenarioCancelled++
				continue
			}
			scenarioFailed++
		default:
			continue
		}
		code := action.ErrorCode
		if code == "" {
			switch action.Status {
			case model.BotLoadActionTimedOut:
				code = CommandErrorDeadlineExceeded
			case model.BotLoadActionCancelled:
				code = ActionErrorCancelled
			default:
				code = ActionErrorInternal
			}
		}
		category, _ := ClassifyBotLoadError(code)
		failureSummary[string(category)]++
	}
	for _, checkpoint := range checkpoints {
		var code string
		switch checkpoint.Status {
		case model.BotLoadCommandCheckpointFailed:
			code = checkpoint.ErrorCode
			if code == "" {
				code = "COMMAND_SEND_FAILED"
			}
		case model.BotLoadCommandCheckpointTimedOut:
			code = checkpoint.ErrorCode
			if code == "" {
				code = CommandErrorDeadlineExceeded
			}
		case model.BotLoadCommandCheckpointCancelled:
			code = checkpoint.ErrorCode
			if code == "" {
				code = ActionErrorCancelled
			}
		default:
			continue
		}
		category, _ := ClassifyBotLoadError(code)
		failureSummary[string(category)]++
	}

	currentSamples, sampleStage := selectFinalizeSamples(samples, stageIndex)
	startedAt := time.Time{}
	if sess != nil && sess.StartedAt != nil {
		startedAt = sess.StartedAt.UTC()
	}
	endedAt := time.Now().UTC()
	if sess != nil && sess.EndedAt != nil {
		endedAt = sess.EndedAt.UTC()
	}
	elapsed := endedAt.Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	expectedSeconds := int(elapsed.Seconds())
	if profile != nil && profile.Type == "stable" && profile.Stable != nil && profile.Stable.DurationSeconds > 0 && expectedSeconds > profile.Stable.DurationSeconds {
		expectedSeconds = profile.Stable.DurationSeconds
	}
	if expectedSeconds <= 0 {
		expectedSeconds = 5
	}
	expectedSampleCount := expectedSeconds / 5
	if expectedSampleCount < 1 {
		expectedSampleCount = 1
	}

	minOnline := 1.0
	minWorkerHealth := 1.0
	if len(currentSamples) == 0 {
		minOnline = 0
		minWorkerHealth = 0
	}
	onlineSamples := onlineRateSamples(currentSamples, expectedBots)
	maxGapSeconds := 0
	var prevTime time.Time
	for _, sample := range currentSamples {
		executors := decodeExecutorHealth(sample.ExecutorJSON)
		healthRate := 0.0
		if len(executors) > 0 {
			healthy := 0
			for _, entry := range executors {
				if entry == "ready" {
					healthy++
				}
			}
			healthRate = float64(healthy) / float64(len(executors))
		}
		if healthRate < minWorkerHealth {
			minWorkerHealth = healthRate
		}
		if !prevTime.IsZero() {
			if gap := int(sample.SampledAt.UTC().Sub(prevTime).Seconds()); gap > maxGapSeconds {
				maxGapSeconds = gap
			}
		}
		prevTime = sample.SampledAt.UTC()
	}
	for _, sample := range onlineSamples {
		counts := decodeJSONMap(sample.CountsJSON)
		connected := int64Value(counts["connected"])
		online := float64(connected) / float64(expectedBots)
		if online > 1 {
			online = 1
		}
		if online < 0 {
			online = 0
		}
		if online < minOnline {
			minOnline = online
		}
	}
	if !prevTime.IsZero() {
		if gap := int(endedAt.Sub(prevTime).Seconds()); gap > maxGapSeconds {
			maxGapSeconds = gap
		}
	} else if expectedSeconds > maxGapSeconds {
		maxGapSeconds = expectedSeconds
	}

	win := BotLoadMetricWindow{
		HasCommandSchedule:      hasCommand,
		HasBarrier:              hasBarrier,
		HasSafety:               thresholds != nil && thresholds.Safety != nil,
		ExpectedBots:            expectedBots,
		SampleCount:             len(currentSamples),
		ExpectedSampleCount:     expectedSampleCount,
		ConsecutiveGapSeconds:   maxGapSeconds,
		MinOnlineRate:           minOnline,
		MinWorkerHealthRate:     minWorkerHealth,
		MinCommandSentRate:      1,
		MinScheduleCompleteRate: 1,
		MinBarrierArrivalRate:   1,
		ProcessCrashes:          0,
	}
	applyCommandWindowToFinalize(&win, checkpoints)
	applyBarrierWindowToFinalize(&win, currentSamples)
	applySafetyWindowToFinalize(&win, thresholds, currentSamples)

	eval := EvaluateThresholds(thresholds, win, &sampleStage)
	reasons := encodeVerdictReasons(eval.Reasons)

	verdict := model.BotLoadVerdictPassed
	switch {
	case eval.SafetyStop != nil:
		verdict = model.BotLoadVerdictAborted
	case opts.Aborted:
		verdict = model.BotLoadVerdictAborted
	case opts.ForceFailed:
		verdict = model.BotLoadVerdictFailed
	case !eval.Passed || scenarioFailed > 0:
		verdict = model.BotLoadVerdictFailed
	}

	maxStable := 0
	if sess != nil && sess.MaxStableBots != nil {
		maxStable = *sess.MaxStableBots
	}
	switch profileType(profile) {
	case "step":
		if plan != nil {
			passedThrough := -1
			for idx := 0; idx <= stageIndex && idx < len(plan.Stages); idx++ {
				if idx == stageIndex && verdict != model.BotLoadVerdictPassed {
					break
				}
				passedThrough = idx
			}
			if passedThrough >= 0 {
				maxStable = plan.Stages[passedThrough].TargetBots
			} else {
				maxStable = 0
			}
		}
	default:
		if verdict == model.BotLoadVerdictPassed {
			maxStable = runTarget
		} else {
			maxStable = 0
		}
	}
	maxStablePtr := &maxStable

	summary := map[string]any{
		"verdict":         string(verdict),
		"maxStableBots":   maxStable,
		"samples":         len(currentSamples),
		"expectedSamples": expectedSampleCount,
		"scenarioActions": map[string]int{
			"succeeded": scenarioSucceeded,
			"failed":    scenarioFailed,
			"cancelled": scenarioCancelled,
		},
		"failureSummary": failureSummary,
	}
	summaryJSON, err := EncodeJSON(summary)
	if err != nil {
		summaryJSON = ""
	}
	return &botLoadFinalizeResult{
		Verdict:        verdict,
		MaxStableBots:  maxStablePtr,
		Reasons:        reasons,
		FailureSummary: failureSummary,
		ReportSummary:  summaryJSON,
	}
}

func profileType(profile *BotLoadProfile) string {
	if profile == nil {
		return ""
	}
	return profile.Type
}

func selectFinalizeSamples(samples []model.BotLoadMetricSample, stageIndex int) ([]model.BotLoadMetricSample, int) {
	if len(samples) == 0 {
		return nil, stageIndex
	}
	selected := make([]model.BotLoadMetricSample, 0, len(samples))
	for _, sample := range samples {
		if sample.StageIndex == stageIndex {
			selected = append(selected, sample)
		}
	}
	if len(selected) > 0 {
		return selected, stageIndex
	}
	// 回退到最近一个已有样本的 stage，避免阶段切换瞬间空窗把整次运行判成零样本。
	fallbackStage := samples[len(samples)-1].StageIndex
	for _, sample := range samples {
		if sample.StageIndex == fallbackStage {
			selected = append(selected, sample)
		}
	}
	return selected, fallbackStage
}

func decodeExecutorHealth(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var rows []struct {
		Health *string `json:"health"`
	}
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Health == nil {
			out = append(out, "")
		} else {
			out = append(out, *row.Health)
		}
	}
	return out
}

func applyCommandWindowToFinalize(win *BotLoadMetricWindow, checkpoints []model.BotLoadCommandCheckpoint) {
	if win == nil || !win.HasCommandSchedule {
		return
	}
	if len(checkpoints) == 0 {
		// 声明了命令计划却没有任何 checkpoint：不能按满分配置通过，也不能伪造 lag。
		win.MinCommandSentRate = 0
		win.MinScheduleCompleteRate = 0
		win.ScheduleLagP95MS = nil
		return
	}
	var planned, sent, failed, timedOut, cancelled int
	lags := make([]float64, 0, len(checkpoints))
	for _, ck := range checkpoints {
		planned++
		switch ck.Status {
		case model.BotLoadCommandCheckpointSent:
			sent++
		case model.BotLoadCommandCheckpointFailed:
			failed++
		case model.BotLoadCommandCheckpointTimedOut:
			timedOut++
		case model.BotLoadCommandCheckpointCancelled:
			cancelled++
		}
		if ck.Status == model.BotLoadCommandCheckpointSent && ck.PlannedAtUnixMs != nil && ck.SentAtUnixMs != nil {
			lags = append(lags, float64(ClampNonNegativeLatency(*ck.SentAtUnixMs-*ck.PlannedAtUnixMs)))
		}
	}
	if planned > 0 {
		win.MinCommandSentRate = float64(sent) / float64(planned)
		// 调度完成率 = 已进入终态（sent/failed/timedOut/cancelled）的出现次数 / 计划数；
		// 发送成功率单独由 command_sent_rate 表达。
		terminal := sent + failed + timedOut + cancelled
		win.MinScheduleCompleteRate = float64(terminal) / float64(planned)
	}
	if value, ok := NearestRankPercentile(lags, 0.95); ok {
		win.ScheduleLagP95MS = &value
	}
}

func applyBarrierWindowToFinalize(win *BotLoadMetricWindow, samples []model.BotLoadMetricSample) {
	if win == nil || !win.HasBarrier || len(samples) == 0 {
		return
	}
	var expected, arrived int64
	for _, sample := range samples[len(samples)-1:] {
		barrier := decodeJSONMap(sample.BarrierJSON)
		expected = int64Value(barrier["expected"])
		arrived = int64Value(barrier["arrived"])
	}
	if expected > 0 {
		rate := float64(arrived) / float64(expected)
		if rate > 1 {
			rate = 1
		}
		win.MinBarrierArrivalRate = rate
	} else {
		win.MinBarrierArrivalRate = 0
	}
}

func applySafetyWindowToFinalize(win *BotLoadMetricWindow, thresholds *BotLoadThresholds, samples []model.BotLoadMetricSample) {
	if win == nil || thresholds == nil || thresholds.Safety == nil || len(samples) == 0 {
		return
	}
	need := thresholds.Safety.SustainSeconds / 5
	if need < 1 {
		need = 1
	}
	consecutive := 0
	var maxLoop float64
	met := false
	for _, sample := range samples {
		var rows []struct {
			EventLoopP95MS *float64 `json:"eventLoopP95Ms"`
		}
		if err := json.Unmarshal([]byte(sample.ExecutorJSON), &rows); err != nil || len(rows) == 0 {
			consecutive = 0
			continue
		}
		exceeded := false
		for _, row := range rows {
			if row.EventLoopP95MS == nil {
				continue
			}
			if *row.EventLoopP95MS > maxLoop {
				maxLoop = *row.EventLoopP95MS
			}
			if *row.EventLoopP95MS > float64(thresholds.Safety.MaxEventLoopP95MS) {
				exceeded = true
			}
		}
		if exceeded {
			consecutive++
			if consecutive >= need {
				met = true
			}
		} else {
			consecutive = 0
		}
	}
	if met {
		win.SafetySustainMet = true
		win.SafetyEventLoopP95Sustained = &maxLoop
	}
}

// onlineRateSamples 跳过连接预热阶段的头部样本，直到 Bot 创建齐全且不再有
// pending/connecting；一旦进入稳态，后续样本（含中途掉线）全部参与在线率最小值。
func onlineRateSamples(samples []model.BotLoadMetricSample, expectedBots int) []model.BotLoadMetricSample {
	for i, sample := range samples {
		counts := decodeJSONMap(sample.CountsJSON)
		if int64Value(counts["pending"]) > 0 || int64Value(counts["connecting"]) > 0 {
			continue
		}
		if total, ok := counts["total"]; ok && int(int64Value(total)) < expectedBots {
			continue
		}
		return samples[i:]
	}
	return samples
}

func sessionScenarioHasBarrier(snapshot string) bool {
	if strings.TrimSpace(snapshot) == "" {
		return false
	}
	scenario, err := ParseScenarioSnapshot(snapshot)
	if err != nil {
		return false
	}
	for _, cohort := range scenario.Cohorts {
		for _, step := range cohort.Steps {
			if step.Base() != nil && step.Barrier != nil {
				return true
			}
		}
	}
	return false
}

func int64Value(value any) int64 {
	switch v := value.(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	default:
		return 0
	}
}
