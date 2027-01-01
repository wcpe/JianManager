package grpc

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/protobuf/proto"
)

const testThrottle = "listeners:\n- host: 0.0.0.0:25565\nconnection_throttle: 4000\nconnection_throttle_limit: 3\n"

func TestBungeePacingConfiguration(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "config.yml")
	require.Zero(t, proxyLoginInterval(dir, 25565))
	for _, bad := range []string{"", "invalid: [", "connection_throttle: 4000", testThrottle + "connection_throttle: 7\n", "listeners: [{host: 'localhost:25565'}]\nconnection_throttle: 0\nconnection_throttle_limit: 3", "listeners: [{host: 'localhost:25565'}]\nconnection_throttle: 4000\nconnection_throttle_limit: -1"} {
		require.NoError(t, os.WriteFile(name, []byte(bad), 0600))
		require.Zero(t, proxyLoginInterval(dir, 25565))
	}
	require.NoError(t, os.WriteFile(name, []byte(testThrottle), 0600))
	require.Zero(t, proxyLoginInterval(dir, 25566))
	require.EqualValues(t, 4250, proxyLoginInterval(dir, 25565))
	other := t.TempDir()
	if os.Symlink(name, filepath.Join(other, "config.yml")) == nil {
		require.Zero(t, proxyLoginInterval(other, 25565))
	}
}

func TestBungeePacingLocalOnly(t *testing.T) {
	a := validRunningAssignment("tester", 1)
	a.Host = "192.0.2.5"
	_, ok := pacedBotTarget(a)
	require.False(t, ok)
	a.Host = "[::1]"
	_, ok = pacedBotTarget(a)
	require.True(t, ok)
	a.ScenarioJson = `{"scenario":{"steps":[{"type":"wait","durationMs":50}]}}`
	_, ok = pacedBotTarget(a)
	require.False(t, ok)
	a.ScenarioJson = `{"scenario":{"steps":[{"type":"legacy_behavior","behavior":"roam"},{"type":"wait"}]}}`
	_, ok = pacedBotTarget(a)
	require.False(t, ok)
	_, ok = pacedBotTarget(validStoppedAssignment("tester", 1))
	require.False(t, ok)
	_, ok = pacedBotTarget(nil)
	require.False(t, ok)
}

func TestBungeePacingRealBatchPlan(t *testing.T) {
	dir := t.TempDir()
	fake := &fakeBotFleetManager{capacity: bot.BotCapacitySnapshot{Ready: true, MaxBots: 50, CapacityGeneration: 1, WorkerEpoch: "epoch", WorkerEpochGeneration: 1}}
	srv := newBotFleetTestServer(fake)
	srv.manager = process.NewManager(dir)
	require.NoError(t, srv.manager.Create("instance-1", "local", "", "", dir, nil, false, process.ProcessTypeDaemon, "", "", 0, 0))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yml"), []byte(testThrottle), 0600))
	a := validRunningAssignment("tester", 1)
	require.Empty(t, srv.botLoginIntervals([]*workerpb.BotAssignment{a}))
	instance, ok := srv.manager.GetInstance("instance-1")
	require.True(t, ok)
	instance.State = process.StateRunning
	start := time.Now().Add(time.Minute).UnixMilli()
	var all []int64
	for batch := 0; batch < 2; batch++ {
		req := &workerpb.ApplyBotBatchRequest{BatchId: fmt.Sprint("batch", batch), IdempotencyKey: fmt.Sprint("idem", batch)}
		fake.apply = &bot.BotWorkerEvent{Evt: "batch-result"}
		for i := 0; i < 12; i++ {
			n := batch*12 + i
			a := validRunningAssignment(fmt.Sprint("bot-", n), 1)
			a.ConnectNotBeforeUnixMs = start + int64(n*1000)
			a.ScenarioJson = `{"runDeadlineUnixMs":5000000000000,"scenario":{"key":"legacy","steps":[{"type":"legacy_behavior","behavior":"roam","durationMs":3600000}]}}`
			req.Assignments = append(req.Assignments, a)
			fake.apply.Results = append(fake.apply.Results, bot.BotItemResult{BotID: a.BotUuid, Accepted: true, Status: "connecting"})
		}
		orig := proto.Clone(req)
		result, err := srv.ApplyBotBatch(t.Context(), req)
		require.NoError(t, err)
		require.True(t, proto.Equal(orig, req))
		require.Len(t, result.Results, 12)
		require.Len(t, fake.applyConfigs, 12)
		for i, cfg := range fake.applyConfigs {
			require.GreaterOrEqual(t, cfg.ConnectNotBefore, req.Assignments[i].ConnectNotBeforeUnixMs)
			require.Equal(t, req.Assignments[i].ScenarioJson, string(cfg.Scenario))
			all = append(all, cfg.ConnectNotBefore)
		}
		_, err = srv.ApplyBotBatch(t.Context(), req)
		require.NoError(t, err)
		require.Equal(t, 1+batch*2, fake.applyCalls)
		req.IdempotencyKey += "reconcile"
		_, err = srv.ApplyBotBatch(t.Context(), req)
		require.NoError(t, err)
		for i, cfg := range fake.applyConfigs {
			require.Equal(t, all[batch*12+i], cfg.ConnectNotBefore)
		}
	}
	for i, at := range all {
		require.Equal(t, start+int64(i*4250), at)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yml"), []byte("connection_throttle: 0"), 0600))
	require.Empty(t, srv.botLoginIntervals([]*workerpb.BotAssignment{a}))
}
