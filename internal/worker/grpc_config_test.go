package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func writeTestCA(t *testing.T, path string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	return path
}

func TestLoadGRPCTransport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.yml")
	cfg, err := Load(path)
	require.NoError(t, err)
	require.False(t, cfg.GRPC.TLS.Enabled)

	ca := writeTestCA(t, filepath.Join(t.TempDir(), "node-ca.pem"))
	require.NoError(t, os.WriteFile(path, []byte(`grpc:
  tls:
    enabled: true
    ca_file: `+ca+`
    server_name: cp.example.test
`), 0o600))
	cfg, err = Load(path)
	require.NoError(t, err)
	require.True(t, cfg.GRPC.TLS.Enabled)
	require.Equal(t, ca, cfg.GRPC.TLS.CAFile)
	require.Equal(t, "cp.example.test", cfg.GRPC.TLS.ServerName)

	t.Setenv("JIANMANAGER_GRPC_TLS_ENABLED", "false")
	t.Setenv("JIANMANAGER_GRPC_TLS_CA_FILE", "alternate.pem")
	t.Setenv("JIANMANAGER_GRPC_TLS_SERVER_NAME", "alternate.example.test")
	cfg, err = Load(path)
	require.NoError(t, err)
	require.False(t, cfg.GRPC.TLS.Enabled)
	require.Equal(t, "alternate.pem", cfg.GRPC.TLS.CAFile)
	require.Equal(t, "alternate.example.test", cfg.GRPC.TLS.ServerName)

	t.Setenv("JIANMANAGER_GRPC_TLS_ENABLED", "true")
	_, err = Load(filepath.Join(t.TempDir(), "missing.yml"))
	require.ErrorContains(t, err, "grpc.tls.ca_file")
	t.Setenv("JIANMANAGER_GRPC_TLS_CA_FILE", ca)
	cfg, err = Load(filepath.Join(t.TempDir(), "missing.yml"))
	require.NoError(t, err)
	require.True(t, cfg.GRPC.TLS.Enabled)
	require.Equal(t, ca, cfg.GRPC.TLS.CAFile)
	t.Setenv("JIANMANAGER_GRPC_TLS_ENABLED", "not-valid")
	_, err = Load(path)
	require.Error(t, err)
}
