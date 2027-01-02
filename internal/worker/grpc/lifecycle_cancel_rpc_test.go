package grpc

import (
	"context"
	"net"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/worker/daemon"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
	gogrpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func lifecycleRPCClient(t *testing.T, srv *Server, options ...gogrpc.ServerOption) workerpb.WorkerServiceClient {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	rpc := gogrpc.NewServer(options...)
	workerpb.RegisterWorkerServiceServer(rpc, srv)
	go func() { _ = rpc.Serve(lis) }()
	conn, err := gogrpc.NewClient("passthrough:///lifecycle", gogrpc.WithTransportCredentials(insecure.NewCredentials()), gogrpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(); rpc.Stop(); _ = lis.Close() })
	// NewClient 惰性建连。不要把首次建连和 HTTP/2 握手消耗在排队取消用例的
	// 80ms 调用预算中，否则高负载时可能根本没有进入要观测的服务端处理函数。
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn.Connect()
	for state := conn.GetState(); state != connectivity.Ready; state = conn.GetState() {
		require.True(t, conn.WaitForStateChange(ctx, state), "生命周期测试客户端建连超时")
	}
	return workerpb.NewWorkerServiceClient(conn)
}

// 真实本地 RPC 取消必须传到上一代退出等待；不能等预算耗尽才写 CRASHED。
func TestRV016RPCStartAndRestartCancellation(t *testing.T) {
	t.Setenv("JIANMANAGER_START_WAIT_PRIOR_EXIT_TIMEOUT", "20s")
	for _, action := range []string{"start", "restart"} {
		t.Run(action, func(t *testing.T) {
			pidDir := t.TempDir()
			m := process.NewManager(pidDir)
			// 本用例需要进入上一代 PID 等待。测试进程没有 systemd 委托，单独验证取消路径。
			m.SetMemGuard(process.MemGuardConfig{Disabled: true})
			const uuid = "rv016-rpc"
			require.NoError(t, m.Create(uuid, "实例", "sleep 60", "", t.TempDir(), nil, false, process.ProcessTypeDaemon, "", "", 0, 0))
			// RPC 处理结束后，取消触发的终态清单仍可能在写入。先关闭下方注册的
			// RPC 客户端与服务，再由 Remove 等待清单写完，最后交给 TempDir 回收。
			t.Cleanup(func() { require.NoError(t, m.Remove(uuid)) })
			require.NoError(t, daemon.NewPIDFile(daemon.PIDFileName(pidDir, uuid)).WriteRecord(daemon.PIDRecord{WrapperPID: os.Getpid(), JavaPID: os.Getpid(), InstanceUUID: uuid}))
			// 先确认服务端进入启动流程，再从客户端取消。拦截器记录处理函数
			// 真正退出的时刻，避免在客户端先返回时误判状态已经收敛。
			starting, finished := make(chan struct{}), make(chan struct{})
			client := lifecycleRPCClient(t, NewServer(m, "node", nil, nil, nil), gogrpc.WaitForHandlers(true),
				gogrpc.UnaryInterceptor(func(ctx context.Context, req any, _ *gogrpc.UnaryServerInfo, handler gogrpc.UnaryHandler) (any, error) {
					defer close(finished)
					return handler(ctx, req)
				}))
			m.SetStateChangeHandler(func(id string, _, state process.InstanceState) {
				if id == uuid && state == process.StateStarting {
					close(starting)
				}
			})
			watch, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			ctx, cancel := context.WithCancel(watch)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				req := &workerpb.InstanceActionRequest{InstanceUuid: uuid}
				var err error
				if action == "start" {
					_, err = client.StartInstance(ctx, req)
				} else {
					_, err = client.RestartInstance(ctx, req)
				}
				result <- err
			}()
			select {
			case <-starting:
				cancel()
			case err := <-result:
				t.Fatalf("尚未开始等待，RPC 已返回: %v", err)
			case <-watch.Done():
				t.Fatal("未进入启动流程")
			}
			select {
			case err := <-result:
				require.Equal(t, codes.Canceled, status.Code(err))
			case <-watch.Done():
				t.Fatal("客户端取消未生效")
			}
			select {
			case <-finished:
			case <-watch.Done():
				t.Fatal("服务端未响应取消")
			}
			state, err := m.GetState(uuid)
			require.NoError(t, err)
			require.Equal(t, process.StateStopped, state, "不能迟到崩溃或迟到启动")
		})
	}
}

// 既有重推入口应补足收养实例的完整规格，而不是只补端口。
func TestRV015RPCResyncFillsCompleteSpec(t *testing.T) {
	m := process.NewManager(t.TempDir())
	const uuid = "rv015-spec"
	require.NoError(t, m.Create(uuid, "未知实例", "", "", t.TempDir(), nil, false, process.ProcessTypeDaemon, "", "", 0, 0))
	srv := NewServer(m, "node", nil, nil, nil)
	spec := &workerpb.CreateInstanceRequest{InstanceUuid: uuid, Name: "实例", StartCommand: "sleep 60", StopCommand: "save-stop", EnvVars: map[string]string{"K": "V"}, AutoRestart: true, JdkPath: "home", JdkBinPath: "bin", ProcessType: "daemon", GracefulStopTimeoutSeconds: 120}
	_, err := srv.ResyncInstances(context.Background(), &workerpb.ResyncInstancesRequest{Instances: []*workerpb.CreateInstanceRequest{spec}})
	require.NoError(t, err)
	inst, _ := m.GetInstance(uuid)
	require.Equal(t, spec.StartCommand, inst.StartCommand)
	require.Equal(t, spec.StopCommand, inst.StopCommand)
	require.Equal(t, spec.EnvVars, inst.EnvVars)
	require.Equal(t, spec.JdkPath, inst.JDKPath)
	require.Equal(t, spec.JdkBinPath, inst.JDKBinPath)
	require.True(t, inst.AutoRestart)
	require.Equal(t, 120, inst.GracefulStopTimeoutSeconds)
	require.Equal(t, process.StateStopped, inst.State)
}

// 真实 gRPC 调用也要把启动保护失败带回面板，不能只记录 Worker 日志。
func TestLinuxDaemonMemoryProtectionRPC(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("仅 Linux daemon 支持 cgroup v2")
	}
	t.Setenv(daemon.EnvCgroupIsolation, "off")
	pidDir := t.TempDir()
	m := process.NewManager(pidDir)
	m.SetMemReader(func() (int64, int64, error) { return 4096, 8192, nil })
	const id = "guarded"
	require.NoError(t, m.Create(id, id, "java -Xmx128M -jar server.jar", "stop", t.TempDir(), nil, false, process.ProcessTypeDaemon, "", "", 0, 0))
	c := lifecycleRPCClient(t, NewServer(m, "node", nil, nil, nil))
	req := &workerpb.InstanceActionRequest{InstanceUuid: id}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, call := range []func(context.Context, *workerpb.InstanceActionRequest, ...gogrpc.CallOption) (*workerpb.InstanceActionResponse, error){
		c.PreflightStartInstance, c.StartInstance, c.RestartInstance,
	} {
		resp, err := call(ctx, req)
		require.NoError(t, err)
		require.False(t, resp.Success)
		require.Contains(t, resp.Error, "cgroup")
		state, err := m.GetState(id)
		require.NoError(t, err)
		require.Equal(t, process.StateStopped, state)
		require.NoFileExists(t, daemon.PIDFileName(pidDir, id))
	}
}
