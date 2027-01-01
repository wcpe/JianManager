package bot

import (
	pb "github.com/wcpe/JianManager/proto/botgamepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GameClient 只复用已就绪的本地通道。不能因为用户查看背包而启动客户端。
func (m *Manager) GameClient(id string) (pb.BotGameServiceClient, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running || m.stopping || m.transport == nil || m.transport.conn == nil {
		return nil, status.Error(codes.Unavailable, "本机 Bot 服务不可用")
	}
	if _, ok := m.bots[id]; !ok {
		return nil, status.Error(codes.NotFound, "未找到 Bot")
	}
	return pb.NewBotGameServiceClient(m.transport.conn), nil
}

// GameClient 按机器人归属路由，不能向空闲分片广播控制动作。
func (s *ShardedManager) GameClient(id string) (pb.BotGameServiceClient, error) {
	_, sh := s.routeShard(id)
	if sh == nil {
		return nil, status.Error(codes.NotFound, "未找到 Bot 分片")
	}
	return sh.GameClient(id)
}
