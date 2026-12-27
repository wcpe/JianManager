package grpctransport

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/netip"
	"strings"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

// TrustedNetworks 保存控制面明确授权的私有网段。零值仅允许 TLS 和实际回环连接。
type TrustedNetworks struct {
	prefixes []netip.Prefix
}

// ParseTrustedCIDRs 在启动时验证每个子网的完整范围，禁止只靠起始地址判定内网。
func ParseTrustedCIDRs(cidrs []string) (TrustedNetworks, error) {
	private := [...]netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("fc00::/7"),
	}
	var trusted TrustedNetworks
	for _, raw := range cidrs {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil || prefix != prefix.Masked() {
			return TrustedNetworks{}, fmt.Errorf("grpc.trusted_cidrs 中的 %q 不是有效的网络前缀", raw)
		}
		allowed := false
		for _, block := range private {
			if block.Contains(prefix.Addr()) && prefix.Bits() >= block.Bits() {
				allowed = true
				break
			}
		}
		if !allowed {
			return TrustedNetworks{}, fmt.Errorf("grpc.trusted_cidrs 中的 %q 超出 RFC 1918 或 IPv6 ULA 私有网段", raw)
		}
		trusted.prefixes = append(trusted.prefixes, prefix)
	}
	return trusted, nil
}

// Allows 仅使用已认证隧道的服务端连接信息，忽略请求头和节点上报的地址。
func (n TrustedNetworks) Allows(ctx context.Context) bool {
	p, ok := peer.FromContext(ctx)
	if !ok || p == nil {
		return false
	}
	if info, ok := p.AuthInfo.(credentials.TLSInfo); ok {
		return info.State.HandshakeComplete && info.State.Version >= tls.VersionTLS12
	}
	addr, ok := p.Addr.(*net.TCPAddr)
	if !ok || addr == nil {
		return false
	}
	ip, ok := netip.AddrFromSlice(addr.IP)
	if !ok {
		return false
	}
	ip = ip.Unmap()
	if ip.IsLoopback() {
		return true
	}
	for _, prefix := range n.prefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}
