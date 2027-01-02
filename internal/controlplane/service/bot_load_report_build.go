package service

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type botLoadReportStageMeta struct {
	startedAt *time.Time
	endedAt   *time.Time
	state     string
	target    int
}

type botLoadReportBarrierMeta struct {
	report          BotLoadBarrierReport
	releaseAt       *time.Time
	releaseWindowMS int64
	firstCommand    string
	firstOccurrence int
	hasCommand      bool
	cohortKey       string
	barrierStepID   string
}

func (s *BotLoadReportService) buildReport(sess *model.BotStressSession) (*BotLoadReportJSON, error) {
	var bots []model.Bot
	if err := s.db.Where("stress_session_id = ?", sess.ID).Order("created_at ASC, id ASC").Find(&bots).Error; err != nil {
		return nil, fmt.Errorf("查询报告 Bot 列表失败: %w", err)
	}
	var samples []model.BotLoadMetricSample
	if err := s.db.Where("stress_session_id = ?", sess.ID).Order("sampled_at ASC, id ASC").Find(&samples).Error; err != nil {
		return nil, fmt.Errorf("查询报告指标样本失败: %w", err)
	}
	var checkpoints []model.BotLoadCommandCheckpoint
	if err := s.db.Where("stress_session_id = ?", sess.ID).Order("id ASC").Find(&checkpoints).Error; err != nil {
		return nil, fmt.Errorf("查询报告命令检查点失败: %w", err)
	}
	var actions []model.BotLoadActionResult
	if err := s.db.Where("stress_session_id = ? AND step_id <> ?", sess.ID, ScenarioCompleteStepID).
		Order("started_at ASC, id ASC").Find(&actions).Error; err != nil {
		return nil, fmt.Errorf("查询报告动作结果失败: %w", err)
	}
	var events []model.BotLoadRunEvent
	if err := s.db.Where("stress_session_id = ?", sess.ID).
		Order("occurred_at ASC, id ASC").Find(&events).Error; err != nil {
		return nil, fmt.Errorf("查询报告运行事件失败: %w", err)
	}
	var batches []model.BotLoadBatch
	if err := s.db.Where("stress_session_id = ?", sess.ID).
		Order("ordinal ASC, id ASC").Find(&batches).Error; err != nil {
		return nil, fmt.Errorf("查询报告批次失败: %w", err)
	}

	allocations := []BotLoadAllocation{}
	if strings.TrimSpace(sess.AllocationPlan) != "" {
		if plan, err := DecodeBotLoadAllocationPlan(sess.AllocationPlan); err == nil && plan != nil {
			allocations = append(allocations, plan.Allocations...)
		}
	}
	sort.SliceStable(allocations, func(i, j int) bool {
		if allocations[i].Ordinal != allocations[j].Ordinal {
			return allocations[i].Ordinal < allocations[j].Ordinal
		}
		return allocations[i].BatchID < allocations[j].BatchID
	})

	profile := decodeReportProfile(sess)
	thresholds := decodeReportThresholds(sess)
	profileJSON, _ := json.Marshal(profile)
	thresholdsJSON, _ := json.Marshal(thresholds)
	baseTime := sess.CreatedAt.UTC()
	if sess.StartedAt != nil {
		baseTime = sess.StartedAt.UTC()
	}
	plan, _ := PlanLoadProfile(profile, baseTime)
	stageEvents := collectReportStageEvents(events)

	nodeIDs := map[uint]struct{}{}
	for _, bot := range bots {
		if bot.ExecutorNodeID != nil {
			nodeIDs[*bot.ExecutorNodeID] = struct{}{}
		}
	}
	for _, batch := range batches {
		nodeIDs[batch.ExecutorNodeID] = struct{}{}
	}
	for _, allocation := range allocations {
		nodeIDs[allocation.ExecutorNodeID] = struct{}{}
	}
	nodes := map[uint]model.Node{}
	if len(nodeIDs) > 0 {
		ids := make([]uint, 0, len(nodeIDs))
		for id := range nodeIDs {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		var rows []model.Node
		if err := s.db.Where("id IN ?", ids).Find(&rows).Error; err != nil {
			return nil, fmt.Errorf("查询报告执行节点失败: %w", err)
		}
		for _, node := range rows {
			nodes[node.ID] = node
		}
	}

	accounts := buildReportCommandAccounts(checkpoints)
	commandReports := make(map[string]BotLoadCommandReport, len(accounts))
	runCommandCounts := make(map[string]map[string]int64, len(accounts))
	for commandID, account := range accounts {
		lag := ComputeLatencyPercentiles(account.lags)
		commandReports[commandID] = BotLoadCommandReport{
			Planned: account.planned, Sent: account.sent, Failed: account.failed,
			TimedOut: account.timedOut, Cancelled: account.cancelled,
			LagP50Ms: lag.P50, LagP95Ms: lag.P95, LagP99Ms: lag.P99,
		}
		runCommandCounts[commandID] = map[string]int64{
			"planned": int64(account.planned), "sent": int64(account.sent),
			"failed": int64(account.failed), "timedOut": int64(account.timedOut),
			"cancelled": int64(account.cancelled),
		}
	}

	failures, failureSummary := buildReportFailures(sess, bots, actions, checkpoints)
	executors := buildReportExecutors(samples, events, allocations, batches, bots, nodes)
	barriers, barrierSamples := buildReportBarriers(plan, samples, events, checkpoints, actions, bots)
	latency := buildReportLatency(bots, batches, allocations, checkpoints, barrierSamples)

	runState := string(*sess.RunState)
	verdict := string(*sess.Verdict)
	currentStage := 0
	if sess.CurrentStage != nil && *sess.CurrentStage >= 0 {
		currentStage = *sess.CurrentStage
	}
	verdictReasons := decodeVerdictReasons(sess.VerdictReasons)
	if verdictReasons == nil {
		verdictReasons = []BotLoadVerdictReason{}
	}
	maxStable := 0
	if sess.MaxStableBots != nil && *sess.MaxStableBots > 0 {
		maxStable = *sess.MaxStableBots
	}

	barrierCounts := map[string]int64{"waiting": 0, "arrived": 0, "released": 0, "timedOut": 0}
	for _, barrier := range barriers {
		barrierCounts["arrived"] += int64(barrier.Arrived)
		barrierCounts["released"] += int64(barrier.Released)
		barrierCounts["timedOut"] += int64(barrier.TimedOut)
		if barrier.Expected > barrier.Arrived {
			barrierCounts["waiting"] += int64(barrier.Expected - barrier.Arrived)
		}
	}

	counts, loadCounts := buildReportBotCounts(bots, sess.BotCount)
	run := BotLoadReportRun{
		SchemaVersion: sess.SchemaVersion, ID: sess.ID, UUID: sess.UUID, InstanceID: sess.InstanceID,
		Name: sess.Name, NamePrefix: sess.NamePrefix, Count: sess.BotCount, Behavior: sess.Behavior,
		Config: decodeReportObject(sess.Config), Status: string(sess.Status), Counts: counts,
		Allocations: allocations, Batches: make([]BotLoadBatchSummary, 0, len(batches)),
		StartedAt: sess.StartedAt, EndedAt: sess.EndedAt, StoppedAt: sess.EndedAt,
		CreatedAt: sess.CreatedAt.UTC(), UpdatedAt: sess.UpdatedAt.UTC(), TemplateID: sess.TemplateID,
		TargetBots: sess.BotCount, RunState: runState, Verdict: verdict, VerdictReasons: verdictReasons,
		CurrentStage: currentStage, LoadProfile: reportRawJSON(sess.LoadProfile, string(profileJSON)),
		Thresholds: reportRawJSON(sess.Thresholds, string(thresholdsJSON)), LoadCounts: loadCounts,
		CommandCounts: runCommandCounts, Barrier: barrierCounts, MaxStableBots: maxStable,
		FailureSummary: failureSummary, OrchestrationYAML: sess.OrchestrationYAML,
	}
	if strings.TrimSpace(sess.OrchestrationSummary) != "" {
		if summary := decodeReportObject(sess.OrchestrationSummary); len(summary) > 0 {
			run.OrchestrationSummary = summary
		}
	}
	if strings.TrimSpace(sess.CommandScheduleSnap) != "" {
		run.CommandSchedule = reportRawJSON(sess.CommandScheduleSnap, "")
	}
	if scenario, err := projectPublicScenario(sess.ScenarioSnapshot); err == nil && scenario != nil {
		run.Scenario = scenario
	}
	if sess.EndedAt == nil && runState == string(model.BotLoadRunCompleted) {
		run.StoppedAt = nil
		run.EndedAt = nil
	}
	var instance model.Instance
	if err := s.db.Select("id", "name").First(&instance, sess.InstanceID).Error; err == nil {
		run.InstanceName = instance.Name
	}
	for _, batch := range batches {
		run.Batches = append(run.Batches, BotLoadBatchSummary{
			ID: batch.ID, UUID: batch.UUID, ExecutorNodeID: batch.ExecutorNodeID, Ordinal: batch.Ordinal,
			PlannedCount: batch.PlannedCount, AcceptedCount: batch.AcceptedCount,
			ConnectedCount: counts.connectedByBatch[batch.ID], FailedCount: batch.FailedCount, State: batch.State,
			StartedAt: batch.StartedAt, EndedAt: batch.EndedAt,
		})
	}
	sort.SliceStable(run.Batches, func(i, j int) bool {
		if run.Batches[i].Ordinal != run.Batches[j].Ordinal {
			return run.Batches[i].Ordinal < run.Batches[j].Ordinal
		}
		return run.Batches[i].ID < run.Batches[j].ID
	})

	stages := buildReportStages(sess, profile, plan, currentStage, runState, verdict, verdictReasons, stageEvents)
	capacity := buildBotLoadCapacityReport(*sess, samples)
	rep := &BotLoadReportJSON{
		Run: run, Stages: stages, VerdictReasons: verdictReasons, MaxStableBots: maxStable,
		Latency: latency, Failures: BotLoadFailureReport{Summary: failureSummary, Items: failures},
		Executors: executors, Commands: commandReports, Barriers: barriers,
		Disclaimer: botLoadReportDisclaimer, Capacity: capacity,
	}
	return rep, nil
}

func decodeReportProfile(sess *model.BotStressSession) *BotLoadProfile {
	if sess != nil && strings.TrimSpace(sess.LoadProfile) != "" {
		var profile BotLoadProfile
		if err := json.Unmarshal([]byte(sess.LoadProfile), &profile); err == nil && profile.Type != "" {
			return &profile
		}
	}
	count := 1
	if sess != nil && sess.BotCount > 0 {
		count = sess.BotCount
	}
	return defaultFinalizeProfile(count)
}

func decodeReportThresholds(sess *model.BotStressSession) *BotLoadThresholds {
	if sess != nil && strings.TrimSpace(sess.Thresholds) != "" {
		var thresholds BotLoadThresholds
		if err := json.Unmarshal([]byte(sess.Thresholds), &thresholds); err == nil {
			return &thresholds
		}
	}
	value := DefaultBotLoadThresholds()
	return &value
}

func decodeReportObject(raw string) map[string]any {
	out := decodeJSONMap(raw)
	if out == nil {
		return map[string]any{}
	}
	return out
}

func reportRawJSON(raw, fallback string) json.RawMessage {
	if strings.TrimSpace(raw) != "" && json.Valid([]byte(raw)) {
		return json.RawMessage(raw)
	}
	if strings.TrimSpace(fallback) == "" {
		return nil
	}
	return json.RawMessage(fallback)
}

func collectReportStageEvents(events []model.BotLoadRunEvent) map[int]*botLoadReportStageMeta {
	out := map[int]*botLoadReportStageMeta{}
	for _, event := range events {
		if event.Type != model.BotLoadRunEventStage {
			continue
		}
		payload := decodeJSONMap(event.PayloadJSON)
		stage := int(int64Value(payload["stageIndex"]))
		if event.StageIndex != nil {
			stage = *event.StageIndex
		}
		if stage < 0 {
			continue
		}
		meta := out[stage]
		if meta == nil {
			meta = &botLoadReportStageMeta{target: int(int64Value(payload["targetBots"]))}
			out[stage] = meta
		}
		at := event.OccurredAt.UTC()
		if meta.startedAt == nil || at.Before(*meta.startedAt) {
			value := at
			meta.startedAt = &value
		}
		if state, _ := payload["state"].(string); state != "" {
			meta.state = state
			if state != "running" && state != "started" {
				if meta.endedAt == nil || at.After(*meta.endedAt) {
					value := at
					meta.endedAt = &value
				}
			}
		}
		if target := int(int64Value(payload["targetBots"])); target > 0 {
			meta.target = target
		}
	}
	return out
}

func buildReportStages(
	sess *model.BotStressSession,
	profile *BotLoadProfile,
	plan *ProfileRunPlan,
	currentStage int,
	runState, verdict string,
	verdictReasons []BotLoadVerdictReason,
	stageEvents map[int]*botLoadReportStageMeta,
) []BotLoadStageReport {
	stageCount := 1
	if plan != nil && len(plan.Stages) > stageCount {
		stageCount = len(plan.Stages)
	}
	if currentStage+1 > stageCount {
		stageCount = currentStage + 1
	}
	for idx := range stageEvents {
		if idx+1 > stageCount {
			stageCount = idx + 1
		}
	}
	stages := make([]BotLoadStageReport, 0, stageCount)
	for idx := 0; idx < stageCount; idx++ {
		target := 0
		if plan != nil && idx >= 0 && idx < len(plan.Stages) {
			target = plan.Stages[idx].TargetBots
		}
		if target <= 0 && idx == currentStage {
			target = sess.BotCount
		}
		if meta := stageEvents[idx]; meta != nil && meta.target > 0 {
			target = meta.target
		}
		state := "pending"
		stageVerdict := string(model.BotLoadVerdictPending)
		switch {
		case idx < currentStage:
			state = "completed"
			stageVerdict = string(model.BotLoadVerdictPassed)
		case idx == currentStage:
			state = reportTerminalStageState(runState)
			stageVerdict = verdict
		}
		if meta := stageEvents[idx]; meta != nil && meta.state != "" {
			switch meta.state {
			case "completed", "succeeded", "passed", "failed", "cancelled":
				state = meta.state
			}
		}
		var startedAt, endedAt *time.Time
		if meta := stageEvents[idx]; meta != nil {
			startedAt = cloneTimePtr(meta.startedAt)
			endedAt = cloneTimePtr(meta.endedAt)
		}
		if startedAt == nil && idx == 0 && sess.StartedAt != nil {
			startedAt = cloneTimePtr(sess.StartedAt)
		}
		if endedAt == nil && idx == currentStage && sess.EndedAt != nil {
			endedAt = cloneTimePtr(sess.EndedAt)
		}
		if idx > 0 && startedAt == nil {
			if prev := stageEvents[idx-1]; prev != nil {
				startedAt = cloneTimePtr(prev.endedAt)
			}
		}
		if idx < currentStage && endedAt == nil {
			if next := stageEvents[idx+1]; next != nil {
				endedAt = cloneTimePtr(next.startedAt)
			}
		}
		reasons := make([]BotLoadVerdictReason, 0, len(verdictReasons))
		for _, reason := range verdictReasons {
			copyReason := reason
			stage := idx
			copyReason.StageIndex = &stage
			reasons = append(reasons, copyReason)
		}
		stages = append(stages, BotLoadStageReport{
			StageIndex: idx, TargetBots: target, State: state,
			StartedAt: startedAt, EndedAt: endedAt, Verdict: stageVerdict, VerdictReasons: reasons,
		})
	}
	return stages
}

func reportTerminalStageState(runState string) string {
	switch runState {
	case string(model.BotLoadRunCompleted):
		return "completed"
	case string(model.BotLoadRunFailed):
		return "failed"
	case string(model.BotLoadRunCancelled):
		return "cancelled"
	default:
		return runState
	}
}

func cloneTimePtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copyValue := value.UTC()
	return &copyValue
}

func buildReportBotCounts(bots []model.Bot, planned int) (BotStressSessionCounts, map[string]int64) {
	byStatus := map[string]int64{}
	byBatch := make(map[uint]int)
	for _, bot := range bots {
		byStatus[string(bot.Status)]++
		if bot.Status == model.BotStatusConnected && bot.LoadBatchID != nil {
			byBatch[*bot.LoadBatchID]++
		}
	}
	load := map[string]int64{
		"planned":      int64(planned),
		"accepted":     int64(len(bots)),
		"connecting":   byStatus[string(model.BotStatusConnecting)],
		"connected":    byStatus[string(model.BotStatusConnected)],
		"disconnected": byStatus[string(model.BotStatusDisconnected)],
		"failed":       byStatus[string(model.BotStatusError)] + byStatus["not_found"],
		"stopped":      byStatus[string(model.BotStatusStopped)],
	}
	return BotStressSessionCounts{Total: int64(len(bots)), ByStatus: byStatus, connectedByBatch: byBatch}, load
}

type botLoadReportCommandAccount struct {
	planned, sent, failed, timedOut, cancelled int
	lags                                       []float64
}

func buildReportCommandAccounts(checkpoints []model.BotLoadCommandCheckpoint) map[string]*botLoadReportCommandAccount {
	out := map[string]*botLoadReportCommandAccount{}
	for _, checkpoint := range checkpoints {
		commandID := strings.TrimSpace(checkpoint.CommandID)
		if commandID == "" {
			continue
		}
		account := out[commandID]
		if account == nil {
			account = &botLoadReportCommandAccount{}
			out[commandID] = account
		}
		switch checkpoint.Status {
		case model.BotLoadCommandCheckpointSent:
			account.sent++
			if checkpoint.PlannedAtUnixMs != nil && checkpoint.SentAtUnixMs != nil {
				account.lags = append(account.lags, float64(ClampNonNegativeLatency(*checkpoint.SentAtUnixMs-*checkpoint.PlannedAtUnixMs)))
			}
		case model.BotLoadCommandCheckpointFailed:
			account.failed++
		case model.BotLoadCommandCheckpointTimedOut:
			account.timedOut++
		case model.BotLoadCommandCheckpointCancelled:
			account.cancelled++
		}
		account.planned = account.sent + account.failed + account.timedOut + account.cancelled
	}
	return out
}

type reportFailureItem struct {
	at   time.Time
	view BotLoadFailureView
}

func buildReportFailures(
	sess *model.BotStressSession,
	bots []model.Bot,
	actions []model.BotLoadActionResult,
	checkpoints []model.BotLoadCommandCheckpoint,
) ([]BotLoadFailureView, map[string]int) {
	botByID := make(map[uint]model.Bot, len(bots))
	for _, bot := range bots {
		botByID[bot.ID] = bot
	}
	items := make([]reportFailureItem, 0)
	for _, action := range actions {
		if action.Status != model.BotLoadActionFailed &&
			action.Status != model.BotLoadActionTimedOut &&
			action.Status != model.BotLoadActionCancelled {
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
		category, legacy := ClassifyBotLoadError(code)
		occurred := action.StartedAt.UTC()
		if action.EndedAt != nil {
			occurred = action.EndedAt.UTC()
		}
		bot := botByID[action.BotID]
		items = append(items, reportFailureItem{at: occurred, view: BotLoadFailureView{
			ID: fmt.Sprintf("ar-%d", action.ID), RunUUID: sess.UUID, BotUUID: bot.UUID,
			ExecutorNodeID: bot.ExecutorNodeID, ActionRunID: action.ActionRunID, StepID: action.StepID,
			Category: string(category), LegacyCategory: legacy, ErrorCode: code, Message: action.Message,
			Retryable: isRetryableError(code), OccurredAt: occurred.Format(time.RFC3339Nano),
		}})
	}
	for _, checkpoint := range checkpoints {
		if checkpoint.Status != model.BotLoadCommandCheckpointFailed &&
			checkpoint.Status != model.BotLoadCommandCheckpointTimedOut &&
			checkpoint.Status != model.BotLoadCommandCheckpointCancelled {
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
		category, legacy := ClassifyBotLoadError(code)
		occurred := checkpoint.UpdatedAt.UTC()
		if checkpoint.EndedAt != nil {
			occurred = checkpoint.EndedAt.UTC()
		}
		var executorID *uint
		if checkpoint.BotID != nil {
			if bot, ok := botByID[*checkpoint.BotID]; ok {
				executorID = bot.ExecutorNodeID
			}
		}
		items = append(items, reportFailureItem{at: occurred, view: BotLoadFailureView{
			ID: fmt.Sprintf("ck-%d", checkpoint.ID), RunUUID: sess.UUID, BotUUID: checkpoint.BotUUID,
			ExecutorNodeID: executorID, ActionRunID: checkpoint.ActionRunID, StepID: checkpoint.StepID,
			CommandID: checkpoint.CommandID, Category: string(category), LegacyCategory: legacy,
			ErrorCode: code, Message: string(checkpoint.Status), Retryable: isRetryableError(code),
			OccurredAt: occurred.Format(time.RFC3339Nano),
		}})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].at.Equal(items[j].at) {
			return items[i].at.Before(items[j].at)
		}
		return items[i].view.ID < items[j].view.ID
	})
	out := make([]BotLoadFailureView, 0, len(items))
	for _, item := range items {
		out = append(out, item.view)
	}
	summary := EmptyFailureSummary()
	for _, item := range out {
		summary[item.Category]++
	}
	raw := decodeJSONMap(sess.FailureSummary)
	for _, category := range AllBotLoadFailureCategories {
		if value := int(int64Value(raw[string(category)])); value > 0 {
			summary[string(category)] = value
		}
	}
	return out, summary
}

func buildReportExecutors(
	samples []model.BotLoadMetricSample,
	events []model.BotLoadRunEvent,
	allocations []BotLoadAllocation,
	batches []model.BotLoadBatch,
	bots []model.Bot,
	nodes map[uint]model.Node,
) []BotLoadExecutorReport {
	byNode := map[uint]*BotLoadExecutorReport{}
	ensure := func(nodeID uint) *BotLoadExecutorReport {
		if nodeID == 0 {
			return nil
		}
		item := byNode[nodeID]
		if item == nil {
			item = &BotLoadExecutorReport{NodeID: nodeID, Health: "unknown"}
			byNode[nodeID] = item
		}
		return item
	}
	for _, allocation := range allocations {
		if item := ensure(allocation.ExecutorNodeID); item != nil && item.NodeUUID == "" {
			item.NodeUUID = allocation.ExecutorNodeUUID
		}
	}
	for _, batch := range batches {
		ensure(batch.ExecutorNodeID)
	}
	for _, bot := range bots {
		if bot.ExecutorNodeID != nil {
			ensure(*bot.ExecutorNodeID)
		}
	}
	for nodeID, item := range byNode {
		if node, ok := nodes[nodeID]; ok {
			item.NodeUUID = node.UUID
		}
	}
	for _, sample := range samples {
		rows := decodeJSONArray(sample.ExecutorJSON)
		for _, raw := range rows {
			row, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			nodeID := uint(int64Value(row["nodeId"]))
			item := ensure(nodeID)
			if item == nil {
				continue
			}
			if active := int(int64Value(row["activeBots"])); active > item.PeakActiveBots {
				item.PeakActiveBots = active
			}
			if value, ok := reportFloat(row["botWorkerRssBytes"]); ok {
				valueInt := int64(math.Round(value))
				if item.PeakRssBytes == nil || valueInt > *item.PeakRssBytes {
					item.PeakRssBytes = &valueInt
				}
			} else if value, ok := reportFloat(row["rssBytes"]); ok {
				valueInt := int64(math.Round(value))
				if item.PeakRssBytes == nil || valueInt > *item.PeakRssBytes {
					item.PeakRssBytes = &valueInt
				}
			}
			if value, ok := reportFloat(row["eventLoopP95Ms"]); ok {
				if item.PeakEventLoopP95Ms == nil || value > *item.PeakEventLoopP95Ms {
					item.PeakEventLoopP95Ms = &value
				}
			}
			if health, ok := row["health"].(string); ok && health != "" {
				item.Health = health
			}
		}
	}
	for _, event := range events {
		if event.Type != model.BotLoadRunEventWorkerHealth || event.ExecutorNodeID == nil {
			continue
		}
		item := ensure(*event.ExecutorNodeID)
		if item == nil {
			continue
		}
		payload := decodeJSONMap(event.PayloadJSON)
		if active := int(int64Value(payload["activeBots"])); active > item.PeakActiveBots {
			item.PeakActiveBots = active
		}
		if value, ok := reportFloat(payload["rssBytes"]); ok {
			valueInt := int64(math.Round(value))
			if item.PeakRssBytes == nil || valueInt > *item.PeakRssBytes {
				item.PeakRssBytes = &valueInt
			}
		}
		if value, ok := reportFloat(payload["eventLoopP95Ms"]); ok {
			if item.PeakEventLoopP95Ms == nil || value > *item.PeakEventLoopP95Ms {
				item.PeakEventLoopP95Ms = &value
			}
		}
		if health, ok := payload["health"].(string); ok && health != "" {
			item.Health = health
		}
	}
	ids := make([]uint, 0, len(byNode))
	for id := range byNode {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]BotLoadExecutorReport, 0, len(ids))
	for _, id := range ids {
		out = append(out, *byNode[id])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].NodeID != out[j].NodeID {
			return out[i].NodeID < out[j].NodeID
		}
		return out[i].NodeUUID < out[j].NodeUUID
	})
	return out
}

func buildReportBarriers(
	plan *ProfileRunPlan,
	samples []model.BotLoadMetricSample,
	events []model.BotLoadRunEvent,
	checkpoints []model.BotLoadCommandCheckpoint,
	actions []model.BotLoadActionResult,
	bots []model.Bot,
) (map[string]BotLoadBarrierReport, map[string][]float64) {
	metas := map[string]*botLoadReportBarrierMeta{}
	ensure := func(stage int, key string, round int) *botLoadReportBarrierMeta {
		if key == "" {
			key = "barrier"
		}
		if round <= 0 {
			round = 1
		}
		id := fmt.Sprintf("%d:%s:%d", stage, key, round)
		item := metas[id]
		if item == nil {
			item = &botLoadReportBarrierMeta{report: BotLoadBarrierReport{
				StageIndex: stage, BarrierKey: key, Round: round,
			}}
			metas[id] = item
		}
		return item
	}
	for _, event := range events {
		if event.Type != model.BotLoadRunEventBarrier {
			continue
		}
		payload := decodeJSONMap(event.PayloadJSON)
		stage := int(int64Value(payload["stageIndex"]))
		if event.StageIndex != nil {
			stage = *event.StageIndex
		}
		key, _ := payload["barrierKey"].(string)
		if key == "" && event.StepID != nil {
			key = *event.StepID
		}
		round := int(int64Value(payload["round"]))
		item := ensure(stage, key, round)
		item.report.Expected = maxInt(item.report.Expected, int(int64Value(payload["expected"])))
		item.report.Arrived = maxInt(item.report.Arrived, int(int64Value(payload["arrived"])))
		item.report.Released = maxInt(item.report.Released, int(int64Value(payload["released"])))
		item.report.TimedOut = maxInt(item.report.TimedOut, int(int64Value(payload["timedOut"])))
		if value, ok := payload["releaseAt"].(string); ok {
			if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
				item.releaseAt = &parsed
			}
		} else if releaseMS := int64Value(payload["releaseAtUnixMs"]); releaseMS > 0 {
			value := time.UnixMilli(releaseMS).UTC()
			item.releaseAt = &value
		}
		if source, _ := payload["source"].(string); source == "command" {
			if commandID, ok := payload["firstCommandId"].(string); ok && commandID != "" {
				item.firstCommand = commandID
				item.firstOccurrence = int(int64Value(payload["firstOccurrence"]))
				item.hasCommand = true
			}
			if cohort, _ := payload["cohortKey"].(string); cohort != "" {
				item.cohortKey = cohort
			}
			if event.StepID != nil && *event.StepID != "" {
				item.barrierStepID = *event.StepID
			}
			if stepID, _ := payload["stepId"].(string); stepID != "" && item.barrierStepID == "" {
				item.barrierStepID = stepID
			}
			if window := int64Value(payload["releaseWindowMs"]); window > 0 {
				item.releaseWindowMS = window
			}
		}
	}
	if plan != nil {
		for _, stage := range plan.Stages {
			if !stage.HasBarrier {
				continue
			}
			stageIndex := stage.StageIndex
			key := stage.BarrierKey
			id := fmt.Sprintf("%d:%s:%d", stageIndex, key, 1)
			if _, exists := metas[id]; exists {
				continue
			}
			item := ensure(stageIndex, key, 1)
			var last *model.BotLoadMetricSample
			for idx := range samples {
				if samples[idx].StageIndex == stageIndex {
					last = &samples[idx]
				}
			}
			if last != nil {
				barrier := decodeJSONMap(last.BarrierJSON)
				item.report.Expected = int(int64Value(barrier["expected"]))
				item.report.Arrived = int(int64Value(barrier["arrived"]))
				item.report.Released = int(int64Value(barrier["released"]))
				item.report.TimedOut = int(int64Value(barrier["timedOut"]))
			}
		}
	}
	botUUIDByID := make(map[uint]string, len(bots))
	for _, bot := range bots {
		botUUIDByID[bot.ID] = bot.UUID
	}
	type checkpointLookup struct {
		commandID  string
		occurrence int
		at         int64
	}
	sent := make([]checkpointLookup, 0, len(checkpoints))
	for _, checkpoint := range checkpoints {
		if checkpoint.Status == model.BotLoadCommandCheckpointSent && checkpoint.SentAtUnixMs != nil {
			sent = append(sent, checkpointLookup{
				commandID: checkpoint.CommandID, occurrence: checkpoint.Occurrence, at: *checkpoint.SentAtUnixMs,
			})
		}
	}
	releaseLags := map[string][]float64{}
	for id, meta := range metas {
		if meta.releaseAt == nil {
			continue
		}
		if meta.hasCommand {
			releaseMS := meta.releaseAt.UnixMilli()
			for _, row := range sent {
				if row.commandID == meta.firstCommand && row.occurrence == meta.firstOccurrence {
					if meta.releaseWindowMS > 0 && row.at > releaseMS+meta.releaseWindowMS {
						continue
					}
					if row.at < releaseMS {
						continue
					}
					releaseLags[id] = append(releaseLags[id],
						float64(ClampNonNegativeLatency(row.at-releaseMS)))
				}
			}
			continue
		}
		if meta.report.Released <= 0 {
			continue
		}
		cutoff := time.Time{}
		for _, at := range firstScenarioActionStartByBot(actions, botUUIDByID, *meta.releaseAt, meta.cohortKey, meta.barrierStepID, cutoff) {
			releaseLags[id] = append(releaseLags[id], float64(
				ClampNonNegativeLatency(at.UnixMilli()-meta.releaseAt.UnixMilli())))
		}
	}
	out := make(map[string]BotLoadBarrierReport, len(metas))
	for id, meta := range metas {
		lag := ComputeLatencyPercentiles(releaseLags[id])
		report := meta.report
		report.ReleaseLagP50Ms = lag.P50
		report.ReleaseLagP95Ms = lag.P95
		report.ReleaseLagP99Ms = lag.P99
		out[id] = report
	}
	return out, releaseLags
}

func buildReportLatency(
	bots []model.Bot,
	batches []model.BotLoadBatch,
	allocations []BotLoadAllocation,
	checkpoints []model.BotLoadCommandCheckpoint,
	barrierLags map[string][]float64,
) BotLoadLatencySummary {
	allocationByBatch := map[string]BotLoadAllocation{}
	for _, allocation := range allocations {
		allocationByBatch[allocation.BatchID] = allocation
	}
	botsByBatch := map[uint][]model.Bot{}
	for _, bot := range bots {
		if bot.LoadBatchID != nil {
			botsByBatch[*bot.LoadBatchID] = append(botsByBatch[*bot.LoadBatchID], bot)
		}
	}
	connectLags := make([]float64, 0, len(bots))
	for _, batch := range batches {
		allocation, ok := allocationByBatch[batch.UUID]
		if !ok {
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
			if bot.ConnectedAt == nil {
				continue
			}
			notBefore := allocation.ConnectStartAt.Add(
				time.Duration(index*allocation.ConnectIntervalMS) * time.Millisecond)
			connectLags = append(connectLags, float64(ClampNonNegativeLatency(
				bot.ConnectedAt.UnixMilli()-notBefore.UnixMilli())))
		}
	}
	scheduleLags := make([]float64, 0, len(checkpoints))
	for _, checkpoint := range checkpoints {
		if checkpoint.Status == model.BotLoadCommandCheckpointSent &&
			checkpoint.PlannedAtUnixMs != nil && checkpoint.SentAtUnixMs != nil {
			scheduleLags = append(scheduleLags,
				float64(ClampNonNegativeLatency(*checkpoint.SentAtUnixMs-*checkpoint.PlannedAtUnixMs)))
		}
	}
	barrierLagsFlat := make([]float64, 0)
	for _, lags := range barrierLags {
		barrierLagsFlat = append(barrierLagsFlat, lags...)
	}
	connect := ComputeLatencyPercentiles(connectLags)
	schedule := ComputeLatencyPercentiles(scheduleLags)
	barrier := ComputeLatencyPercentiles(barrierLagsFlat)
	return BotLoadLatencySummary{
		ConnectP50Ms: connect.P50, ConnectP95Ms: connect.P95, ConnectP99Ms: connect.P99,
		ScheduleLagP50Ms: schedule.P50, ScheduleLagP95Ms: schedule.P95, ScheduleLagP99Ms: schedule.P99,
		BarrierReleaseLagP50Ms: barrier.P50, BarrierReleaseLagP95Ms: barrier.P95, BarrierReleaseLagP99Ms: barrier.P99,
	}
}

func reportFloat(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	case json.Number:
		parsed, err := number.Float64()
		if err == nil {
			return parsed, true
		}
	case string:
		parsed, err := strconv.ParseFloat(number, 64)
		if err == nil {
			return parsed, true
		}
	}
	return 0, false
}
