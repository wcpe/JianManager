package grpctransport

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

func TestTLSRejectsBadConfiguration(t *testing.T) {
	invalid := filepath.Join(t.TempDir(), "invalid.pem")
	require.NoError(t, os.WriteFile(invalid, []byte("invalid"), 0o600))
	for _, cfg := range []ServerTLS{{Enabled: true}, {Enabled: true, CertFile: invalid}, {Enabled: true, KeyFile: invalid}, {Enabled: true, CertFile: invalid, KeyFile: invalid}} {
		_, err := cfg.ServerOptions()
		require.ErrorContains(t, err, "grpc.tls")
	}
	for _, cfg := range []ClientTLS{{Enabled: true, CAFile: invalid}, {Enabled: true, CAFile: invalid + ".missing"}, {Enabled: true, ServerName: " "}, {Enabled: true, ServerName: "cp.example.test:9100"}, {Enabled: true, ServerName: "[::1]"}, {Enabled: true, ServerName: "fe80::1%eth0"}} {
		_, err := cfg.Dialer()
		require.ErrorContains(t, err, "grpc.tls")
	}
	_, err := (ClientTLS{Enabled: true}).Dialer()
	require.NoError(t, err)
	_, err = (ClientTLS{CAFile: invalid}).Dialer()
	require.NoError(t, err)
	_, err = (ServerTLS{CertFile: invalid}).ServerOptions()
	require.NoError(t, err)
}

func TestTrustedNetworksRequireRealPeer(t *testing.T) {
	trusted, err := ParseTrustedCIDRs([]string{"10.15.0.0/16", " 172.16.0.0/12", "192.168.0.0/16", "fd12::/48"})
	require.NoError(t, err)
	require.False(t, trusted.Allows(context.Background()))
	for _, tc := range []struct {
		addr string
		want bool
	}{
		{"127.0.0.2", true}, {"::1", true}, {"::ffff:127.0.0.1", true},
		{"10.15.0.12", true}, {"::ffff:10.15.0.12", true}, {"10.14.0.12", false},
		{"172.31.0.1", true}, {"192.168.0.1", true}, {"fd12::1", true}, {"fd13::1", false},
		{"0.0.0.0", false}, {"::", false}, {"2001:db8::1", false},
	} {
		t.Run(tc.addr, func(t *testing.T) {
			ctx := peer.NewContext(t.Context(), &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(tc.addr)}})
			require.Equal(t, tc.want, trusted.Allows(ctx))
			require.Equal(t, net.ParseIP(tc.addr).IsLoopback(), (TrustedNetworks{}).Allows(ctx))
		})
	}
	for _, state := range []tls.ConnectionState{{}, {HandshakeComplete: true, Version: tls.VersionTLS11}, {HandshakeComplete: true, Version: tls.VersionTLS12}, {HandshakeComplete: true, Version: tls.VersionTLS13}} {
		ctx := peer.NewContext(t.Context(), &peer.Peer{AuthInfo: credentials.TLSInfo{State: state}})
		require.Equal(t, state.Version >= tls.VersionTLS12, trusted.Allows(ctx))
	}
}
