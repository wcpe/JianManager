package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// 分片感知的批次与单 bot 操作。这些方法的语义与 Manager 对应方法一致，
// 只是在多片场景下先做归属切分，再分别下发并合并结果。

// shardCallCtx 为分片内部的下发派生一个短超时 ctx，脱离调用方 ctx 的生命周期。
//
// 分片下游的 RPC 是「已接受的工作」，其完成不应随上游连接断开而中断。
//
// 超时取各片 Manager 自身的 requestTimeout（默认 10s）+ 余量，保证单片内的真实
// 超时语义仍由 Manager 自己判定，此处只兜底防止永久挂起。
func (s *ShardedManager) shardCallCtx(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil || parent.Err() != nil {
		// 调用方已取消/无 ctx：仍要给下游一个可用的完整窗口。
		return context.WithTimeout(context.Background(), shardCallTimeout)
	}
	return context.WithTimeout(context.WithoutCancel(parent), shardCallTimeout)
}

// shardCallTimeout 分片级下发的兜底超时。
const shardCallTimeout = 30 * time.Second

// ApplyBotBatch 按各片剩余容量切分 configs，分别下发后合并回执。
//
// 合并规则：保持调用方传入的顺序（CP 侧按 assignments 顺序读取 results）。
// 每片的回执按其收到的 configs 顺序拼接，最终按原下标回填。
func (s *ShardedManager) ApplyBotBatch(ctx context.Context, requestID, batchID, idempotencyKey string, configs []BotConfig) (*BotWorkerEvent, error) {
	s.runtimeGate.RLock()
	defer s.runtimeGate.RUnlock()
	// 要容量之前先给未就绪分片一次惰性自愈机会（带退避）。
	// 动机（issue #102）：分片曾因运行时未部署而启动失败，此后没有 Ready 片，
	// 一切创建都报「分片容量不足」，运维补齐 mcbot 后也只能重启整个 worker 才恢复。
	// 这里把「真的要 Bot」的入口当成重试触发点：健康路径上零副作用（就绪片直接跳过）。
	s.recoverUnreadyShards(ctx, "apply-batch")
	if len(s.shards) == 1 {
		event, err := s.shards[0].ApplyBotBatch(ctx, requestID, batchID, idempotencyKey, configs)
		if err == nil && event != nil {
			for _, result := range event.Results {
				if result.Accepted {
					s.rememberShard(result.BotID, 0)
				}
			}
		}
		return event, err
	}

	type slice struct {
		shardIdx int
		configs  []BotConfig
		// positions 记录该切片内每个 config 在原始 configs 中的下标。
		positions []int
	}
	var slices []slice
	// 未分配完的 configs：容量耗尽时这些会在结果里标 capacity。
	var overflow []int

	// pending 记录本批次内「已分配但尚未下发」的数量。
	// 各片 CapacitySnapshot 只反映已上线/连接中的 bot，不含本批待下发的，
	// 若只看快照会把整批都塞进同一片（同一瞬间每片看起来同样空闲）。故按批内累加记账。
	pending := make(map[int]int, len(s.shards))

	// sliceIndex 快速定位已存在的切片，避免每次都线性扫描。
	sliceIndex := make(map[int]int, len(s.shards))

	assigned := make([]bool, len(configs))
	for i, cfg := range configs {
		idx, owner := s.routeShard(cfg.ID)
		if owner == nil {
			idx = s.pickShardWithPending(pending)
			if idx < 0 {
				overflow = append(overflow, i)
				continue
			}
			assigned[i] = true
			s.rememberShard(cfg.ID, idx)
			pending[idx]++
		} else if state, ok := owner.GetBot(cfg.ID); !ok || (state.Status != "connected" && state.Status != "connecting") {
			// 在线和连接中的 Bot 已计入心跳容量，重发这些配置不再占用新名额。
			pending[idx]++
		}
		j, exists := sliceIndex[idx]
		if !exists {
			slices = append(slices, slice{shardIdx: idx})
			j = len(slices) - 1
			sliceIndex[idx] = j
		}
		slices[j].configs = append(slices[j].configs, configs[i])
		slices[j].positions = append(slices[j].positions, i)
	}

	merged := &BotWorkerEvent{
		Evt:            "bots-applied",
		RequestID:      requestID,
		BatchID:        batchID,
		IdempotencyKey: idempotencyKey,
		Results:        make([]BotItemResult, len(configs)),
		Accepted:       true,
	}
	// 容量耗尽的先标结果，保证调用方拿到完整长度的 results。
	//
	// 若「无片可用」的根因是分片未就绪（而不是真的塞满了），必须把根因带出来：
	// 只报「分片容量不足」会把「依赖没装齐」误导成「容量用完了」，运维会去加容量而不是查依赖。
	// 分片已就绪但被塞满时 unavailableDetail 返回空串，文案保持原样。
	unreadyDetail := ""
	if len(overflow) > 0 {
		unreadyDetail = s.unavailableDetail()
	}
	for _, i := range overflow {
		result := BotItemResult{
			BotID:     configs[i].ID,
			Accepted:  false,
			ErrorCode: "capacity_insufficient",
			Error:     "分片容量不足",
		}
		if unreadyDetail != "" {
			result.Error = "分片容量不足：" + unreadyDetail
		}
		merged.Results[i] = result
		merged.Accepted = false
	}

	for _, sl := range slices {
		// 每片用独立 requestID，避免跨片幂等缓存串味。
		// ctx 也须脱离调用方生命周期：gRPC 请求 ctx 在响应后即取消，
		// 不要让后续分片丢失已接收的请求。
		callCtx, cancel := s.shardCallCtx(ctx)
		shardReqID := fmt.Sprintf("%s:s%d", requestID, sl.shardIdx)
		evt, err := s.shards[sl.shardIdx].ApplyBotBatch(callCtx, shardReqID, batchID, fmt.Sprintf("%s:s%d", idempotencyKey, sl.shardIdx), sl.configs)
		cancel()
		if err != nil {
			// 超时时子进程可能已经执行，保留原片供重试，其它片继续下发。
			for _, pos := range sl.positions {
				merged.Results[pos] = BotItemResult{
					BotID: configs[pos].ID, Accepted: false,
					ErrorCode: "shard_error", Error: err.Error(),
				}
			}
			merged.Accepted = false
			continue
		}
		for k, pos := range sl.positions {
			if evt == nil || k >= len(evt.Results) || evt.Results[k].BotID != configs[pos].ID {
				merged.Results[pos] = BotItemResult{BotID: configs[pos].ID, ErrorCode: "shard_error", Error: "分片创建回执缺失或不匹配"}
				merged.Accepted = false
				continue
			}
			merged.Results[pos] = evt.Results[k]
			if !evt.Results[k].Accepted {
				merged.Accepted = false
				// 明确拒绝仅撤销本次新分配，保留已准入的旧归属和传输失败的归属。
				if assigned[pos] && evt.Error == "" {
					s.forgetShard(configs[pos].ID)
				}
			}
		}
	}
	return merged, nil
}

// StopBotBatch 按 bot 归属切分后分别下发。
func (s *ShardedManager) StopBotBatch(ctx context.Context, requestID string, botIDs []string, generation int64, reason string) (*BotWorkerEvent, error) {
	if len(s.shards) == 1 {
		event, err := s.shards[0].StopBotBatch(ctx, requestID, botIDs, generation, reason)
		if err == nil {
			s.forgetStoppedBots(event)
		}
		return event, err
	}

	byShard := make(map[int][]string)
	for _, id := range botIDs {
		idx, _ := s.routeShard(id)
		if idx < 0 {
			// 未知归属：广播给所有片，让持有它的那片处理（幂等，未持有的会跳过）。
			for i := range s.shards {
				byShard[i] = append(byShard[i], id)
			}
			continue
		}
		byShard[idx] = append(byShard[idx], id)
	}

	merged := &BotWorkerEvent{Evt: "bots-stopped", RequestID: requestID, Accepted: true}
	for idx, ids := range byShard {
		callCtx, cancel := s.shardCallCtx(ctx)
		shardReqID := fmt.Sprintf("%s:s%d", requestID, idx)
		evt, err := s.shards[idx].StopBotBatch(callCtx, shardReqID, ids, generation, reason)
		cancel()
		if err != nil {
			slog.Warn("分片停止 Bot 失败", "shard", idx, "count", len(ids), "error", err)
			merged.Accepted = false
			merged.Error = err.Error()
			continue
		}
		if evt == nil || len(evt.Results) != len(ids) {
			merged.Accepted = false
			merged.Error = "分片停止回执数量不符"
			continue
		}
		if evt.Error != "" {
			merged.Accepted = false
			merged.Error = evt.Error
		}
		for _, result := range evt.Results {
			if !stopConfirmed(result) {
				merged.Accepted = false
			}
		}
		s.forgetStoppedBots(evt)
		merged.Results = append(merged.Results, evt.Results...)
	}
	return merged, nil
}

func stopConfirmed(r BotItemResult) bool {
	return r.Accepted || r.Status == "already-stopped" || r.ErrorCode == "already_stopped"
}

// forgetStoppedBots 只释放已确认停止的归属，过期或失败的停止请求不改变路由。
func (s *ShardedManager) forgetStoppedBots(event *BotWorkerEvent) {
	if event == nil || event.Error != "" {
		return
	}
	for _, r := range event.Results {
		if stopConfirmed(r) {
			s.forgetShard(r.BotID)
		}
	}
}

// SignalActions 按 bot 归属切分后分别下发。
func (s *ShardedManager) SignalActions(ctx context.Context, requestID string, signals []ActionSignal) (*BotWorkerEvent, error) {
	if len(s.shards) == 1 {
		return s.shards[0].SignalActions(ctx, requestID, signals)
	}
	byShard := make([][]ActionSignal, len(s.shards))
	for _, sig := range signals {
		idx, _ := s.routeShard(sig.BotID)
		if idx < 0 {
			for i := range s.shards {
				byShard[i] = append(byShard[i], sig)
			}
			continue
		}
		byShard[idx] = append(byShard[idx], sig)
	}

	merged := &BotWorkerEvent{Evt: "signals-applied", RequestID: requestID, Accepted: true}
	// 路由未知时同一信号会被多个分片接收。按分片序号归并，成功回执
	// 不能被其他分片的未找到覆盖；最后按请求顺序每个信号返回一次。
	results := make(map[string]SignalItemResult, len(signals))
	for idx, sigs := range byShard {
		if len(sigs) == 0 {
			continue
		}
		callCtx, cancel := s.shardCallCtx(ctx)
		shardReqID := fmt.Sprintf("%s:s%d", requestID, idx)
		evt, err := s.shards[idx].SignalActions(callCtx, shardReqID, sigs)
		cancel()
		if err != nil {
			merged.Accepted = false
			merged.Error = err.Error()
			continue
		}
		if evt == nil {
			continue
		}
		for _, r := range evt.SignalResults {
			if prev, ok := results[r.SignalID]; !ok || signalResultPriority(r) > signalResultPriority(prev) {
				results[r.SignalID] = r
			}
		}
	}
	for _, sig := range signals {
		if result, ok := results[sig.SignalID]; ok {
			merged.SignalResults = append(merged.SignalResults, result)
		}
	}
	return merged, nil
}

// 与控制面逐项回执一致，只有无错误的跳过才能视作已处理。
func signalResultPriority(r SignalItemResult) int {
	switch {
	case r.Accepted:
		return 2
	case r.Skipped && r.ErrorCode == "":
		return 1
	default:
		return 0
	}
}

// RequestFleetSnapshot 合并各片快照。
func (s *ShardedManager) RequestFleetSnapshot(ctx context.Context, requestID string) (*BotWorkerEvent, error) {
	if len(s.shards) == 1 {
		return s.shards[0].RequestFleetSnapshot(ctx, requestID)
	}
	merged := &BotWorkerEvent{Evt: "fleet-snapshot", RequestID: requestID, Accepted: true}
	for i, sh := range s.shards {
		callCtx, cancel := s.shardCallCtx(ctx)
		shardReqID := fmt.Sprintf("%s:s%d", requestID, i)
		evt, err := sh.RequestFleetSnapshot(callCtx, shardReqID)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("分片 %d 快照请求失败: %w", i, err)
		}
		if evt != nil {
			merged.Bots = append(merged.Bots, evt.Bots...)
		}
	}
	return merged, nil
}

// FleetSnapshot 合并各片快照（sessionID 为空时返回全部）。
func (s *ShardedManager) FleetSnapshot(sessionID string) []BotState {
	var out []BotState
	for _, sh := range s.shards {
		out = append(out, sh.FleetSnapshot(sessionID)...)
	}
	return out
}

// GetBots 合并各片 bot 表。
func (s *ShardedManager) GetBots() map[string]*BotState {
	out := make(map[string]*BotState)
	for _, sh := range s.shards {
		for id, st := range sh.GetBots() {
			out[id] = st
		}
	}
	return out
}

// GetBot 按归属查找 bot；未登记时遍历兜底。
func (s *ShardedManager) GetBot(botID string) (*BotState, bool) {
	_, sh := s.routeShard(botID)
	if sh == nil {
		return nil, false
	}
	return sh.GetBot(botID)
}

// CreateBots 分配后创建（单 bot 路径旧接口）。
//
// 先给未就绪分片一次惰性自愈机会（见 ApplyBotBatch 同处说明）：旧路径此前在分片
// 启动失败后必然返回「分片容量不足，无法创建 Bot」，装齐依赖也无从恢复。
func (s *ShardedManager) CreateBots(configs []BotConfig) error {
	s.runtimeGate.RLock()
	defer s.runtimeGate.RUnlock()
	// 该旧接口签名没有 ctx：传入 nil 表示只受 recoveryWait 与 rootCtx（Stop）约束。
	s.recoverUnreadyShards(nil, "create-bots")
	for _, cfg := range configs {
		idx, sh := s.routeShard(cfg.ID)
		if sh == nil {
			idx, sh = s.pickShard()
		}
		if sh == nil {
			if detail := s.unavailableDetail(); detail != "" {
				return fmt.Errorf("分片容量不足，无法创建 Bot %s：%s", cfg.ID, detail)
			}
			return fmt.Errorf("分片容量不足，无法创建 Bot %s", cfg.ID)
		}
		if err := sh.CreateBots([]BotConfig{cfg}); err != nil {
			return err
		}
		s.rememberShard(cfg.ID, idx)
	}
	return nil
}

// StopBots 按归属停止。
func (s *ShardedManager) StopBots(botIDs []string) error {
	for _, id := range botIDs {
		_, sh := s.routeShard(id)
		if sh == nil {
			continue
		}
		if err := sh.StopBots([]string{id}); err != nil {
			return err
		}
		s.forgetShard(id)
	}
	return nil
}

// SetBehavior 路由到 bot 所在片。
func (s *ShardedManager) SetBehavior(botID, behavior, target string) error {
	return s.SetBehaviorConfig(botID, behavior, target, nil)
}

// SetBehaviorConfig 按机器人归属下发完整行为配置。
func (s *ShardedManager) SetBehaviorConfig(botID, behavior, target string, config any) error {
	_, sh := s.routeShard(botID)
	if sh == nil {
		return fmt.Errorf("Bot 不存在: %s", botID)
	}
	return sh.SetBehaviorConfig(botID, behavior, target, config)
}

// SendBotCommand 路由到 bot 所在片。
func (s *ShardedManager) SendBotCommand(botID, command string) error {
	_, sh := s.routeShard(botID)
	if sh == nil {
		return fmt.Errorf("Bot 不存在: %s", botID)
	}
	return sh.SendBotCommand(botID, command)
}

// RunScript 先解析全部目标的归属，再按分片顺序派发。原生接口要求显式目标。
func (s *ShardedManager) RunScript(scriptID string, steps []ScriptStep, botIDs []string) error {
	s.runtimeGate.RLock()
	defer s.runtimeGate.RUnlock()
	if len(botIDs) == 0 {
		return fmt.Errorf("脚本缺少目标 Bot")
	}
	byShard := make([][]string, len(s.shards))
	for _, id := range botIDs {
		idx, _ := s.routeShard(id)
		if idx < 0 {
			return fmt.Errorf("未找到目标 Bot %s 所在分片", id)
		}
		byShard[idx] = append(byShard[idx], id)
	}
	for idx, ids := range byShard {
		if len(ids) == 0 {
			continue
		}
		if err := s.shards[idx].RunScript(scriptID, steps, ids); err != nil {
			// 仅撤回本批已受理的分片，不广播停止其他分片上的同名任务。
			for prior, accepted := range byShard[:idx] {
				if len(accepted) > 0 {
					err = errors.Join(err, s.shards[prior].StopScript(scriptID))
				}
			}
			return err
		}
	}
	return nil
}

// StopScript 广播到所有片（脚本可能跨片）。
func (s *ShardedManager) StopScript(scriptID string) error {
	var firstErr error
	for _, sh := range s.shards {
		if err := sh.StopScript(scriptID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// routeCommandSchedule 仅向持有该 Bot 的分片发送计划，防止其它片也调度并上报失败。
func (s *ShardedManager) routeCommandSchedule(ctx context.Context, botID string, send func(context.Context, *Manager) (*BotWorkerEvent, error)) (*BotWorkerEvent, error) {
	_, sh := s.routeShard(botID)
	if sh == nil {
		return nil, fmt.Errorf("未找到 Bot %s 的归属分片", botID)
	}
	callCtx, cancel := s.shardCallCtx(ctx)
	defer cancel()
	return send(callCtx, sh)
}

// ApplyCommandSchedule 在目标 Bot 所在的分片创建计划。
func (s *ShardedManager) ApplyCommandSchedule(ctx context.Context, requestID string, cmd CommandScheduleCommand, deadline time.Duration) (*BotWorkerEvent, error) {
	return s.routeCommandSchedule(ctx, cmd.BotUUID, func(callCtx context.Context, sh *Manager) (*BotWorkerEvent, error) {
		return sh.ApplyCommandSchedule(callCtx, requestID, cmd, deadline)
	})
}

// ReleaseCommandSchedule 放行归属分片上的计划。
func (s *ShardedManager) ReleaseCommandSchedule(ctx context.Context, requestID string, cmd CommandScheduleReleaseCommand, deadline time.Duration) (*BotWorkerEvent, error) {
	return s.routeCommandSchedule(ctx, cmd.BotUUID, func(callCtx context.Context, sh *Manager) (*BotWorkerEvent, error) {
		return sh.ReleaseCommandSchedule(callCtx, requestID, cmd, deadline)
	})
}

// CancelCommandSchedule 取消归属分片上的计划。
func (s *ShardedManager) CancelCommandSchedule(ctx context.Context, requestID string, cmd CommandScheduleCancelCommand, deadline time.Duration) (*BotWorkerEvent, error) {
	return s.routeCommandSchedule(ctx, cmd.BotUUID, func(callCtx context.Context, sh *Manager) (*BotWorkerEvent, error) {
		return sh.CancelCommandSchedule(callCtx, requestID, cmd, deadline)
	})
}

// DesiredSnapshot 合并各片期望状态。
func (s *ShardedManager) DesiredSnapshot() map[string]desiredAssignment {
	out := make(map[string]desiredAssignment)
	for _, sh := range s.shards {
		for id, d := range sh.DesiredSnapshot() {
			out[id] = d
		}
	}
	return out
}
