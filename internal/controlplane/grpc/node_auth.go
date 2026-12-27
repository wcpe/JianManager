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

// nodeCredsCarrier 把节点身份放在请求体字段里的上报请求（老 Worker 的形态）。
// 用接口而不是具体类型：四个上报请求各自实现了 GetNodeUuid/GetNodeSecret。
type nodeCredsCarrier interface {
	GetNodeUuid() string
	GetNodeSecret() string
}

// verifyNodeCreds 用 uuid + secret 核对节点身份。
// 节点不存在或 secret 不匹配 → PermissionDenied（统一文案，避免成为节点 UUID 的探测接口）。
func verifyNodeCreds(db *gorm.DB, uuid, secret string) (*NodeIdentity, error) {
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

// authenticateNodeMetadata 从 gRPC metadata 取 node-uuid / node-secret 并核对节点。
// 缺任一 → Unauthenticated。
func authenticateNodeMetadata(ctx context.Context, db *gorm.DB) (*NodeIdentity, error) {
	uuid := nodeUUIDFromContext(ctx)
	secret := nodeSecretFromContext(ctx)
	if uuid == "" || secret == "" {
		return nil, status.Error(codes.Unauthenticated, "缺少节点身份（node-uuid/node-secret）")
	}
	return verifyNodeCreds(db, uuid, secret)
}

// authenticateNodeRequest 先按 metadata（新 Worker），缺失时回退到请求体字段（老 Worker：
// 四个上报 RPC 在改造前把 node_uuid/node_secret 放在请求体里，metadata 不带身份）。
// 两条路都拿不到身份 → Unauthenticated（默认拒绝）。
func authenticateNodeRequest(ctx context.Context, db *gorm.DB, req any) (*NodeIdentity, error) {
	if uuid, secret := nodeUUIDFromContext(ctx), nodeSecretFromContext(ctx); uuid != "" && secret != "" {
		return verifyNodeCreds(db, uuid, secret)
	}
	if carrier, ok := req.(nodeCredsCarrier); ok {
		uuid := strings.TrimSpace(carrier.GetNodeUuid())
		secret := strings.TrimSpace(carrier.GetNodeSecret())
		if uuid != "" && secret != "" {
			return verifyNodeCreds(db, uuid, secret)
		}
	}
	return nil, status.Error(codes.Unauthenticated, "缺少节点身份（node-uuid/node-secret）")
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
		id, err := authenticateNodeRequest(ctx, db, req)
		if err != nil {
			return nil, err
		}
		return handler(WithNodeIdentity(ctx, id), req)
	}
}

// StreamNodeAuthInterceptor 对 WorkerService 流式 RPC 做统一节点鉴权。
//
// 通过后用 nodeIdentityServerStream 把带身份的 ctx 交给 handler（handler 用 stream.Context() 读取）。
//
// 兼容老 Worker 的心跳：改造前心跳 metadata 只带 node-secret（node-uuid 在首条消息体里）。
// 这类流在拦截器阶段无法核对 UUID，放行给 handler 走 legacy 校验（见 Heartbeat 内的
// NodeIdentityFromContext 缺失分支）——handler 仍会核验 secret 与流内 UUID 一致。
// 该豁免只限 Heartbeat 一个方法：其余流式方法（含未来新增）仍要求 metadata 双头。
func StreamNodeAuthInterceptor(db *gorm.DB) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if !strings.HasPrefix(info.FullMethod, workerServiceMethodPrefix) || nodeAuthExemptMethods[info.FullMethod] {
			return handler(srv, ss)
		}
		id, err := authenticateNodeMetadata(ss.Context(), db)
		if err != nil {
			// legacy 心跳：metadata 只有 node-secret（无 node-uuid）→ 放行给 handler 鉴权。
			if info.FullMethod == workerpb.WorkerService_Heartbeat_FullMethodName &&
				status.Code(err) == codes.Unauthenticated &&
				nodeUUIDFromContext(ss.Context()) == "" && nodeSecretFromContext(ss.Context()) != "" {
				return handler(srv, ss)
			}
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
