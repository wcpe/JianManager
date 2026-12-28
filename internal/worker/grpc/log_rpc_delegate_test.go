package grpc

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/wcpe/JianManager/internal/worker/logs/query"
	"github.com/wcpe/JianManager/internal/worker/logs/query/grpcsvc"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// startLogRPCWorkerGRPC 起 bufconn 真 gRPC server 挂本包的 *Server，返回生成的客户端。
// 为什么必须穿透 gRPC 边界：直接调 grpcsvc 层会绕过 Server 的 delegate 装配，
// 「RPC 在 Server 上没接线 ⇒ 恒返回 Unimplemented」这类断链正是这样漏检的（PROTO-1）。
func startLogRPCWorkerGRPC(t *testing.T, srv *Server) workerpb.WorkerServiceClient {
	t.Helper()
	grpcServer := grpc.NewServer()
	workerpb.RegisterWorkerServiceServer(grpcServer, srv)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return workerpb.NewWorkerServiceClient(conn)
}

// retiredLogRPCs 是**已随旧采集链路退役**的 RPC 名单（2026-11-06）。
//
// 它们的 proto 定义还在（wire 兼容：混版 CP 调用时得到 UNIMPLEMENTED 而不是连接错误），
// 但 Worker 已不再实现，也不再有 delegate。对它们不做「必须有 delegate」的检查。
//
// 为什么不在 proto 里删掉：proto 是已发布的线格式契约，删 message/RPC 会让老 CP 的
// 代码生成与反序列化失效。保留定义 + 不实现，是这类下线最安全的形态。
var retiredLogRPCs = map[string]string{
	"LogCutoverReadiness":       "旧账本的「能否接管写入」判定，账本已删",
	"LogResolveIngestGaps":      "旧账本的缺口/放弃裁定，新采集器不追踪完整性",
	"LogImportArchives":         "旧链路的归档回灌，新采集器无「待导入队列」",
	"LogClearIdentityConflicts": "旧账本的冲突记录，新采集器不产生身份冲突",
}

// logDelegateStream 提供一个空请求。已装配但关闭查询的日志服务应主动拒绝请求，不能退回未实现。
type logDelegateStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s logDelegateStream) Context() context.Context { return s.ctx }
func (logDelegateStream) RecvMsg(any) error          { return nil }

// 实时尾随在未启用能力时也合法返回 Unimplemented。为它提供能力，
// 让空请求到达参数校验，不会启动真实的订阅。
type liveDelegateQuery struct {
	grpcsvc.QueryService
	query.NativeLiveClient
}

func TestLogRPCs_AllHaveExplicitDelegate(t *testing.T) {
	srv := &Server{}
	srv.SetLogQueryService(grpcsvc.NewDisabled())
	checked, retired := 0, 0
	// 直接遍历生成的 gRPC 注册表，执行每个方法的真实解码入口和 Server 委托。
	// 服务关闭时允许业务降级或返回前置条件错误，仅退役方法应为 Unimplemented。
	check := func(name string, invoke func(*testing.T) error) {
		if name != "GetLogCapabilities" && !strings.HasPrefix(name, "Log") {
			return
		}
		t.Run(name, func(t *testing.T) {
			if name == "LogTailLive" {
				srv.SetLogQueryService(grpcsvc.New(liveDelegateQuery{}, nil))
				t.Cleanup(func() { srv.SetLogQueryService(grpcsvc.NewDisabled()) })
			}
			code := status.Code(invoke(t))
			if reason, ok := retiredLogRPCs[name]; ok {
				retired++
				require.Equal(t, codes.Unimplemented, code, reason)
				return
			}
			checked++
			require.NotEqual(t, codes.Unimplemented, code)
		})
	}
	for _, method := range workerpb.WorkerService_ServiceDesc.Methods {
		check(method.MethodName, func(t *testing.T) error {
			_, err := method.Handler(srv, t.Context(), func(any) error { return nil }, nil)
			return err
		})
	}
	for _, stream := range workerpb.WorkerService_ServiceDesc.Streams {
		check(stream.StreamName, func(t *testing.T) error {
			return stream.Handler(srv, logDelegateStream{ctx: t.Context()})
		})
	}
	require.Positive(t, checked)
	require.Equal(t, len(retiredLogRPCs), retired)
}
