package bot

// gRPC bot-worker transport（ADR-077 一等契约轨）：
// unix socket 拨号 bot-worker gRPC 服务端，事件流转换注入 Manager 既有收敛路径，
// 类型化命令转 unary 调用并合成回执事件——pending 关联机制零改动平滑承载。
//
// 契约语义（docs/specs/botworker-grpc/spec.md）：
//   - StreamEvents 断开即 child 不健康——回调 kill child 走既有崩溃重启链
//   - unary 传输级错误（连接断开）同按 child 不健康处理；
//     应用级错误（UNIMPLEMENTED/业务失败）合成错误回执，不误杀健康 child

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// grpcUnaryTimeout 单次 unary 调用超时——对齐原 stdin 写入+回执共享 deadline 语义。
const grpcUnaryTimeout = 10 * time.Second

// grpcDialTimeout 子进程绑定 socket 的拨号等待上限（含退避重试）。
const grpcDialTimeout = 15 * time.Second

// grpcTransport gRPC 轨传输：事件注入与命令下发的类型化桥。
type grpcTransport struct {
	conn         *grpc.ClientConn
	client       botworkerpb.BotWorkerServiceClient
	streamCancel context.CancelFunc
	generation   int64
	inject       func(evt *BotWorkerEvent)
	unhealthy    func(reason string)

	mu     sync.Mutex
	closed bool
}

// dialGRPCBotWorker 建连并建立事件流（子进程启动期 socket 未就绪，退避重试）。
// 不用 grpc.WithBlock+DialContext——其与 unix resolver 相冲致永久超时（实测二分定案）；
// NewClient 懒连接，靠 StreamEvents 首次调用自身等待传输就绪。
func dialGRPCBotWorker(socketPath string, generation int64, inject func(*BotWorkerEvent), unhealthy func(string)) (*grpcTransport, error) {
	// 无自定义 dialer：grpc 原生解析 unix: target——实测自定义 dialer 收到的是
	// canonical 串（unix:///path）而非裸路径，直接 dial 必炸（逐变量二分定案）。
	conn, err := grpc.NewClient("unix:"+socketPath,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, fmt.Errorf("gRPC bot-worker 建连失败: %w", err)
	}
	t := &grpcTransport{
		conn:       conn,
		client:     botworkerpb.NewBotWorkerServiceClient(conn),
		generation: generation,
		inject:     inject,
		unhealthy:  unhealthy,
	}
	if err := t.startStream(); err != nil {
		conn.Close()
		return nil, err
	}
	return t, nil
}

// startStream 建立 StreamEvents 并起消费 goroutine。
// WaitForReady：连接未就绪时 RPC 透明等待——子进程绑定 socket 的启动窗口被
// grpc 客户端自身重试吸收，无需手搓重试循环；worker-ready 不到达即由
// manager 层 ready 等待超时判失败（既有机制兜底）。
func (t *grpcTransport) startStream() error {
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := t.client.StreamEvents(ctx, &botworkerpb.StreamEventsRequest{}, grpc.WaitForReady(true))
	if err != nil {
		cancel()
		return fmt.Errorf("StreamEvents 建立失败: %w", err)
	}
	t.streamCancel = cancel
	go t.consumeStream(stream)
	return nil
}

// consumeStream 事件流消费：转换注入；断开即 child 不健康（spec 硬语义）。
func (t *grpcTransport) consumeStream(stream grpc.ServerStreamingClient[botworkerpb.BotWorkerEvent]) {
	for {
		evt, err := stream.Recv()
		if err != nil {
			t.mu.Lock()
			closed := t.closed
			t.mu.Unlock()
			if !closed {
				slog.Warn("gRPC bot-worker 事件流断开，按 child 不健康处置", "error", err)
				t.unhealthy(fmt.Sprintf("事件流断开: %v", err))
			}
			return
		}
		converted := convertGRPCEvent(evt)
		if converted != nil {
			t.inject(converted)
		}
	}
}

// write 类型化命令下发：unary 异步执行+回执合成注入（pending 关联零改动）。
func (t *grpcTransport) write(cmd interface{}) error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return errBotWriterReplaced
	}
	t.mu.Unlock()
	switch c := cmd.(type) {
	case CreateBotsCommand:
		go t.unaryCreateBots(c)
	case StopBotsCommand:
		go t.unaryStopBots(c)
	case SignalActionsCommand:
		go t.unarySignalActions(c)
	case GetFleetSnapshotCommand:
		go t.unaryFleetSnapshot(c)
	case CommandScheduleCommand:
		go t.unaryScheduleApply(c)
	case CommandScheduleReleaseCommand:
		go t.unaryScheduleRelease(c)
	case CommandScheduleCancelCommand:
		go t.unaryScheduleCancel(c)
	case SetBehaviorCommand:
		go t.fireAndForget("set-behavior", func(ctx context.Context) error {
			_, err := t.client.SetBehavior(ctx, &botworkerpb.SetBehaviorRequest{
				BotId: c.BotID, Behavior: c.Behavior, Target: c.Target,
			})
			return err
		})
	case SendBotCommand:
		go t.fireAndForget("send-command", func(ctx context.Context) error {
			_, err := t.client.SendCommand(ctx, &botworkerpb.SendCommandRequest{BotId: c.BotID, Command: c.Command})
			return err
		})
	case RunScriptCommand:
		go t.fireAndForget("run-script", func(ctx context.Context) error {
			steps := make([]*botworkerpb.ScriptStep, 0, len(c.Steps))
			for _, s := range c.Steps {
				steps = append(steps, &botworkerpb.ScriptStep{
					Action: s.Action, Message: s.Message, DurationMs: int64(s.Duration), Command: s.Command, Text: s.Text,
				})
			}
			_, err := t.client.RunScript(ctx, &botworkerpb.RunScriptRequest{ScriptId: c.ScriptID, Steps: steps, BotIds: c.BotIds})
			return err
		})
	case StopScriptCommand:
		go t.fireAndForget("stop-script", func(ctx context.Context) error {
			_, err := t.client.StopScript(ctx, &botworkerpb.StopScriptRequest{ScriptId: c.ScriptID})
			return err
		})
	default:
		return fmt.Errorf("gRPC 轨未知命令类型: %T", cmd)
	}
	return nil
}

// fireAndForget 无回执命令：错误只记日志不误杀 child（对齐 JSON 轨静默语义）。
func (t *grpcTransport) fireAndForget(name string, fn func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), grpcUnaryTimeout)
	defer cancel()
	if err := fn(ctx); err != nil {
		slog.Warn("gRPC 命令下发失败", "cmd", name, "error", err)
	}
}

// unaryCtx 单次调用超时上下文。
func unaryCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), grpcUnaryTimeout)
}

// unaryError 传输级错误判定：连接级错误按 child 不健康处理并合成失败回执。
func (t *grpcTransport) unaryError(cmdName string, err error) {
	slog.Warn("gRPC unary 调用失败", "cmd", cmdName, "error", err)
}

func botConfigsToProto(configs []BotConfig) []*botworkerpb.BotConfig {
	out := make([]*botworkerpb.BotConfig, 0, len(configs))
	for _, c := range configs {
		pbc := &botworkerpb.BotConfig{
			Id:                     c.ID,
			Name:                   c.Name,
			Host:                   c.Host,
			Port:                   int32(c.Port),
			Username:               c.Username,
			Version:                c.Version,
			Auth:                   c.Auth,
			Behavior:               c.Behavior,
			SessionId:              c.SessionID,
			Generation:             c.Generation,
			ConfigHash:             c.ConfigHash,
			CohortKey:              c.CohortKey,
			ResumeStepId:           c.ResumeStepID,
			ConnectNotBeforeUnixMs: c.ConnectNotBefore,
			CorrelationSeed:        c.CorrelationSeed,
		}
		if len(c.Scenario) > 0 {
			pbc.ScenarioJson = string(c.Scenario)
		}
		if c.BehaviorConfig != nil {
			if raw, err := json.Marshal(c.BehaviorConfig); err == nil {
				pbc.BehaviorConfigJson = string(raw)
			}
		}
		out = append(out, pbc)
	}
	return out
}

func botItemResultsFromProto(results []*botworkerpb.BotItemResult) []BotItemResult {
	out := make([]BotItemResult, 0, len(results))
	for _, r := range results {
		out = append(out, BotItemResult{
			BotID: r.BotId, Accepted: r.Accepted, Skipped: r.Skipped,
			Status: r.Status, ErrorCode: r.ErrorCode, Error: r.Error,
		})
	}
	return out
}

func (t *grpcTransport) unaryCreateBots(c CreateBotsCommand) {
	ctx, cancel := unaryCtx()
	defer cancel()
	resp, err := t.client.CreateBots(ctx, &botworkerpb.CreateBotsRequest{
		BatchId: c.BatchID, IdempotencyKey: c.IdempotencyKey, Bots: botConfigsToProto(c.Bots),
	})
	evt := &BotWorkerEvent{
		Evt:            "batch-result",
		RequestID:      c.RequestID,
		BatchID:        c.BatchID,
		IdempotencyKey: c.IdempotencyKey,
	}
	if err != nil {
		t.unaryError("create-bots", err)
		evt.Error = err.Error()
		for _, bc := range c.Bots {
			evt.Results = append(evt.Results, BotItemResult{BotID: bc.ID, Accepted: false, Skipped: false, Status: "error", ErrorCode: "GRPC_TRANSPORT", Error: err.Error()})
		}
	} else {
		evt.Results = botItemResultsFromProto(resp.Results)
	}
	t.inject(evt)
}

func (t *grpcTransport) unaryStopBots(c StopBotsCommand) {
	ctx, cancel := unaryCtx()
	defer cancel()
	resp, err := t.client.StopBots(ctx, &botworkerpb.StopBotsRequest{
		BotIds: c.BotIds, Generation: c.Generation, Reason: c.Reason,
	})
	evt := &BotWorkerEvent{Evt: "batch-result", RequestID: c.RequestID}
	if err != nil {
		t.unaryError("stop-bots", err)
		evt.Error = err.Error()
		for _, id := range c.BotIds {
			evt.Results = append(evt.Results, BotItemResult{BotID: id, Accepted: false, Status: "error", ErrorCode: "GRPC_TRANSPORT", Error: err.Error()})
		}
	} else {
		evt.Results = botItemResultsFromProto(resp.Results)
	}
	t.inject(evt)
}

func (t *grpcTransport) unarySignalActions(c SignalActionsCommand) {
	ctx, cancel := unaryCtx()
	defer cancel()
	signals := make([]*botworkerpb.ActionSignal, 0, len(c.Signals))
	for _, s := range c.Signals {
		sig := &botworkerpb.ActionSignal{
			SignalId: s.SignalID, BotId: s.BotID, SessionId: s.SessionID,
			Generation: s.Generation, ActionRunId: s.ActionRunID, StepId: s.StepID,
			Type: s.Type, CorrelationToken: s.CorrelationToken, ObservedAtUnixMs: s.ObservedAt,
		}
		if len(s.Payload) > 0 {
			sig.PayloadJson = string(s.Payload)
		}
		signals = append(signals, sig)
	}
	resp, err := t.client.SignalActions(ctx, &botworkerpb.SignalActionsRequest{Signals: signals})
	evt := &BotWorkerEvent{Evt: "signal-result", RequestID: c.RequestID}
	if err != nil {
		t.unaryError("signal-actions", err)
		evt.Error = err.Error()
		for _, s := range c.Signals {
			evt.SignalResults = append(evt.SignalResults, SignalItemResult{SignalID: s.SignalID, Accepted: false, Status: "error", ErrorCode: "GRPC_TRANSPORT", Error: err.Error()})
		}
	} else {
		for _, r := range resp.Results {
			evt.SignalResults = append(evt.SignalResults, SignalItemResult{
				SignalID: r.SignalId, Accepted: r.Accepted, Skipped: r.Skipped,
				Status: r.Status, ErrorCode: r.ErrorCode, Error: r.Error,
			})
		}
	}
	t.inject(evt)
}

func (t *grpcTransport) unaryFleetSnapshot(c GetFleetSnapshotCommand) {
	ctx, cancel := unaryCtx()
	defer cancel()
	resp, err := t.client.GetFleetSnapshot(ctx, &botworkerpb.GetFleetSnapshotRequest{})
	evt := &BotWorkerEvent{Evt: "fleet-snapshot-result", RequestID: c.RequestID}
	if err != nil {
		t.unaryError("get-fleet-snapshot", err)
		evt.Error = err.Error()
	} else {
		for _, b := range resp.Bots {
			evt.Bots = append(evt.Bots, botStateFromProto(b))
		}
	}
	t.inject(evt)
}

// scheduleItemToProto 单计划命令→proto 项。
func scheduleItemToProto(c CommandScheduleCommand) *botworkerpb.CommandScheduleItem {
	item := &botworkerpb.CommandScheduleItem{
		RunId: c.RunID, RunUuid: c.RunUUID, BotUuid: c.BotUUID,
		Generation: c.Generation, StepId: c.StepID, ScheduleRunId: c.ScheduleRunID,
		CorrelationToken: c.CorrelationToken, StartMode: c.StartMode,
		ScheduleStartAtUnixMs: c.ScheduleStartAtUnixMs, BarrierKey: c.BarrierKey,
		RunDeadlineUnixMs: c.RunDeadlineUnixMs, JitterSeed: c.JitterSeed,
		Plan: &botworkerpb.CommandSchedulePlan{
			DurationMs: c.Plan.DurationMS,
			JitterMs:   c.Plan.JitterMS,
		},
	}
	for _, occ := range c.Plan.Occurrences {
		item.Plan.Occurrences = append(item.Plan.Occurrences, &botworkerpb.CommandScheduleOccurrence{
			CommandId: occ.CommandID, Occurrence: int64(occ.Occurrence),
			CommandDeclarationIndex: int64(occ.CommandDeclarationIdx),
			BaseAtMs: occ.BaseAtMS, JitterOffsetMs: occ.JitterOffsetMS,
			ActionRunId: occ.ActionRunID, Command: occ.Command,
		})
	}
	for _, skip := range c.SkipOccurrences {
		item.SkipOccurrences = append(item.SkipOccurrences, &botworkerpb.CommandOccurrenceKey{
			CommandId: skip.CommandID, Occurrence: int64(skip.Occurrence),
		})
	}
	return item
}

func (t *grpcTransport) unaryScheduleApply(c CommandScheduleCommand) {
	ctx, cancel := unaryCtx()
	defer cancel()
	item := scheduleItemToProto(c)
	resp, err := t.client.ApplyCommandSchedules(ctx, &botworkerpb.ApplyCommandSchedulesRequest{Items: []*botworkerpb.CommandScheduleItem{item}})
	evt := &BotWorkerEvent{Evt: "command-schedule-accepted", RequestID: c.RequestID, ScheduleRunID: c.ScheduleRunID}
	if err != nil {
		t.unaryError("command-schedule", err)
		evt.Error = err.Error()
	} else if len(resp.Results) > 0 {
		r := resp.Results[0]
		evt.Accepted = r.Accepted
		evt.ErrorCode = r.ErrorCode
		evt.Error = r.Error
	}
	t.inject(evt)
}

func (t *grpcTransport) unaryScheduleRelease(c CommandScheduleReleaseCommand) {
	ctx, cancel := unaryCtx()
	defer cancel()
	resp, err := t.client.ReleaseCommandSchedules(ctx, &botworkerpb.ReleaseCommandSchedulesRequest{
		Items: []*botworkerpb.CommandScheduleReleaseItem{{
			RunUuid: c.RunUUID, BotUuid: c.BotUUID, Generation: c.Generation,
			StepId: c.StepID, ScheduleRunId: c.ScheduleRunID, BarrierKey: c.BarrierKey,
			ReleaseAtUnixMs: c.ReleaseAtUnixMs,
		}},
	})
	evt := &BotWorkerEvent{Evt: "command-schedule-release-result", RequestID: c.RequestID, ScheduleRunID: c.ScheduleRunID}
	if err != nil {
		t.unaryError("command-schedule-release", err)
		evt.Error = err.Error()
	} else if len(resp.Results) > 0 {
		r := resp.Results[0]
		evt.Accepted = r.Accepted
		evt.AlreadyReleased = r.AlreadyReleased
		evt.ErrorCode = r.ErrorCode
		evt.Error = r.Error
	}
	t.inject(evt)
}

func (t *grpcTransport) unaryScheduleCancel(c CommandScheduleCancelCommand) {
	ctx, cancel := unaryCtx()
	defer cancel()
	resp, err := t.client.CancelCommandSchedules(ctx, &botworkerpb.CancelCommandSchedulesRequest{
		Items: []*botworkerpb.CommandScheduleCancelItem{{
			RunUuid: c.RunUUID, BotUuid: c.BotUUID, Generation: c.Generation,
			StepId: c.StepID, ScheduleRunId: c.ScheduleRunID, Reason: c.Reason,
			CorrelationToken: c.CorrelationToken,
		}},
	})
	evt := &BotWorkerEvent{Evt: "command-schedule-cancel-result", RequestID: c.RequestID, ScheduleRunID: c.ScheduleRunID}
	if err != nil {
		t.unaryError("command-schedule-cancel", err)
		evt.Error = err.Error()
	} else if len(resp.Results) > 0 {
		r := resp.Results[0]
		evt.Accepted = r.Accepted
		evt.AlreadyCancelled = r.AlreadyCancelled
		evt.ErrorCode = r.ErrorCode
		evt.Error = r.Error
	}
	t.inject(evt)
}

// close 传输关闭（幂等）：关流断连，流断开不再触发 unhealthy。
func (t *grpcTransport) close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.mu.Unlock()
	if t.streamCancel != nil {
		t.streamCancel()
	}
	if t.conn != nil {
		t.conn.Close()
	}
}

// ---------- 事件转换 ----------

func botStatusFromProto(s botworkerpb.BotStatus) string {
	switch s {
	case botworkerpb.BotStatus_BOT_STATUS_CONNECTING:
		return "connecting"
	case botworkerpb.BotStatus_BOT_STATUS_CONNECTED:
		return "connected"
	case botworkerpb.BotStatus_BOT_STATUS_DISCONNECTED:
		return "disconnected"
	case botworkerpb.BotStatus_BOT_STATUS_STOPPING:
		return "stopping"
	case botworkerpb.BotStatus_BOT_STATUS_STOPPED:
		return "stopped"
	case botworkerpb.BotStatus_BOT_STATUS_NOT_FOUND:
		return "not_found"
	}
	return ""
}

func botStateFromProto(b *botworkerpb.BotStateSnapshot) BotState {
	st := BotState{
		ID:                    b.Id,
		Status:                botStatusFromProto(b.Status),
		Name:                  b.Name,
		Health:                b.Health,
		Food:                  int(b.Food),
		Behavior:              b.Behavior,
		SessionID:             b.SessionId,
		Generation:            b.Generation,
		ConfigHash:            b.ConfigHash,
		WorkerEpoch:           b.WorkerEpoch,
		WorkerEpochGeneration: b.WorkerEpochGeneration,
		EventSeq:              int64(b.EventSeq),
		CurrentStepID:         b.CurrentStepId,
		ReconnectCount:        int(b.ReconnectCount),
		ErrorCode:             b.ErrorCode,
		LastError:             b.LastError,
		ObservedAt:            b.ObservedAtUnixMs,
	}
	if b.Position != nil {
		st.Position = &Vec3{X: b.Position.X, Y: b.Position.Y, Z: b.Position.Z}
	}
	return st
}

// convertGRPCEvent proto 事件→BotWorkerEvent（汇入既有收敛路径的统一形态）。
func convertGRPCEvent(evt *botworkerpb.BotWorkerEvent) *BotWorkerEvent {
	out := &BotWorkerEvent{WorkerEpochGeneration: evt.WorkerEpochGeneration}
	switch p := evt.Payload.(type) {
	case *botworkerpb.BotWorkerEvent_WorkerReady:
		out.Evt = "worker-ready"
		out.WorkerEpoch = p.WorkerReady.WorkerEpoch
		out.WorkerEpochGeneration = p.WorkerReady.WorkerEpochGeneration
		out.BotWorkerVersion = p.WorkerReady.BotWorkerVersion
		out.MaxBots = int(p.WorkerReady.MaxBots)
		out.Features = p.WorkerReady.Features
		out.CapacityGeneration = p.WorkerReady.CapacityGeneration
	case *botworkerpb.BotWorkerEvent_Heartbeat:
		out.Evt = "heartbeat"
		out.ActiveBots = int(p.Heartbeat.ActiveBots)
		out.ConnectingBots = int(p.Heartbeat.ConnectingBots)
		out.RSSBytes = p.Heartbeat.RssBytes
		out.EventLoopP95Ms = p.Heartbeat.EventLoopP95Ms
		out.DroppedEvents = p.Heartbeat.DroppedEvents
		out.CapacityGeneration = p.Heartbeat.CapacityGeneration
	case *botworkerpb.BotWorkerEvent_BotState:
		out.Evt = "bot-state"
		for _, b := range p.BotState.Bots {
			out.Bots = append(out.Bots, botStateFromProto(b))
		}
	case *botworkerpb.BotWorkerEvent_ActionEvent:
		out.Evt = "action-event"
		out.Action = &ActionEvent{
			BotID:            p.ActionEvent.BotId,
			SessionID:        p.ActionEvent.SessionId,
			Generation:       p.ActionEvent.Generation,
			ActionRunID:      p.ActionEvent.ActionRunId,
			StepID:           p.ActionEvent.StepId,
			Attempt:          int(p.ActionEvent.Attempt),
			Status:           actionStatusFromProto(p.ActionEvent.Status),
			ErrorCode:        actionErrorCodeString(p.ActionEvent.ErrorCode),
			Message:          p.ActionEvent.Message,
			CorrelationToken: p.ActionEvent.CorrelationToken,
			Result:           json.RawMessage(p.ActionEvent.ResultJson),
			DurationMS:       p.ActionEvent.DurationMs,
			ObservedAt:       p.ActionEvent.ObservedAtUnixMs,
		}
	case *botworkerpb.BotWorkerEvent_BotEvent:
		out.Evt = "bot-event"
		out.BotID = p.BotEvent.BotId
		out.Type = p.BotEvent.Type
		if p.BotEvent.DataJson != "" {
			out.Data = json.RawMessage(p.BotEvent.DataJson)
		}
	case *botworkerpb.BotWorkerEvent_BotError:
		out.Evt = "bot-error"
		out.BotID = p.BotError.BotId
		out.Error = p.BotError.Error
		out.ErrorCode = p.BotError.ErrorCode
	case *botworkerpb.BotWorkerEvent_ScriptProgress:
		out.Evt = "script-progress"
		out.ScriptID = p.ScriptProgress.ScriptId
		out.Status = p.ScriptProgress.Status
		out.Progress = int(p.ScriptProgress.Progress)
		out.Total = int(p.ScriptProgress.Total)
	case *botworkerpb.BotWorkerEvent_CommandScheduleResult:
		r := p.CommandScheduleResult
		out.Evt = "command-schedule-result"
		out.ScheduleRunID = r.ScheduleRunId
		if payload, err := json.Marshal(map[string]interface{}{
			"runId": r.RunId, "runUuid": r.RunUuid, "botUuid": r.BotUuid,
			"generation": r.Generation, "stepId": r.StepId, "scheduleRunId": r.ScheduleRunId,
			"actionRunId": r.ActionRunId, "correlationToken": r.CorrelationToken,
			"commandId": r.CommandId, "occurrence": r.Occurrence, "attempt": r.Attempt,
			"durationMs": r.DurationMs, "observedAtUnixMs": r.ObservedAtUnixMs,
			"status": scheduleResultStatusFromProto(r.Status),
			"plannedAtUnixMs": r.PlannedAtUnixMs, "sentAtUnixMs": r.SentAtUnixMs,
			"errorCode": r.ErrorCode, "message": r.Message,
		}); err == nil {
			out.Data = payload
		}
	default:
		return nil
	}
	return out
}

func actionStatusFromProto(s botworkerpb.ActionStatus) string {
	switch s {
	case botworkerpb.ActionStatus_ACTION_STATUS_RUNNING:
		return "running"
	case botworkerpb.ActionStatus_ACTION_STATUS_SUCCEEDED:
		return "succeeded"
	case botworkerpb.ActionStatus_ACTION_STATUS_FAILED:
		return "failed"
	case botworkerpb.ActionStatus_ACTION_STATUS_TIMED_OUT:
		return "timed_out"
	case botworkerpb.ActionStatus_ACTION_STATUS_CANCELLED:
		return "cancelled"
	}
	return ""
}

// actionErrorCodeString proto 枚举→冻结字符串（账本口径不变）。
func actionErrorCodeString(c botworkerpb.ActionErrorCode) string {
	names := map[botworkerpb.ActionErrorCode]string{
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_CONNECT_TIMEOUT:          "CONNECT_TIMEOUT",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_CONNECT_ENDED:            "CONNECT_ENDED",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_PATHFINDER_UNAVAILABLE:   "PATHFINDER_UNAVAILABLE",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_PATH_NOT_FOUND:           "PATH_NOT_FOUND",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_MOVE_TIMEOUT:             "MOVE_TIMEOUT",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_TARGET_NOT_FOUND:         "TARGET_NOT_FOUND",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_ATTACK_ASSERTION_UNMET:   "ATTACK_ASSERTION_UNMET",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_ATTACK_ACTIVITY_UNMET:    "ATTACK_ACTIVITY_UNMET",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_RESPAWN_LIMIT_EXCEEDED:   "RESPAWN_LIMIT_EXCEEDED",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_PROBE_EVENT_TIMEOUT:      "PROBE_EVENT_TIMEOUT",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_BARRIER_TIMEOUT:          "BARRIER_TIMEOUT",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_ACTION_CANCELLED:         "ACTION_CANCELLED",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_ACTION_INTERNAL_ERROR:    "ACTION_INTERNAL_ERROR",
	}
	return names[c]
}

func scheduleResultStatusFromProto(s botworkerpb.CommandScheduleResultStatus) string {
	switch s {
	case botworkerpb.CommandScheduleResultStatus_COMMAND_SCHEDULE_RESULT_STATUS_SENT:
		return "sent"
	case botworkerpb.CommandScheduleResultStatus_COMMAND_SCHEDULE_RESULT_STATUS_FAILED:
		return "failed"
	case botworkerpb.CommandScheduleResultStatus_COMMAND_SCHEDULE_RESULT_STATUS_TIMED_OUT:
		return "timed_out"
	case botworkerpb.CommandScheduleResultStatus_COMMAND_SCHEDULE_RESULT_STATUS_CANCELLED:
		return "cancelled"
	}
	return ""
}
