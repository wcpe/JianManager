package grpc

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestVelocityLoginInterval(t *testing.T) {
	dir := t.TempDir()
	// 测试代理可能保留另一平台的旧配置，不能因此采用旧限流值。
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yml"), []byte(testThrottle), 0600))
	f := filepath.Join(dir, "velocity.toml")
	for _, tc := range []struct {
		name, content string
		want          int64
	}{
		{"enabled", "bind = \"0.0.0.0:25565\"\n[advanced]\nlogin-ratelimit = 3000", 3500},
		{"v6", "bind='[::]:25565'\n[advanced]\nlogin-ratelimit=600", 700},
		{"wrong-port", "bind='127.0.0.1:25566'\n[advanced]\nlogin-ratelimit=3000", 0},
		{"off", "bind='127.0.0.1:25565'\n[advanced]\nlogin-ratelimit=0", 0},
		{"missing", "bind='127.0.0.1:25565'", 0},
		{"malformed", "bind='127.0.0.1:25565'\n[advanced]\nlogin-ratelimit='x'", 0},
		{"negative", "bind='127.0.0.1:25565'\n[advanced]\nlogin-ratelimit=-1", 0},
		{"tooBig", "bind='127.0.0.1:25565'\n[advanced]\nlogin-ratelimit=9223372036854775807", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(f, []byte(tc.content), 0600))
			require.Equal(t, tc.want, proxyLoginInterval(dir, 25565))
		})
	}
	require.NoError(t, os.Remove(f))
	if os.Symlink(filepath.Join(dir, "config.yml"), f) == nil {
		require.Zero(t, proxyLoginInterval(dir, 25565))
		require.NoError(t, os.Remove(f))
	}
	require.EqualValues(t, 4250, proxyLoginInterval(dir, 25565))
}

func TestVelocityLoginPacingAcrossBatches(t *testing.T) {
	dir := t.TempDir()
	fake := &fakeBotFleetManager{capacity: bot.BotCapacitySnapshot{Ready: true, MaxBots: 50, CapacityGeneration: 1, WorkerEpoch: "epoch", WorkerEpochGeneration: 1}}
	srv := newBotFleetTestServer(fake)
	srv.manager = process.NewManager(dir)
	require.NoError(t, srv.manager.Create("instance-1", "velocity", "", "", dir, nil, false, process.ProcessTypeDaemon, "", "", 0, 0))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "velocity.toml"), []byte("bind='127.0.0.1:25565'\n[advanced]\nlogin-ratelimit=3000"), 0600))
	inst, ok := srv.manager.GetInstance("instance-1")
	require.True(t, ok)
	inst.State = process.StateRunning
	start := time.Now().Add(time.Minute).UnixMilli()
	for j := 0; j < 2; j++ {
		req := &workerpb.ApplyBotBatchRequest{BatchId: fmt.Sprint("batch-", j), IdempotencyKey: fmt.Sprint("wave-", j)}
		fake.apply = &bot.BotWorkerEvent{Evt: "batch-result"}
		for i := 0; i < 12; i++ {
			k := j*12 + i
			a := validRunningAssignment(fmt.Sprint("visitor-", k), 1)
			a.ConnectNotBeforeUnixMs = start + int64(k)*1000
			req.Assignments = append(req.Assignments, a)
			fake.apply.Results = append(fake.apply.Results, bot.BotItemResult{BotID: a.BotUuid, Accepted: true, Status: "connecting"})
		}
		original := proto.Clone(req)
		_, err := srv.ApplyBotBatch(t.Context(), req)
		require.NoError(t, err)
		require.True(t, proto.Equal(req, original))
		require.Len(t, fake.applyConfigs, 12)
		for i, c := range fake.applyConfigs {
			require.Equal(t, start+int64(12*j+i)*3500, c.ConnectNotBefore)
		}
		req.IdempotencyKey += "-recheck"
		_, err = srv.ApplyBotBatch(t.Context(), req)
		require.NoError(t, err)
		for i, c := range fake.applyConfigs {
			require.Equal(t, start+int64(12*j+i)*3500, c.ConnectNotBefore)
		}
	}
}
