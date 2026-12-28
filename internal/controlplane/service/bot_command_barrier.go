package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	barrierEventSourceCommand                    = "command"
	botCommandBarrierStageIndex                  = 0
	botCommandBarrierRound                 int64 = 1
	botCommandBarrierDecisionDelay               = 2 * time.Second
	botCommandBarrierReasonDeadline              = "prepare_deadline_exceeded"
	botCommandBarrierReasonReleaseWindow         = "release_window_exceeded"
	botCommandBarrierReasonReleaseDeadline       = "release_after_run_deadline"
)

type botLoadCommandBarrierPayload struct {
	StageIndex       int      `json:"stageIndex"`
	BarrierKey       string   `json:"barrierKey"`
	Round            int64    `json:"round"`
	Expected         int      `json:"expected"`
	Arrived          int      `json:"arrived"`
	Released         int      `json:"released"`
	TimedOut         int      `json:"timedOut"`
	Source           string   `json:"source"`
	PrepareDeadline  string   `json:"prepareDeadlineAt"`
	ReleaseWindowMS  int64    `json:"releaseWindowMs"`
	FirstCommandID   string   `json:"firstCommandId"`
	FirstOccurrence  int      `json:"firstOccurrence"`
	State            string   `json:"state"`
	Decision         string   `json:"decision,omitempty"`
	DecidedAt        string   `json:"decidedAt,omitempty"`
	ReleaseAt        string   `json:"releaseAt,omitempty"`
	Reason           string   `json:"reason,omitempty"`
	AffectedBotUUIDs []string `json:"affectedBotUuids,omitempty"`
	ChunkIndex       *int     `json:"chunkIndex,omitempty"`
	ChunkCount       *int     `json:"chunkCount,omitempty"`
}

type botLoadCommandBarrierState struct {
	hasPreparing bool
	decision     string
	decidedAt    time.Time
	releaseAt    time.Time
	dispatched   bool
	accepted     bool
	released     bool
	failed       bool
	cancelled    bool
	expected     int
	arrived      int
	releasedNum  int
	timedOutNum  int
	failReason   string
	timedOutBots map[string]struct{}
}

type botCommandBarrierStatus struct {
	Configured bool
	Active     bool
	Failed     bool
}

type commandBarrierConfig struct {
	stageIndex      int
	barrierKey      string
	round           int64
	prepareDeadline time.Time
	runDeadline     time.Time
	releaseWindowMS int64
	firstCommandID  string
	firstOccurrence int
}

type commandBarrierCounts struct {
	expected int
	arrived  int
	released int
	timedOut int
}

type commandBarrierBotPlan struct {
	scheduleRunID    string
	correlationToken string
	jitterSeed       string
	plan             *CommandSchedulePlan
}

// advanceCommandBarrier 推进单个 spike barrier 阶段；返回值通知协调器是否阻塞普通时长收束。
func (s *BotLoadExecutionService) advanceCommandBarrier(ctx context.Context, session *model.BotStressSession) (botCommandBarrierStatus, error) {
	if s == nil || s.db == nil || session == nil || strings.TrimSpace(session.CommandScheduleSnap) == "" {
		return botCommandBarrierStatus{}, nil
	}
	profile, err := DecodeSessionProfile(session)
	if err != nil || !ProfileHasBarrier(profile) {
		return botCommandBarrierStatus{}, nil
	}
	s.barrierMu.Lock()
	defer s.barrierMu.Unlock()
	return s.advanceCommandBarrierLocked(ctx, session, profile)
}

func (s *BotLoadExecutionService) advanceCommandBarrierLocked(ctx context.Context, session *model.BotStressSession, profile *BotLoadProfile) (botCommandBarrierStatus, error) {
	status := botCommandBarrierStatus{Configured: true}
	if session == nil || session.StartedAt == nil || profile == nil || profile.Spike == nil || profile.Spike.Barrier == nil {
		return status, nil
	}
	basePlan, first, err := loadCommandBarrierSchedule(session)
	if err != nil {
		return status, err
	}
	cfg := buildCommandBarrierConfig(session, profile, first)
	expectedBots, err := s.loadCommandBarrierExpectedBots(ctx, session.ID)
	if err != nil {
		return status, err
	}
	if len(expectedBots) == 0 {
		return status, nil
	}
	state, err := s.loadCommandBarrierState(ctx, session, cfg)
	if err != nil {
		return status, err
	}
	if state.expected > 0 && state.expected < len(expectedBots) {
		expectedBots = expectedBots[:state.expected]
	}
	now := s.clock.Now().UTC()
	if !state.hasPreparing {
		accepted, err := s.loadCommandBarrierAccepted(ctx, session, expectedBots, cfg)
		if err != nil {
			return status, err
		}
		counts := commandBarrierCounts{expected: len(expectedBots), arrived: len(accepted)}
		if err := appendCommandBarrierEvent(ctx, s.db, session, commandBarrierCountsPayload(cfg, counts, barrierEventStatePreparing, "", time.Time{}, time.Time{}), now); err != nil {
			return status, err
		}
		state.hasPreparing = true
	}
	if state.failed || state.released || state.cancelled {
		status.Failed = state.failed
		return status, nil
	}

	accepted, err := s.loadCommandBarrierAccepted(ctx, session, expectedBots, cfg)
	if err != nil {
		return status, err
	}
	if state.decision == "" {
		if err := s.applyConnectedCommandBarrierBots(ctx, session, basePlan, cfg, expectedBots, accepted); err != nil {
			return status, err
		}
		accepted, err = s.loadCommandBarrierAccepted(ctx, session, expectedBots, cfg)
		if err != nil {
			return status, err
		}
		now = s.clock.Now().UTC()
		allPrepared := len(accepted) >= len(expectedBots)
		deadlineReached := !now.Before(cfg.prepareDeadline)
		if allPrepared || deadlineReached {
			if err := s.decideCommandBarrierRelease(ctx, session, cfg, expectedBots, accepted, now, deadlineReached && !allPrepared); err != nil {
				return status, err
			}
			state, err = s.loadCommandBarrierState(ctx, session, cfg)
			if err != nil {
				return status, err
			}
			now = s.clock.Now().UTC()
			if state.failed {
				status.Failed = true
				return status, nil
			}
		}
	}

	if state.decision != barrierEventDecisionRelease {
		status.Active = true
		return status, nil
	}
	if !state.accepted {
		allAccepted, err := s.dispatchCommandBarrierRelease(ctx, session, basePlan, cfg, expectedBots, accepted, state, now)
		if err != nil {
			return status, err
		}
		if !allAccepted {
			state.failed = true
			state.failReason = "release_admission_failed"
			if err := s.writeCommandBarrierReleaseFailure(ctx, session, cfg, expectedBots, accepted, state, now); err != nil {
				return status, err
			}
			status.Failed = true
			return status, nil
		}
		state.accepted = true
	}
	windowEndMS := state.releaseAt.Add(time.Duration(cfg.releaseWindowMS) * time.Millisecond).UnixMilli()
	if s.clock.Now().UTC().UnixMilli() >= windowEndMS {
		if err := s.finishCommandBarrierWindow(ctx, session, cfg, expectedBots, accepted, state); err != nil {
			return status, err
		}
		return status, nil
	}
	status.Active = true
	return status, nil
}

func loadCommandBarrierSchedule(session *model.BotStressSession) (*CommandSchedulePlan, *CommandScheduleOccurrence, error) {
	plan, err := parseSessionCommandSchedulePlan(session.CommandScheduleSnap)
	if err != nil {
		return nil, nil, err
	}
	first, ok := firstCommandScheduleOccurrenceAtZero(plan)
	if !ok {
		return nil, nil, fmt.Errorf("%w: 配置 barrier 时 commandSchedule 必须包含基础 atMs=0 occurrence", ErrBotLoadProfileInvalid)
	}
	return plan, first, nil
}

func buildCommandBarrierConfig(session *model.BotStressSession, profile *BotLoadProfile, first *CommandScheduleOccurrence) commandBarrierConfig {
	startedAt := session.StartedAt.UTC()
	prepareDeadline := startedAt.Add(time.Duration(profile.Spike.ConnectWindowSeconds+60) * time.Second)
	runDeadline := startedAt.Add(time.Duration(profile.Spike.ConnectWindowSeconds+60+profile.Spike.HoldSeconds) * time.Second)
	if prepareDeadline.After(runDeadline) {
		prepareDeadline = runDeadline
	}
	return commandBarrierConfig{
		stageIndex:      botCommandBarrierStageIndex,
		barrierKey:      profile.Spike.Barrier.Key,
		round:           botCommandBarrierRound,
		prepareDeadline: prepareDeadline,
		runDeadline:     runDeadline,
		releaseWindowMS: int64(profile.Spike.Barrier.ReleaseWindowMS),
		firstCommandID:  first.CommandID,
		firstOccurrence: first.Occurrence,
	}
}

func (s *BotLoadExecutionService) loadCommandBarrierExpectedBots(ctx context.Context, sessionID uint) ([]model.Bot, error) {
	var bots []model.Bot
	if err := s.db.WithContext(ctx).
		Where("stress_session_id = ?", sessionID).
		Order("uuid ASC").
		Find(&bots).Error; err != nil {
		return nil, fmt.Errorf("查询命令屏障 expected Bot 失败: %w", err)
	}
	return bots, nil
}

func (s *BotLoadExecutionService) loadCommandBarrierState(ctx context.Context, session *model.BotStressSession, cfg commandBarrierConfig) (*botLoadCommandBarrierState, error) {
	state := &botLoadCommandBarrierState{timedOutBots: make(map[string]struct{})}
	var rows []model.BotLoadRunEvent
	if err := s.db.WithContext(ctx).
		Where("stress_session_id = ? AND type = ? AND stage_index = ? AND step_id = ?",
			session.ID, model.BotLoadRunEventBarrier, cfg.stageIndex, commandScheduleDefaultStepID).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("读取命令屏障事件失败: %w", err)
	}
	for _, row := range rows {
		var payload botLoadCommandBarrierPayload
		if err := json.Unmarshal([]byte(row.PayloadJSON), &payload); err != nil {
			continue
		}
		if payload.Source != barrierEventSourceCommand || payload.BarrierKey != cfg.barrierKey || payload.Round != cfg.round {
			continue
		}
		state.expected = maxInt(state.expected, payload.Expected)
		state.arrived = maxInt(state.arrived, payload.Arrived)
		state.releasedNum = maxInt(state.releasedNum, payload.Released)
		state.timedOutNum = maxInt(state.timedOutNum, payload.TimedOut)
		switch payload.State {
		case barrierEventStatePreparing:
			state.hasPreparing = true
		case barrierEventStateDecision:
			state.decidedAt = parseBarrierEventTime(payload.DecidedAt)
			switch payload.Decision {
			case barrierEventDecisionRelease:
				state.decision = barrierEventDecisionRelease
				state.releaseAt = parseBarrierEventTime(payload.ReleaseAt)
			case barrierEventDecisionFail:
				state.decision = barrierEventDecisionFail
				state.failed = true
				state.failReason = payload.Reason
			}
		case barrierEventStateReleaseDispatched:
			state.dispatched = true
		case barrierEventStateReleaseAccepted:
			state.accepted = true
		case barrierEventStateReleased:
			state.released = true
		case barrierEventStateFailed:
			state.failed = true
			state.failReason = payload.Reason
		case barrierEventStateTimedOut:
			for _, botUUID := range payload.AffectedBotUUIDs {
				if botUUID != "" {
					state.timedOutBots[botUUID] = struct{}{}
				}
			}
		case barrierEventStateCancelled:
			state.cancelled = true
		}
	}
	state.timedOutNum = maxInt(state.timedOutNum, len(state.timedOutBots))
	return state, nil
}

func (s *BotLoadExecutionService) loadCommandBarrierAccepted(ctx context.Context, session *model.BotStressSession, expectedBots []model.Bot, cfg commandBarrierConfig) (map[string]struct{}, error) {
	expectedSchedules := make(map[string]string, len(expectedBots))
	for _, bot := range expectedBots {
		scheduleRunID, err := commandBarrierScheduleRunID(session.UUID, cfg.barrierKey, bot.UUID)
		if err != nil {
			return nil, err
		}
		expectedSchedules[bot.UUID] = scheduleRunID
	}
	type checkpointStatusRow struct {
		BotUUID       string
		ScheduleRunID string
		Status        model.BotLoadCommandCheckpointStatus
		RowCount      int
	}
	var rows []checkpointStatusRow
	if err := s.db.WithContext(ctx).Model(&model.BotLoadCommandCheckpoint{}).
		Select("bot_uuid, schedule_run_id, status, COUNT(*) AS row_count").
		Where("run_uuid = ? AND step_id = ?", session.UUID, commandScheduleDefaultStepID).
		Group("bot_uuid, schedule_run_id, status").
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询命令屏障 checkpoint 状态失败: %w", err)
	}
	accepted := make(map[string]struct{}, len(expectedBots))
	for _, row := range rows {
		if expectedSchedules[row.BotUUID] != row.ScheduleRunID || row.RowCount <= 0 {
			continue
		}
		switch row.Status {
		case model.BotLoadCommandCheckpointScheduled, model.BotLoadCommandCheckpointSent,
			model.BotLoadCommandCheckpointFailed, model.BotLoadCommandCheckpointTimedOut:
			accepted[row.BotUUID] = struct{}{}
		}
	}
	return accepted, nil
}

func (s *BotLoadExecutionService) applyConnectedCommandBarrierBots(
	ctx context.Context,
	session *model.BotStressSession,
	basePlan *CommandSchedulePlan,
	cfg commandBarrierConfig,
	expectedBots []model.Bot,
	accepted map[string]struct{},
) error {
	nodeUUIDs, err := s.loadCommandBarrierNodeUUIDs(ctx, expectedBots)
	if err != nil {
		return err
	}
	grouped := make(map[uint][]model.Bot)
	for _, bot := range expectedBots {
		if bot.Status != model.BotStatusConnected || bot.ExecutorNodeID == nil {
			continue
		}
		if _, ok := accepted[bot.UUID]; ok {
			continue
		}
		grouped[*bot.ExecutorNodeID] = append(grouped[*bot.ExecutorNodeID], bot)
	}
	if len(grouped) == 0 {
		return nil
	}
	ordinals := stableBotLoadOrdinals(session.UUID, session.BotCount)
	nodeIDs := make([]uint, 0, len(grouped))
	for nodeID := range grouped {
		nodeIDs = append(nodeIDs, nodeID)
	}
	sort.Slice(nodeIDs, func(i, j int) bool { return nodeIDs[i] < nodeIDs[j] })
	checkpoints := NewBotLoadCommandCheckpointService(s.db)
	for _, nodeID := range nodeIDs {
		nodeUUID := nodeUUIDs[nodeID]
		if nodeUUID == "" {
			slog.Warn("命令屏障找不到执行节点 UUID", "runId", session.ID, "nodeId", nodeID)
			continue
		}
		bots := grouped[nodeID]
		for start := 0; start < len(bots); start += barrierEventAffectedChunkSize {
			end := min(start+barrierEventAffectedChunkSize, len(bots))
			items := make([]*workerpb.ApplyBotCommandScheduleItem, 0, end-start)
			itemByBot := make(map[string]*workerpb.ApplyBotCommandScheduleItem, end-start)
			for _, bot := range bots[start:end] {
				botPlan, err := buildCommandBarrierBotPlan(session, basePlan, cfg, bot, ordinals[bot.UUID])
				if err != nil {
					slog.Warn("构建命令屏障 Apply 计划失败", "runId", session.ID, "botUuid", bot.UUID, "error", err)
					continue
				}
				if err := checkpoints.EnsureOccurrences(ctx, session.ID, session.UUID, bot.UUID,
					commandScheduleDefaultStepID, botPlan.scheduleRunID, botPlan.correlationToken,
					bot.DesiredStateGeneration, botPlan.plan.Occurrences, nil); err != nil {
					slog.Warn("物化命令屏障 checkpoint 失败", "runId", session.ID, "botUuid", bot.UUID, "error", err)
					continue
				}
				item := &workerpb.ApplyBotCommandScheduleItem{
					RunId:                 int64(session.ID),
					RunUuid:               session.UUID,
					BotUuid:               bot.UUID,
					Generation:            bot.DesiredStateGeneration,
					StepId:                commandScheduleDefaultStepID,
					ScheduleRunId:         botPlan.scheduleRunID,
					CorrelationToken:      botPlan.correlationToken,
					StartMode:             "barrier",
					ScheduleStartAtUnixMs: 0,
					BarrierKey:            cfg.barrierKey,
					RunDeadlineUnixMs:     cfg.runDeadline.UnixMilli(),
					JitterSeed:            botPlan.jitterSeed,
					Plan:                  commandSchedulePlanToProto(botPlan.plan),
				}
				items = append(items, item)
				itemByBot[bot.UUID] = item
			}
			if len(items) == 0 {
				continue
			}
			response, err := s.applyBotCommandBarrierChunk(ctx, nodeUUID, items)
			if err != nil {
				slog.Warn("命令屏障 Apply RPC 失败", "runId", session.ID, "nodeUuid", nodeUUID, "error", err)
				continue
			}
			for _, result := range response.Results {
				if result == nil || !strings.EqualFold(result.Disposition, "accepted") {
					continue
				}
				item := itemByBot[result.BotUuid]
				if item == nil || result.ScheduleRunId != item.ScheduleRunId {
					continue
				}
				if err := checkpoints.MarkScheduled(ctx, session.UUID, result.BotUuid,
					commandScheduleDefaultStepID, result.ScheduleRunId); err != nil {
					return fmt.Errorf("回写命令屏障 scheduled 状态失败: %w", err)
				}
			}
		}
	}
	return nil
}

func (s *BotLoadExecutionService) applyBotCommandBarrierChunk(ctx context.Context, nodeUUID string, items []*workerpb.ApplyBotCommandScheduleItem) (*workerpb.ApplyBotCommandSchedulesResponse, error) {
	req := &workerpb.ApplyBotCommandSchedulesRequest{RequestId: uuid.New().String(), Items: items}
	rpcCtx, cancel := context.WithTimeout(ctx, botLoadApplyTimeout)
	defer cancel()
	resp, err := s.dispatcher.ApplyBotCommandSchedules(rpcCtx, nodeUUID, req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, fmt.Errorf("ApplyBotCommandSchedules 空响应")
	}
	return resp, nil
}

func (s *BotLoadExecutionService) decideCommandBarrierRelease(
	ctx context.Context,
	session *model.BotStressSession,
	cfg commandBarrierConfig,
	expectedBots []model.Bot,
	accepted map[string]struct{},
	now time.Time,
	partialDeadline bool,
) error {
	releaseAt := now.Add(botCommandBarrierDecisionDelay)
	counts := commandBarrierCounts{expected: len(expectedBots), arrived: len(accepted)}
	var unprepared []string
	if partialDeadline {
		for _, bot := range expectedBots {
			if _, ok := accepted[bot.UUID]; !ok {
				unprepared = append(unprepared, bot.UUID)
			}
		}
		counts.timedOut = len(unprepared)
	}
	if !releaseAt.Before(cfg.runDeadline) {
		affected := make([]string, 0, len(expectedBots))
		for _, bot := range expectedBots {
			affected = append(affected, bot.UUID)
		}
		counts.timedOut = len(affected)
		return s.writeCommandBarrierDecisionFail(ctx, session, cfg, counts, affected, now)
	}
	return s.writeCommandBarrierReleaseDecision(ctx, session, cfg, counts, unprepared, now, releaseAt)
}

func (s *BotLoadExecutionService) writeCommandBarrierReleaseDecision(
	ctx context.Context,
	session *model.BotStressSession,
	cfg commandBarrierConfig,
	counts commandBarrierCounts,
	unprepared []string,
	decidedAt, releaseAt time.Time,
) error {
	decision := commandBarrierCountsPayload(cfg, counts, barrierEventStateDecision, barrierEventDecisionRelease, decidedAt, releaseAt)
	decision.Decision = barrierEventDecisionRelease
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := appendCommandBarrierEventTx(ctx, tx, session, decision, decidedAt); err != nil {
			return err
		}
		if len(unprepared) == 0 {
			return nil
		}
		return writeCommandBarrierAffectedTx(ctx, tx, session, cfg, counts, barrierEventStateTimedOut,
			botCommandBarrierReasonDeadline, unprepared, decidedAt, &releaseAt, decidedAt)
	})
}

func (s *BotLoadExecutionService) writeCommandBarrierDecisionFail(
	ctx context.Context,
	session *model.BotStressSession,
	cfg commandBarrierConfig,
	counts commandBarrierCounts,
	affected []string,
	now time.Time,
) error {
	decision := commandBarrierCountsPayload(cfg, counts, barrierEventStateDecision, "", now, time.Time{})
	decision.Decision = barrierEventDecisionFail
	decision.Reason = botCommandBarrierReasonReleaseDeadline
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := appendCommandBarrierEventTx(ctx, tx, session, decision, now); err != nil {
			return err
		}
		return writeCommandBarrierAffectedTx(ctx, tx, session, cfg, counts, barrierEventStateTimedOut,
			botCommandBarrierReasonReleaseDeadline, affected, now, nil, now)
	})
}

func (s *BotLoadExecutionService) writeCommandBarrierReleaseFailure(
	ctx context.Context,
	session *model.BotStressSession,
	cfg commandBarrierConfig,
	expectedBots []model.Bot,
	accepted map[string]struct{},
	state *botLoadCommandBarrierState,
	now time.Time,
) error {
	affected := make([]string, 0, len(expectedBots))
	for _, bot := range expectedBots {
		if _, ok := accepted[bot.UUID]; ok {
			affected = append(affected, bot.UUID)
		}
	}
	counts := commandBarrierCounts{expected: len(expectedBots), arrived: len(accepted), timedOut: state.timedOutNum}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		decision := commandBarrierCountsPayload(cfg, counts, barrierEventStateDecision, barrierEventDecisionFail, now, time.Time{})
		decision.Reason = "release_admission_failed"
		if err := appendCommandBarrierEventTx(ctx, tx, session, decision, now); err != nil {
			return err
		}
		payload := commandBarrierCountsPayload(cfg, counts, barrierEventStateFailed, "", state.decidedAt, state.releaseAt)
		payload.Reason = "release_admission_failed"
		payload.AffectedBotUUIDs = affected
		return appendCommandBarrierEventTx(ctx, tx, session, payload, now)
	})
}

func (s *BotLoadExecutionService) dispatchCommandBarrierRelease(
	ctx context.Context,
	session *model.BotStressSession,
	basePlan *CommandSchedulePlan,
	cfg commandBarrierConfig,
	expectedBots []model.Bot,
	accepted map[string]struct{},
	state *botLoadCommandBarrierState,
	now time.Time,
) (bool, error) {
	counts := commandBarrierCounts{
		expected: len(expectedBots),
		arrived:  len(accepted),
		timedOut: state.timedOutNum,
	}
	if !state.dispatched {
		ordinals := stableBotLoadOrdinals(session.UUID, session.BotCount)
		checkpoints := NewBotLoadCommandCheckpointService(s.db)
		for _, bot := range expectedBots {
			if _, ok := accepted[bot.UUID]; !ok {
				continue
			}
			botPlan, err := buildCommandBarrierBotPlan(session, basePlan, cfg, bot, ordinals[bot.UUID])
			if err != nil {
				return false, err
			}
			planned := commandSchedulePlannedTimes(botPlan.plan, state.releaseAt.UnixMilli(), cfg.runDeadline.UnixMilli())
			if err := checkpoints.SetPlannedTimes(ctx, session.UUID, bot.UUID,
				commandScheduleDefaultStepID, botPlan.scheduleRunID, planned); err != nil {
				return false, fmt.Errorf("写入命令屏障 plannedAt 失败: %w", err)
			}
		}
		payload := commandBarrierCountsPayload(cfg, counts, barrierEventStateReleaseDispatched, "", state.decidedAt, state.releaseAt)
		if err := appendCommandBarrierEvent(ctx, s.db, session, payload, now); err != nil {
			return false, err
		}
		state.dispatched = true
	}
	preparedBots := make([]model.Bot, 0, len(accepted))
	for _, bot := range expectedBots {
		if _, ok := accepted[bot.UUID]; ok {
			preparedBots = append(preparedBots, bot)
		}
	}
	nodeUUIDs, err := s.loadCommandBarrierNodeUUIDs(ctx, preparedBots)
	if err != nil {
		return false, err
	}
	grouped := make(map[uint][]model.Bot)
	for _, bot := range preparedBots {
		if bot.ExecutorNodeID == nil {
			continue
		}
		grouped[*bot.ExecutorNodeID] = append(grouped[*bot.ExecutorNodeID], bot)
	}
	nodeIDs := make([]uint, 0, len(grouped))
	for nodeID := range grouped {
		nodeIDs = append(nodeIDs, nodeID)
	}
	sort.Slice(nodeIDs, func(i, j int) bool { return nodeIDs[i] < nodeIDs[j] })
	allAccepted := true
	acceptedIDs := make(map[string]struct{}, len(preparedBots))
	preparedByUUID := make(map[string]struct{}, len(preparedBots))
	for _, bot := range preparedBots {
		preparedByUUID[bot.UUID] = struct{}{}
	}
	for _, nodeID := range nodeIDs {
		nodeUUID := nodeUUIDs[nodeID]
		if nodeUUID == "" {
			allAccepted = false
			continue
		}
		bots := grouped[nodeID]
		for start := 0; start < len(bots); start += barrierEventAffectedChunkSize {
			end := min(start+barrierEventAffectedChunkSize, len(bots))
			items := make([]*workerpb.ReleaseBotCommandScheduleItem, 0, end-start)
			itemByBot := make(map[string]*workerpb.ReleaseBotCommandScheduleItem, end-start)
			for _, bot := range bots[start:end] {
				scheduleRunID, err := commandBarrierScheduleRunID(session.UUID, cfg.barrierKey, bot.UUID)
				if err != nil {
					return false, err
				}
				item := &workerpb.ReleaseBotCommandScheduleItem{
					RunUuid:         session.UUID,
					BotUuid:         bot.UUID,
					Generation:      bot.DesiredStateGeneration,
					StepId:          commandScheduleDefaultStepID,
					ScheduleRunId:   scheduleRunID,
					BarrierKey:      cfg.barrierKey,
					ReleaseAtUnixMs: state.releaseAt.UnixMilli(),
				}
				items = append(items, item)
				itemByBot[bot.UUID] = item
			}
			response, err := s.releaseBotCommandBarrierChunk(ctx, nodeUUID, items)
			if err != nil {
				slog.Warn("命令屏障 Release RPC 失败", "runId", session.ID, "nodeUuid", nodeUUID, "error", err)
				allAccepted = false
				continue
			}
			if len(response.Results) != len(items) {
				allAccepted = false
			}
			for _, result := range response.Results {
				if result == nil || !strings.EqualFold(result.Disposition, "accepted") {
					allAccepted = false
					continue
				}
				item := itemByBot[result.BotUuid]
				if item == nil || result.ScheduleRunId != item.ScheduleRunId {
					allAccepted = false
					continue
				}
				if _, duplicate := acceptedIDs[result.BotUuid]; duplicate {
					allAccepted = false
					continue
				}
				acceptedIDs[result.BotUuid] = struct{}{}
			}
		}
	}
	if len(acceptedIDs) != len(preparedByUUID) {
		allAccepted = false
	}
	if allAccepted && !state.accepted {
		payload := commandBarrierCountsPayload(cfg, counts, barrierEventStateReleaseAccepted, "", state.decidedAt, state.releaseAt)
		if err := appendCommandBarrierEvent(ctx, s.db, session, payload, now); err != nil {
			return false, err
		}
		state.accepted = true
	}
	return allAccepted, nil
}

func (s *BotLoadExecutionService) releaseBotCommandBarrierChunk(ctx context.Context, nodeUUID string, items []*workerpb.ReleaseBotCommandScheduleItem) (*workerpb.ReleaseBotCommandSchedulesResponse, error) {
	req := &workerpb.ReleaseBotCommandSchedulesRequest{RequestId: uuid.New().String(), Items: items}
	rpcCtx, cancel := context.WithTimeout(ctx, botLoadApplyTimeout)
	defer cancel()
	resp, err := s.dispatcher.ReleaseBotCommandSchedules(rpcCtx, nodeUUID, req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, fmt.Errorf("ReleaseBotCommandSchedules 空响应")
	}
	return resp, nil
}

func (s *BotLoadExecutionService) finishCommandBarrierWindow(
	ctx context.Context,
	session *model.BotStressSession,
	cfg commandBarrierConfig,
	expectedBots []model.Bot,
	accepted map[string]struct{},
	state *botLoadCommandBarrierState,
) error {
	released, err := s.loadCommandBarrierReleasedBots(ctx, session, cfg, expectedBots, state.releaseAt)
	if err != nil {
		return err
	}
	timedOut := make([]string, 0, len(expectedBots))
	newTimedOut := make([]string, 0, len(expectedBots))
	for _, bot := range expectedBots {
		if _, ok := released[bot.UUID]; ok {
			continue
		}
		timedOut = append(timedOut, bot.UUID)
		if _, emitted := state.timedOutBots[bot.UUID]; !emitted {
			newTimedOut = append(newTimedOut, bot.UUID)
		}
	}
	counts := commandBarrierCounts{
		expected: len(expectedBots),
		arrived:  len(accepted),
		released: len(released),
		timedOut: maxInt(len(timedOut), len(state.timedOutBots)),
	}
	now := s.clock.Now().UTC()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(newTimedOut) > 0 {
			if err := writeCommandBarrierAffectedTx(ctx, tx, session, cfg, counts, barrierEventStateTimedOut,
				botCommandBarrierReasonReleaseWindow, newTimedOut, state.decidedAt, &state.releaseAt, now); err != nil {
				return err
			}
		}
		payload := commandBarrierCountsPayload(cfg, counts, barrierEventStateReleased, "", state.decidedAt, state.releaseAt)
		return appendCommandBarrierEventTx(ctx, tx, session, payload, now)
	})
}

func (s *BotLoadExecutionService) loadCommandBarrierReleasedBots(
	ctx context.Context,
	session *model.BotStressSession,
	cfg commandBarrierConfig,
	expectedBots []model.Bot,
	releaseAt time.Time,
) (map[string]struct{}, error) {
	expectedSchedules := make(map[string]string, len(expectedBots))
	for _, bot := range expectedBots {
		scheduleRunID, err := commandBarrierScheduleRunID(session.UUID, cfg.barrierKey, bot.UUID)
		if err != nil {
			return nil, err
		}
		expectedSchedules[bot.UUID] = scheduleRunID
	}
	var rows []model.BotLoadCommandCheckpoint
	if err := s.db.WithContext(ctx).
		Where("run_uuid = ? AND step_id = ? AND command_id = ? AND occurrence = ?",
			session.UUID, commandScheduleDefaultStepID, cfg.firstCommandID, cfg.firstOccurrence).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询命令屏障代表 occurrence 失败: %w", err)
	}
	releaseAtMS := releaseAt.UnixMilli()
	windowEndMS := releaseAtMS + cfg.releaseWindowMS
	released := make(map[string]struct{})
	for _, row := range rows {
		if expectedSchedules[row.BotUUID] != row.ScheduleRunID ||
			row.Status != model.BotLoadCommandCheckpointSent || row.SentAtUnixMs == nil {
			continue
		}
		sentAt := *row.SentAtUnixMs
		if sentAt < releaseAtMS || sentAt > windowEndMS {
			continue
		}
		released[row.BotUUID] = struct{}{}
	}
	return released, nil
}

func (s *BotLoadExecutionService) loadCommandBarrierNodeUUIDs(ctx context.Context, bots []model.Bot) (map[uint]string, error) {
	ids := make([]uint, 0)
	seen := make(map[uint]struct{})
	for _, bot := range bots {
		if bot.ExecutorNodeID == nil {
			continue
		}
		if _, ok := seen[*bot.ExecutorNodeID]; ok {
			continue
		}
		seen[*bot.ExecutorNodeID] = struct{}{}
		ids = append(ids, *bot.ExecutorNodeID)
	}
	if len(ids) == 0 {
		return map[uint]string{}, nil
	}
	var nodes []model.Node
	if err := s.db.WithContext(ctx).Select("id", "uuid").Where("id IN ?", ids).Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("查询命令屏障执行节点失败: %w", err)
	}
	result := make(map[uint]string, len(nodes))
	for _, node := range nodes {
		result[node.ID] = node.UUID
	}
	return result, nil
}

func buildCommandBarrierBotPlan(session *model.BotStressSession, basePlan *CommandSchedulePlan, cfg commandBarrierConfig, bot model.Bot, ordinal int) (*commandBarrierBotPlan, error) {
	scheduleRunID, err := commandBarrierScheduleRunID(session.UUID, cfg.barrierKey, bot.UUID)
	if err != nil {
		return nil, err
	}
	correlationToken, err := ComputeScheduleCorrelationToken(scheduleRunID, bot.UUID, commandScheduleDefaultStepID)
	if err != nil {
		return nil, err
	}
	jitterSeed := NewCommandScheduleJitterSeed(scheduleRunID, bot.UUID)
	plan := cloneCommandSchedulePlan(basePlan)
	tplCtx := CommandScheduleTemplateContext{
		BotName:          bot.Name,
		BotOrdinal:       fmt.Sprintf("%d", ordinal),
		CohortKey:        bot.CohortKey,
		RunID:            fmt.Sprintf("%d", session.ID),
		CorrelationToken: correlationToken,
	}
	if err := FinalizeCommandSchedulePlan(plan, scheduleRunID, jitterSeed, commandScheduleDefaultStepID, bot.UUID, tplCtx, nil); err != nil {
		return nil, err
	}
	return &commandBarrierBotPlan{
		scheduleRunID:    scheduleRunID,
		correlationToken: correlationToken,
		jitterSeed:       jitterSeed,
		plan:             plan,
	}, nil
}

func commandBarrierScheduleRunID(sessionUUID, barrierKey, botUUID string) (string, error) {
	namespace, err := uuid.Parse(sessionUUID)
	if err != nil {
		return "", fmt.Errorf("会话 UUID 非法: %w", err)
	}
	name := fmt.Sprintf("command-barrier\x00%d\x00%s\x00%d\x00%s",
		botCommandBarrierStageIndex, barrierKey, botCommandBarrierRound, strings.ToLower(botUUID))
	return uuid.NewSHA1(namespace, []byte(name)).String(), nil
}

func (s *BotLoadExecutionService) cancelCommandBarrier(ctx context.Context, session *model.BotStressSession, reason string) error {
	if s == nil || s.db == nil || session == nil || session.SchemaVersion != 2 || strings.TrimSpace(session.CommandScheduleSnap) == "" {
		return nil
	}
	profile, err := DecodeSessionProfile(session)
	if err != nil || !ProfileHasBarrier(profile) {
		return nil
	}
	s.barrierMu.Lock()
	defer s.barrierMu.Unlock()
	_, first, err := loadCommandBarrierSchedule(session)
	if err != nil {
		return err
	}
	cfg := buildCommandBarrierConfig(session, profile, first)
	expectedBots, err := s.loadCommandBarrierExpectedBots(ctx, session.ID)
	if err != nil {
		return err
	}
	state, err := s.loadCommandBarrierState(ctx, session, cfg)
	if err != nil {
		return err
	}
	if !state.hasPreparing || state.released || state.failed || state.cancelled {
		return nil
	}
	accepted, err := s.loadCommandBarrierAccepted(ctx, session, expectedBots, cfg)
	if err != nil {
		return err
	}
	released := map[string]struct{}{}
	if state.decision == barrierEventDecisionRelease && !state.releaseAt.IsZero() {
		released, err = s.loadCommandBarrierReleasedBots(ctx, session, cfg, expectedBots, state.releaseAt)
		if err != nil {
			return err
		}
	}
	affected := make([]string, 0, len(expectedBots))
	for _, bot := range expectedBots {
		if _, done := released[bot.UUID]; done {
			continue
		}
		if _, timedOut := state.timedOutBots[bot.UUID]; timedOut {
			continue
		}
		affected = append(affected, bot.UUID)
	}
	if len(affected) == 0 {
		return nil
	}
	if reason == "" {
		reason = barrierEventReasonRunStopped
	}
	counts := commandBarrierCounts{
		expected: len(expectedBots),
		arrived:  len(accepted),
		released: len(released),
		timedOut: len(state.timedOutBots),
	}
	now := s.clock.Now().UTC()
	var releaseAt *time.Time
	if state.decision == barrierEventDecisionRelease && !state.releaseAt.IsZero() {
		value := state.releaseAt
		releaseAt = &value
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return writeCommandBarrierAffectedTx(ctx, tx, session, cfg, counts, barrierEventStateCancelled,
			reason, affected, now, releaseAt, now)
	})
}

func commandBarrierCountsPayload(
	cfg commandBarrierConfig,
	counts commandBarrierCounts,
	eventState, decision string,
	decidedAt, releaseAt time.Time,
) botLoadCommandBarrierPayload {
	payload := botLoadCommandBarrierPayload{
		StageIndex:      cfg.stageIndex,
		BarrierKey:      cfg.barrierKey,
		Round:           cfg.round,
		Expected:        counts.expected,
		Arrived:         counts.arrived,
		Released:        counts.released,
		TimedOut:        counts.timedOut,
		Source:          barrierEventSourceCommand,
		PrepareDeadline: formatBarrierEventTime(cfg.prepareDeadline),
		ReleaseWindowMS: cfg.releaseWindowMS,
		FirstCommandID:  cfg.firstCommandID,
		FirstOccurrence: cfg.firstOccurrence,
		State:           eventState,
		Decision:        decision,
	}
	if !decidedAt.IsZero() {
		payload.DecidedAt = formatBarrierEventTime(decidedAt)
	}
	if !releaseAt.IsZero() {
		payload.ReleaseAt = formatBarrierEventTime(releaseAt)
	}
	return payload
}

func writeCommandBarrierAffectedTx(
	ctx context.Context,
	tx *gorm.DB,
	session *model.BotStressSession,
	cfg commandBarrierConfig,
	counts commandBarrierCounts,
	eventState, reason string,
	affected []string,
	decidedAt time.Time,
	releaseAt *time.Time,
	now time.Time,
) error {
	chunks, err := barrierAffectedChunks(affected)
	if err != nil {
		return err
	}
	for _, chunk := range chunks {
		releaseValue := time.Time{}
		if releaseAt != nil {
			releaseValue = *releaseAt
		}
		payload := commandBarrierCountsPayload(cfg, counts, eventState, "", decidedAt, releaseValue)
		payload.Reason = reason
		payload.AffectedBotUUIDs = append([]string(nil), chunk.botUUIDs...)
		index, count := chunk.index, chunk.count
		payload.ChunkIndex = &index
		payload.ChunkCount = &count
		if err := appendCommandBarrierEventTx(ctx, tx, session, payload, now); err != nil {
			return err
		}
	}
	return nil
}

func appendCommandBarrierEvent(
	ctx context.Context,
	db *gorm.DB,
	session *model.BotStressSession,
	payload botLoadCommandBarrierPayload,
	occurredAt time.Time,
) error {
	return appendCommandBarrierEventTx(ctx, db.WithContext(ctx), session, payload, occurredAt)
}

func appendCommandBarrierEventTx(
	ctx context.Context,
	tx *gorm.DB,
	session *model.BotStressSession,
	payload botLoadCommandBarrierPayload,
	occurredAt time.Time,
) error {
	stage := payload.StageIndex
	err := insertBotLoadRunEvent(tx.WithContext(ctx), session.ID, session.UUID, botLoadRunEventRecord{
		Type:       model.BotLoadRunEventBarrier,
		OccurredAt: occurredAt.UTC(),
		StageIndex: &stage,
		StepID:     commandScheduleDefaultStepID,
		Payload:    payload,
	})
	if err != nil {
		return fmt.Errorf("写入命令屏障运行事件失败: %w", err)
	}
	return nil
}
