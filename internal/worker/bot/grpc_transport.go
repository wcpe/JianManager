package bot

// 每个子进程使用独立事件流。回执和节点上报复用 Manager 的事件处理。
import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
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

// newGRPCBotWorker 创建本机连接，后续通过首个 StreamEvents 等待套接字就绪。
// 不用 grpc.WithBlock+DialContext——其与 unix resolver 相冲致永久超时（实测二分定案）；
// NewClient 懒连接，靠 StreamEvents 首次调用自身等待传输就绪。
func newGRPCBotWorker(socketPath string, generation int64) (*grpcTransport, error) {
	// 无自定义 dialer：grpc 原生解析 unix: target——实测自定义 dialer 收到的是
	// canonical 串（unix:///path）而非裸路径，直接 dial 必炸（逐变量二分定案）。
	conn, err := grpc.NewClient("unix:"+socketPath,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, fmt.Errorf("gRPC bot-worker 建连失败: %w", err)
	}
	return &grpcTransport{
		conn:       conn,
		client:     botworkerpb.NewBotWorkerServiceClient(conn),
		generation: generation,
	}, nil
}

// 建流后由 Manager 先登记传输再放行消费，避免响应先于句柄切换。
// 首次握手前也可能暂停。重连首帧总要核实代次和非空进程标识，已有标识不能改变。
func (t *grpcTransport) prepareStream(parent context.Context, resume *ShardEpoch) (func(), error) {
	ctx, cancel := context.WithCancel(parent)
	timer := time.AfterFunc(grpcDialTimeout, cancel)
	stream, err := t.client.StreamEvents(ctx, &botworkerpb.StreamEventsRequest{}, grpc.WaitForReady(true))
	var ready *BotWorkerEvent
	if err == nil && resume != nil {
		var first *botworkerpb.BotWorkerEvent
		first, err = stream.Recv()
		if err == nil {
			reply := first.GetWorkerReady()
			if reply == nil || reply.WorkerEpoch == "" || (resume.Epoch != "" && reply.WorkerEpoch != resume.Epoch) ||
				resume.Generation != t.generation || reply.WorkerEpochGeneration != t.generation ||
				first.WorkerEpochGeneration != t.generation || !hasFeature(reply.Features, "fleet-v1") {
				err = fmt.Errorf("恢复事件流时分片身份、代次或协议不匹配")
			} else {
				ready = convertGRPCEvent(first)
			}
		}
	}
	if !timer.Stop() {
		err = context.DeadlineExceeded
	} else if parent.Err() != nil {
		err = parent.Err()
	}
	if err != nil {
		cancel()
		return nil, fmt.Errorf("StreamEvents 建立失败: %w", err)
	}
	t.streamCancel = cancel
	return func() {
		if ready != nil {
			t.inject(ready)
		}
		t.consumeStream(ctx, stream)
	}, nil
}

// consumeStream 只将运行中的意外断流报告为故障。父进程停机也会取消分片上下文。
func (t *grpcTransport) consumeStream(ctx context.Context, stream grpc.ServerStreamingClient[botworkerpb.BotWorkerEvent]) {
	for {
		evt, err := stream.Recv()
		if err != nil {
			t.mu.Lock()
			closed := t.closed
			t.mu.Unlock()
			if !closed && ctx.Err() == nil {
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

// write 下发类型化命令，将异步一元调用的回执关联到等待者。
func (t *grpcTransport) write(cmd interface{}) error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return errBotWriterReplaced
	}
	t.mu.Unlock()
	switch c := cmd.(type) {
	case CreateBotsCommand:
		for _, cfg := range c.Bots {
			if bungee := strings.TrimSpace(string(cfg.Bungee)); bungee != "" && bungee != "null" {
				return fmt.Errorf("原生 Bot 当前仅支持离线直连")
			}
			if cfg.BehaviorConfig != nil {
				if _, err := json.Marshal(cfg.BehaviorConfig); err != nil {
					return fmt.Errorf("行为配置解析失败: %w", err)
				}
			}
		}
		if c.RequestID == "" {
			ctx, cancel := unaryCtx()
			defer cancel()
			resp, err := t.client.CreateBots(ctx, &botworkerpb.CreateBotsRequest{Bots: botConfigsToProto(c.Bots)})
			return checkAdmission(c.Bots, nil, resp.GetResults(), err)
		}
		go t.unaryCreateBots(c)
	case StopBotsCommand:
		if c.RequestID == "" {
			ctx, cancel := unaryCtx()
			defer cancel()
			resp, err := t.client.StopBots(ctx, &botworkerpb.StopBotsRequest{BotIds: c.BotIds, Generation: c.Generation, Reason: c.Reason})
			return checkAdmission(nil, c.BotIds, resp.GetResults(), err)
		}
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
		config := ""
		if c.Config != nil {
			raw, err := json.Marshal(c.Config)
			if err != nil {
				return err
			}
			config = string(raw)
		}
		ctx, cancel := unaryCtx()
		defer cancel()
		resp, err := t.client.SetBehavior(ctx, &botworkerpb.SetBehaviorRequest{BotId: c.BotID, Behavior: c.Behavior, Target: c.Target, ConfigJson: config})
		return commandResult("切换行为", resp, err)
	case SendBotCommand:
		ctx, cancel := unaryCtx()
		defer cancel()
		resp, err := t.client.SendCommand(ctx, &botworkerpb.SendCommandRequest{BotId: c.BotID, Command: c.Command})
		return commandResult("发送命令", resp, err)
	case RunScriptCommand:
		steps := make([]*botworkerpb.ScriptStep, len(c.Steps))
		for n, step := range c.Steps {
			item := &botworkerpb.ScriptStep{Action: step.Action, Message: step.Message, DurationMs: int64(step.Duration), Command: step.Command, Text: step.Text}
			if pos := step.Pos; pos != nil {
				item.Pos = &botworkerpb.Vec3{X: pos.X, Y: pos.Y, Z: pos.Z}
			}
			steps[n] = item
		}
		ctx, cancel := unaryCtx()
		defer cancel()
		resp, err := t.client.RunScript(ctx, &botworkerpb.RunScriptRequest{ScriptId: c.ScriptID, Steps: steps, BotIds: c.BotIds})
		return commandResult("执行脚本", resp, err)
	case StopScriptCommand:
		ctx, cancel := unaryCtx()
		defer cancel()
		resp, err := t.client.StopScript(ctx, &botworkerpb.StopScriptRequest{ScriptId: c.ScriptID})
		return commandResult("停止脚本", resp, err)
	default:
		return fmt.Errorf("未知的原生 Bot 命令类型: %T", cmd)
	}
	return nil
}

func commandResult(name string, r interface {
	GetAccepted() bool
	GetError() string
}, err error) error {
	if err != nil {
		return fmt.Errorf("%s失败: %w", name, err)
	}
	if !r.GetAccepted() {
		return fmt.Errorf("%s被拒绝: %s", name, r.GetError())
	}
	return nil
}

func checkAdmission(bots []BotConfig, stops []string, results []*botworkerpb.BotItemResult, err error) error {
	if err = validateBatchReceipt(bots, stops, results, err); err != nil {
		return err
	}
	for _, r := range results {
		if !r.GetAccepted() && !(len(stops) > 0 && r.GetStatus() == "already-stopped") {
			return fmt.Errorf("Bot %s 被拒绝: %s %s", r.GetBotId(), r.GetErrorCode(), r.GetError())
		}
	}
	return nil
}

// 批量请求允许部分拒绝，数量和顺序仍必须与提交项逐一对应。
func validateBatchReceipt(bots []BotConfig, stops []string, results []*botworkerpb.BotItemResult, err error) error {
	if err != nil {
		return err
	}
	if len(results) != len(bots)+len(stops) {
		return fmt.Errorf("Bot 回执数量不符")
	}
	for n, r := range results {
		var expected string
		if len(stops) > 0 {
			expected = stops[n]
		} else {
			expected = bots[n].ID
		}
		if r == nil || r.GetBotId() != expected {
			return fmt.Errorf("Bot 回执标识不符")
		}
	}
	return nil
}

func unaryCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), grpcUnaryTimeout)
}

// unaryError 记录本次调用的错误，子进程状态由独立的事件流判断。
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
			Target:                 c.Target,
			SessionId:              c.SessionID,
			Generation:             c.Generation,
			ConfigHash:             c.ConfigHash,
			CohortKey:              c.CohortKey,
			ResumeStepId:           c.ResumeStepID,
			ConnectNotBeforeUnixMs: c.ConnectNotBefore,
			CorrelationSeed:        c.CorrelationSeed,
			DisablePhysics:         c.DisablePhysics, ViewDistance: int32(c.ViewDistance),
			Server: c.Server,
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
	if err = validateBatchReceipt(c.Bots, nil, resp.GetResults(), err); err != nil {
		t.unaryError("create-bots", err)
		evt.Error = err.Error()
		for _, bc := range c.Bots {
			evt.Results = append(evt.Results, BotItemResult{BotID: bc.ID, Accepted: false, Skipped: false, Status: "error", ErrorCode: "GRPC_TRANSPORT", Error: err.Error()})
		}
	} else {
		evt.Results = botItemResultsFromProto(resp.Results)
		evt.Accepted = true
		for _, result := range evt.Results {
			evt.Accepted = evt.Accepted && result.Accepted
		}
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
	if err = validateBatchReceipt(nil, c.BotIds, resp.GetResults(), err); err != nil {
		t.unaryError("stop-bots", err)
		evt.Error = err.Error()
		for _, id := range c.BotIds {
			evt.Results = append(evt.Results, BotItemResult{BotID: id, Accepted: false, Status: "error", ErrorCode: "GRPC_TRANSPORT", Error: err.Error()})
		}
	} else {
		evt.Results = botItemResultsFromProto(resp.Results)
		evt.Accepted = true
		for _, result := range evt.Results {
			evt.Accepted = evt.Accepted && stopConfirmed(result)
		}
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
			BaseAtMs:                occ.BaseAtMS, JitterOffsetMs: occ.JitterOffsetMS,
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

// 每次仅向本机提交一个计划。缺少、重复或串到其它计划的回执均不能证明执行结果。
func scheduleReceipt[T interface{ GetScheduleRunId() string }](id string, results []T, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, err
	}
	if id == "" || len(results) != 1 || results[0].GetScheduleRunId() != id {
		return zero, fmt.Errorf("命令计划回执数量或标识不匹配")
	}
	return results[0], nil
}

func (t *grpcTransport) unaryScheduleApply(c CommandScheduleCommand) {
	ctx, cancel := unaryCtx()
	defer cancel()
	item := scheduleItemToProto(c)
	resp, err := t.client.ApplyCommandSchedules(ctx, &botworkerpb.ApplyCommandSchedulesRequest{Items: []*botworkerpb.CommandScheduleItem{item}})
	r, err := scheduleReceipt(c.ScheduleRunID, resp.GetResults(), err)
	evt := &BotWorkerEvent{Evt: "command-schedule-accepted", RequestID: c.RequestID}
	if err != nil {
		t.unaryError("command-schedule", err)
		evt.Error = err.Error()
	} else {
		evt.ScheduleRunID = r.ScheduleRunId
		evt.Accepted = r.Accepted
		evt.AlreadyCancelled = r.AlreadyCancelled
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
	r, err := scheduleReceipt(c.ScheduleRunID, resp.GetResults(), err)
	evt := &BotWorkerEvent{Evt: "command-schedule-release-result", RequestID: c.RequestID}
	if err != nil {
		t.unaryError("command-schedule-release", err)
		evt.Error = err.Error()
	} else {
		evt.ScheduleRunID = r.ScheduleRunId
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
	r, err := scheduleReceipt(c.ScheduleRunID, resp.GetResults(), err)
	evt := &BotWorkerEvent{Evt: "command-schedule-cancel-result", RequestID: c.RequestID}
	if err != nil {
		t.unaryError("command-schedule-cancel", err)
		evt.Error = err.Error()
	} else {
		evt.ScheduleRunID = r.ScheduleRunId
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
		ID:     b.Id,
		Status: botStatusFromProto(b.Status),
		Name:   b.Name,
		Health: b.Health,
		Food:   int(b.Food), Dimension: b.Dimension,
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
		out.BotID = p.ScriptProgress.BotId
		out.Step = p.ScriptProgress.Step
		out.Status = p.ScriptProgress.Status
		out.Progress = int(p.ScriptProgress.Progress)
		out.Total = int(p.ScriptProgress.Total)
		out.Error = p.ScriptProgress.Error
	case *botworkerpb.BotWorkerEvent_CommandScheduleResult:
		r := p.CommandScheduleResult
		out.Evt = "command-schedule-result"
		out.ScheduleRunID = r.ScheduleRunId
		out.RunID, out.RunUUID, out.BotUUID = r.RunId, r.RunUuid, r.BotUuid
		out.Generation, out.StepID, out.ActionRunID = r.Generation, r.StepId, r.ActionRunId
		out.CommandID, out.CorrelationToken = r.CommandId, r.CorrelationToken
		out.Occurrence, out.Attempt = int(r.Occurrence), int(r.Attempt)
		out.DurationMs, out.ObservedAtUnixMs = r.DurationMs, r.ObservedAtUnixMs
		out.Status, out.PlannedAtUnixMs = scheduleResultStatusFromProto(r.Status), r.PlannedAtUnixMs
		if r.SentAtUnixMs > 0 {
			sent := r.SentAtUnixMs
			out.SentAtUnixMs = &sent
		}
		out.ErrorCode, out.Message = r.ErrorCode, r.Message
		for _, x := range r.AttemptErrors {
			out.AttemptErrors = append(out.AttemptErrors, CommandAttemptError{Attempt: int(x.Attempt), ErrorCode: x.ErrorCode, Message: x.Message, ObservedAtUnixMs: x.ObservedAtUnixMs})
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
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_CONNECT_TIMEOUT:        "CONNECT_TIMEOUT",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_CONNECT_ENDED:          "CONNECT_ENDED",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_PATHFINDER_UNAVAILABLE: "PATHFINDER_UNAVAILABLE",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_PATH_NOT_FOUND:         "PATH_NOT_FOUND",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_MOVE_TIMEOUT:           "MOVE_TIMEOUT",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_TARGET_NOT_FOUND:       "TARGET_NOT_FOUND",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_ATTACK_ASSERTION_UNMET: "ATTACK_ASSERTION_UNMET",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_ATTACK_ACTIVITY_UNMET:  "ATTACK_ACTIVITY_UNMET",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_RESPAWN_LIMIT_EXCEEDED: "RESPAWN_LIMIT_EXCEEDED",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_PROBE_EVENT_TIMEOUT:    "PROBE_EVENT_TIMEOUT",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_BARRIER_TIMEOUT:        "BARRIER_TIMEOUT",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_ACTION_CANCELLED:       "ACTION_CANCELLED",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_ACTION_INTERNAL_ERROR:  "ACTION_INTERNAL_ERROR",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_RESPAWN_TIMEOUT:        "RESPAWN_TIMEOUT",
		botworkerpb.ActionErrorCode_ACTION_ERROR_CODE_CHAT_NOT_READY:         "CHAT_NOT_READY",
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
