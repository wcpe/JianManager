package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// botLoadCoordinatorTickInterval 是协调器推进阶段与自动收束的默认节拍。
const botLoadCoordinatorTickInterval = time.Second

// botLoadCoordinatorStopRetryInterval 是停止中会话仍未收敛时重发停止意图的最小间隔。
const botLoadCoordinatorStopRetryInterval = 20 * time.Second

// BotLoadRunCoordinator 是 V2 运行的后台推进器：
// 负责阶段推进、场景自然结束/时长到期/safety 的自动收束、停止收敛与终态判定落库。
type BotLoadRunCoordinator struct {
	mu      sync.Mutex
	active  map[uint]context.CancelFunc
	intents *BotLoadRunIntentService
	db      *gorm.DB

	execution *BotLoadExecutionService
	clock     BotLoadClock

	runMu   sync.Mutex
	runCtx  context.Context
	runStop context.CancelFunc
	wg      sync.WaitGroup

	tickMu   sync.Mutex
	lastSync map[uint]time.Time
}

// NewBotLoadRunCoordinator 创建协调器。
func NewBotLoadRunCoordinator(intents *BotLoadRunIntentService) *BotLoadRunCoordinator {
	var db *gorm.DB
	if intents != nil {
		db = intents.db
	}
	return &BotLoadRunCoordinator{
		active:   make(map[uint]context.CancelFunc),
		intents:  intents,
		db:       db,
		clock:    normalizeBotLoadClock(nil),
		lastSync: make(map[uint]time.Time),
	}
}

// SetExecution 注入执行服务，供自动收束与停止收敛调用。
func (c *BotLoadRunCoordinator) SetExecution(execution *BotLoadExecutionService) {
	if c == nil {
		return
	}
	c.execution = execution
}

// SetClock 注入时钟（测试用）。
func (c *BotLoadRunCoordinator) SetClock(clock BotLoadClock) {
	if c == nil {
		return
	}
	c.clock = normalizeBotLoadClock(clock)
}

// Start 启动后台协调循环；重复调用幂等。
func (c *BotLoadRunCoordinator) Start() {
	if c == nil || c.db == nil {
		return
	}
	c.runMu.Lock()
	defer c.runMu.Unlock()
	if c.runCtx != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.runCtx, c.runStop = ctx, cancel
	c.wg.Add(1)
	go c.loop(ctx)
}

// Stop 停止后台协调循环并等待退出。
func (c *BotLoadRunCoordinator) Stop() {
	if c == nil {
		return
	}
	c.runMu.Lock()
	cancel := c.runStop
	c.runStop = nil
	c.runCtx = nil
	c.runMu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.wg.Wait()
}

func (c *BotLoadRunCoordinator) loop(ctx context.Context) {
	defer c.wg.Done()
	// 启动即扫描一轮，承担 CP 重启后的非终态恢复。
	c.BackfillTerminalSessions(ctx)
	c.TickOnce(ctx)
	ticker := time.NewTicker(botLoadCoordinatorTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.TickOnce(ctx)
		}
	}
}

// BackfillTerminalSessions 修复历史上已进入终态但 verdict 仍为 pending 或缺少
// report-ready 的 V2 会话；按会话逐条补齐，失败不影响其他会话。
func (c *BotLoadRunCoordinator) BackfillTerminalSessions(ctx context.Context) {
	if c == nil || c.db == nil {
		return
	}
	var sessions []model.BotStressSession
	err := c.db.WithContext(ctx).
		Where("schema_version = ? AND run_state IN ?", 2, []model.BotLoadRunState{
			model.BotLoadRunCompleted, model.BotLoadRunFailed, model.BotLoadRunCancelled,
		}).
		Order("id ASC").
		Find(&sessions).Error
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Warn("Bot 负载终态回填扫描失败", "error", err)
		}
		return
	}
	for i := range sessions {
		if ctx.Err() != nil {
			return
		}
		sess := &sessions[i]
		pendingVerdict := sess.Verdict == nil || *sess.Verdict == "" || *sess.Verdict == model.BotLoadVerdictPending
		if pendingVerdict {
			opts := botLoadFinalizeOptions{}
			if sess.RunState != nil {
				switch *sess.RunState {
				case model.BotLoadRunCancelled:
					opts.Aborted = true
				case model.BotLoadRunFailed:
					opts.ForceFailed = true
				default:
					if botLoadStopIsManual(sess.LastError) {
						opts.Aborted = true
					}
				}
			}
			if _, err := FinalizeBotLoadRun(ctx, c.db, c.intents, sess.ID, opts); err != nil {
				slog.Warn("Bot 负载终态回填判定失败", "runId", sess.ID, "error", err)
				continue
			}
		}
		if err := persistReportReadyRunEvent(ctx, c.db, sess.ID); err != nil {
			slog.Debug("Bot 负载终态回填 report-ready 失败", "runId", sess.ID, "error", err)
		}
	}
}

// TickOnce 推进一轮所有非终态 V2 会话（测试可直接调用）。
func (c *BotLoadRunCoordinator) TickOnce(ctx context.Context) {
	if c == nil || c.db == nil {
		return
	}
	c.tickMu.Lock()
	defer c.tickMu.Unlock()
	var sessions []model.BotStressSession
	err := c.db.WithContext(ctx).
		Where("schema_version = ? AND run_state IN ?", 2, []model.BotLoadRunState{
			model.BotLoadRunStarting, model.BotLoadRunRunning, model.BotLoadRunDegraded,
			model.BotLoadRunStopping, model.BotLoadRunCancelling,
		}).
		Order("id ASC").
		Find(&sessions).Error
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Warn("Bot 负载协调器扫描非终态会话失败", "error", err)
		}
		return
	}
	for i := range sessions {
		if ctx.Err() != nil {
			return
		}
		c.tickSession(ctx, &sessions[i])
	}
}

func (c *BotLoadRunCoordinator) tickSession(ctx context.Context, sess *model.BotStressSession) {
	if sess == nil || sess.RunState == nil {
		return
	}
	switch *sess.RunState {
	case model.BotLoadRunStopping, model.BotLoadRunCancelling:
		c.tickStopping(ctx, sess)
	case model.BotLoadRunStarting, model.BotLoadRunRunning, model.BotLoadRunDegraded:
		c.tickActive(ctx, sess)
	}
}

// tickStopping 在 Bot 全部停止后推进终态；未收敛时按节流刷新快照或重发停止。
func (c *BotLoadRunCoordinator) tickStopping(ctx context.Context, sess *model.BotStressSession) {
	remaining, err := c.countRemainingBots(ctx, sess.ID)
	if err != nil {
		slog.Debug("Bot 负载协调器统计剩余 Bot 失败", "runId", sess.ID, "error", err)
		return
	}
	if remaining == 0 {
		if c.execution != nil {
			if err := c.execution.FinishStopped(ctx, sess.ID); err != nil {
				slog.Warn("Bot 负载协调器推进终态失败", "runId", sess.ID, "error", err)
			}
		}
		return
	}
	now := c.clock.Now().UTC()
	last := c.lastSync[sess.ID]
	if now.Sub(last) < botLoadCoordinatorStopRetryInterval {
		return
	}
	c.lastSync[sess.ID] = now
	if c.execution == nil {
		return
	}
	if err := c.execution.refreshStopRuntimeSnapshots(ctx, sess.ID); err != nil {
		slog.Debug("Bot 负载停止收敛刷新快照失败", "runId", sess.ID, "error", err)
	}
	if remaining, err = c.countRemainingBots(ctx, sess.ID); err == nil && remaining == 0 {
		if err := c.execution.FinishStopped(ctx, sess.ID); err != nil {
			slog.Warn("Bot 负载协调器推进终态失败", "runId", sess.ID, "error", err)
		}
		return
	}
	// 停止意图已记录但仍有 Bot 未停：重发一次停止派发，避免单次 RPC 丢失导致永久悬挂。
	if _, err := c.execution.Stop(ctx, sess.ID, "auto:reconcile_stop"); err != nil {
		slog.Debug("Bot 负载停止重发失败", "runId", sess.ID, "error", err)
	}
}

// tickActive 推进运行中的阶段与自动收束条件。
func (c *BotLoadRunCoordinator) tickActive(ctx context.Context, sess *model.BotStressSession) {
	if sess.StartedAt == nil {
		// starting 尚未物化 started_at，下一拍再看。
		return
	}
	now := c.clock.Now().UTC()
	startedAt := sess.StartedAt.UTC()
	elapsed := now.Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	profile, err := DecodeSessionProfile(sess)
	if err != nil || profile == nil {
		profile = defaultFinalizeProfile(sess.BotCount)
	}
	stageIndex := 0
	if sess.CurrentStage != nil && *sess.CurrentStage >= 0 {
		stageIndex = *sess.CurrentStage
	}

	// 1) 场景自然结束：所有 Bot 都上报了场景完成事件后自动收束。
	if completedBots, failedBots, err := c.scenarioCompletionCounts(ctx, sess.ID); err == nil {
		botTotal, totalErr := c.countSessionBots(ctx, sess.ID)
		if totalErr == nil && botTotal > 0 {
			if failedBots > 0 {
				c.requestAutoStop(ctx, sess, "auto:scenario_failed")
				return
			}
			if completedBots >= botTotal {
				c.requestAutoStop(ctx, sess, "auto:scenario_completed")
				return
			}
		}
	}

	// 2) safety 阈值连续超标：走 stopping + aborted。
	if triggered, err := c.safetyStopTriggered(ctx, sess); err == nil && triggered {
		if err := c.recordSafetyStopEvent(ctx, sess, "event_loop_p95"); err != nil {
			slog.Debug("写入 safety-stop 事件失败", "runId", sess.ID, "error", err)
		}
		c.requestAutoStop(ctx, sess, "auto:safety_stop")
		return
	}

	// 3) 通用命令计划 spike barrier：未收束前阻塞普通时长收束。
	if c.execution != nil {
		status, err := c.execution.advanceCommandBarrier(ctx, sess)
		if err != nil {
			slog.Warn("Bot 负载命令屏障推进失败", "runId", sess.ID, "error", err)
		} else if status.Failed {
			c.requestAutoStop(ctx, sess, "auto:barrier_failed")
			return
		} else if status.Active {
			return
		}
	}

	// 4) 阶段推进与时长到期。
	switch profile.Type {
	case "step":
		nextStage, done := stepStageAt(profile, startedAt, now)
		if nextStage != stageIndex && nextStage >= 0 {
			c.updateStage(ctx, sess, nextStage, profile)
		}
		if done {
			c.requestAutoStop(ctx, sess, "auto:duration_elapsed")
		}
	case "spike":
		total := time.Duration(profile.Spike.ConnectWindowSeconds+60+profile.Spike.HoldSeconds) * time.Second
		if elapsed >= total {
			c.requestAutoStop(ctx, sess, "auto:duration_elapsed")
		}
	default:
		duration := time.Duration(profile.Stable.DurationSeconds) * time.Second
		if duration <= 0 {
			duration = 60 * time.Second
		}
		if elapsed >= duration {
			c.requestAutoStop(ctx, sess, "auto:duration_elapsed")
		}
	}
}

func (c *BotLoadRunCoordinator) requestAutoStop(ctx context.Context, sess *model.BotStressSession, reason string) {
	if c.execution == nil {
		return
	}
	if _, err := c.execution.Stop(ctx, sess.ID, reason); err != nil {
		slog.Warn("Bot 负载自动收束请求停止失败", "runId", sess.ID, "reason", reason, "error", err)
	}
}

func (c *BotLoadRunCoordinator) countSessionBots(ctx context.Context, sessionID uint) (int, error) {
	var count int64
	if err := c.db.WithContext(ctx).Model(&model.Bot{}).Where("stress_session_id = ?", sessionID).Count(&count).Error; err != nil {
		return 0, err
	}
	return int(count), nil
}

func (c *BotLoadRunCoordinator) countRemainingBots(ctx context.Context, sessionID uint) (int, error) {
	var count int64
	if err := c.db.WithContext(ctx).Model(&model.Bot{}).
		Where("stress_session_id = ? AND status <> ?", sessionID, model.BotStatusStopped).
		Count(&count).Error; err != nil {
		return 0, err
	}
	return int(count), nil
}

// scenarioCompletionCounts 统计已上报场景完成事件的 Bot 数与失败数。
func (c *BotLoadRunCoordinator) scenarioCompletionCounts(ctx context.Context, sessionID uint) (completed int, failed int, err error) {
	type row struct {
		BotUUID     *string
		PayloadJSON string
	}
	var rows []row
	if err := c.db.WithContext(ctx).Model(&model.BotLoadRunEvent{}).
		Select("bot_uuid, payload_json").
		Where("stress_session_id = ? AND type = ? AND step_id = ?", sessionID, model.BotLoadRunEventScenarioAction, ScenarioCompleteStepID).
		Find(&rows).Error; err != nil {
		return 0, 0, err
	}
	seen := make(map[string]struct{}, len(rows))
	for _, item := range rows {
		key := ""
		if item.BotUUID != nil {
			key = *item.BotUUID
		}
		if key != "" {
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
		}
		var payload struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal([]byte(item.PayloadJSON), &payload)
		completed++
		if payload.Status == "failed" || payload.Status == "timed_out" {
			failed++
		}
	}
	return completed, failed, nil
}

func (c *BotLoadRunCoordinator) safetyStopTriggered(ctx context.Context, sess *model.BotStressSession) (bool, error) {
	thresholds, err := DecodeSessionThresholds(sess)
	if err != nil || thresholds == nil || thresholds.Safety == nil {
		return false, nil
	}
	limit := thresholds.Safety.SustainSeconds/5 + 3
	if limit < 3 {
		limit = 3
	}
	var samples []model.BotLoadMetricSample
	if err := c.db.WithContext(ctx).Where("stress_session_id = ?", sess.ID).
		Order("sampled_at DESC").Limit(limit).Find(&samples).Error; err != nil {
		return false, err
	}
	if len(samples) == 0 {
		return false, nil
	}
	for left, right := 0, len(samples)-1; left < right; left, right = left+1, right-1 {
		samples[left], samples[right] = samples[right], samples[left]
	}
	win := BotLoadMetricWindow{HasSafety: true}
	applySafetyWindowToFinalize(&win, thresholds, samples)
	return win.SafetySustainMet, nil
}

func (c *BotLoadRunCoordinator) recordSafetyStopEvent(ctx context.Context, sess *model.BotStressSession, metric string) error {
	if c.db == nil {
		return nil
	}
	return insertBotLoadRunEvent(c.db.WithContext(ctx), sess.ID, sess.UUID, botLoadRunEventRecord{
		Type:       model.BotLoadRunEventSafetyStop,
		OccurredAt: c.clock.Now().UTC(),
		Payload:    map[string]any{"reason": "safety_threshold_exceeded", "metric": metric},
	})
}

func (c *BotLoadRunCoordinator) updateStage(ctx context.Context, sess *model.BotStressSession, stageIndex int, profile *BotLoadProfile) {
	stage := stageIndex
	target := 0
	if plan, err := PlanLoadProfile(profile, c.clock.Now().UTC()); err == nil && stageIndex >= 0 && stageIndex < len(plan.Stages) {
		target = plan.Stages[stageIndex].TargetBots
	}
	if err := c.db.WithContext(ctx).Model(&model.BotStressSession{}).Where("id = ?", sess.ID).
		Updates(map[string]any{"current_stage": stageIndex, "updated_at": c.clock.Now().UTC()}).Error; err != nil {
		slog.Debug("更新 Bot 负载阶段失败", "runId", sess.ID, "stage", stageIndex, "error", err)
		return
	}
	sess.CurrentStage = &stage
	if err := insertBotLoadRunEvent(c.db.WithContext(ctx), sess.ID, sess.UUID, botLoadRunEventRecord{
		Type:       model.BotLoadRunEventStage,
		OccurredAt: c.clock.Now().UTC(),
		StageIndex: &stage,
		Payload:    map[string]any{"stageIndex": stage, "targetBots": target, "state": "running"},
	}); err != nil {
		slog.Debug("写入 Bot 负载阶段事件失败", "runId", sess.ID, "stage", stageIndex, "error", err)
	}
}

// stepStageAt 按 step profile 的 hold+宽限窗口推算当前阶段与是否全部结束。
func stepStageAt(profile *BotLoadProfile, startedAt, now time.Time) (stage int, done bool) {
	if profile == nil || profile.Step == nil || len(profile.Step.Stages) == 0 {
		return 0, true
	}
	elapsed := now.Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	cursor := time.Duration(0)
	for idx, item := range profile.Step.Stages {
		span := time.Duration(item.HoldSeconds+60) * time.Second
		if elapsed < cursor+span {
			return idx, false
		}
		cursor += span
	}
	return len(profile.Step.Stages) - 1, true
}

// RegisterStarting 登记 starting 运行；重复 start 返回错误。
func (c *BotLoadRunCoordinator) RegisterStarting(sessionID uint) (context.Context, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.active[sessionID]; ok {
		return nil, fmt.Errorf("%w: 运行已在协调器中", ErrBotLoadInvalidState)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.active[sessionID] = cancel
	return ctx, nil
}

// Unregister 移除登记（终态或失败时调用）。
func (c *BotLoadRunCoordinator) Unregister(sessionID uint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cancel, ok := c.active[sessionID]; ok {
		cancel()
		delete(c.active, sessionID)
	}
	delete(c.lastSync, sessionID)
}

// Cancel 取消登记中的运行上下文。
func (c *BotLoadRunCoordinator) Cancel(sessionID uint) {
	c.Unregister(sessionID)
}

// IsActive 是否已登记。
func (c *BotLoadRunCoordinator) IsActive(sessionID uint) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.active[sessionID]
	return ok
}

// ActiveCount 当前登记数（测试/诊断）。
func (c *BotLoadRunCoordinator) ActiveCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.active)
}

// RequestStop 对 V2 会话发 stop intent 并取消协调器上下文。
func (c *BotLoadRunCoordinator) RequestStop(ctx context.Context, sessionID uint, reason string) error {
	if c.intents == nil {
		return fmt.Errorf("意图服务未配置")
	}
	if _, err := c.intents.AcceptStop(ctx, sessionID, reason); err != nil {
		return err
	}
	c.Cancel(sessionID)
	return nil
}

// RequestCancel 对 V2 会话发 cancel intent 并取消协调器上下文。
func (c *BotLoadRunCoordinator) RequestCancel(ctx context.Context, sessionID uint, reason string) error {
	if c.intents == nil {
		return fmt.Errorf("意图服务未配置")
	}
	if _, err := c.intents.AcceptCancel(ctx, sessionID, reason); err != nil {
		return err
	}
	c.Cancel(sessionID)
	return nil
}
