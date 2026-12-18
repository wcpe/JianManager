package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadGRPCTransport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control-plane.yml")
	require.NoError(t, os.WriteFile(path, []byte("grpc:\n  port: 9100\n"), 0o600))
	cfg, err := Load(path)
	require.NoError(t, err)
	require.False(t, cfg.GRPC.TLS.Enabled)
	require.Empty(t, cfg.GRPC.TrustedCIDRs)

	require.NoError(t, os.WriteFile(path, []byte(`grpc:
  tls:
    enabled: true
    cert_file: server.crt
    key_file: server.key
  trusted_cidrs: ["10.23.0.0/16", "fd12::/48"]
`), 0o600))
	cfg, err = Load(path)
	require.NoError(t, err)
	require.True(t, cfg.GRPC.TLS.Enabled)
	require.Equal(t, "server.crt", cfg.GRPC.TLS.CertFile)
	require.Equal(t, "server.key", cfg.GRPC.TLS.KeyFile)
	require.Equal(t, []string{"10.23.0.0/16", "fd12::/48"}, cfg.GRPC.TrustedCIDRs)

	t.Setenv("JIANMANAGER_GRPC_TLS_ENABLED", "false")
	t.Setenv("JIANMANAGER_GRPC_TLS_CERT_FILE", "other.crt")
	t.Setenv("JIANMANAGER_GRPC_TLS_KEY_FILE", "other.key")
	t.Setenv("JIANMANAGER_GRPC_TRUSTED_CIDRS", "172.20.0.0/16,192.168.10.0/24")
	cfg, err = Load(path)
	require.NoError(t, err)
	require.False(t, cfg.GRPC.TLS.Enabled)
	require.Equal(t, "other.crt", cfg.GRPC.TLS.CertFile)
	require.Equal(t, "other.key", cfg.GRPC.TLS.KeyFile)
	require.Equal(t, []string{"172.20.0.0/16", "192.168.10.0/24"}, cfg.GRPC.TrustedCIDRs)

	t.Setenv("JIANMANAGER_GRPC_TLS_ENABLED", "oops")
	_, err = Load(path)
	require.Error(t, err)
}

func TestLoadGRPCRejectsInvalidTrust(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control-plane.yml")
	require.NoError(t, os.WriteFile(path, []byte("grpc:\n  trusted_cidrs: [\"172.16.0.0/11\"]\n"), 0o600))
	_, err := Load(path)
	require.ErrorContains(t, err, "grpc.trusted_cidrs")
	for _, cidr := range []string{"invalid", "10.0.0.0/7", "192.168.0.0/15", "fd00::/6", "0.0.0.0/0", "::/0", "::ffff:10.0.0.0/104", "10.0.0.0/8,invalid", "10.0.0.0/8,", "2001:db8::/32"} {
		t.Run(cidr, func(t *testing.T) {
			t.Setenv("JIANMANAGER_GRPC_TRUSTED_CIDRS", cidr)
			_, err := Load(path)
			require.ErrorContains(t, err, "grpc.trusted_cidrs")
		})
	}
}
