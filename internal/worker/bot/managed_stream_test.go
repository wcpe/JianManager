package bot

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	pb "github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
)

type resumeEventServer struct {
	pb.UnimplementedBotWorkerServiceServer
}

func (s *resumeEventServer) StreamEvents(_ *pb.StreamEventsRequest, stream grpc.ServerStreamingServer[pb.BotWorkerEvent]) error {
	if err := stream.Send(&pb.BotWorkerEvent{
		WorkerEpochGeneration: 4,
		Payload: &pb.BotWorkerEvent_WorkerReady{WorkerReady: &pb.WorkerReadyPayload{
			WorkerEpoch: "first", WorkerEpochGeneration: 4, Features: []string{"fleet-v1"},
		}},
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return nil
}

// 常规 CI 也通过原生本机连接验证取消准备后的重新订阅，不依赖外部制品。
func TestManagedStreamReconnectsOnCancel(t *testing.T) {
	t.Run("before-ready", func(t *testing.T) { checkManagedStreamReconnect(t, false) })
	t.Run("after-ready", func(t *testing.T) { checkManagedStreamReconnect(t, true) })
}

func checkManagedStreamReconnect(t *testing.T, ready bool) {
	dir, err := os.MkdirTemp("", "jm-r-")
	require.NoError(t, err)
	defer os.Remove(dir)
	path := filepath.Join(dir, "events.sock")
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	srv := grpc.NewServer()
	pb.RegisterBotWorkerServiceServer(srv, &resumeEventServer{})
	go func() { _ = srv.Serve(ln) }()
	defer srv.Stop()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	m := NewManager(ManagerConfig{})
	defer m.rootCancel()
	m.running = true
	m.cmd = &exec.Cmd{}
	m.activeReaderGeneration = 4
	m.capacity = BotCapacitySnapshot{WorkerEpochGeneration: 4}
	if ready {
		m.capacity.Ready = true
		m.capacity.WorkerEpoch = "first"
	}
	initial := m.readyCh
	old := &grpcTransport{}
	m.transport = old
	m.SetManagedStopping(true)
	info := grpcStartInfo{socketPath: path, child: m.cmd, generation: 4}
	done := make(chan struct{})
	go func() { m.onGRPCStreamLost(ctx, info, old, "closed"); close(done) }()
	require.Eventually(t, func() bool {
		c := m.CapacitySnapshot()
		return !c.Ready && c.UnavailableReason != ""
	}, 3*time.Second, 10*time.Millisecond)
	m.SetManagedStopping(false)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("未完成同代订阅切换")
	}
	require.NoError(t, m.WaitReady(ctx))
	require.Equal(t, "first", m.CapacitySnapshot().WorkerEpoch)
	if !ready {
		select {
		case <-initial:
		default:
			t.Fatal("初次握手的等待者未被唤醒")
		}
	}
	m.mu.Lock()
	m.stopping = true
	current := m.transport
	m.mu.Unlock()
	defer current.close()
	require.NotSame(t, old, current)
	require.True(t, old.closed)
	require.True(t, m.IsRunning())
}

type resumeClient struct {
	pb.BotWorkerServiceClient
	first *pb.BotWorkerEvent
}

func (c resumeClient) StreamEvents(ctx context.Context, _ *pb.StreamEventsRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[pb.BotWorkerEvent], error) {
	return &resumeStream{idleStream: idleStream{ctx: ctx}, first: c.first}, nil
}

type resumeStream struct {
	idleStream
	first *pb.BotWorkerEvent
}

func (s *resumeStream) Recv() (*pb.BotWorkerEvent, error) {
	if s.first == nil {
		return s.idleStream.Recv()
	}
	first := s.first
	s.first = nil
	return first, nil
}

func TestManagedStreamRequiresSameReadyReceipt(t *testing.T) {
	for _, mode := range []string{"valid", "epoch", "empty-epoch", "frame", "payload", "protocol", "wrong-event", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ready := &pb.WorkerReadyPayload{WorkerEpoch: "old", WorkerEpochGeneration: 7, Features: []string{"fleet-v1"}}
				resume := &ShardEpoch{Epoch: "old", Generation: 7}
				frame := &pb.BotWorkerEvent{WorkerEpochGeneration: 7, Payload: &pb.BotWorkerEvent_WorkerReady{WorkerReady: ready}}
				switch mode {
				case "epoch":
					ready.WorkerEpoch = "another"
				case "empty-epoch":
					resume.Epoch, ready.WorkerEpoch = "", ""
				case "frame":
					frame.WorkerEpochGeneration++
				case "payload":
					ready.WorkerEpochGeneration++
				case "protocol":
					ready.Features = nil
				case "wrong-event":
					frame.Payload = nil
				case "timeout":
					frame = nil
				}
				got := make(chan *BotWorkerEvent, 1)
				tr := &grpcTransport{generation: 7, client: resumeClient{first: frame}, inject: func(evt *BotWorkerEvent) { got <- evt }}
				defer tr.close()
				consume, err := tr.prepareStream(t.Context(), resume)
				require.Empty(t, got)
				if mode != "valid" {
					require.Error(t, err)
					require.Nil(t, consume)
					if mode == "timeout" {
						require.ErrorIs(t, err, context.DeadlineExceeded)
					}
					return
				}
				require.NoError(t, err)
				go consume()
				synctest.Wait()
				require.Len(t, got, 1)
				require.Equal(t, "old", (<-got).WorkerEpoch)
			})
		})
	}
}

func TestManagedStreamDoesNotRecoverAfterCommitOrReplacement(t *testing.T) {
	for _, mode := range []string{"committed", "replaced", "waiting", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := NewManager(ManagerConfig{})
				m.SetManagedStopping(true)
				m.running = true
				m.cmd = &exec.Cmd{}
				m.activeReaderGeneration = 4
				m.capacity = BotCapacitySnapshot{Ready: true, WorkerEpoch: "first", WorkerEpochGeneration: 4}
				tr := &grpcTransport{}
				m.transport = tr
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				info := grpcStartInfo{child: m.cmd, generation: 4}
				switch mode {
				case "committed":
					m.stopping = true
				case "replaced":
					m.transport = &grpcTransport{}
				case "cancelled":
					cancel()
				}
				done := make(chan struct{})
				go func() { m.onGRPCStreamLost(ctx, info, tr, "closed"); close(done) }()
				synctest.Wait()
				if mode == "waiting" {
					select {
					case <-done:
						t.Fatal("未等待准备阶段结束")
					default:
					}
					cancel()
				}
				<-done
				require.Equal(t, mode == "replaced" || mode == "cancelled", m.CapacitySnapshot().Ready)
				require.True(t, m.IsRunning())
			})
		})
	}
}

// 断开本机 gRPC 连接并保持真实进程存活，验证取消准备后重连不换代。
func TestManagedStreamResumesSameRealShard(t *testing.T) {
	binary := os.Getenv("JM_TEST_MCBOT_BINARY")
	if binary == "" {
		t.Skip("未指定本机 mcbot")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	m := NewManager(ManagerConfig{BinaryPath: binary})
	defer m.Stop()
	require.NoError(t, m.Start(ctx))
	require.NoError(t, m.WaitReady(ctx))
	before := m.RuntimeSnapshot()
	m.SetManagedStopping(true)
	m.mu.Lock()
	transport := m.transport
	m.mu.Unlock()
	require.NoError(t, transport.conn.Close())
	require.Eventually(t, func() bool { return !m.CapacitySnapshot().Ready }, 10*time.Second, 20*time.Millisecond)
	require.True(t, m.IsRunning())
	m.SetManagedStopping(false)
	wait, cancelWait := context.WithTimeout(ctx, 10*time.Second)
	defer cancelWait()
	require.NoError(t, m.WaitReady(wait))
	after := m.RuntimeSnapshot()
	require.Equal(t, before.PID, after.PID)
	require.Equal(t, before.Capacity.WorkerEpoch, after.Capacity.WorkerEpoch)
	require.Equal(t, before.Capacity.WorkerEpochGeneration, after.Capacity.WorkerEpochGeneration)
	require.True(t, after.Capacity.Ready)
	fleet, known := m.inspectManagedFleet(ctx)
	require.True(t, known)
	require.NotNil(t, fleet)
	require.Equal(t, before.PID, fleet.shard.PID)
}

// 将首次订阅的消费推迟到断流之后，模拟尚未处理 worker-ready 的窗口。
func TestManagedStreamResumesBeforeFirstRealReady(t *testing.T) {
	binary := os.Getenv("JM_TEST_MCBOT_BINARY")
	if binary == "" {
		t.Skip("未指定本机 mcbot")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	m := NewManager(ManagerConfig{BinaryPath: binary})
	child, cancelChild := context.WithCancel(ctx)
	defer cancelChild()
	m.mu.Lock()
	m.startCancel = cancelChild
	m.capacity.WorkerEpochGeneration = 1
	info, err := m.startGRPCLocked(child)
	m.mu.Unlock()
	require.NoError(t, err)
	defer m.Stop()
	transport, err := newGRPCBotWorker(info.socketPath, info.generation)
	require.NoError(t, err)
	defer transport.close()
	_, err = transport.prepareStream(child, nil)
	require.NoError(t, err)
	m.mu.Lock()
	m.transport = transport
	m.mu.Unlock()
	m.SetManagedStopping(true)
	require.NoError(t, transport.conn.Close())
	done := make(chan struct{})
	go func() {
		m.onGRPCStreamLost(child, info, transport, "closed")
		close(done)
	}()
	require.Eventually(t, func() bool { return m.CapacitySnapshot().UnavailableReason == "Bot 停机期间事件流已断开" }, 5*time.Second, 20*time.Millisecond)
	require.Empty(t, m.CapacitySnapshot().WorkerEpoch)
	m.SetManagedStopping(false)
	wait, stopWait := context.WithTimeout(ctx, 10*time.Second)
	defer stopWait()
	require.NoError(t, m.WaitReady(wait))
	select {
	case <-done:
	case <-wait.Done():
		t.Fatal("未完成首次握手重连")
	}
	after := m.RuntimeSnapshot()
	require.Equal(t, info.child.Process.Pid, after.PID)
	require.NotEmpty(t, after.Capacity.WorkerEpoch)
	require.Equal(t, info.generation, after.Capacity.WorkerEpochGeneration)
	require.True(t, after.Capacity.Ready)
}
