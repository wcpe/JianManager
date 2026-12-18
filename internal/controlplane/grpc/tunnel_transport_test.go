package grpc_test

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jhump/grpctunnel"
	"github.com/jhump/grpctunnel/tunnelpb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type backupWorker struct {
	fakeTunnelWorker
	calls atomic.Int32
}

func (w *backupWorker) CreateWorldBackup(context.Context, *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
	w.calls.Add(1)
	return &workerpb.CreateWorldBackupResponse{}, nil
}

// 真实的回环连接与无 TCP 对端的内存连接共用一个节点，模拟重连交叠。
// 复用最早取得的客户端，检查授权始终跟随发送请求的具体隧道。
func TestReverseTunnelRestrictsWorldBackupToActualConnection(t *testing.T) {
	reg, db, lis := startTunnelCP(t)
	// 测试密钥拆成两条独立常量：联合赋值的左侧片段会被隐私闸门误读为 secret 的值。
	const uuid = "transport-node"
	const secret = "node-key"
	require.NoError(t, db.Unscoped().Where("uuid = ?", uuid).Delete(&model.Node{}).Error)
	require.NoError(t, db.Create(&model.Node{UUID: uuid, Name: "n", Secret: secret, Host: "127.0.0.1"}).Error)
	untrusted := new(backupWorker)
	serveTunnelWorker(t, lis, uuid, secret, untrusted)
	waitConnected(t, reg, uuid, true)
	pool := cpgrpc.NewClientPool()
	pool.SetTunnelProvider(reg)
	client, ok := pool.Get(uuid)
	require.True(t, ok)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "x-forwarded-for", "127.0.0.1")
	call := func() error {
		_, err := client.Worker.CreateWorldBackup(ctx, &workerpb.CreateWorldBackupRequest{})
		return err
	}
	require.Equal(t, codes.FailedPrecondition, status.Code(call()))
	require.Zero(t, untrusted.calls.Load())
	_, err := client.Worker.GetVersion(ctx, &workerpb.GetVersionRequest{})
	require.NoError(t, err)

	server := grpc.NewServer(grpc.ChainStreamInterceptor(reg.StreamAuthInterceptor()))
	tunnelpb.RegisterTunnelServiceServer(server, reg.Service())
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = server.Serve(tcp) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient(tcp.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	trusted := new(backupWorker)
	reverse := grpctunnel.NewReverseTunnelServer(tunnelpb.NewTunnelServiceClient(conn))
	workerpb.RegisterWorkerServiceServer(reverse, trusted)
	opened := make(chan struct{})
	reg.SetOnConnected(func(string) { close(opened) })
	go func() {
		_, _ = reverse.Serve(metadata.AppendToOutgoingContext(ctx, "node-uuid", uuid, "node-secret", secret))
	}()
	select {
	case <-opened:
	case <-ctx.Done():
		t.Fatal("未建立回环隧道")
	}
	for range 4 {
		require.NoError(t, call())
	}
	require.EqualValues(t, 4, trusted.calls.Load())
	require.Zero(t, untrusted.calls.Load())
	reverse.Stop()
	require.Eventually(t, func() bool { return status.Code(call()) == codes.FailedPrecondition }, 3*time.Second, 20*time.Millisecond)
	require.Zero(t, untrusted.calls.Load())
	_, err = client.Worker.GetVersion(ctx, &workerpb.GetVersionRequest{})
	require.NoError(t, err)
}
