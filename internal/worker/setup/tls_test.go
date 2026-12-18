package setup

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"gopkg.in/yaml.v3"

	workercfg "github.com/wcpe/JianManager/internal/worker"
	"github.com/wcpe/JianManager/internal/worker/register"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 仅在本机接受加密注册，避免模拟注册函数掩盖首次拨号未使用 TLS 的问题。
type tlsRegistrationServer struct {
	workerpb.UnimplementedWorkerServiceServer
}

func (tlsRegistrationServer) Register(ctx context.Context, _ *workerpb.RegisterRequest) (*workerpb.RegisterResponse, error) {
	tokens := metadata.ValueFromIncomingContext(ctx, "enroll-token")
	uuids := metadata.ValueFromIncomingContext(ctx, "node-uuid")
	secrets := metadata.ValueFromIncomingContext(ctx, "node-secret")
	first := len(tokens) == 1 && tokens[0] == "jmet_setup" && len(uuids) == 0 && len(secrets) == 0
	restart := len(tokens) == 0 && len(uuids) == 1 && uuids[0] == "node-id" && len(secrets) == 1 && secrets[0] == "node-secret"
	if !first && !restart {
		return nil, context.Canceled
	}
	return &workerpb.RegisterResponse{NodeUuid: "node-id", NodeSecret: "node-secret", WsTokenSecret: "ws-secret"}, nil
}

func TestRun_TLSRegistrationAndRestart(t *testing.T) {
	// 复用标准库的本机测试证书，无需外部 CA 或磁盘私钥。
	t.Setenv("JIANMANAGER_CONTROL_PLANE", "")
	t.Setenv("JIANMANAGER_CONTROL_PLANE_GRPC", "")
	t.Setenv("JIANMANAGER_DATA_DIR", "")
	t.Setenv("JIANMANAGER_ENROLL_TOKEN", "")
	fixture := httptest.NewTLSServer(nil)
	cert := fixture.TLS.Certificates[0]
	fixture.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert},
	})))
	workerpb.RegisterWorkerServiceServer(srv, tlsRegistrationServer{})
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(srv.Stop)

	for _, tc := range []struct {
		name, serverName string
		interactive      bool
		wantFailure      bool
	}{
		{name: "无人值守环境变量与地址派生"},
		{name: "交互式启动参数覆盖环境变量", serverName: "example.com", interactive: true},
		{name: "主机名不匹配保留加密配置", serverName: "wrong.example", wantFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			caFile := filepath.Join(dir, "根证书 #1.pem")
			require.NoError(t, os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0o600))
			t.Setenv("JIANMANAGER_GRPC_TLS_ENABLED", "true")
			t.Setenv("JIANMANAGER_GRPC_TLS_CA_FILE", caFile)
			t.Setenv("JIANMANAGER_GRPC_TLS_SERVER_NAME", tc.serverName)
			opts := Options{
				Args: []string{"--control-plane", listener.Addr().String(), "--token", "jmet_setup", "--data-dir", filepath.Join(dir, "data")},
				Out:  io.Discard,
				Registrar: func(ctx context.Context, cfg register.Config) (*register.Result, error) {
					cfg.Host = "127.0.0.1"
					return register.Register(ctx, cfg)
				},
			}
			if tc.interactive {
				t.Setenv("JIANMANAGER_GRPC_TLS_ENABLED", "false")
				t.Setenv("JIANMANAGER_GRPC_TLS_CA_FILE", "")
				t.Setenv("JIANMANAGER_GRPC_TLS_SERVER_NAME", "")
				opts.IsTTY = true
				opts.In = strings.NewReader("\n\n\n\n\n")
				opts.Args = append(opts.Args, "--grpc-tls", "--grpc-tls-ca-file", caFile, "--grpc-tls-server-name="+tc.serverName)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			res, err := Run(ctx, dir, opts)
			if tc.wantFailure {
				require.Error(t, err)
				require.NoFileExists(t, filepath.Join(dir, "data", "etc", "node-identity.json"))
			} else {
				require.NoError(t, err)
				require.Equal(t, "node-id", res.Identity.NodeUUID)
			}
			ymlPath := filepath.Join(dir, "worker.yml")
			raw, err := os.ReadFile(ymlPath)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "jmet_setup")
			require.NotContains(t, string(raw), "node-secret")
			require.NotContains(t, string(raw), "BEGIN CERTIFICATE")
			var written map[string]any
			require.NoError(t, yaml.Unmarshal(raw, &written))
			require.Equal(t, map[string]any{"tls": map[string]any{
				"enabled": true, "ca_file": caFile, "server_name": tc.serverName,
			}}, written["grpc"])
			// 去掉首次安装注入，二次、三次启动只能从磁盘恢复原来的传输设置。
			t.Setenv("JIANMANAGER_GRPC_TLS_ENABLED", "")
			t.Setenv("JIANMANAGER_GRPC_TLS_CA_FILE", "")
			t.Setenv("JIANMANAGER_GRPC_TLS_SERVER_NAME", "")
			for range 2 {
				cfg, err := workercfg.Load(ymlPath)
				require.NoError(t, err)
				require.True(t, cfg.GRPC.TLS.Enabled)
				require.Equal(t, caFile, cfg.GRPC.TLS.CAFile)
				require.Equal(t, tc.serverName, cfg.GRPC.TLS.ServerName)
				if tc.wantFailure {
					continue
				}
				require.Equal(t, res.Config.GRPC.TLS, cfg.GRPC.TLS)
				id, err := register.LoadIdentity(filepath.Join(cfg.DataDir, "etc"))
				require.NoError(t, err)
				require.NotNil(t, id)
				dialer, err := cfg.GRPC.TLS.Dialer()
				require.NoError(t, err)
				_, err = register.Register(ctx, register.Config{
					ControlPlaneAddr: cfg.ControlPlane, Dialer: dialer, Host: "127.0.0.1",
					NodeUUID: id.NodeUUID, NodeSecret: id.NodeSecret,
				})
				require.NoError(t, err)
			}
		})
	}
}

func TestRun_InvalidTLSStopsBeforeWritingOrRegistering(t *testing.T) {
	for _, tc := range []struct {
		name, enabled string
		args          []string
	}{
		{name: "非法开关", enabled: "not-a-boolean"},
		{name: "CA 不存在", enabled: "true"},
		{name: "证书参数缺值", args: []string{"--grpc-tls", "--grpc-tls-ca-file"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("JIANMANAGER_GRPC_TLS_ENABLED", tc.enabled)
			t.Setenv("JIANMANAGER_GRPC_TLS_CA_FILE", filepath.Join(dir, "missing.pem"))
			_, err := Run(context.Background(), dir, Options{
				Args: append([]string{"--token", "jmet_setup", "--data-dir", filepath.Join(dir, "data")}, tc.args...),
				Out:  io.Discard,
				Registrar: func(context.Context, register.Config) (*register.Result, error) {
					t.Fatal("TLS 配置无效时不应发起注册")
					return nil, nil
				},
			})
			require.Error(t, err)
			require.NoFileExists(t, filepath.Join(dir, "worker.yml"))
		})
	}
}
