package grpc

import (
	"context"
	"io"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/platform/grpcmsg"
	"github.com/wcpe/JianManager/internal/worker/artifactcache"
	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type stopTestRegistrar struct {
	unary  map[string]grpc.MethodHandler
	stream map[string]grpc.StreamHandler
}

func (r *stopTestRegistrar) RegisterService(desc *grpc.ServiceDesc, _ any) {
	for _, m := range desc.Methods {
		r.unary[m.MethodName] = m.Handler
	}
	for _, m := range desc.Streams {
		r.stream[m.StreamName] = m.Handler
	}
}

type stopTestServer struct {
	*Server
	check func()
}

func (s *stopTestServer) CreateWorldBackup(_ context.Context, _ *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
	s.check()
	return &workerpb.CreateWorldBackupResponse{Success: true}, nil
}

func (s *stopTestServer) ManageMcbot(context.Context, *workerpb.ManageMcbotRequest) (*workerpb.ManageMcbotResponse, error) {
	s.check()
	return &workerpb.ManageMcbotResponse{}, nil
}

type stopTestStream struct {
	grpc.ServerStream
	check func()
}

func (s *stopTestStream) RecvMsg(any) error {
	s.check()
	return io.EOF
}

// 经生成的真实 handler 进入服务，按生产顺序叠加消息守卫和准入守卫。
// 模拟备份恢复与制品写入重叠期间 prepare，确保二者都能被看到。
func TestManagedStopConcurrentRPCs(t *testing.T) {
	s := &stopTestServer{Server: NewServer(process.NewManager(t.TempDir()), "node-a", nil, nil, nil)}
	cache := NewArtifactCacheReceiver(artifactcache.New(t.TempDir()))
	rec := &stopTestRegistrar{unary: make(map[string]grpc.MethodHandler), stream: make(map[string]grpc.StreamHandler)}
	reg := s.ManagedRegistrar(grpcmsg.WrapRegistrar(rec))
	workerpb.RegisterWorkerServiceServer(reg, s)
	workerpb.RegisterArtifactCacheServiceServer(reg, cache)
	empty := func(any) error { return nil }
	stream := &stopTestStream{check: func() {
		require.False(t, s.TrySetManagedStopping(true))
		targets, tasks, known := s.ManagedStopEvidence(t.Context())
		require.True(t, known)
		require.Empty(t, targets)
		require.Len(t, tasks, 2)
		require.Equal(t, "restore-a", tasks[0].ID)
		require.Equal(t, process.StopTaskRestore, tasks[0].Kind)
		require.Equal(t, process.StopTaskArtifactSwitch, tasks[1].Kind)
		for _, task := range tasks {
			require.True(t, task.Active)
			require.False(t, task.Cancellable)
			require.NotEmpty(t, task.Stage)
			require.NotEmpty(t, task.Recovery)
		}
		require.False(t, process.EvaluateStopPreflight(process.StopPreflightEvidence{LoadKnown: known, LoadFresh: true, Tasks: tasks}).Allowed)
	}}
	checkPaused := func() {
		for _, method := range []string{"CreateBackup", "CloneWorkDir", "ApplyBotBatch", "StartInstance", "WriteFile", "GetBotCapacity"} {
			_, err := rec.unary[method](s, t.Context(), empty, nil)
			require.Equal(t, codes.FailedPrecondition, status.Code(err), method)
		}
		_, err := rec.unary["ListInstances"](s, t.Context(), empty, nil)
		require.NoError(t, err)
		for _, method := range []string{"UploadFile", "FetchBinary", "Store", "StreamBotFleetEvents"} {
			err := rec.stream[method](s, nil)
			require.Equal(t, codes.FailedPrecondition, status.Code(err), method)
		}
	}
	s.check = func() {
		err := rec.stream["Store"](cache, stream)
		require.Equal(t, codes.InvalidArgument, status.Code(err))
		_, tasks, _ := s.ManagedStopEvidence(t.Context())
		require.Len(t, tasks, 1, "流错误退出也要释放登记")
	}
	_, err := rec.unary["CreateWorldBackup"](s, t.Context(), func(req any) error {
		req.(*workerpb.CreateWorldBackupRequest).RunId = "restore-a"
		return nil
	}, nil)
	require.NoError(t, err)
	_, tasks, _ := s.ManagedStopEvidence(t.Context())
	require.Empty(t, tasks)
	require.True(t, s.TrySetManagedStopping(true))
	checkPaused()
	require.True(t, s.TrySetManagedStopping(false))
	resp, err := rec.unary["CreateBackup"](s, t.Context(), empty, nil)
	require.NoError(t, err)
	require.False(t, resp.(*workerpb.CreateBackupResponse).Success, "已进入实际 handler，测试实例未登记")
}

type stopTestBotController struct {
	botManager
	paused  bool
	stopped []bot.ManagedStopShard
}

func (b *stopTestBotController) SetManagedStopping(v bool) { b.paused = v }
func (b *stopTestBotController) ManagedStopSnapshot(context.Context) ([]bot.ManagedStopShard, bool) {
	return []bot.ManagedStopShard{{Index: 1, PID: 123, Connections: 2, Generation: "gen-a", Sessions: []string{"id-a"}}}, true
}
func (b *stopTestBotController) StopManagedShard(_ context.Context, shard bot.ManagedStopShard) error {
	b.stopped = append(b.stopped, shard)
	return nil
}

func TestManagedStopBotEvidence(t *testing.T) {
	b := &stopTestBotController{}
	s := &Server{botMgr: b}
	require.True(t, s.TrySetManagedStopping(true))
	require.True(t, b.paused)
	targets, tasks, known := s.ManagedStopEvidence(t.Context())
	require.True(t, known)
	require.Empty(t, tasks)
	require.Equal(t, []process.StopTargetEvidence{{
		ID: "bot-shard-1", Name: "Bot 分片 1", Generation: "gen-a", PID: 123,
		Active: true, BotShards: 1, BotConnections: 2, BotSessions: []string{"id-a"},
	}}, targets)
	targets[0].Generation = "gen-b"
	require.Error(t, s.StopManagedBots(t.Context(), targets))
	require.Empty(t, b.stopped)
	targets[0].Generation = "gen-a"
	require.NoError(t, s.StopManagedBots(t.Context(), targets))
	require.Len(t, b.stopped, 1)
	require.Equal(t, 1, b.stopped[0].Index)
	require.True(t, s.TrySetManagedStopping(false))
	require.False(t, b.paused)
	require.Error(t, s.StopManagedBots(t.Context(), targets))
	s.botMgr = &struct{ botManager }{}
	_, _, known = s.ManagedStopEvidence(t.Context())
	require.False(t, known, "不支持采集的管理器不能判作空载")
}

func TestManagedStopDoesNotPauseMcbotSwitch(t *testing.T) {
	b := &stopTestBotController{}
	s := &stopTestServer{Server: &Server{botMgr: b}}
	rec := &stopTestRegistrar{unary: make(map[string]grpc.MethodHandler), stream: make(map[string]grpc.StreamHandler)}
	workerpb.RegisterWorkerServiceServer(s.ManagedRegistrar(grpcmsg.WrapRegistrar(rec)), s)
	switching, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	s.check = func() {
		close(switching)
		<-resume
	}
	update := func() error {
		_, err := rec.unary["ManageMcbot"](s, t.Context(), func(any) error { return nil }, nil)
		return err
	}
	done := make(chan error, 1)
	go func() { done <- update() }()
	select {
	case <-switching:
	case err := <-done:
		t.Fatalf("未进入更新逻辑: %v", err)
	}
	// 旧分片已经停止，更新仍然需要拉起新版本或回退到旧版本。
	require.False(t, s.TrySetManagedStopping(true))
	require.False(t, b.paused)
	release()
	require.NoError(t, <-done)
	require.True(t, s.TrySetManagedStopping(true))
	require.True(t, b.paused)
	require.Equal(t, codes.FailedPrecondition, status.Code(update()))
}

func TestManagedStopTaskKinds(t *testing.T) {
	cases := map[string]process.StopTaskKind{
		"CreateBackup":         process.StopTaskBackup,
		"CreateWorldBackup":    process.StopTaskBackup,
		"RestoreBackup":        process.StopTaskRestore,
		"CloneWorkDir":         process.StopTaskMigration,
		"ImportServerDir":      process.StopTaskMigration,
		"UploadFile":           process.StopTaskFileDeployment,
		"WriteFile":            process.StopTaskFileDeployment,
		"DeployServerProbe":    process.StopTaskFileDeployment,
		"FetchBinary":          process.StopTaskArtifactSwitch,
		"ManageMcbot":          process.StopTaskArtifactSwitch,
		"InstallJDK":           process.StopTaskArtifactSwitch,
		"StopInstance":         process.StopTaskShutdown,
		"AdoptInPlaceRuntime":  process.StopTaskTakeover,
		"StreamInstanceEvents": "",
		"NewOperation":         process.StopTaskOperation,
	}
	for name, kind := range cases {
		require.Equal(t, kind, managedTaskKind(name), name)
	}
}
