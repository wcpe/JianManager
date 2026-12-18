package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

// stubTunnelChannel 是 TunnelChannel 的最小替身，仅用于表达通道是否已关闭。
type stubTunnelChannel struct {
	grpc.ClientConnInterface
	ctx  context.Context
	done chan struct{}
}

func (s *stubTunnelChannel) Close()                   {}
func (s *stubTunnelChannel) Context() context.Context { return s.ctx }
func (s *stubTunnelChannel) Done() <-chan struct{}    { return s.done }
func (s *stubTunnelChannel) Err() error               { return nil }

func openStubTunnel() *stubTunnelChannel {
	return &stubTunnelChannel{ctx: context.Background(), done: make(chan struct{})}
}

func closedStubTunnel() *stubTunnelChannel {
	ch := openStubTunnel()
	close(ch.done)
	return ch
}

// TestSelectTrustedChannelSkipsClosed 锁定重连交叠窗口的选路：旧连接可能尚未被
// onClose 从注册表移除，sensitive 选择必须跳过已关闭的受信通道，把请求导向存活通道。
func TestSelectTrustedChannelSkipsClosed(t *testing.T) {
	const nodeUUID = "node-reconnect"
	live := openStubTunnel()
	stale := closedStubTunnel()
	reg := &TunnelRegistry{tunnels: map[string][]*tunnelConnection{
		nodeUUID: {
			{ch: live, trusted: true},
			{ch: stale, trusted: true},
		},
	}}

	selected, ok := reg.selectTrustedChannel(nodeUUID)
	require.True(t, ok)
	require.Same(t, live, selected, "必须跳过列表尾部已关闭的受信通道")
}
