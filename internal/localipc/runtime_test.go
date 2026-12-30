//go:build windows || linux

package localipc

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestServerRoundTripAndGenerationMismatch(t *testing.T) {
	root := t.TempDir()
	var called atomic.Int32
	server, _, err := Start(t.Context(), root, root, RoleWorker, "node-a", 3, func(_ context.Context, req Request) (any, error) {
		called.Add(1)
		return req.Action, nil
	})
	require.NoError(t, err)
	defer server.Close()
	identity := server.Identity
	identity.Generation = 0
	var got string
	generation, err := Call(t.Context(), root, identity, os.Getpid(), "status", nil, &got)
	require.NoError(t, err)
	require.Equal(t, uint64(3), generation)
	require.Equal(t, "status", got)
	_, err = Call(t.Context(), root, identity, os.Getppid(), "status", nil, nil)
	require.True(t, IsCode(err, ErrorTargetMismatch), "%v", err)
	_, err = Call(t.Context(), root, identity, os.Getpid(), "prepare_stop", nil, nil)
	require.True(t, IsCode(err, ErrorGenerationMismatch))
	identity.Generation = 4
	_, err = Call(t.Context(), root, identity, os.Getpid(), "status", nil, nil)
	require.True(t, IsCode(err, ErrorGenerationMismatch), "%v", err)
	require.Equal(t, int32(1), called.Load())
}

func TestServerShutdownInterruptsReadAndHandler(t *testing.T) {
	root := t.TempDir()
	entered := make(chan struct{})
	sent := make(chan bool, 1)
	server, address, err := Start(t.Context(), root, root, RoleWorker, "node-a", 3, func(ctx context.Context, req Request) (any, error) {
		AfterResponse(ctx, func(ok bool) { sent <- ok })
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	require.NoError(t, err)
	defer server.Close()
	idle, err := Dial(t.Context(), address)
	require.NoError(t, err)
	defer idle.Close()
	done := make(chan error, 1)
	go func() {
		_, err := Call(t.Context(), root, server.Identity, os.Getpid(), "commit_stop", nil, nil)
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("服务未收到请求: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("等待请求超时")
	}
	closed := make(chan error, 1)
	go func() { closed <- server.Close() }()
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("等待关停超时")
	}
	require.Error(t, <-done)
	require.False(t, <-sent)
}

func TestCommitCanShutdownAfterSendingReply(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sent := make(chan bool, 1)
	server, _, err := Start(ctx, root, root, RoleWorker, "worker", 7, func(ctx context.Context, req Request) (any, error) {
		AfterResponse(ctx, func(ok bool) {
			sent <- ok
			cancel()
		})
		return true, nil
	})
	require.NoError(t, err)
	defer server.Close()
	var result bool
	_, err = Call(t.Context(), root, server.Identity, os.Getpid(), "commit_stop", nil, &result)
	require.NoError(t, err)
	require.True(t, result)
	require.True(t, <-sent)
}
