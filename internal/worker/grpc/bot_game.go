package grpc

import (
	"context"
	pb "github.com/wcpe/JianManager/proto/botgamepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// BotGameServer 与主服务共用分片和归属，不向节点额外开放端口。
type BotGameServer struct {
	pb.UnimplementedBotGameServiceServer
	server *Server
}

// NewBotGameServer 创建独立 Bot 交互服务。
func NewBotGameServer(s *Server) *BotGameServer { return &BotGameServer{server: s} }

type gameManager interface {
	GameClient(string) (pb.BotGameServiceClient, error)
}

func (s *BotGameServer) client(id string) (pb.BotGameServiceClient, error) {
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "缺少 Bot 标识")
	}
	srv := s.server
	srv.botOwnershipMu.Lock()
	defer srv.botOwnershipMu.Unlock()
	if srv.rejectLegacyFleetMutationLocked(id) {
		return nil, status.Error(codes.PermissionDenied, "压测成员由会话管理")
	}
	mgr, ok := srv.botMgr.(gameManager)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "当前节点没有游戏控制组件")
	}
	return mgr.GameClient(id)
}

// Snapshot 拉取执行该 Bot 的子进程快照。
func (s *BotGameServer) Snapshot(ctx context.Context, r *pb.GameTarget) (*pb.GameSnapshot, error) {
	client, err := s.client(r.GetBotId())
	if err != nil {
		return nil, err
	}
	return client.Snapshot(ctx, r)
}

// Act 每次都重新检查归属，连接代次由 mcbot 在写入前核对。
func (s *BotGameServer) Act(ctx context.Context, r *pb.GameAction) (*pb.GameReceipt, error) {
	client, err := s.client(r.GetBotId())
	if err != nil {
		return nil, err
	}
	return client.Act(ctx, r)
}
