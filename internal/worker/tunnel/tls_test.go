package tunnel

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jhump/grpctunnel"
	"github.com/jhump/grpctunnel/tunnelpb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func testTunnelTLS(t *testing.T) (grpctransport.ServerTLS, grpctransport.ClientTLS) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, kind string, der []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600))
		return path
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	server := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	certDER, err := x509.CreateCertificate(rand.Reader, server, ca, &serverKey.PublicKey, caKey)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(serverKey)
	require.NoError(t, err)
	return grpctransport.ServerTLS{Enabled: true, CertFile: write("server.crt", "CERTIFICATE", certDER), KeyFile: write("server.key", "PRIVATE KEY", keyDER)},
		grpctransport.ClientTLS{Enabled: true, CAFile: write("ca.pem", "CERTIFICATE", caDER)}
}

func TestRunner_TLSReconnectDoesNotDowngrade(t *testing.T) {
	serverTLS, clientTLS := testTunnelTLS(t)
	opts, err := serverTLS.ServerOptions()
	require.NoError(t, err)
	handler := grpctunnel.NewTunnelServiceHandler(grpctunnel.TunnelServiceHandlerOptions{})
	server := grpc.NewServer(opts...)
	tunnelpb.RegisterTunnelServiceServer(server, handler.Service())
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	dialer, err := clientTLS.Dialer()
	require.NoError(t, err)
	r := NewWithDialer(lis.Addr().String(), "node-tls", "secret-tls", func(reg grpc.ServiceRegistrar) {
		workerpb.RegisterWorkerServiceServer(reg, &fakeWorker{})
	}, dialer)
	r.initialBackoff = 30 * time.Millisecond
	r.maxBackoff = 60 * time.Millisecond
	r.Start()
	defer r.Stop()

	waitTunnelCount := func(want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if len(handler.AllReverseTunnels()) >= want {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("未达到 %d 条 TLS 隧道", want)
	}
	waitTunnelCount(1)
	handler.AllReverseTunnels()[0].Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tunnels := handler.AllReverseTunnels()
		if len(tunnels) == 1 {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			_, err := workerpb.NewWorkerServiceClient(tunnels[0]).GetVersion(ctx, &workerpb.GetVersionRequest{})
			cancel()
			if err == nil {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("TLS 隧道断开后未能使用同一证书策略重连")
}
