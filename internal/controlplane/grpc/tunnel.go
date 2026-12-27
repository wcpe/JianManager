package grpc

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/jhump/grpctunnel"
	"github.com/jhump/grpctunnel/tunnelpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 亲和键为 UUID，所取的连接只代表同一节点，不能代表同一传输或同一认证实例。
type tunnelAffinity struct{ nodeUUID string }

// 信任状态以当前连接的认证上下文为准，不能从节点记录或请求头推导。
type tunnelConnection struct {
	ch      grpctunnel.TunnelChannel
	trusted bool
}

type trustedTunnelKey struct{}

// TunnelRegistry 管理 Worker 主动建立的 gRPC 反向隧道。
// 节点身份认证通过后才登记；同一节点可能在重连交叠期间短暂存在两条连接。
type TunnelRegistry struct {
	db              *gorm.DB
	handler         *grpctunnel.TunnelServiceHandler
	trustedNetworks grpctransport.TrustedNetworks

	mu               sync.RWMutex
	tunnels          map[string][]*tunnelConnection
	onConnected      func(nodeUUID string)
	onFirstConnected func(nodeUUID string)
}

// NewTunnelRegistry 创建反向隧道注册表。
func NewTunnelRegistry(db *gorm.DB) *TunnelRegistry {
	r := &TunnelRegistry{db: db, tunnels: make(map[string][]*tunnelConnection)}
	r.handler = grpctunnel.NewTunnelServiceHandler(grpctunnel.TunnelServiceHandlerOptions{
		AffinityKey: func(t grpctunnel.TunnelChannel) any {
			return tunnelAffinity{nodeUUID: nodeUUIDFromContext(t.Context())}
		},
		OnReverseTunnelOpen:  r.onOpen,
		OnReverseTunnelClose: r.onClose,
	})
	return r
}

// Service 返回挂到 CP gRPC server 的 TunnelService 实现（库自带 tunnel.proto）。
func (r *TunnelRegistry) Service() tunnelpb.TunnelServiceServer {
	return r.handler.Service()
}

// SetTrustedNetworks 设置显式授权明文承载的私有网段，在启动并开始监听前完成。
func (r *TunnelRegistry) SetTrustedNetworks(networks grpctransport.TrustedNetworks) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trustedNetworks = networks
}

// StreamAuthInterceptor 校验反向隧道的节点身份并保留本次服务端连接观察到的信任信息。
// 其余 RPC 不经过此拦截器处理。
func (r *TunnelRegistry) StreamAuthInterceptor() grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if info.FullMethod != tunnelpb.TunnelService_OpenReverseTunnel_FullMethodName {
			return handler(srv, ss)
		}
		ctx := ss.Context()
		uuid := nodeUUIDFromContext(ctx)
		secret := nodeSecretFromContext(ctx)
		if uuid == "" || secret == "" {
			return status.Error(codes.Unauthenticated, "反向隧道身份无效")
		}
		var node model.Node
		if err := r.db.Where("uuid = ?", uuid).First(&node).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				slog.Error("反向隧道鉴权查询失败", "err", err)
				return status.Error(codes.Unavailable, "反向隧道鉴权暂不可用")
			}
			slog.Warn("反向隧道鉴权失败：节点不存在", "nodeUUID", uuid)
			return status.Error(codes.Unauthenticated, "反向隧道身份无效")
		}
		if node.Secret != secret {
			slog.Warn("反向隧道鉴权失败：secret 不匹配", "nodeUUID", uuid)
			return status.Error(codes.Unauthenticated, "反向隧道身份无效")
		}
		r.mu.RLock()
		trusted := r.trustedNetworks.Allows(ctx)
		r.mu.RUnlock()
		ctx = context.WithValue(ctx, trustedTunnelKey{}, trusted)
		return handler(srv, &authTunnelStream{ServerStream: ss, ctx: ctx})
	}
}

type authTunnelStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *authTunnelStream) Context() context.Context { return s.ctx }

// nodeChannel 普通 RPC 沿用节点级路由；备份 RPC 每次按当前连接重新授权并绑定单条通道。
type nodeChannel struct {
	normal    grpc.ClientConnInterface
	sensitive func() (grpc.ClientConnInterface, bool)
}

func (c nodeChannel) route(method string) (grpc.ClientConnInterface, error) {
	// 备份与恢复会读取或覆盖大量持久数据，只允许经 TLS、回环或显式受信内网连接。
	sensitive := method == workerpb.WorkerService_CreateBackup_FullMethodName ||
		method == workerpb.WorkerService_CreateWorldBackup_FullMethodName ||
		method == workerpb.WorkerService_RestoreBackup_FullMethodName ||
		method == workerpb.WorkerService_TestStorageBackend_FullMethodName
	if !sensitive {
		return c.normal, nil
	}
	ch, ok := c.sensitive()
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "高风险 RPC 仅允许通过已校验的 TLS、实际回环或显式受信内网传输")
	}
	return ch, nil
}

func (c nodeChannel) Invoke(ctx context.Context, method string, req, resp any, opts ...grpc.CallOption) error {
	ch, err := c.route(method)
	if err != nil {
		return err
	}
	return ch.Invoke(ctx, method, req, resp, opts...)
}

func (c nodeChannel) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	ch, err := c.route(method)
	if err != nil {
		return nil, err
	}
	return ch.NewStream(ctx, desc, method, opts...)
}

// Channel 返回指向该节点的通道；无活跃隧道返回 false。
func (r *TunnelRegistry) Channel(nodeUUID string) (grpc.ClientConnInterface, bool) {
	r.mu.RLock()
	active := len(r.tunnels[nodeUUID]) > 0
	r.mu.RUnlock()
	if !active {
		return nil, false
	}
	normal := r.handler.KeyAsChannel(tunnelAffinity{nodeUUID: nodeUUID})
	if !normal.Ready() {
		return nil, false
	}
	return nodeChannel{normal: normal, sensitive: func() (grpc.ClientConnInterface, bool) {
		return r.selectTrustedChannel(nodeUUID)
	}}, true
}

// selectTrustedChannel 从隧道列表尾部回溯挑选最近一条仍存活的受信通道。
// 重连交叠窗口内旧连接可能尚未被 onClose 移除，已关闭的通道必须跳过；
// 库的 Err() 在 io.EOF 时返回 nil，不能作为关闭判据，故使用 Done() 非阻塞检测。
func (r *TunnelRegistry) selectTrustedChannel(nodeUUID string) (grpc.ClientConnInterface, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	items := r.tunnels[nodeUUID]
	for i := len(items) - 1; i >= 0; i-- {
		if !items[i].trusted {
			continue
		}
		select {
		case <-items[i].ch.Done():
			continue
		default:
		}
		return items[i].ch, true
	}
	return nil, false
}

// SetOnConnected 设置每次隧道建立回调（含瞬时两条连接的新连）。
func (r *TunnelRegistry) SetOnConnected(fn func(nodeUUID string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onConnected = fn
}

// SetOnFirstConnected 设置节点从无连接变为有连接时的回调，避免交叠重连重复订阅。
func (r *TunnelRegistry) SetOnFirstConnected(fn func(nodeUUID string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onFirstConnected = fn
}

// ConnectedNodes 返回当前存在活跃反向隧道的节点 UUID。
func (r *TunnelRegistry) ConnectedNodes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	nodes := make([]string, 0, len(r.tunnels))
	for uuid := range r.tunnels {
		nodes = append(nodes, uuid)
	}
	return nodes
}

// Connected 报告该节点当前是否有活跃反向隧道。
func (r *TunnelRegistry) Connected(nodeUUID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.tunnels[nodeUUID]) > 0
}

func (r *TunnelRegistry) onOpen(t grpctunnel.TunnelChannel) {
	uuid := nodeUUIDFromContext(t.Context())
	if uuid == "" {
		return
	}
	trusted, _ := t.Context().Value(trustedTunnelKey{}).(bool)
	c := &tunnelConnection{ch: t, trusted: trusted}
	r.mu.Lock()
	r.tunnels[uuid] = append(r.tunnels[uuid], c)
	n := len(r.tunnels[uuid])
	onConnected := r.onConnected
	onFirstConnected := r.onFirstConnected
	r.mu.Unlock()
	slog.Info("节点反向隧道已建立", "nodeUUID", uuid, "active", n)
	if onConnected != nil {
		go onConnected(uuid)
	}
	if n == 1 && onFirstConnected != nil {
		go onFirstConnected(uuid)
	}
}

func (r *TunnelRegistry) onClose(t grpctunnel.TunnelChannel) {
	uuid := nodeUUIDFromContext(t.Context())
	if uuid == "" {
		return
	}
	r.mu.Lock()
	active := r.tunnels[uuid]
	for i, c := range active {
		if c.ch == t {
			active = append(active[:i], active[i+1:]...)
			break
		}
	}
	n := len(active)
	if n == 0 {
		delete(r.tunnels, uuid)
	} else {
		r.tunnels[uuid] = active
	}
	r.mu.Unlock()
	slog.Info("节点反向隧道已断开", "nodeUUID", uuid, "active", n)
}
