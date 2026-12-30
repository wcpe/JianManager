package main

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"gopkg.in/yaml.v3"
)

// 模拟修正前已登记、无身份且错误依赖系统信任根的节点。
func untrustedLocalWorker(t *testing.T) (InstallRequest, string, []string) {
	t.Helper()
	old := inspectRepairService
	t.Cleanup(func() { inspectRepairService = old })
	inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
		return registrationState{Stopped: true}, nil
	}
	req := installTestRequest(t)
	req.Options.TLS = localPanelFixture(t)
	req.Options.TLS.CAFile = req.Options.TLS.CertFile
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	c := &m.Components[2]
	var cfg installWorkerConfig
	require.NoError(t, readInstallConfig(req.Destination, *c, &cfg))
	cfg.GRPC.TLS.CAFile = ""
	raw, err := yaml.Marshal(cfg)
	require.NoError(t, err)
	path := filepath.Join(req.Destination, c.ConfigPath)
	require.NoError(t, os.WriteFile(path, append(raw, []byte("# preserve\ncustom_field: true\n")...), 0600))
	c.TLSMaterialFingerprint = ""
	require.NoError(t, writeJmctlManifest(req.Destination, m))
	return req, path, []string{"fix-tls", "--dir", req.Destination, "--name", req.WorkerName, "--grpc-tls-ca-file", req.Options.TLS.CertFile}
}

func TestFixWorkerTLSRestoresPeerTrust(t *testing.T) {
	req, path, args := untrustedLocalWorker(t)
	before := readInstalledFile(t, path)
	record := readInstalledFile(t, jmctlManifestPath(req.Destination))
	require.NoError(t, runJmctlComponent("worker", args))
	require.Equal(t, before, readInstalledFile(t, path))
	require.Equal(t, record, readInstalledFile(t, jmctlManifestPath(req.Destination)))
	require.NoError(t, runJmctlComponent("worker", append(args, "--yes")))
	changed := readInstalledFile(t, path)
	require.Contains(t, string(changed), "# preserve")
	require.Contains(t, string(changed), "custom_field: true")
	// 模拟配置已替换但清单尚未提交时中断，重试只补齐同一目标的绑定。
	require.NoError(t, os.WriteFile(jmctlManifestPath(req.Destination), record, 0600))
	require.NoError(t, runJmctlComponent("worker", append(args, "--yes", "--json")))
	require.Equal(t, changed, readInstalledFile(t, path))
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	c := m.Components[2]
	require.NotEmpty(t, c.TLSMaterialFingerprint)
	require.Equal(t, "pending-enrollment", c.InstallPhase)
	require.Equal(t, "127.0.0.1:9100", c.ControlPlaneAddress)
	var cfg installWorkerConfig
	require.NoError(t, readInstallConfig(req.Destination, c, &cfg))
	require.NoError(t, validateInstallWorkerBinding(c, cfg))
	require.NoFileExists(t, filepath.Join(req.Destination, c.DataPath, "etc", "node-identity.json"))
	checkWorkerTLSHandshake(t, req.Options.TLS, cfg)
}

func checkWorkerTLSHandshake(t *testing.T, options TLSInstallOptions, worker installWorkerConfig) {
	t.Helper()
	pair, err := tls.LoadX509KeyPair(options.CertFile, options.KeyFile)
	require.NoError(t, err)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	host, _, err := net.SplitHostPort(worker.ControlPlane)
	require.NoError(t, err)
	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	client := worker.GRPC.TLS
	s := grpc.NewServer(grpc.Creds(credentials.NewServerTLSFromCert(&pair)))
	healthpb.RegisterHealthServer(s, health.NewServer())
	go func() { _ = s.Serve(listener) }()
	defer s.Stop()
	for _, ca := range []string{"", client.CAFile} {
		config := client
		config.CAFile = ca
		d, err := config.Dialer()
		require.NoError(t, err)
		conn, err := d.NewClient(net.JoinHostPort(host, port))
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		_, err = healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
		cancel()
		require.NoError(t, conn.Close())
		if ca == "" {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
}

func TestFixWorkerTLSRefusesUnsafeState(t *testing.T) {
	req, path, args := untrustedLocalWorker(t)
	before := readInstalledFile(t, path)
	record := readInstalledFile(t, jmctlManifestPath(req.Destination))
	etc := filepath.Join(filepath.Dir(path), "data", "etc")
	for _, name := range []string{"node-identity.json", "node-binding.json", "node-identity.json.tmp", "node-binding.json.tmp", "jmctl-enroll.token", "jmctl-enroll.token.inflight"} {
		file := filepath.Join(etc, name)
		require.NoError(t, os.WriteFile(file, []byte("pending"), 0600))
		require.ErrorIs(t, runJmctlComponent("worker", append(args, "--yes")), errRefused)
		require.NoError(t, os.Remove(file))
	}
	require.ErrorIs(t, runJmctlComponent("worker", append(args, "--yes", "--grpc-tls-server-name", "invalid.example.test")), errRefused)
	require.ErrorIs(t, runJmctlComponent("worker", append(args, "--yes", "--cp", "other.example.test:9100")), errUsage)
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	m.Components[2].InstallPhase = "enrolled"
	require.NoError(t, writeJmctlManifest(req.Destination, m))
	require.ErrorIs(t, runJmctlComponent("worker", append(args, "--yes")), errRefused)
	require.NoError(t, os.WriteFile(jmctlManifestPath(req.Destination), record, 0600))
	inspectRepairService = func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
		return registrationState{Stopped: false}, nil
	}
	require.ErrorIs(t, runJmctlComponent("worker", append(args, "--yes")), errRefused)
	require.Equal(t, before, readInstalledFile(t, path))
	require.Equal(t, record, readInstalledFile(t, jmctlManifestPath(req.Destination)))
}
