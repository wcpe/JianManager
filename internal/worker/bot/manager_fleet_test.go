package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pb "github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
)

func TestManagerPendingRequestTimeoutRemovesWaiter(t *testing.T) {
	mgr := NewManager(ManagerConfig{RequestTimeout: 20 * time.Millisecond})
	mgr.running = true
	mgr.transport = &grpcTransport{client: &testFleetClient{gate: t.Context().Done()}, inject: mgr.handleEvent}

	_, err := mgr.ApplyBotBatch(context.Background(), "request-timeout", "batch-1", "key-1", []BotConfig{{ID: "bot-1"}})
	require.ErrorContains(t, err, "等待 Bot Worker 回执超时")
	require.Zero(t, mgr.PendingRequestCount())

	mgr.handleEvent(&BotWorkerEvent{Evt: "batch-result", RequestID: "request-timeout"})
	require.Zero(t, mgr.PendingRequestCount())
	require.Empty(t, mgr.DesiredSnapshot())
}

func TestManagerProcessExitReleasesPendingRequest(t *testing.T) {
	mgr := NewManager(ManagerConfig{RequestTimeout: time.Second})
	mgr.running = true
	mgr.transport = &grpcTransport{client: &testFleetClient{gate: t.Context().Done()}, inject: mgr.handleEvent}

	errCh := make(chan error, 1)
	go func() {
		_, err := mgr.RequestFleetSnapshot(context.Background(), "request-exit")
		errCh <- err
	}()

	require.Eventually(t, func() bool { return mgr.PendingRequestCount() == 1 }, time.Second, time.Millisecond)
	mgr.mu.Lock()
	mgr.running = false
	mgr.failPendingLocked(fmt.Errorf("Bot Worker 进程已退出"))
	mgr.mu.Unlock()

	require.ErrorContains(t, <-errCh, "进程已退出")
	require.Zero(t, mgr.PendingRequestCount())
}

func TestFleetIPCRoundTripPreservesFrozenFields(t *testing.T) {
	signalCommand := SignalActionsCommand{
		Cmd:       "signal-actions",
		RequestID: "request-signal",
		Signals: []ActionSignal{{
			SignalID: "signal-1", BotID: "bot-1", SessionID: "run-1", Generation: 3,
			ActionRunID: "action-1", StepID: "step-1", Type: "probe",
			CorrelationToken: "token-1", Payload: json.RawMessage(`{"ok":true}`), ObservedAt: 123,
		}},
	}
	payload, err := json.Marshal(signalCommand)
	require.NoError(t, err)
	var decodedSignal SignalActionsCommand
	require.NoError(t, json.Unmarshal(payload, &decodedSignal))
	require.Equal(t, signalCommand, decodedSignal)
	require.Contains(t, string(payload), `"cmd":"signal-actions"`)

	createCommand := CreateBotsCommand{
		Cmd:  "create-bots",
		Bots: []BotConfig{{ID: "bot-1", ConnectNotBefore: 456}},
	}
	payload, err = json.Marshal(createCommand)
	require.NoError(t, err)
	var rawCreate map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(payload, &rawCreate))
	var rawBots []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rawCreate["bots"], &rawBots))
	require.Contains(t, rawBots[0], "connectNotBefore")
	require.NotContains(t, rawBots[0], "connectNotBeforeUnixMs")
	var decodedCreate CreateBotsCommand
	require.NoError(t, json.Unmarshal(payload, &decodedCreate))
	require.EqualValues(t, 456, decodedCreate.Bots[0].ConnectNotBefore)

	resultPayload, err := json.Marshal(SignalItemResult{SignalID: "signal-1", Accepted: true, Status: "accepted"})
	require.NoError(t, err)
	require.Contains(t, string(resultPayload), `"status":"accepted"`)
	var decodedResult SignalItemResult
	require.NoError(t, json.Unmarshal(resultPayload, &decodedResult))
	require.Equal(t, "accepted", decodedResult.Status)
}

func TestManagerWorkerExitIsNotDroppedForBufferedSubscriber(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	mgr.capacity.WorkerEpoch = "epoch-exit"
	mgr.capacity.WorkerEpochGeneration = 7
	events, cancel := mgr.SubscribeEvents(1)
	defer cancel()
	// 先塞满订阅缓冲，模拟慢消费者；worker-exit 必须仍可达。
	mgr.handleEvent(&BotWorkerEvent{Evt: "bot-event", BotID: "bot-1"})
	require.Eventually(t, func() bool {
		return len(events) == 1
	}, time.Second, time.Millisecond)

	mgr.mu.Lock()
	exitEvent, cb := mgr.invalidateRuntimeLocked("bot-worker 进程已退出", fmt.Errorf("Bot Worker 进程已退出"))
	mgr.mu.Unlock()
	if cb != nil {
		cb(exitEvent)
	}

	deadline := time.After(2 * time.Second)
	for {
		select {
		case event := <-events:
			if event.Evt != "worker-exit" {
				// 允许看到 worker-exit 前残留的 runtime 事件，但不能丢退出信号。
				continue
			}
			require.Equal(t, "epoch-exit", event.WorkerEpoch)
			require.EqualValues(t, 7, event.WorkerEpochGeneration)
			return
		case <-deadline:
			t.Fatal("订阅缓冲已满时仍必须收到 worker-exit")
		}
	}
}

func TestManagerFleetSnapshotResultAuthoritativelyClearsCache(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	mgr.bots["ghost-bot"] = &BotState{ID: "ghost-bot", Status: "connected"}

	mgr.handleEvent(&BotWorkerEvent{Evt: "fleet-snapshot-result", RequestID: "snapshot-empty", Bots: []BotState{}})

	require.Empty(t, mgr.FleetSnapshot(""))
}

func TestManagerFleetSnapshotTransportErrorIsNotAnEmptySuccess(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	mgr.running = true
	mgr.bots["live"] = &BotState{ID: "live", Status: "connected"}
	mgr.transport = &grpcTransport{
		client: &testFleetClient{snapshotErr: fmt.Errorf("temporary failure")},
		inject: mgr.handleEvent,
	}

	_, err := mgr.RequestFleetSnapshot(context.Background(), "snapshot-error")
	require.ErrorContains(t, err, "temporary failure")
	state, ok := mgr.GetBot("live")
	require.True(t, ok, "失败响应不能冒充权威空快照")
	require.Equal(t, "connected", state.Status)
	require.Zero(t, mgr.PendingRequestCount())
}

func TestManagerFleetSnapshotTracksEpochCapacityAndBots(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	mgr.handleEvent(&BotWorkerEvent{
		Evt:                   "worker-ready",
		WorkerEpoch:           "epoch-1",
		WorkerEpochGeneration: 3,
		MaxBots:               50,
		Features:              []string{"fleet-v1", "batch-result"},
		CapacityGeneration:    7,
		BotWorkerVersion:      "0.4.0",
	})
	mgr.handleEvent(&BotWorkerEvent{
		Evt:                "heartbeat",
		ActiveBots:         2,
		ConnectingBots:     1,
		RSSBytes:           1024,
		EventLoopP95Ms:     12.5,
		CapacityGeneration: 8,
	})
	mgr.handleEvent(&BotWorkerEvent{Evt: "bot-state", Bots: []BotState{{ID: "bot-1", Status: "connected", SessionID: "run-1", Generation: 2, EventSeq: 9}}})

	capacity := mgr.CapacitySnapshot()
	require.True(t, capacity.Ready)
	require.False(t, capacity.Legacy)
	require.Equal(t, 50, capacity.MaxBots)
	require.Equal(t, 2, capacity.ActiveBots)
	require.Equal(t, 1, capacity.ConnectingBots)
	require.EqualValues(t, 8, capacity.CapacityGeneration)
	require.Equal(t, "epoch-1", capacity.WorkerEpoch)
	require.EqualValues(t, 3, capacity.WorkerEpochGeneration)

	mgr.handleEvent(&BotWorkerEvent{Evt: "heartbeat", ActiveBots: 4, ConnectingBots: 2, CapacityGeneration: 8})
	require.EqualValues(t, 8, mgr.CapacitySnapshot().CapacityGeneration, "即时利用率变化不应递增容量语义世代")

	fleet := mgr.FleetSnapshot("")
	require.Len(t, fleet, 1)
	require.Equal(t, "run-1", fleet[0].SessionID)
	require.EqualValues(t, 9, fleet[0].EventSeq)
}

func TestManagerMergeBotStateFencesEpochAndEventSequence(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	mgr.handleEvent(&BotWorkerEvent{Evt: "bot-state", Bots: []BotState{{
		ID: "bot-1", Status: "connected", WorkerEpochGeneration: 3, EventSeq: 10,
	}}})

	mgr.handleEvent(&BotWorkerEvent{Evt: "bot-state", Bots: []BotState{{
		ID: "bot-1", Status: "stopped", WorkerEpochGeneration: 2, EventSeq: 99,
	}}})
	state, ok := mgr.GetBot("bot-1")
	require.True(t, ok, "旧 epoch 的停止事件不能删除当前 Bot")
	require.Equal(t, "connected", state.Status)

	mgr.handleEvent(&BotWorkerEvent{Evt: "bot-state", Bots: []BotState{{
		ID: "bot-1", Status: "disconnected", WorkerEpochGeneration: 3, EventSeq: 10,
	}}})
	state, ok = mgr.GetBot("bot-1")
	require.True(t, ok)
	require.Equal(t, "connected", state.Status, "同 epoch 的重复 eventSeq 必须丢弃")

	mgr.handleEvent(&BotWorkerEvent{Evt: "bot-state", Bots: []BotState{{
		ID: "bot-1", Status: "connecting", WorkerEpochGeneration: 4, EventSeq: 1,
	}}})
	state, ok = mgr.GetBot("bot-1")
	require.True(t, ok)
	require.Equal(t, "connecting", state.Status)
	require.EqualValues(t, 4, state.WorkerEpochGeneration)
	require.EqualValues(t, 1, state.EventSeq, "更高 epoch 应允许 eventSeq 重置")
}

func TestManagerRejectsStaleGRPCEvents(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	mgr.capacity = BotCapacitySnapshot{
		Ready: true, ActiveBots: 7, ConnectingBots: 2,
		CapacityGeneration: 20, WorkerEpoch: "epoch-current", WorkerEpochGeneration: 5,
	}
	mgr.readyCh = make(chan struct{})
	mgr.bots["bot-1"] = &BotState{
		ID: "bot-1", Status: "connected", WorkerEpochGeneration: 5, EventSeq: 8,
	}
	waiter := make(chan pendingRequestResult, 1)
	mgr.pending["late-request"] = pendingRequest{result: waiter}
	mgr.running = true
	mgr.activeReaderGeneration = 5
	for _, evt := range []*BotWorkerEvent{
		{Evt: "worker-ready", WorkerEpoch: "epoch-old", WorkerEpochGeneration: 4, MaxBots: 1},
		{Evt: "heartbeat", ActiveBots: 99, ConnectingBots: 99, CapacityGeneration: 99},
		{Evt: "bot-state", Bots: []BotState{{ID: "bot-1", Status: "disconnected", WorkerEpochGeneration: 4, EventSeq: 99}}},
		{Evt: "batch-result", RequestID: "late-request"},
	} {
		mgr.handleReaderEvent(evt, 4)
	}

	capacity := mgr.CapacitySnapshot()
	require.Equal(t, "epoch-current", capacity.WorkerEpoch)
	require.Equal(t, 7, capacity.ActiveBots)
	require.Equal(t, 2, capacity.ConnectingBots)
	require.EqualValues(t, 20, capacity.CapacityGeneration)
	select {
	case <-mgr.readyCh:
		t.Fatal("旧 reader 的 worker-ready 不得关闭当前 readyCh")
	default:
	}
	state, ok := mgr.GetBot("bot-1")
	require.True(t, ok)
	require.Equal(t, "connected", state.Status)
	require.Equal(t, 1, mgr.PendingRequestCount(), "旧 reader 的 batch-result 不得完成当前 pending")
	select {
	case <-waiter:
		t.Fatal("旧 reader 的回执不得唤醒当前 waiter")
	default:
	}
}

// 同步准入与异步回执都走真实的 gRPC 适配层；用门闩模拟迟到回执。
type testFleetClient struct {
	pb.BotWorkerServiceClient
	gate        <-chan struct{}
	snapshotErr error
}

func (c *testFleetClient) CreateBots(ctx context.Context, req *pb.CreateBotsRequest, _ ...grpc.CallOption) (*pb.CreateBotsResponse, error) {
	if c.gate != nil {
		select {
		case <-c.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	resp := &pb.CreateBotsResponse{}
	for _, cfg := range req.Bots {
		resp.Results = append(resp.Results, &pb.BotItemResult{BotId: cfg.Id, Accepted: true, Status: "connecting"})
	}
	return resp, nil
}

func (c *testFleetClient) GetFleetSnapshot(ctx context.Context, _ *pb.GetFleetSnapshotRequest, _ ...grpc.CallOption) (*pb.GetFleetSnapshotResponse, error) {
	if c.snapshotErr != nil {
		return nil, c.snapshotErr
	}
	select {
	case <-c.gate:
		return &pb.GetFleetSnapshotResponse{}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestManagerApplyBotBatchWaitsForMatchingResult(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	mgr.running = true
	mgr.transport = &grpcTransport{client: &testFleetClient{}, inject: mgr.handleEvent}
	evt, err := mgr.ApplyBotBatch(t.Context(), "request-1", "batch-1", "key-1", []BotConfig{{ID: "bot-1"}})
	require.NoError(t, err)
	require.Equal(t, "request-1", evt.RequestID)
	require.Equal(t, "batch-1", evt.BatchID)
	require.Equal(t, "key-1", evt.IdempotencyKey)
	require.Len(t, evt.Results, 1)
	require.Equal(t, "bot-1", evt.Results[0].BotID)
	require.True(t, evt.Results[0].Accepted)
	require.Zero(t, mgr.PendingRequestCount())
}

type malformedAdmissionClient struct {
	pb.BotWorkerServiceClient
	results []*pb.BotItemResult
}

func (c malformedAdmissionClient) CreateBots(context.Context, *pb.CreateBotsRequest, ...grpc.CallOption) (*pb.CreateBotsResponse, error) {
	return &pb.CreateBotsResponse{Results: c.results}, nil
}

func TestManagerRejectsMalformedAdmissionBeforeReplay(t *testing.T) {
	first := &pb.BotItemResult{BotId: "first", Accepted: true}
	for name, results := range map[string][]*pb.BotItemResult{
		"missing": {first}, "nil": {first, nil}, "duplicate": {first, first}, "wrong": {first, {BotId: "other", Accepted: true}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestShard(4, 0)
			m.transport = &grpcTransport{client: malformedAdmissionClient{results: results}, inject: m.handleEvent}
			evt, err := m.ApplyBotBatch(t.Context(), "apply", "batch", "key", []BotConfig{{ID: "first"}, {ID: "second"}})
			require.NoError(t, err)
			require.NotEmpty(t, evt.Error)
			require.Len(t, evt.Results, 2)
			for _, r := range evt.Results {
				require.False(t, r.Accepted)
			}
			require.Empty(t, m.DesiredSnapshot())
		})
	}
}

func TestManagerStartCancellationStopsWaitingForSocket(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	mgr := NewManager(ManagerConfig{BinaryPath: "cmd.exe"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	err := mgr.Start(ctx)
	require.Error(t, err)
	require.Less(t, time.Since(start), 2*time.Second)
	mgr.Stop()
}

func TestManagerMissingBinaryDoesNotFallback(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	mgr := NewManager(ManagerConfig{})
	defer mgr.Stop()
	require.ErrorContains(t, mgr.Start(t.Context()), "bot_worker.binary")
	require.False(t, mgr.IsRunning())
	require.False(t, mgr.CapacitySnapshot().Ready)
}

// 同一订阅跨受管切换和回滚继续使用。退出消息只能淘汰对应代次，后续代次的状态、心跳和动作必须可达。
func TestSubscriberSurvivesRuntimeReplacement(t *testing.T) {
	sub := newEventSubscriber(8)
	defer sub.stop()
	receive := func(kind string, generation int64) {
		t.Helper()
		select {
		case event := <-sub.out:
			require.Equal(t, kind, event.Evt)
			require.Equal(t, generation, event.WorkerEpochGeneration)
		case <-time.After(time.Second):
			t.Fatalf("第 %d 代事件 %s 未送达", generation, kind)
		}
	}
	for old := int64(1); old <= 3; old++ {
		require.True(t, sub.enqueue(&BotWorkerEvent{Evt: "worker-exit", WorkerEpochGeneration: old}))
		receive("worker-exit", old)
		require.True(t, sub.shouldDropInFlight(&BotWorkerEvent{Evt: "bot-state", WorkerEpochGeneration: old}))
		require.True(t, sub.enqueue(&BotWorkerEvent{Evt: "action-event", WorkerEpochGeneration: old}))
		receive("action-event", old)
		for _, kind := range []string{"worker-ready", "heartbeat", "bot-state"} {
			require.True(t, sub.enqueue(&BotWorkerEvent{Evt: kind, WorkerEpochGeneration: old + 1}))
			receive(kind, old+1)
		}
		require.True(t, sub.shouldDropInFlight(&BotWorkerEvent{Evt: "heartbeat", WorkerEpochGeneration: old}))
	}
}

func TestSubscriberLateExitKeepsNewRuntime(t *testing.T) {
	s := &eventSubscriber{out: make(chan *BotWorkerEvent, 4), limit: 8, retiredThrough: -1}
	fresh := &BotWorkerEvent{Evt: "bot-state", WorkerEpochGeneration: 3}
	older := &BotWorkerEvent{Evt: "bot-state", WorkerEpochGeneration: 2}
	s.out <- &BotWorkerEvent{Evt: "heartbeat", WorkerEpochGeneration: 3}
	s.out <- older
	require.True(t, s.enqueue(fresh))
	require.True(t, s.enqueue(&BotWorkerEvent{Evt: "worker-exit", WorkerEpochGeneration: 2}))
	require.True(t, s.enqueue(older))
	require.Equal(t, "heartbeat", s.next().Evt)
	require.Same(t, fresh, s.next())
	require.Equal(t, "worker-exit", s.next().Evt)
	require.Nil(t, s.next())
}
