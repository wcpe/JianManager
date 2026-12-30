package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	workercfg "github.com/wcpe/JianManager/internal/worker"
	"github.com/wcpe/JianManager/internal/worker/register"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type registrationServer struct {
	workerpb.UnimplementedWorkerServiceServer
	onRegister func(context.Context) (*workerpb.RegisterResponse, error)
}

func (s registrationServer) Register(ctx context.Context, _ *workerpb.RegisterRequest) (*workerpb.RegisterResponse, error) {
	return s.onRegister(ctx)
}

func testRegistrationServer(t *testing.T, handler func(context.Context) (*workerpb.RegisterResponse, error)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	workerpb.RegisterWorkerServiceServer(server, registrationServer{onRegister: handler})
	go func() { _ = server.Serve(l) }()
	t.Cleanup(server.Stop)
	return l.Addr().String()
}

func TestManagedWorkerRegistrationBoundaries(t *testing.T) {
	for _, scenario := range []string{"accepted", "denied", "reply-lost", "write-failed"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			etc := filepath.Join(root, "workers", "worker-a", "data", "etc")
			tokenFile := filepath.Join(etc, "jmctl-enroll.token")
			marker := tokenFile + ".inflight"
			var calls atomic.Int32
			addr := testRegistrationServer(t, func(ctx context.Context) (*workerpb.RegisterResponse, error) {
				attempt := calls.Add(1)
				if attempt == 1 {
					if _, err := os.Stat(tokenFile); !os.IsNotExist(err) {
						t.Error("提交前应移除凭据")
					}
					pending, err := os.ReadFile(marker)
					if err != nil || len(pending) == 0 || string(pending) == "test-value" {
						t.Error("提交前缺少非敏感未决记录")
					}
					if values := metadata.ValueFromIncomingContext(ctx, "enroll-token"); len(values) != 1 || values[0] != "test-value" {
						t.Error("首次请求缺少测试凭据")
					}
				} else if len(metadata.ValueFromIncomingContext(ctx, "enroll-token")) != 0 {
					t.Error("重注册再次发送了凭据")
				}
				switch scenario {
				case "denied":
					return nil, status.Error(codes.PermissionDenied, "rejected")
				case "reply-lost":
					return nil, status.Error(codes.Unavailable, "unavailable")
				}
				return &workerpb.RegisterResponse{NodeUuid: "node-a", NodeSecret: "value-a", WsTokenSecret: "value-b"}, nil
			})
			_, _, original := managedBindingFixture(t, root, addr, false)
			if scenario == "write-failed" {
				require.NoError(t, os.Mkdir(register.IdentityPath(etc), 0700))
			}
			binding, err := checkManagedBinding(etc, addr, original, false)
			require.NoError(t, err)
			cfg := register.Config{ControlPlaneAddr: addr, Host: "127.0.0.1", NodeName: "worker-a", EnrollToken: "test-value"}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			res, err := registerManagedWorker(ctx, etc, tokenFile, cfg, binding)
			require.EqualValues(t, 1, calls.Load())
			require.NoFileExists(t, tokenFile)
			switch scenario {
			case "accepted":
				require.NoError(t, err)
				require.Equal(t, "node-a", res.NodeUUID)
				saved, err := register.LoadIdentity(etc)
				require.NoError(t, err)
				require.NotNil(t, saved)
				require.Equal(t, res.NodeUUID, saved.NodeUUID)
				require.Equal(t, res.NodeSecret, saved.NodeSecret)
				require.NoFileExists(t, marker)
				existing, err := checkManagedBinding(etc, addr, &workercfg.Config{}, true)
				require.NoError(t, err)
				_, err = checkManagedBinding(etc, "other.example.test:9100", &workercfg.Config{}, true)
				require.ErrorContains(t, err, "漂移")
				cfg.NodeUUID, cfg.NodeSecret, cfg.EnrollToken = saved.NodeUUID, saved.NodeSecret, ""
				_, err = registerManagedWorker(ctx, etc, tokenFile, cfg, existing)
				require.NoError(t, err)
				require.EqualValues(t, 2, calls.Load())
			case "denied":
				require.ErrorContains(t, err, "拒绝")
				require.NoFileExists(t, marker)
				require.NoFileExists(t, register.BindingPath(etc))
			default:
				require.ErrorContains(t, err, "待核对")
				require.FileExists(t, marker)
				require.NoError(t, os.WriteFile(tokenFile, []byte("test-value"), 0600))
				_, err = checkManagedBinding(etc, addr, &workercfg.Config{}, false)
				require.ErrorContains(t, err, "待核对")
				_, err = registerManagedWorker(ctx, etc, tokenFile, cfg, binding)
				require.Error(t, err)
				require.EqualValues(t, 1, calls.Load())
			}
		})
	}
}

func TestManagedWorkerCanStopDuringRegistration(t *testing.T) {
	observed := make(chan struct{})
	addr := testRegistrationServer(t, func(ctx context.Context) (*workerpb.RegisterResponse, error) {
		close(observed)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	ctx, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	cfg := register.Config{ControlPlaneAddr: addr, Host: "127.0.0.1", NodeUUID: "node-a", NodeSecret: "test-value"}
	done := make(chan error, 1)
	dir := t.TempDir()
	go func() {
		_, err := registerManagedWorker(ctx, dir, "", cfg, register.Binding{})
		done <- err
	}()
	select {
	case <-observed:
	case <-time.After(5 * time.Second):
		t.Fatal("注册请求未发出")
	}
	shutdown()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("注册未响应取消")
	}
}

func TestManagedWorkerFirstRegistrationCancelledBeforeSending(t *testing.T) {
	dir := t.TempDir()
	token := filepath.Join(dir, "jmctl-enroll.token")
	require.NoError(t, os.WriteFile(token, []byte("test-value"), 0600))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	cfg := register.Config{ControlPlaneAddr: l.Addr().String(), Host: "127.0.0.1", EnrollToken: "test-value"}
	ctx, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	done := make(chan error, 1)
	go func() {
		_, err := registerManagedWorker(ctx, dir, token, cfg, register.Binding{})
		done <- err
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(token)
		return os.IsNotExist(err)
	}, 5*time.Second, 20*time.Millisecond)
	shutdown()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorContains(t, err, "未发送注册请求")
		require.NoFileExists(t, token+".inflight")
		require.NoFileExists(t, register.IdentityPath(dir))
	case <-time.After(3 * time.Second):
		t.Fatal("首次接入等待传输时未响应取消")
	}
}
