package privateaccess

import (
	"context"
	"net"
	"net/netip"
	"strconv"
)

// ConfigureAlias permits one additional literal IPv4 destination belonging to
// a named local interface. It never extends the list of trusted client networks.
func (m *Manager) ConfigureAlias(alias, device string) error {
	if !m.lanAddr.IsValid() || m.web != nil || m.alias.IsValid() || device == "" {
		return ErrUnsafe
	}
	ip, err := netip.ParseAddr(alias)
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip == m.lanAddr.Addr() {
		return ErrUnsafe
	}
	iface, err := net.InterfaceByName(device)
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return ErrUnsafe
	}
	addrs, err := iface.Addrs()
	if err != nil || !ownsAddress(addrs, ip) {
		return ErrUnsafe
	}
	m.alias = ip
	return nil
}
func ownsAddress(addresses []net.Addr, want netip.Addr) bool {
	for _, a := range addresses {
		p, err := netip.ParsePrefix(a.String())
		if err == nil && p.Addr().Unmap() == want {
			return true
		}
	}
	return false
}
func (m *Manager) AliasHost() string {
	if !m.alias.IsValid() {
		return ""
	}
	return net.JoinHostPort(m.alias.String(), strconv.Itoa(int(m.lanAddr.Port())))
}
func (m *Manager) ListenAlias(ctx context.Context) (net.Listener, error) {
	if !m.alias.IsValid() {
		return nil, ErrUnsafe
	}
	return (&net.ListenConfig{}).Listen(ctx, "tcp4", m.AliasHost())
}
func (m *Manager) pinnedAddress(s string) bool {
	return m.isAlias(s) || m.lanAddr.IsValid() && m.lanAddr.Addr().IsLoopback() && s == m.lanAddr.Addr().String()
}
func (m *Manager) isAlias(address string) bool {
	return m.alias.IsValid() && m.alias.String() == address
}
