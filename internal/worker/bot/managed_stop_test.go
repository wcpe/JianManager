package bot

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	pb "github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
)

type managedFleetClient struct {
	pb.BotWorkerServiceClient
	bots []*pb.BotStateSnapshot
	stop func(context.Context, *pb.StopBotsRequest) (*pb.StopBotsResponse, error)
}

func (c *managedFleetClient) GetFleetSnapshot(context.Context, *pb.GetFleetSnapshotRequest, ...grpc.CallOption) (*pb.GetFleetSnapshotResponse, error) {
	return &pb.GetFleetSnapshotResponse{Bots: c.bots}, nil
}

func (c *managedFleetClient) StopBots(ctx context.Context, req *pb.StopBotsRequest, _ ...grpc.CallOption) (*pb.StopBotsResponse, error) {
	return c.stop(ctx, req)
}

func TestManagedStopShardSnapshot(t *testing.T) {
	s := newRetrySharded(t, 2, 8, newFakeShardEnv(2))
	shards, known := s.ManagedStopSnapshot(t.Context())
	require.True(t, known)
	require.Empty(t, shards)
	m := s.shards[1]
	m.starting = true
	_, known = s.ManagedStopSnapshot(t.Context())
	require.False(t, known)
	m.starting = false
	markShardStarted(m)
	_, known = s.ManagedStopSnapshot(t.Context())
	require.False(t, known, "缺少子进程 PID 和启动代")
	m.cmd = &exec.Cmd{Process: &os.Process{Pid: 123}}
	m.waitDone = make(chan struct{})
	client := &managedFleetClient{}
	m.transport.client = client
	m.activeReaderGeneration = 2
	m.capacity.WorkerEpochGeneration = 2
	shards, known = s.ManagedStopSnapshot(t.Context())
	require.True(t, known)
	require.Len(t, shards, 1, "零连接的分片仍有子进程")
	require.Equal(t, 123, shards[0].PID)
	require.Zero(t, shards[0].Connections)
	m.handleEvent(&BotWorkerEvent{Evt: "heartbeat", ActiveBots: 1, ConnectingBots: 1})
	shards, known = s.ManagedStopSnapshot(t.Context())
	require.False(t, known, "容量尚未和连接身份对齐")
	require.Equal(t, 2, shards[0].Connections)
	client.bots = []*pb.BotStateSnapshot{
		{Id: "bot-a", SessionId: "session-a", Status: pb.BotStatus_BOT_STATUS_CONNECTED},
		{Id: "bot-b", SessionId: "session-b", Status: pb.BotStatus_BOT_STATUS_CONNECTING},
		{Id: "bot-c", Status: pb.BotStatus_BOT_STATUS_DISCONNECTED},
	}
	for _, b := range client.bots {
		b.WorkerEpoch = m.capacity.WorkerEpoch
		b.WorkerEpochGeneration = 2
	}
	shards, known = s.ManagedStopSnapshot(t.Context())
	require.True(t, known)
	require.Len(t, shards, 1)
	require.Equal(t, 1, shards[0].Index)
	require.Equal(t, 2, shards[0].Connections)
	require.NotContains(t, shards[0].Generation, "session-a")
	require.Len(t, shards[0].Sessions, 2)
	require.NotContains(t, shards[0].Sessions, "session-a")
	require.Empty(t, m.bots, "预检不向业务事件或缓存注入快照")
	client.bots[0].EventSeq++
	again, known := s.ManagedStopSnapshot(t.Context())
	require.True(t, known)
	require.Equal(t, shards, again)
	client.bots[0].SessionId = "session-next"
	changed, known := s.ManagedStopSnapshot(t.Context())
	require.True(t, known)
	require.NotEqual(t, shards[0].Generation, changed[0].Generation)
	m.cmd.Process.Pid++
	next, known := s.ManagedStopSnapshot(t.Context())
	require.True(t, known)
	require.Equal(t, 124, next[0].PID)
	require.NotEqual(t, changed[0].Generation, next[0].Generation)
	client.bots[0].WorkerEpoch = "old"
	_, known = s.ManagedStopSnapshot(t.Context())
	require.False(t, known)
	client.bots[0].WorkerEpoch = m.capacity.WorkerEpoch
	m.capacity.ObservedAt = time.Now().Add(-time.Minute)
	_, known = s.ManagedStopSnapshot(t.Context())
	require.False(t, known)
}

func TestManagedBotStatusRequiresCurrentShards(t *testing.T) {
	s := newRetrySharded(t, 2, 8, newFakeShardEnv(2))
	for _, sh := range s.shards {
		sh.binaryPath = ""
	}
	require.Equal(t, "unconfigured", s.ManagedBotStatus().State)
	for _, sh := range s.shards {
		sh.binaryPath = "mcbot"
	}
	require.Equal(t, "not_started", s.ManagedBotStatus().State)
	require.False(t, s.IsRunning())
	for i, sh := range s.shards {
		markShardStarted(sh)
		sh.cmd = &exec.Cmd{Process: &os.Process{Pid: 23 + i}}
		sh.activeReaderGeneration = 1
		sh.capacity.WorkerEpochGeneration = 1
		if i == 0 {
			require.Equal(t, "unavailable", s.ManagedBotStatus().State)
		}
	}
	report := s.ManagedBotStatus()
	require.Equal(t, "ready", report.State)
	require.Equal(t, 2, report.Shards)
	require.Equal(t, 2, report.ReadyShards)
	s.SetManagedStopping(true)
	require.Equal(t, "unavailable", s.ManagedBotStatus().State)
	s.SetManagedStopping(false)
	s.shards[1].capacity.ObservedAt = time.Now().Add(-time.Minute)
	require.Equal(t, "unavailable", s.ManagedBotStatus().State)
	require.Equal(t, 1, s.ManagedBotStatus().ReadyShards)
	s.shards[1].capacity.ObservedAt = time.Now()
	s.shards[1].activeReaderGeneration++
	require.Equal(t, "unavailable", s.ManagedBotStatus().State)
	s.runtimeGate.Lock()
	defer s.runtimeGate.Unlock()
	require.Equal(t, "unknown", s.ManagedBotStatus().State)
}

func TestManagedStopBlocksShardStartAndRecovers(t *testing.T) {
	env := newFakeShardEnv(2)
	env.depsReady.Store(true)
	s := newRetrySharded(t, 2, 8, env)
	s.SetManagedStopping(true)
	s.SetManagedStopping(true)
	require.ErrorIs(t, s.Start(t.Context()), errManagedStopping)
	require.ErrorIs(t, s.launchShard(0), errManagedStopping)
	s.recoverUnreadyShards(t.Context(), "test")
	require.Zero(t, env.totalAttempts())
	m := s.shards[0]
	require.ErrorIs(t, m.Start(t.Context()), errManagedStopping)
	require.ErrorIs(t, m.CreateBots([]BotConfig{{ID: "bot-1"}}), errManagedStopping)
	_, err := m.ApplyBotBatch(t.Context(), "request", "batch", "key", []BotConfig{{ID: "bot-1"}})
	require.ErrorIs(t, err, errManagedStopping)
	s.SetManagedStopping(false)
	s.SetManagedStopping(false)
	s.recoverUnreadyShards(t.Context(), "test")
	require.Equal(t, 2, env.totalAttempts())
	require.NoError(t, m.CreateBots([]BotConfig{{ID: "bot-1"}}))
}

func TestManagedStopRejectsChangedDeniedOrResidualFleet(t *testing.T) {
	for _, mode := range []string{"changed", "wrong-id", "denied", "timeout", "residual", "generation"} {
		t.Run(mode, func(t *testing.T) {
			s := newRetrySharded(t, 1, 8, newFakeShardEnv(1))
			m := s.shards[0]
			markShardStarted(m)
			m.cmd = &exec.Cmd{Process: &os.Process{Pid: 123}}
			m.waitDone = make(chan struct{})
			m.activeReaderGeneration = 2
			m.capacity.WorkerEpochGeneration = 2
			m.capacity.ActiveBots = 1
			b := &pb.BotStateSnapshot{Id: "bot", SessionId: "one", Generation: 7,
				Status: pb.BotStatus_BOT_STATUS_CONNECTED, WorkerEpoch: m.capacity.WorkerEpoch, WorkerEpochGeneration: 2}
			client := &managedFleetClient{bots: []*pb.BotStateSnapshot{b}}
			m.transport.client = client
			shards, known := s.ManagedStopSnapshot(t.Context())
			require.True(t, known)
			require.Error(t, s.StopManagedShard(t.Context(), shards[0]), "未暂停时拒绝断开")
			s.SetManagedStopping(true)
			if mode == "changed" {
				b.SessionId = "two"
			}
			calls := 0
			client.stop = func(_ context.Context, req *pb.StopBotsRequest) (*pb.StopBotsResponse, error) {
				calls++
				require.Equal(t, []string{"bot"}, req.BotIds)
				require.EqualValues(t, 7, req.Generation)
				result := &pb.BotItemResult{BotId: "bot", Accepted: true, Status: "stopped"}
				switch mode {
				case "wrong-id":
					result.BotId = "other"
				case "denied":
					result.Accepted = false
				case "timeout":
					return nil, context.DeadlineExceeded
				case "generation":
					m.capacity.WorkerEpoch = "new"
				}
				if mode != "residual" {
					client.bots = nil
				}
				return &pb.StopBotsResponse{Results: []*pb.BotItemResult{result}}, nil
			}
			require.Error(t, s.StopManagedShard(t.Context(), shards[0]))
			require.Equal(t, mode != "changed", calls == 1)
			require.True(t, m.running)
			require.False(t, m.stopping)
		})
	}
}

func TestManagedStopSuspendsAutoRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(ManagerConfig{})
		starts := 0
		m.startFn = func(context.Context) error {
			starts++
			markShardStarted(m)
			return nil
		}
		m.SetManagedStopping(true)
		m.scheduleAutoRestart()
		synctest.Wait()
		_, known := m.inspectManagedFleet(t.Context())
		require.False(t, known)
		require.Zero(t, starts)
		m.SetManagedStopping(false)
		synctest.Wait()
		require.Equal(t, 1, starts)
		require.False(t, m.autoRestarting)
		m.SetManagedStopping(true)
		m.scheduleAutoRestart()
		synctest.Wait()
		m.rootCancel()
		synctest.Wait()
		require.False(t, m.autoRestarting)
		require.Equal(t, 1, starts)
	})
}

func TestManagedStopResumesInterruptedReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(ManagerConfig{})
		markShardStarted(m)
		m.transport.inject = m.handleEvent
		m.rememberDesiredRunning([]BotConfig{{ID: "bot-1"}})
		m.SetManagedStopping(true)
		result := make(chan error, 1)
		go func() { result <- m.replayDesiredRunning(t.Context()) }()
		synctest.Wait()
		require.Empty(t, result)
		m.SetManagedStopping(false)
		require.NoError(t, <-result)
	})
}
