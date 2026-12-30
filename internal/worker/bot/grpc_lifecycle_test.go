package bot

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	pb "github.com/wcpe/JianManager/proto/botworkerpb"
	"google.golang.org/grpc"
)

type streamClient struct {
	pb.BotWorkerServiceClient
	dialing chan struct{}
}

func (c streamClient) StreamEvents(ctx context.Context, _ *pb.StreamEventsRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[pb.BotWorkerEvent], error) {
	if c.dialing != nil {
		close(c.dialing)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &idleStream{ctx: ctx}, nil
}

type idleStream struct {
	grpc.ClientStream
	ctx context.Context
}

func (s *idleStream) Recv() (*pb.BotWorkerEvent, error) {
	<-s.ctx.Done()
	return nil, s.ctx.Err()
}

func TestEventStreamOutlivesDialTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failed := make(chan string, 1)
		transport := &grpcTransport{client: streamClient{}, unhealthy: func(reason string) { failed <- reason }}
		consume, err := transport.prepareStream(t.Context(), nil)
		require.NoError(t, err)
		go consume()
		defer transport.close()
		time.Sleep(2 * grpcDialTimeout)
		synctest.Wait()
		select {
		case reason := <-failed:
			t.Fatal(reason)
		default:
		}
	})
}

func TestEventStreamParentShutdownDoesNotReportFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		failed := make(chan string, 1)
		transport := &grpcTransport{client: streamClient{}, unhealthy: func(reason string) { failed <- reason }}
		defer transport.close()
		consume, err := transport.prepareStream(ctx, nil)
		require.NoError(t, err)
		go consume()
		cancel()
		synctest.Wait()
		require.Empty(t, failed)
	})
}

func TestEventStreamDialCancellationAndTimeout(t *testing.T) {
	for _, cancelParent := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dialing := make(chan struct{})
			transport := &grpcTransport{client: streamClient{dialing: dialing}}
			done := make(chan error, 1)
			go func() {
				_, err := transport.prepareStream(ctx, nil)
				done <- err
			}()
			<-dialing
			start := time.Now()
			if cancelParent {
				cancel()
				require.ErrorIs(t, <-done, context.Canceled)
				require.Zero(t, time.Since(start))
			} else {
				require.ErrorIs(t, <-done, context.DeadlineExceeded)
				require.Equal(t, grpcDialTimeout, time.Since(start))
			}
		})
	}
}

// 用未归位的 Wait 模拟失败清理窗口，确保收尾期间不会发布启动完成。
func TestFailedStartKeepsGateUntilWaitReturns(t *testing.T) {
	m := NewManager(ManagerConfig{})
	cleaning, exited := make(chan struct{}), make(chan struct{})
	m.cancel = func() { close(cleaning) }
	m.waitDone = exited
	done := make(chan error, 1)
	go func() { done <- m.Start(t.Context()) }()
	select {
	case <-cleaning:
	case <-time.After(3 * time.Second):
		close(exited)
		t.Fatal("未进入失败清理")
	}
	m.mu.Lock()
	starting, wait := m.starting, m.startDone
	m.mu.Unlock()
	if starting {
		require.ErrorContains(t, m.Start(t.Context()), "正在收束或启动")
	}
	close(exited)
	require.Error(t, <-done)
	require.True(t, starting)
	require.NotNil(t, wait)
	require.ErrorContains(t, m.Start(t.Context()), "未配置")
}
