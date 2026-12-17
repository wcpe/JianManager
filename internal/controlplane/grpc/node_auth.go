package grpc

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// NodeIdentity 已认证的节点身份。
//
// 由 NodeAuthInterceptor 在入口统一校验 metadata（node-uuid + node-secret）后写入调用上下文，
// 各 RPC 从上下文读取身份，不再各自查库比对——这样「新增 RPC 忘了校验」的缺口被一次性消除：
// 未被显式豁免的 WorkerService 方法一律要求有效节点身份（默认拒绝）。
type NodeIdentity struct {
	// NodeID 节点主键。
	NodeID uint
	// UUID 节点 UUID（Worker 上报的 node_uuid）。
	UUID string
	// Name 节点名（日志用）。
	Name string
}

type nodeIdentityCtxKey struct{}

// WithNodeIdentity 把节点身份写入上下文（拦截器使用；测试用同一入口模拟「已认证调用」）。
func WithNodeIdentity(ctx context.Context, id *NodeIdentity) context.Context {
	return context.WithValue(ctx, nodeIdentityCtxKey{}, id)
}

// NodeIdentityFromContext 取出拦截器写入的节点身份。
// 返回 false 表示未经拦截器认证（直调 handler 或请求被放行但未带身份）。
func NodeIdentityFromContext(ctx context.Context) (*NodeIdentity, bool) {
	id, ok := ctx.Value(nodeIdentityCtxKey{}).(*NodeIdentity)
	return id, ok && id != nil
}

// workerServiceMethodPrefix WorkerService 方法全名前缀（FullMethod 形如 /worker.WorkerService/Heartbeat）。
const workerServiceMethodPrefix = "/worker.WorkerService/"

// nodeAuthExemptMethods 不要求节点身份的 WorkerService 方法（其他方法一律默认要求）：
//   - Register：新节点首次注册只有 enrollment token（尚无私密身份）或已有 uuid+secret 重注册，
//     两种形态都在 handler 内按其自身规则判定；
//   - ReportStartupProgress：注册前就能调的启动进度通道，身份「二选一」（node 身份或 enrollment token），
//     同样由 handler 自行判定。
var nodeAuthExemptMethods = map[string]bool{
	workerpb.WorkerService_Register_FullMethodName:              true,
	workerpb.WorkerService_ReportStartupProgress_FullMethodName: true,
}

// authenticateNodeMetadata 从 gRPC metadata 取 node-uuid / node-secret 并核对节点。
//
// 缺任一 → Unauthenticated；节点不存在或 secret 不匹配 → PermissionDenied
// （两者统一文案，避免成为节点 UUID 的探测接口）。
func authenticateNodeMetadata(ctx context.Context, db *gorm.DB) (*NodeIdentity, error) {
	uuid := nodeUUIDFromContext(ctx)
	secret := nodeSecretFromContext(ctx)
	if uuid == "" || secret == "" {
		return nil, status.Error(codes.Unauthenticated, "缺少节点身份（node-uuid/node-secret）")
	}
	var node model.Node
	if err := db.Where("uuid = ?", uuid).First(&node).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			slog.Warn("节点身份校验失败：节点不存在", "nodeUUID", uuid)
			return nil, status.Error(codes.PermissionDenied, "节点身份校验失败")
		}
		slog.Error("节点身份校验查询失败", "error", err)
		return nil, status.Error(codes.Unavailable, "节点身份校验暂不可用")
	}
	if node.Secret != secret {
		slog.Warn("节点身份校验失败：node_secret 不匹配", "nodeUUID", uuid)
		return nil, status.Error(codes.PermissionDenied, "节点身份校验失败")
	}
	return &NodeIdentity{NodeID: node.ID, UUID: node.UUID, Name: node.Name}, nil
}

// UnaryNodeAuthInterceptor 对 WorkerService 一元 RPC 做统一节点鉴权。
//
// 非 WorkerService 方法（如 TunnelService）原样放行——那类方法各自有专用防线。
// 未在豁免表中的 WorkerService 方法必须携带有效 node-uuid/node-secret（默认拒绝）。
func UnaryNodeAuthInterceptor(db *gorm.DB) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if !strings.HasPrefix(info.FullMethod, workerServiceMethodPrefix) || nodeAuthExemptMethods[info.FullMethod] {
			return handler(ctx, req)
		}
		id, err := authenticateNodeMetadata(ctx, db)
		if err != nil {
			return nil, err
		}
		return handler(WithNodeIdentity(ctx, id), req)
	}
}

// StreamNodeAuthInterceptor 对 WorkerService 流式 RPC 做统一节点鉴权。
//
// 通过后用 nodeIdentityServerStream 把带身份的 ctx 交给 handler（handler 用 stream.Context() 读取）。
func StreamNodeAuthInterceptor(db *gorm.DB) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if !strings.HasPrefix(info.FullMethod, workerServiceMethodPrefix) || nodeAuthExemptMethods[info.FullMethod] {
			return handler(srv, ss)
		}
		id, err := authenticateNodeMetadata(ss.Context(), db)
		if err != nil {
			return err
		}
		return handler(srv, &nodeIdentityServerStream{ServerStream: ss, ctx: WithNodeIdentity(ss.Context(), id)})
	}
}

// nodeIdentityServerStream 把经拦截器认证的 ctx（含节点身份）暴露给 handler。
type nodeIdentityServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *nodeIdentityServerStream) Context() context.Context { return s.ctx }
