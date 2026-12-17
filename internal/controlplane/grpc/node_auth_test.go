package grpc_test

import (
	"context"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// newInterceptTestDB 建只含 nodes 表的内存库（拦截器只查节点身份）。
func newInterceptTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Node{}))
	t.Cleanup(func() {
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// TestNodeAuthInterceptor_RequiresIdentity 被拦截的 WorkerService 方法缺身份/错 secret/未知节点一律被拒。
func TestNodeAuthInterceptor_RequiresIdentity(t *testing.T) {
	db := newInterceptTestDB(t)
	node := &model.Node{UUID: "node-auth-1", Name: "n", Secret: "sec-1"}
	require.NoError(t, db.Create(node).Error)

	interceptor := cpgrpc.UnaryNodeAuthInterceptor(db)
	called := false
	handler := func(ctx context.Context, req any) (any, error) { called = true; return "ok", nil }
	info := &grpc.UnaryServerInfo{FullMethod: workerpb.WorkerService_FetchBotWorkerArchive_FullMethodName}

	// 缺身份 → Unauthenticated
	_, err := interceptor(context.Background(), nil, info, handler)
	require.Equal(t, codes.Unauthenticated, status.Code(err))
	require.False(t, called)

	// secret 不匹配 → PermissionDenied
	_, err = interceptor(ctxWithIdentity(node.UUID, "wrong"), nil, info, handler)
	require.Equal(t, codes.PermissionDenied, status.Code(err))

	// 节点不存在 → PermissionDenied（统一文案，不泄露存在性）
	_, err = interceptor(ctxWithIdentity("ghost", "sec-1"), nil, info, handler)
	require.Equal(t, codes.PermissionDenied, status.Code(err))

	// 正确身份 → 进入 handler，且上下文带节点身份
	var got *cpgrpc.NodeIdentity
	called = false
	capture := func(ctx context.Context, req any) (any, error) {
		called = true
		got, _ = cpgrpc.NodeIdentityFromContext(ctx)
		return "ok", nil
	}
	_, err = interceptor(ctxWithIdentity(node.UUID, "sec-1"), nil, info, capture)
	require.NoError(t, err)
	require.True(t, called)
	require.NotNil(t, got)
	require.Equal(t, node.UUID, got.UUID)
}

// TestNodeAuthInterceptor_ExemptsRegisterAndStartupProgress 注册与启动进度上报在豁免表内，不要求节点身份。
func TestNodeAuthInterceptor_ExemptsRegisterAndStartupProgress(t *testing.T) {
	db := newInterceptTestDB(t)
	interceptor := cpgrpc.UnaryNodeAuthInterceptor(db)
	handler := func(ctx context.Context, req any) (any, error) { return "ok", nil }

	for _, m := range []string{
		workerpb.WorkerService_Register_FullMethodName,
		workerpb.WorkerService_ReportStartupProgress_FullMethodName,
		"/tunnel.TunnelService/OpenReverseTunnel", // 非 WorkerService，原样放行
	} {
		_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: m}, handler)
		require.NoError(t, err, m)
	}
}

// TestStreamNodeAuthInterceptor_WritesIdentityToContext 流式拦截器通过后把身份写入 stream.Context()。
func TestStreamNodeAuthInterceptor_WritesIdentityToContext(t *testing.T) {
	db := newInterceptTestDB(t)
	node := &model.Node{UUID: "node-stream-1", Name: "stream-node", Secret: "sec-s"}
	require.NoError(t, db.Create(node).Error)

	interceptor := cpgrpc.StreamNodeAuthInterceptor(db)
	info := &grpc.StreamServerInfo{FullMethod: workerpb.WorkerService_Heartbeat_FullMethodName}

	var got *cpgrpc.NodeIdentity
	ss := &identServerStream{ctx: ctxWithIdentity(node.UUID, "sec-s")}
	err := interceptor(nil, ss, info, func(srv interface{}, stream grpc.ServerStream) error {
		got, _ = cpgrpc.NodeIdentityFromContext(stream.Context())
		return nil
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, node.UUID, got.UUID)

	// 缺身份时拒。
	ssBad := &identServerStream{ctx: context.Background()}
	err = interceptor(nil, ssBad, info, func(srv interface{}, stream grpc.ServerStream) error { return nil })
	require.Equal(t, codes.Unauthenticated, status.Code(err))
}

type identServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *identServerStream) Context() context.Context { return s.ctx }
