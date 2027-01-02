package bot

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestRuntimeNativeUpgrade 在临时目录以真实进程验证握手、双分片换代和延迟连接的快照。
// 不向外部服务器发包。只使用测试者提供的两份官方安装文件。
func TestRuntimeNativeUpgrade(t *testing.T) {
	old, candidate := os.Getenv("JM_TEST_MCBOT_PREVIOUS"), os.Getenv("JM_TEST_MCBOT_CANDIDATE")
	if old == "" || candidate == "" {
		t.Skip("需提供用于测试的两份 mcbot 发行文件")
	}
	contents, err := os.ReadFile(old)
	require.NoError(t, err)
	next, err := os.ReadFile(candidate)
	require.NoError(t, err)
	candidateBuild, err := inspectRuntimeImage(candidate)
	require.NoError(t, err)
	expected := candidateBuild.version
	path := filepath.Join(t.TempDir(), runtimeAssetName())
	require.NoError(t, os.WriteFile(path, contents, 0755))
	n := 2
	mgr := NewShardedManager(ShardedManagerConfig{Shards: n, MaxBots: 20, NewShard: func(i, capacity int) *Manager { return NewManager(ManagerConfig{BinaryPath: path, ShardIndex: i}) }})
	defer mgr.Stop()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	require.NoError(t, mgr.Start(ctx))
	require.NoError(t, mgr.WaitReady(ctx))
	events, unsubscribe := mgr.SubscribeEvents(64)
	defer unsubscribe()
	before := mgr.CapacitySnapshot()
	require.True(t, before.Ready)
	digest := fmt.Sprintf("%x", sha256.Sum256(next))
	client := runtimeHTTP(t, expected, string(next), digest, len(next), nil)
	req := RuntimeRequest{Update: true, Version: expected, SHA256: digest}
	result, err := mgr.ManageRuntime(ctx, client, req)
	require.NoError(t, err)
	require.True(t, result.Updated)
	require.Equal(t, expected, result.CurrentVersion)
	after := mgr.CapacitySnapshot()
	require.True(t, after.Ready)
	require.Greater(t, after.CapacityGeneration, before.CapacityGeneration)
	require.Len(t, after.ShardEpochs, n)
	for i, v := range after.ShardEpochs {
		require.Greater(t, v.Generation, before.ShardEpochs[i].Generation)
	}
	stable, err := mgr.ManageRuntime(ctx, client, req)
	require.NoError(t, err)
	require.False(t, stable.Updated)
	require.Equal(t, after.WorkerEpochGeneration, mgr.CapacitySnapshot().WorkerEpochGeneration)
	// mcbot 在计划时间到来前应已确认归属，避免首次全量快照误判为需要重建。
	cfg := BotConfig{ID: "bot-a", Name: "ProbeLab", Username: "ProbeLab", Host: "127.0.0.1", Port: 25565, Version: "1.20.1", Auth: "offline", Behavior: "roam", SessionID: "run-a", Generation: 1, ConfigHash: "cfg-a", ConnectNotBefore: time.Now().Add(2 * time.Minute).UnixMilli()}
	created, err := mgr.ApplyBotBatch(ctx, "create", "batch", "batch-a", []BotConfig{cfg})
	require.NoError(t, err)
	require.Len(t, created.Results, 1)
	require.True(t, created.Results[0].Accepted)
	fleet, err := mgr.RequestFleetSnapshot(ctx, "check")
	require.NoError(t, err)
	require.Len(t, fleet.Bots, 1)
	snapshot := fleet.Bots[0]
	require.Equal(t, cfg.ID, snapshot.ID)
	require.Equal(t, cfg.SessionID, snapshot.SessionID)
	require.Equal(t, cfg.Generation, snapshot.Generation)
	require.Equal(t, cfg.ConfigHash, snapshot.ConfigHash)
	require.Equal(t, after.WorkerEpochGeneration, snapshot.WorkerEpochGeneration)
	// 更新之前打开的订阅必须继续收到新进程的周期状态。到期前停止，不发起游戏连接。
	waitForReplacementState(t, events, after, cfg.ID)
	require.True(t, mgr.runtimeBusy())
	_, err = mgr.StopBotBatch(ctx, "stop", []string{cfg.ID}, 2, "test complete")
	require.NoError(t, err)
}

func waitForReplacementState(t *testing.T, events <-chan *BotWorkerEvent, after BotCapacitySnapshot, id string) {
	t.Helper()
	timer := time.NewTimer(25 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event, open := <-events:
			require.True(t, open, "升级不应关闭已有订阅")
			if event.Evt != "bot-state" {
				continue
			}
			for _, bot := range event.Bots {
				if bot.ID == id && bot.Status == "connecting" {
					require.Equal(t, after.ShardEpochs[event.ShardIndex].Generation, event.WorkerEpochGeneration)
					return
				}
			}
		case <-timer.C:
			t.Fatal("升级后未能从已有订阅读到新分片的状态")
		}
	}
}
