package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type botLoadMetricBarrierState struct {
	stage           int
	key             string
	round           int
	cohortKey       string
	stepID          string
	expected        int
	arrived         int
	released        int
	timedOut        int
	releaseAt       *time.Time
	releaseWindowMS int64
	firstCommand    string
	firstOccurrence int
	hasCommand      bool
}

func (s *BotLoadMetricSampler) collectDerivedMetrics(
	ctx context.Context,
	sess *model.BotStressSession,
	stage int,
	observedAt time.Time,
) (map[string]any, map[string]int64, map[string]int64, error) {
	if sess == nil {
		return nil, nil, nil, fmt.Errorf("压测会话为空")
	}
	db := s.db.WithContext(ctx)
	var bots []model.Bot
	if err := db.Where("stress_session_id = ?", sess.ID).
		Order("created_at ASC, id ASC").Find(&bots).Error; err != nil {
		return nil, nil, nil, fmt.Errorf("查询压测指标 Bot 失败: %w", err)
	}
	var batches []model.BotLoadBatch
	if err := db.Where("stress_session_id = ?", sess.ID).
		Order("ordinal ASC, id ASC").Find(&batches).Error; err != nil {
		return nil, nil, nil, fmt.Errorf("查询压测指标批次失败: %w", err)
	}
	var checkpoints []model.BotLoadCommandCheckpoint
	if err := db.Where("stress_session_id = ?", sess.ID).
		Order("id ASC").Find(&checkpoints).Error; err != nil {
		return nil, nil, nil, fmt.Errorf("查询压测指标命令检查点失败: %w", err)
	}
	var actions []model.BotLoadActionResult
	if err := db.Where("stress_session_id = ? AND step_id <> ?", sess.ID, ScenarioCompleteStepID).
		Order("started_at ASC, id ASC").Find(&actions).Error; err != nil {
		return nil, nil, nil, fmt.Errorf("查询压测指标动作结果失败: %w", err)
	}
	var events []model.BotLoadRunEvent
	if err := db.Where("stress_session_id = ?", sess.ID).
		Order("occurred_at ASC, id ASC").Find(&events).Error; err != nil {
		return nil, nil, nil, fmt.Errorf("查询压测指标运行事件失败: %w", err)
	}

	allocations := metricDecodeAllocations(sess)
	botUUIDByID := make(map[uint]string, len(bots))
	for _, bot := range bots {
		botUUIDByID[bot.ID] = bot.UUID
	}
	connectLags := metricConnectLags(bots, batches, allocations, observedAt)
	scheduleLags := metricScheduleLags(checkpoints, observedAt)
	barrierCounts, barrierLags := metricBarrierState(events, checkpoints, actions, botUUIDByID, stage, observedAt)
	connect := ComputeLatencyPercentiles(connectLags)
	schedule := ComputeLatencyPercentiles(scheduleLags)
	barrier := ComputeLatencyPercentiles(barrierLags)
	latency := map[string]any{
		"connectP50Ms":           connect.P50,
		"connectP95Ms":           connect.P95,
		"connectP99Ms":           connect.P99,
		"scheduleLagP50Ms":       schedule.P50,
		"scheduleLagP95Ms":       schedule.P95,
		"scheduleLagP99Ms":       schedule.P99,
		"barrierReleaseLagP50Ms": barrier.P50,
		"barrierReleaseLagP95Ms": barrier.P95,
		"barrierReleaseLagP99Ms": barrier.P99,
	}
	errorsByCode := metricErrorCounts(bots, actions, checkpoints, observedAt)
	return latency, barrierCounts, errorsByCode, nil
}

func metricDecodeAllocations(sess *model.BotStressSession) []BotLoadAllocation {
	if sess == nil || strings.TrimSpace(sess.AllocationPlan) == "" {
		return nil
	}
	plan, err := DecodeBotLoadAllocationPlan(sess.AllocationPlan)
	if err != nil || plan == nil {
		return nil
	}
	out := append([]BotLoadAllocation(nil), plan.Allocations...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Ordinal != out[j].Ordinal {
			return out[i].Ordinal < out[j].Ordinal
		}
		return out[i].BatchID < out[j].BatchID
	})
	return out
}

func metricConnectLags(
	bots []model.Bot,
	batches []model.BotLoadBatch,
	allocations []BotLoadAllocation,
	sampledAt time.Time,
) []float64 {
	allocationByBatch := make(map[string]BotLoadAllocation, len(allocations))
	for _, allocation := range allocations {
		allocationByBatch[allocation.BatchID] = allocation
	}
	botsByBatch := make(map[uint][]model.Bot)
	for _, bot := range bots {
		if bot.LoadBatchID != nil {
			botsByBatch[*bot.LoadBatchID] = append(botsByBatch[*bot.LoadBatchID], bot)
		}
	}
	lags := make([]float64, 0, len(bots))
	for _, batch := range batches {
		allocation, ok := allocationByBatch[batch.UUID]
		if !ok || allocation.ConnectStartAt.IsZero() {
			continue
		}
		group := botsByBatch[batch.ID]
		sort.SliceStable(group, func(i, j int) bool {
			if !group[i].CreatedAt.Equal(group[j].CreatedAt) {
				return group[i].CreatedAt.Before(group[j].CreatedAt)
			}
			return group[i].ID < group[j].ID
		})
		for index, bot := range group {
			if bot.ConnectedAt == nil || bot.ConnectedAt.After(sampledAt) {
				continue
			}
			notBefore := allocation.ConnectStartAt.Add(
				time.Duration(index*allocation.ConnectIntervalMS) * time.Millisecond)
			lags = append(lags, float64(ClampNonNegativeLatency(
				bot.ConnectedAt.UnixMilli()-notBefore.UnixMilli())))
		}
	}
	return lags
}

func metricScheduleLags(checkpoints []model.BotLoadCommandCheckpoint, sampledAt time.Time) []float64 {
	lags := make([]float64, 0, len(checkpoints))
	limit := sampledAt.UnixMilli()
	for _, checkpoint := range checkpoints {
		if checkpoint.Status != model.BotLoadCommandCheckpointSent ||
			checkpoint.PlannedAtUnixMs == nil || checkpoint.SentAtUnixMs == nil ||
			*checkpoint.SentAtUnixMs > limit {
			continue
		}
		lags = append(lags, float64(ClampNonNegativeLatency(
			*checkpoint.SentAtUnixMs-*checkpoint.PlannedAtUnixMs)))
	}
	return lags
}

func metricBarrierState(
	events []model.BotLoadRunEvent,
	checkpoints []model.BotLoadCommandCheckpoint,
	actions []model.BotLoadActionResult,
	botUUIDByID map[uint]string,
	stage int,
	observedAt time.Time,
) (map[string]int64, []float64) {
	metas := make(map[string]*botLoadMetricBarrierState)
	for _, event := range events {
		if event.Type != model.BotLoadRunEventBarrier || event.OccurredAt.After(observedAt) {
			continue
		}
		payload := decodeJSONMap(event.PayloadJSON)
		eventStage := stage
		if event.StageIndex != nil {
			eventStage = *event.StageIndex
		} else if value := int(int64Value(payload["stageIndex"])); value != 0 {
			eventStage = value
		}
		if eventStage != stage {
			continue
		}
		key, _ := payload["barrierKey"].(string)
		if key == "" && event.StepID != nil {
			key = *event.StepID
		}
		if key == "" {
			key = "barrier"
		}
		round := int(int64Value(payload["round"]))
		if round <= 0 {
			round = 1
		}
		id := fmt.Sprintf("%d:%s:%d", eventStage, key, round)
		item := metas[id]
		if item == nil {
			item = &botLoadMetricBarrierState{stage: eventStage, key: key, round: round}
			if event.StepID != nil {
				item.stepID = *event.StepID
			}
			metas[id] = item
		}
		if cohort, _ := payload["cohortKey"].(string); cohort != "" && item.cohortKey == "" {
			item.cohortKey = cohort
		}
		if stepID, _ := payload["stepId"].(string); stepID != "" && item.stepID == "" {
			item.stepID = stepID
		}
		item.expected = maxInt(item.expected, int(int64Value(payload["expected"])))
		item.arrived = maxInt(item.arrived, int(int64Value(payload["arrived"])))
		item.released = maxInt(item.released, int(int64Value(payload["released"])))
		item.timedOut = maxInt(item.timedOut, int(int64Value(payload["timedOut"])))
		if releaseAt := parseMetricTimeValue(payload["releaseAt"]); releaseAt != nil {
			item.releaseAt = releaseAt
		} else if releaseMS := int64Value(payload["releaseAtUnixMs"]); releaseMS > 0 {
			value := time.UnixMilli(releaseMS).UTC()
			item.releaseAt = &value
		}
		if window := int64Value(payload["releaseWindowMs"]); window > 0 {
			item.releaseWindowMS = window
		}
		if source, _ := payload["source"].(string); source == "command" {
			if commandID, ok := payload["firstCommandId"].(string); ok && commandID != "" {
				item.firstCommand = commandID
				item.firstOccurrence = int(int64Value(payload["firstOccurrence"]))
				item.hasCommand = true
			}
		}
	}
	if len(metas) == 0 {
		return map[string]int64{}, nil
	}
	counts := map[string]int64{
		"expected": 0, "waiting": 0, "arrived": 0, "released": 0, "timedOut": 0,
	}
	for _, item := range metas {
		counts["expected"] += int64(item.expected)
		counts["arrived"] += int64(item.arrived)
		counts["released"] += int64(item.released)
		counts["timedOut"] += int64(item.timedOut)
		if expected := int64(item.expected - item.arrived); expected > 0 {
			counts["waiting"] += expected
		}
	}
	lags := make([]float64, 0, len(metas))
	limitMS := observedAt.UnixMilli()
	for _, item := range metas {
		if item.releaseAt == nil {
			continue
		}
		if item.hasCommand {
			releaseMS := item.releaseAt.UnixMilli()
			for _, checkpoint := range checkpoints {
				if checkpoint.Status != model.BotLoadCommandCheckpointSent ||
					checkpoint.SentAtUnixMs == nil ||
					checkpoint.CommandID != item.firstCommand ||
					checkpoint.Occurrence != item.firstOccurrence ||
					*checkpoint.SentAtUnixMs > limitMS {
					continue
				}
				if item.releaseWindowMS > 0 && *checkpoint.SentAtUnixMs > releaseMS+item.releaseWindowMS {
					continue
				}
				if *checkpoint.SentAtUnixMs < releaseMS {
					continue
				}
				lags = append(lags, float64(ClampNonNegativeLatency(
					*checkpoint.SentAtUnixMs-releaseMS)))
			}
			continue
		}
		if item.released <= 0 {
			continue
		}
		for _, at := range firstScenarioActionStartByBot(actions, botUUIDByID, *item.releaseAt, item.cohortKey, item.stepID, observedAt) {
			lags = append(lags, float64(ClampNonNegativeLatency(
				at.UnixMilli()-item.releaseAt.UnixMilli())))
		}
	}
	return counts, lags
}

// firstScenarioActionStartByBot 返回每个 Bot 在屏障释放后首个动作的 running 观测时间。
// 屏障步骤自身在 released 之前已 started，不会命中 releaseAt 之后的过滤条件。
func firstScenarioActionStartByBot(
	actions []model.BotLoadActionResult,
	botUUIDByID map[uint]string,
	releaseAt time.Time,
	cohortKey string,
	barrierStepID string,
	observedAt time.Time,
) []time.Time {
	earliest := make(map[string]time.Time)
	for _, action := range actions {
		if action.StartedAt.Before(releaseAt) || (!observedAt.IsZero() && action.StartedAt.After(observedAt)) {
			continue
		}
		if cohortKey != "" && action.CohortKey != "" && action.CohortKey != cohortKey {
			continue
		}
		if barrierStepID != "" && action.StepID == barrierStepID {
			continue
		}
		botUUID := botUUIDByID[action.BotID]
		if botUUID == "" {
			botUUID = fmt.Sprintf("#%d", action.BotID)
		}
		if current, exists := earliest[botUUID]; !exists || action.StartedAt.Before(current) {
			earliest[botUUID] = action.StartedAt
		}
	}
	out := make([]time.Time, 0, len(earliest))
	for _, at := range earliest {
		out = append(out, at)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

func metricErrorCounts(
	bots []model.Bot,
	actions []model.BotLoadActionResult,
	checkpoints []model.BotLoadCommandCheckpoint,
	sampledAt time.Time,
) map[string]int64 {
	out := map[string]int64{}
	for _, bot := range bots {
		if bot.Status != model.BotStatusError || strings.TrimSpace(bot.ErrorCode) == "" {
			continue
		}
		if bot.UpdatedAt.After(sampledAt) {
			continue
		}
		out[strings.TrimSpace(bot.ErrorCode)]++
	}
	limit := sampledAt.UnixMilli()
	for _, action := range actions {
		if action.Status != model.BotLoadActionFailed &&
			action.Status != model.BotLoadActionTimedOut &&
			action.Status != model.BotLoadActionCancelled {
			continue
		}
		occurred := action.StartedAt
		if action.EndedAt != nil {
			occurred = *action.EndedAt
		}
		if occurred.After(sampledAt) {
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
		out[code]++
	}
	for _, checkpoint := range checkpoints {
		if checkpoint.Status != model.BotLoadCommandCheckpointFailed &&
			checkpoint.Status != model.BotLoadCommandCheckpointTimedOut &&
			checkpoint.Status != model.BotLoadCommandCheckpointCancelled {
			continue
		}
		occurred := checkpoint.UpdatedAt
		if checkpoint.EndedAt != nil {
			occurred = *checkpoint.EndedAt
		}
		if occurred.After(sampledAt) {
			continue
		}
		if checkpoint.EndedAt == nil && checkpoint.SentAtUnixMs != nil && *checkpoint.SentAtUnixMs > limit {
			continue
		}
		code := checkpoint.ErrorCode
		if code == "" {
			switch checkpoint.Status {
			case model.BotLoadCommandCheckpointTimedOut:
				code = CommandErrorDeadlineExceeded
			case model.BotLoadCommandCheckpointCancelled:
				code = ActionErrorCancelled
			default:
				code = CommandErrorSendFailed
			}
		}
		out[code]++
	}
	return out
}

func parseMetricTimeValue(value any) *time.Time {
	raw, ok := value.(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return nil
	}
	parsed = parsed.UTC()
	return &parsed
}
