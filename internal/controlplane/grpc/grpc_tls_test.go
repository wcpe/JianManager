package grpc_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jhump/grpctunnel/tunnelpb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/grpctransport"
	"github.com/wcpe/JianManager/internal/worker/botdist"
	"github.com/wcpe/JianManager/internal/worker/crashreport"
	"github.com/wcpe/JianManager/internal/worker/heartbeat"
	"github.com/wcpe/JianManager/internal/worker/orphanaudit"
	"github.com/wcpe/JianManager/internal/worker/register"
	"github.com/wcpe/JianManager/internal/worker/startup"
	"github.com/wcpe/JianManager/internal/worker/tunnel"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 每次生成独立的短期测试证书，同时验证显式服务名与按拨号地址校验 IP。
func testGRPCTLS(t *testing.T) (grpctransport.ServerTLS, grpctransport.ClientTLS) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, kind string, data []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0o600))
		return path
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	root := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	ca, err := x509.CreateCertificate(rand.Reader, root, root, &key.PublicKey, key)
	require.NoError(t, err)
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: root.NotBefore, NotAfter: root.NotAfter,
		DNSNames: []string{"cp.example.test"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	cert, err := x509.CreateCertificate(rand.Reader, leaf, root, &serverKey.PublicKey, key)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(serverKey)
	require.NoError(t, err)
	return grpctransport.ServerTLS{Enabled: true, CertFile: write("server.crt", "CERTIFICATE", cert), KeyFile: write("server.key", "PRIVATE KEY", der)},
		grpctransport.ClientTLS{Enabled: true, CAFile: write("ca.pem", "CERTIFICATE", ca), ServerName: "cp.example.test"}
}

type tlsControlPlane struct {
	workerpb.UnimplementedWorkerServiceServer
	registered, heartbeat, progress, crash, orphan, archive atomic.Int32
}

func (s *tlsControlPlane) Register(ctx context.Context, req *workerpb.RegisterRequest) (*workerpb.RegisterResponse, error) {
	if req.Name == "probe" || len(metadata.ValueFromIncomingContext(ctx, "enroll-token")) == 1 {
		s.registered.Add(1)
	}
	return &workerpb.RegisterResponse{NodeUuid: "tls-node", NodeSecret: "node-key"}, nil
}

func (s *tlsControlPlane) Heartbeat(stream grpc.BidiStreamingServer[workerpb.HeartbeatRequest, workerpb.HeartbeatResponse]) error {
	req, err := stream.Recv()
	if err != nil {
		return err
	}
	if req.NodeUuid == "tls-node" && len(metadata.ValueFromIncomingContext(stream.Context(), "node-secret")) == 1 {
		s.heartbeat.Add(1)
	}
	return stream.Send(&workerpb.HeartbeatResponse{})
}

func (s *tlsControlPlane) ReportStartupProgress(context.Context, *workerpb.ReportStartupProgressRequest) (*workerpb.ReportStartupProgressResponse, error) {
	s.progress.Add(1)
	return &workerpb.ReportStartupProgressResponse{Accepted: true}, nil
}

func (s *tlsControlPlane) ReportCrashSnapshot(context.Context, *workerpb.ReportCrashSnapshotRequest) (*workerpb.ReportCrashSnapshotResponse, error) {
	s.crash.Add(1)
	return &workerpb.ReportCrashSnapshotResponse{}, nil
}

func (s *tlsControlPlane) ReportOrphanAudit(context.Context, *workerpb.ReportOrphanAuditRequest) (*workerpb.ReportOrphanAuditResponse, error) {
	s.orphan.Add(1)
	return &workerpb.ReportOrphanAuditResponse{}, nil
}

func (s *tlsControlPlane) FetchBotWorkerArchive(context.Context, *workerpb.FetchBotWorkerArchiveRequest) (*workerpb.FetchBotWorkerArchiveResponse, error) {
	s.archive.Add(1)
	return &workerpb.FetchBotWorkerArchiveResponse{Error: "未预装测试归档"}, nil
}

func TestWorkerTLSAllConnections(t *testing.T) {
	serverTLS, clientTLS := testGRPCTLS(t)
	opts, err := serverTLS.ServerOptions()
	require.NoError(t, err)
	reg, db, _ := startTunnelCP(t)
	require.NoError(t, db.Unscoped().Where("uuid = ?", "tls-node").Delete(&model.Node{}).Error)
	require.NoError(t, db.Create(&model.Node{UUID: "tls-node", Name: "n", Secret: "node-key"}).Error)
	srv := grpc.NewServer(append(opts, grpc.ChainStreamInterceptor(reg.StreamAuthInterceptor()))...)
	cp := new(tlsControlPlane)
	workerpb.RegisterWorkerServiceServer(srv, cp)
	tunnelpb.RegisterTunnelServiceServer(srv, reg.Service())
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	addr := lis.Addr().String()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	plain, err := (grpctransport.ClientTLS{}).Dialer()
	require.NoError(t, err)
	_, err = register.Register(ctx, register.Config{ControlPlaneAddr: addr, Host: "localhost", Dialer: plain})
	require.Error(t, err)
	_, err = tls.Dial("tcp", addr, &tls.Config{MinVersion: tls.VersionTLS11, MaxVersion: tls.VersionTLS11})
	require.Error(t, err)
	_, other := testGRPCTLS(t)
	for _, test := range []grpctransport.ClientTLS{{Enabled: true}, {Enabled: true, CAFile: clientTLS.CAFile, ServerName: "wrong.example.test"}, other} {
		dialer, err := test.Dialer()
		require.NoError(t, err)
		_, err = register.Register(ctx, register.Config{ControlPlaneAddr: addr, Host: "localhost", EnrollToken: "sample", Dialer: dialer})
		require.ErrorContains(t, err, "certificate")
	}
	require.Zero(t, cp.registered.Load())
	dialer, err := clientTLS.Dialer()
	require.NoError(t, err)
	clientTLS.ServerName = ""
	derived, err := clientTLS.Dialer()
	require.NoError(t, err)
	require.NoError(t, register.WaitForControlPlane(addr, 3*time.Second, derived))
	res, err := register.Register(ctx, register.Config{ControlPlaneAddr: addr, Host: "localhost", EnrollToken: "sample", Dialer: dialer})
	require.NoError(t, err)
	require.EqualValues(t, 2, cp.registered.Load())
	progress := startup.NewReporter(startup.ReporterConfig{ControlPlaneAddr: addr, NodeUUID: res.NodeUUID, NodeSecret: res.NodeSecret, Dialer: dialer})
	defer progress.Close()
	progress.Report(startup.PhaseHeartbeat, 0, 0, 1, 1)
	require.EqualValues(t, 1, cp.progress.Load())
	_, err = botdist.Ensure(ctx, botdist.Options{CPAddr: addr, NodeUUID: res.NodeUUID, NodeSecret: res.NodeSecret, Dir: t.TempDir(), Dialer: dialer})
	require.ErrorContains(t, err, "未预装测试归档")
	require.EqualValues(t, 1, cp.archive.Load())
	crash := crashreport.NewWithDialer(addr, dialer)
	crash.SetIdentity(res.NodeUUID, res.NodeSecret)
	crash.Report(crashreport.Snapshot{InstanceUUID: "instance"})
	orphan := orphanaudit.NewWithDialer(addr, dialer)
	defer orphan.Close()
	orphan.SetIdentity(res.NodeUUID, res.NodeSecret)
	orphan.Report(orphanaudit.Event{Action: "test"})
	hb := heartbeat.NewWithDialer(addr, res.NodeUUID, res.NodeSecret, 100*time.Millisecond, nil, dialer)
	hb.Start()
	defer hb.Stop()
	require.Eventually(t, func() bool { return cp.orphan.Load() == 1 && cp.crash.Load() == 1 && cp.heartbeat.Load() > 0 }, 4*time.Second, 20*time.Millisecond)
	w := new(backupWorker)
	runner := tunnel.NewWithDialer(addr, res.NodeUUID, res.NodeSecret, func(r grpc.ServiceRegistrar) { workerpb.RegisterWorkerServiceServer(r, w) }, dialer)
	runner.Start()
	defer runner.Stop()
	waitConnected(t, reg, res.NodeUUID, true)
	ch, ok := reg.Channel(res.NodeUUID)
	require.True(t, ok)
	_, err = workerpb.NewWorkerServiceClient(ch).CreateWorldBackup(ctx, &workerpb.CreateWorldBackupRequest{})
	require.NoError(t, err)
	require.EqualValues(t, 1, w.calls.Load())
}
