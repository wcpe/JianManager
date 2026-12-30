package bot

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestManagedStopShardSnapshot(t *testing.T) {
	s := newRetrySharded(t, 2, 8, newFakeShardEnv(2))
	shards, known := s.ManagedStopSnapshot()
	require.True(t, known)
	require.Empty(t, shards)
	m := s.shards[1]
	m.starting = true
	_, known = s.ManagedStopSnapshot()
	require.False(t, known)
	m.starting = false
	markShardStarted(m)
	_, known = s.ManagedStopSnapshot()
	require.False(t, known, "缺少子进程 PID 和启动代")
	m.cmd = &exec.Cmd{Process: &os.Process{Pid: 123}}
	m.activeReaderGeneration = 2
	m.capacity.WorkerEpochGeneration = 2
	shards, known = s.ManagedStopSnapshot()
	require.True(t, known)
	require.Len(t, shards, 1, "零连接的分片仍有子进程")
	require.Equal(t, 123, shards[0].PID)
	require.Zero(t, shards[0].Connections)
	m.handleEvent(&BotWorkerEvent{Evt: "heartbeat", ActiveBots: 1, ConnectingBots: 1})
	shards, known = s.ManagedStopSnapshot()
	require.False(t, known, "容量尚未和连接身份对齐")
	require.Equal(t, 2, shards[0].Connections)
	m.handleEvent(&BotWorkerEvent{Evt: "bot-state", Bots: []BotState{
		{ID: "bot-a", SessionID: "session-a", Status: "connected"},
		{ID: "bot-b", SessionID: "session-b", Status: "connecting"},
		{ID: "bot-c", Status: "disconnected"},
	}})
	shards, known = s.ManagedStopSnapshot()
	require.True(t, known)
	require.Len(t, shards, 1)
	require.Equal(t, 1, shards[0].Index)
	require.Equal(t, 2, shards[0].Connections)
	require.NotContains(t, shards[0].Generation, "session-a")
	m.bots["bot-a"].EventSeq++
	again, known := s.ManagedStopSnapshot()
	require.True(t, known)
	require.Equal(t, shards, again)
	m.bots["bot-a"].SessionID = "session-next"
	changed, known := s.ManagedStopSnapshot()
	require.True(t, known)
	require.NotEqual(t, shards[0].Generation, changed[0].Generation)
	m.cmd.Process.Pid++
	next, known := s.ManagedStopSnapshot()
	require.True(t, known)
	require.Equal(t, 124, next[0].PID)
	require.NotEqual(t, changed[0].Generation, next[0].Generation)
	m.bots["bot-a"].WorkerEpoch = "old"
	_, known = s.ManagedStopSnapshot()
	require.False(t, known)
	m.bots["bot-a"].WorkerEpoch = m.capacity.WorkerEpoch
	m.capacity.ObservedAt = time.Now().Add(-time.Minute)
	_, known = s.ManagedStopSnapshot()
	require.False(t, known)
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
		_, known := m.ManagedStopSnapshot()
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
