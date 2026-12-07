package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// BotLoadRetryRequest 是 retry-failed 请求体。
type BotLoadRetryRequest struct {
	RequestID  string   `json:"requestId"`
	BotUUIDs   []string `json:"botUuids,omitempty"`
	ErrorCodes []string `json:"errorCodes,omitempty"`
	FromStepID string   `json:"fromStepId,omitempty"`
}

// BotLoadRetryResult 是 retry-failed 202 响应。
type BotLoadRetryResult struct {
	Requested int                     `json:"requested"`
	Accepted  int                     `json:"accepted"`
	Skipped   int                     `json:"skipped"`
	Errors    []BotLoadRetryItemError `json:"errors"`
}

// BotLoadRetryItemError 描述单个 Bot 被跳过或失败的原因。
type BotLoadRetryItemError struct {
	BotUUID   string `json:"botUuid,omitempty"`
	ErrorCode string `json:"errorCode"`
	Message   string `json:"message"`
}

// ErrBotLoadRetryIdempotent 表示相同 requestId 已处理，应直接返回缓存结果。
var ErrBotLoadRetryIdempotent = errors.New("retry-failed 请求已处理")

const botLoadRetryAuditAction = "bot_load.run.retry_failed"

// RetryFailed 选择失败 Bot，事务内 DesiredStateGeneration+1 且 DesiredState=running，再按节点批量 Apply。
// requestId 经审计幂等：重复调用不重复 generation+1。
func (s *BotLoadExecutionService) RetryFailed(ctx context.Context, sessionID uint, req BotLoadRetryRequest) (*BotLoadRetryResult, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("Bot 负载执行服务未装配")
	}
	requestID := strings.TrimSpace(req.RequestID)
	if requestID == "" {
		return nil, &botLoadValidationError{message: "requestId 不能为空"}
	}
	if _, err := uuid.Parse(requestID); err != nil {
		return nil, &botLoadValidationError{message: "requestId 必须是 UUID"}
	}

	// 审计幂等：同 requestId 已成功处理则直接返回上次结果。
	if cached, ok, err := s.loadRetryIdempotentResult(ctx, sessionID, requestID); err != nil {
		return nil, err
	} else if ok {
		return cached, nil
	}

	session, err := s.loadRetrySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	// V1 仅 running；degraded 待run_state，当前用 status=running 等价。
	if session.Status != model.BotStressSessionRunning {
		return nil, ErrBotLoadInvalidState
	}
	if botLoadStopIntentRecorded(session.LastError) {
		return nil, ErrBotLoadInvalidState
	}

	// desired 变更与分片判定是一个临界区：快照对账若穿插进来，可能先按新代次启动 Bot，
	// 再被过期重试的回写覆盖运行状态。按会话串行后，对账只看到重试前或重试后的完整状态。
	unlockSession := s.lockBotLoadSession(session.UUID)
	defer unlockSession()

	// 首个请求可能正拿着会话锁等待 Worker 回执；同 requestId 的重放此时查不到审计。
	// 进入临界区后必须再查一次，否则会把首次请求已受理的 Bot 误算成零候选回执。
	if cached, ok, err := s.loadRetryIdempotentResult(ctx, sessionID, requestID); err != nil {
		return nil, err
	} else if ok {
		return cached, nil
	}

	candidates, err := s.selectRetryCandidates(ctx, session, req)
	if err != nil {
		return nil, err
	}
	result := &BotLoadRetryResult{Requested: len(candidates), Errors: []BotLoadRetryItemError{}}
	if len(candidates) == 0 {
		// 无失败 Bot 也记审计，保证幂等。
		if err := s.persistRetryAudit(ctx, sessionID, requestID, result, nil); err != nil {
			return nil, err
		}
		return result, nil
	}

	accepted, skipped, itemErrors, err := s.applyRetryCandidates(ctx, session, candidates, strings.TrimSpace(req.FromStepID))
	if err != nil {
		return nil, err
	}
	result.Accepted = accepted
	result.Skipped = skipped
	result.Errors = itemErrors
	if err := s.persistRetryAudit(ctx, sessionID, requestID, result, nil); err != nil {
		return result, err
	}
	return result, nil
}

type botLoadValidationError struct{ message string }

func (e *botLoadValidationError) Error() string { return e.message }

func (s *BotLoadExecutionService) loadRetrySession(ctx context.Context, sessionID uint) (*model.BotStressSession, error) {
	var session model.BotStressSession
	if err := s.db.WithContext(ctx).Preload("Instance").First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrBotStressSessionNotFound
		}
		return nil, fmt.Errorf("查询压测会话失败: %w", err)
	}
	return &session, nil
}

func (s *BotLoadExecutionService) selectRetryCandidates(ctx context.Context, session *model.BotStressSession, req BotLoadRetryRequest) ([]model.Bot, error) {
	query := s.db.WithContext(ctx).Where("stress_session_id = ?", session.ID).
		Where("status IN ?", []model.BotStatus{model.BotStatusError, model.BotStatusDisconnected}).
		Where("desired_state = ? OR desired_state = ''", model.BotDesiredRunning).
		// scenario_completed 是成功跑完后的终态停机，不是失败；无筛选的重试不得把它重新拉活。
		Where("error_code IS NULL OR error_code = '' OR error_code != ?", "scenario_completed")
	if len(req.BotUUIDs) > 0 {
		query = query.Where("uuid IN ?", req.BotUUIDs)
	}
	if len(req.ErrorCodes) > 0 {
		ors := make([]string, 0, len(req.ErrorCodes))
		args := make([]any, 0, len(req.ErrorCodes)*2)
		for _, code := range req.ErrorCodes {
			code = strings.TrimSpace(code)
			if code == "" {
				continue
			}
			// error_code 是 worker 上报的稳定机器码；last_error 保留兼容旧 worker 的文案匹配。
			ors = append(ors, "(error_code = ? OR last_error LIKE ?)")
			args = append(args, code, "%"+code+"%")
		}
		if len(ors) > 0 {
			query = query.Where(strings.Join(ors, " OR "), args...)
		}
	}
	var bots []model.Bot
	if err := query.Order("id ASC").Find(&bots).Error; err != nil {
		return nil, fmt.Errorf("查询失败 Bot 失败: %w", err)
	}
	return bots, nil
}

func (s *BotLoadExecutionService) applyRetryCandidates(ctx context.Context, session *model.BotStressSession, candidates []model.Bot, fromStepID string) (accepted, skipped int, itemErrors []BotLoadRetryItemError, err error) {
	// 过期场景必须先于重试状态变更拦截，并把意图落为 stopped：reconcile 对
	// desired=running 且 runtime 缺失的 Bot 会补发 assignment，仅跳过本接口还不够。
	actionable := make([]model.Bot, 0, len(candidates))
	for index := range candidates {
		bot := candidates[index]
		assignment, buildErr := s.rebuildRunningAssignment(ctx, session, &bot)
		if buildErr != nil {
			return 0, 0, nil, buildErr
		}
		if retryAssignmentExpired(assignment, s.nowUnixMilli()) {
			// 不递增代次：这不是重试下发，而是把已经不可能再执行的场景收敛为停止意图。
			// 代次条件避免覆盖并发的新 desired 写入；并发赢时本 Bot 仍按过期跳过本次重试。
			if err := s.db.WithContext(ctx).Model(&model.Bot{}).
				Where("id = ? AND desired_state_generation = ?", bot.ID, bot.DesiredStateGeneration).
				Updates(retryScenarioExpiredUpdates(bot.DesiredStateGeneration)).Error; err != nil {
				return 0, 0, nil, fmt.Errorf("标记过期重试 Bot 停止意图失败: %w", err)
			}
			skipped++
			itemErrors = append(itemErrors, BotLoadRetryItemError{
				BotUUID: bot.UUID, ErrorCode: "scenario_expired", Message: "场景运行截止时间已过",
			})
			continue
		}
		actionable = append(actionable, bot)
	}

	// 事务会先把候选置为 pending 并清空错误；若分片等待期间场景过期，必须能恢复这些原失败事实。
	originalByID := make(map[uint]model.Bot, len(actionable))
	for _, bot := range actionable {
		originalByID[bot.ID] = bot
	}

	// 事务内 bump generation、清 last_error、desired=running。
	bumped := make([]model.Bot, 0, len(actionable))
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for index := range actionable {
			bot := actionable[index]
			updates := map[string]any{
				"desired_state":            model.BotDesiredRunning,
				"desired_state_generation": gorm.Expr("desired_state_generation + 1"),
				"last_error":               "",
				"error_code":               "",
				"status":                   model.BotStatusPending,
			}
			result := tx.Model(&model.Bot{}).
				Where("id = ? AND stress_session_id = ? AND desired_state_generation = ?", bot.ID, session.ID, bot.DesiredStateGeneration).
				Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				skipped++
				itemErrors = append(itemErrors, BotLoadRetryItemError{
					BotUUID: bot.UUID, ErrorCode: "concurrent_update", Message: "Bot 已被并发更新，跳过",
				})
				continue
			}
			var reloaded model.Bot
			if err := tx.First(&reloaded, bot.ID).Error; err != nil {
				return err
			}
			bumped = append(bumped, reloaded)
		}
		return nil
	})
	if err != nil {
		return 0, 0, nil, fmt.Errorf("更新 retry-failed desired 失败: %w", err)
	}

	// 按执行节点分组 Apply。
	groups := groupBotsByExecutor(bumped)
	for nodeID, bots := range groups {
		nodeUUID, nodeErr := s.lookupNodeUUID(ctx, nodeID)
		if nodeErr != nil || nodeUUID == "" {
			// 首版：原节点不可用时尝试 resolver 重分配；失败则记 error。
			for _, bot := range bots {
				skipped++
				itemErrors = append(itemErrors, BotLoadRetryItemError{
					BotUUID: bot.UUID, ErrorCode: "executor_unavailable",
					Message: "原执行节点不可用，暂未重新分配",
				})
			}
			continue
		}
		items, applyErr := s.dispatchRetryBots(ctx, session, nodeUUID, bots, fromStepID)
		if applyErr != nil {
			for _, bot := range bots {
				skipped++
				itemErrors = append(itemErrors, BotLoadRetryItemError{
					BotUUID: bot.UUID, ErrorCode: "dispatch_failed", Message: applyErr.Error(),
				})
			}
			continue
		}
		for _, item := range items {
			if item.accepted {
				accepted++
			} else {
				skipped++
				errorCode := item.errorCode
				if errorCode == "" {
					errorCode = "apply_rejected"
				}
				message := item.lastErr
				if errorCode == "scenario_expired" {
					// 代次只能单调前进，不能回滚：reconcile 可能已经按新代次同步过。
					// 停止意图与原失败事实必须同事务提交；否则请求在两次写入间取消时，
					// Bot 会停留在 pending 且丢失原失败原因。补偿写入脱离请求取消：
					// 若沿用请求上下文，取消连同事务一起回滚，对账又会把过期场景重新下发。
					// 恢复仍带 pending/空错误条件，
					// 避免覆盖 Worker 或对账刚刚上报的新运行状态。
					if err := s.db.WithContext(context.WithoutCancel(ctx)).Transaction(func(tx *gorm.DB) error {
						if err := tx.Model(&model.Bot{}).
							Where("id = ? AND desired_state_generation = ?", item.bot.ID, item.bot.DesiredStateGeneration).
							Updates(retryScenarioExpiredUpdates(item.bot.DesiredStateGeneration)).Error; err != nil {
							return fmt.Errorf("标记停止意图失败: %w", err)
						}
						original, ok := originalByID[item.bot.ID]
						if !ok {
							return nil
						}
						restore := map[string]any{"status": original.Status, "last_error": original.LastError, "error_code": original.ErrorCode}
						if err := tx.Model(&model.Bot{}).
							Where("id = ? AND desired_state_generation = ? AND status = ? AND (last_error = '' OR last_error IS NULL) AND (error_code = '' OR error_code IS NULL)", item.bot.ID, item.bot.DesiredStateGeneration, model.BotStatusPending).
							Updates(restore).Error; err != nil {
							return fmt.Errorf("恢复原失败状态失败: %w", err)
						}
						return nil
					}); err != nil {
						message += "；" + err.Error()
					}
				}
				itemErrors = append(itemErrors, BotLoadRetryItemError{
					BotUUID: item.bot.UUID, ErrorCode: errorCode, Message: message,
				})
			}
		}
	}
	return accepted, skipped, itemErrors, nil
}

func groupBotsByExecutor(bots []model.Bot) map[uint][]model.Bot {
	groups := make(map[uint][]model.Bot)
	for _, bot := range bots {
		var nodeID uint
		if bot.ExecutorNodeID != nil {
			nodeID = *bot.ExecutorNodeID
		}
		groups[nodeID] = append(groups[nodeID], bot)
	}
	return groups
}

func (s *BotLoadExecutionService) lookupNodeUUID(ctx context.Context, nodeID uint) (string, error) {
	if nodeID == 0 {
		return "", nil
	}
	var node model.Node
	if err := s.db.WithContext(ctx).Select("id", "uuid").First(&node, nodeID).Error; err != nil {
		return "", err
	}
	return node.UUID, nil
}

func (s *BotLoadExecutionService) dispatchRetryBots(ctx context.Context, session *model.BotStressSession, nodeUUID string, bots []model.Bot, fromStepID string) ([]botLoadDispatchItem, error) {
	// Worker 对单个 ApplyBotBatch 有 assignments 上限（目前 50）。超过就整批被拒（InvalidArgument），
	// 重试反而全部不生效——而候选在此之前已经被置为 pending，下一次重试又只挑 error/disconnected，
	// 于是一批 >50 的失败 Bot 会卡在 pending 上无法靠重试拉回。这里按上限切片、逐片下发。
	const maxAssignmentBatch = 50
	items := make([]botLoadDispatchItem, 0, len(bots))
	for start := 0; start < len(bots); start += maxAssignmentBatch {
		end := start + maxAssignmentBatch
		if end > len(bots) {
			end = len(bots)
		}
		chunkItems, err := s.dispatchRetryBotChunk(ctx, session, nodeUUID, bots[start:end], fromStepID)
		if err != nil {
			return nil, err
		}
		items = append(items, chunkItems...)
	}
	return items, nil
}

func (s *BotLoadExecutionService) dispatchRetryBotChunk(ctx context.Context, session *model.BotStressSession, nodeUUID string, bots []model.Bot, fromStepID string) ([]botLoadDispatchItem, error) {
	assignments := make([]*workerpb.BotAssignment, 0, len(bots))
	assignmentBots := make([]model.Bot, 0, len(bots))
	items := make([]botLoadDispatchItem, 0, len(bots))
	for index := range bots {
		bot := &bots[index]
		assignment, err := s.rebuildRunningAssignment(ctx, session, bot)
		if err != nil {
			return nil, err
		}
		// Apply 按 50 个分片串行等待 Worker 回执；前序分片可能把后序 Bot 拖过场景截止时间。
		// 因此每个分片真正下发前必须重查，不能只依赖事务开始前的预过滤。
		if retryAssignmentExpired(assignment, s.nowUnixMilli()) {
			items = append(items, botLoadDispatchItem{
				bot: *bot, accepted: false, errorCode: "scenario_expired", lastErr: "场景运行截止时间已过",
			})
			continue
		}
		if fromStepID != "" {
			assignment.ResumeStepId = fromStepID
		} else if bot.CurrentStepID != "" {
			assignment.ResumeStepId = bot.CurrentStepID
		}
		// retry 立即连接，不等待原 connectNotBefore。
		assignment.ConnectNotBeforeUnixMs = s.nowUnixMilli()
		assignments = append(assignments, assignment)
		assignmentBots = append(assignmentBots, *bot)
	}
	if len(assignments) == 0 {
		return items, nil
	}
	raw, err := json.Marshal(assignments)
	if err != nil {
		return nil, fmt.Errorf("序列化重试 Bot 分配摘要失败: %w", err)
	}
	identity := fmt.Sprintf("retry|%s|%s|%s", session.UUID, nodeUUID, stableBotLoadDigest(string(raw)))
	request := &workerpb.ApplyBotBatchRequest{
		BatchId:        stableBotLoadUUID(identity),
		IdempotencyKey: "bot-load-retry-" + stableBotLoadDigest(identity),
		Assignments:    assignments,
	}
	response, rpcErr := s.applyBotLoadBatch(ctx, nodeUUID, request)
	return append(items, normalizeBotLoadDispatchItems(assignmentBots, request, response, rpcErr)...), nil
}

func (s *BotLoadExecutionService) nowUnixMilli() int64 {
	return s.clock.Now().UTC().UnixMilli()
}

func retryScenarioExpiredUpdates(generation int64) map[string]any {
	// 只落停止意图，不改写当前 status/error：过期跳过重试并没有产生一次新的执行结果，
	// 原失败原因仍是排障事实；同时 status 保持非 stopped，停止会话时会继续向 Worker
	// 发移除，未退出的运行时不会隐形占用容量。
	return map[string]any{
		"desired_state":            model.BotDesiredStopped,
		"desired_state_generation": generation,
	}
}

func retryAssignmentExpired(assignment *workerpb.BotAssignment, nowMS int64) bool {
	if assignment == nil || assignment.ScenarioJson == "" {
		return false
	}
	var envelope struct {
		RunDeadlineUnixMS int64 `json:"runDeadlineUnixMs"`
	}
	if json.Unmarshal([]byte(assignment.ScenarioJson), &envelope) != nil {
		return false
	}
	return envelope.RunDeadlineUnixMS > 0 && nowMS >= envelope.RunDeadlineUnixMS
}

func (s *BotLoadExecutionService) loadRetryIdempotentResult(ctx context.Context, sessionID uint, requestID string) (*BotLoadRetryResult, bool, error) {
	// 这里必须只认**带 result 的**审计记录。
	//
	// handler 在 service 之后还会用同一 action/target/requestId 再写一条审计，那条只有
	// requestId 与 count、没有 result。此前按 id DESC 取最新，于是第二次相同 requestId
	// 命中 handler 那条，detail 解出零值 Result（且 unmarshal 成功、不报错），
	// 调用方拿到全 0 的「幂等回执」——看起来像什么都没做，实际第一次已经下发过。
	var log model.AuditLog
	err := s.db.WithContext(ctx).
		Where("action = ? AND target_type = ? AND target_id = ? AND failed = ?",
			botLoadRetryAuditAction, "bot_load_run", fmt.Sprintf("%d", sessionID), false).
		Where("detail LIKE ?", "%\"requestId\":\""+requestID+"\"%").
		// 只要 service 写的那条：它的 detail 里带 "result" 键。
		Where("detail LIKE ?", "%\"result\"%").
		Order("id DESC").
		First(&log).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("查询 retry-failed 幂等审计失败: %w", err)
	}
	var full struct {
		RequestID string             `json:"requestId"`
		Result    BotLoadRetryResult `json:"result"`
	}
	if json.Unmarshal([]byte(log.Detail), &full) == nil {
		return &full.Result, true, nil
	}
	return &BotLoadRetryResult{}, true, nil
}

func (s *BotLoadExecutionService) persistRetryAudit(ctx context.Context, sessionID uint, requestID string, result *BotLoadRetryResult, opErr error) error {
	detail, err := json.Marshal(map[string]any{
		"requestId": requestID,
		"result":    result,
	})
	if err != nil {
		return fmt.Errorf("序列化 Bot 重试审计详情失败: %w", err)
	}
	errMessage := ""
	if opErr != nil {
		errMessage = opErr.Error()
	}
	log := model.AuditLog{
		UserID:     0,
		Action:     botLoadRetryAuditAction,
		TargetType: "bot_load_run",
		TargetID:   fmt.Sprintf("%d", sessionID),
		Detail:     string(detail),
		IP:         "",
		Failed:     opErr != nil,
		Error:      errMessage,
	}
	return s.db.WithContext(ctx).Create(&log).Error
}
