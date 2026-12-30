package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/localipc"
	"github.com/wcpe/JianManager/internal/worker/bot"
	wgrpc "github.com/wcpe/JianManager/internal/worker/grpc"
	"github.com/wcpe/JianManager/internal/worker/process"
)

func init() { bot.HandleManagedSignalHelper() }

func TestWorkerLocalManagementRefusesConcurrentUpdate(t *testing.T) {
	f := newStopFixture(t)
	busy := true
	f.setStopping = func(paused bool) bool {
		if paused && busy {
			return false
		}
		f.paused.Store(paused)
		return true
	}
	p := f.inspect(t)
	f.reject(t, "prepare_stop", workerStopPreparePayload{OperationID: "op", Fingerprint: p.Fingerprint}, localipc.ErrorUnavailable)
	require.False(t, f.paused.Load())
	require.Nil(t, f.prepared)
	require.Nil(t, f.preview)
	busy = false
	f.call(t, "cancel_stop", f.reserve(t, f.inspect(t)))
	require.False(t, f.paused.Load())
}

// 使用实际 mcbot 验证两片的 gRPC、进程中断和 Wait。推迟拨号，不连接游戏服务器。
func TestWorkerLocalManagementRealBotShards(t *testing.T) {
	binary := os.Getenv("JM_TEST_MCBOT_BINARY")
	if binary == "" {
		t.Skip("未指定本地 mcbot")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	f := newStopFixture(t)
	m := bot.NewShardedManager(bot.ShardedManagerConfig{
		Shards: 2,
		NewShard: func(index, _ int) *bot.Manager {
			return bot.NewManager(bot.ManagerConfig{ShardIndex: index, BinaryPath: binary})
		},
	})
	defer m.Stop()
	s := wgrpc.NewServer(f.manager, "node-a", nil, nil, nil)
	s.SetBotManager(m)
	defer s.SetBotManager(nil)
	f.extra = s.ManagedStopEvidence
	f.stopBots = func(ctx context.Context, targets []process.StopTargetEvidence) error {
		err := s.StopManagedBots(ctx, targets)
		require.NoError(t, err)
		return err
	}
	f.botStatus = s.ManagedBotStatus
	f.setStopping = func(paused bool) bool {
		if !s.TrySetManagedStopping(paused) {
			return false
		}
		f.paused.Store(paused)
		return true
	}
	before := f.call(t, "status", nil).(map[string]any)["bot"].(bot.ManagedBotReport)
	require.Equal(t, "not_started", before.State)
	require.False(t, m.IsRunning())
	require.NoError(t, m.Start(ctx))
	require.NoError(t, m.WaitReady(ctx))
	after := f.call(t, "status", nil).(map[string]any)["bot"].(bot.ManagedBotReport)
	require.Equal(t, "ready", after.State)
	require.Equal(t, 2, after.ReadyShards)
	idle := f.inspect(t)
	require.Empty(t, idle.Blocked)
	require.Empty(t, idle.Interruptions)
	require.Len(t, idle.evidence.Targets, 2)
	event, err := m.ApplyBotBatch(ctx, "req", "batch", "key", []bot.BotConfig{{
		ID: "bot-a", Username: "TestBot", Host: "127.0.0.1", Port: 25565,
		Generation: 4, SessionID: "private-session", ConnectNotBefore: time.Now().Add(time.Hour).UnixMilli(),
	}})
	require.NoError(t, err)
	require.Len(t, event.Results, 1)
	require.True(t, event.Results[0].Accepted)
	require.Eventually(t, func() bool { return m.CapacitySnapshot().ConnectingBots == 1 }, 20*time.Second, 100*time.Millisecond)
	f.reject(t, "prepare_stop", workerStopPreparePayload{OperationID: "op", Fingerprint: idle.Fingerprint}, localipc.ErrorUnavailable)
	p := f.inspect(t)
	require.Empty(t, p.Blocked)
	require.Len(t, p.Interruptions, 1)
	require.Contains(t, p.Interruptions[0], "会话摘要")
	require.NotContains(t, p.Interruptions[0], "private-session")
	f.reject(t, "prepare_stop", workerStopPreparePayload{OperationID: "op", Fingerprint: p.Fingerprint}, localipc.ErrorUnavailable)
	f.call(t, "cancel_stop", f.reserve(t, p))
	require.Equal(t, p.evidence, f.inspect(t).evidence)
	f.call(t, "commit_stop", f.reserve(t, f.inspect(t)))
	require.False(t, m.IsRunning())
	require.EqualValues(t, 1, f.stopped.Load())
}

func TestWorkerLocalManagementBotCommit(t *testing.T) {
	for _, mode := range []string{"idle", "active", "changed", "residual", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			f := newStopFixture(t)
			shard := process.StopTargetEvidence{
				ID: "bot-shard-1", PID: 123, Generation: "a", Active: true, BotShards: 1,
			}
			if mode != "idle" {
				shard.BotConnections = 2
				shard.BotSessions = []string{"session-digest"}
			}
			f.bots = []process.StopTargetEvidence{shard}
			calls := 0
			f.stopBots = func(_ context.Context, expected []process.StopTargetEvidence) error {
				calls++
				require.True(t, f.paused.Load())
				require.Equal(t, []process.StopTargetEvidence{shard}, expected)
				switch mode {
				case "timeout":
					return errors.New("超时")
				case "residual":
					return nil
				}
				f.bots = nil
				return nil
			}
			p := f.inspect(t)
			require.Empty(t, p.Blocked)
			prepare := workerStopPreparePayload{OperationID: "op", Fingerprint: p.Fingerprint}
			if mode != "idle" {
				require.Contains(t, p.Interruptions[0], "session-digest")
				f.reject(t, "prepare_stop", prepare, localipc.ErrorUnavailable)
				prepare.AcceptImpact = true
			} else {
				require.Empty(t, p.Interruptions)
			}
			reply := f.call(t, "prepare_stop", prepare).(map[string]any)
			op := workerStopActionPayload{OperationID: "op", Ticket: reply["ticket"].(string)}
			require.Zero(t, calls)
			if mode == "active" || mode == "idle" {
				f.call(t, "commit_stop", op)
				require.Equal(t, 1, calls)
				require.EqualValues(t, 1, f.stopped.Load())
				return
			}
			if mode == "changed" {
				f.bots[0].Generation = "b"
			}
			f.reject(t, "commit_stop", op, localipc.ErrorUnavailable)
			require.Equal(t, mode != "changed", calls == 1)
			require.False(t, f.paused.Load())
			require.Zero(t, f.stopped.Load())
		})
	}
}
