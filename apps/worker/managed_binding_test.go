package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
	workercfg "github.com/wcpe/JianManager/internal/worker"
	"github.com/wcpe/JianManager/internal/worker/register"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 沿用安装器的实际目录结构和受管服务环境，凭据始终留在测试目录内。
func managedBindingFixture(t *testing.T, root, addr string, encrypted bool) (string, string, *workercfg.Config) {
	t.Helper()
	for _, k := range []string{"JIANMANAGER_CONTROL_PLANE_GRPC", "JIANMANAGER_CONTROL_PLANE", "JIANMANAGER_GRPC_TLS_ENABLED", "JIANMANAGER_GRPC_TLS_CA_FILE", "JIANMANAGER_GRPC_TLS_SERVER_NAME", "JIANMANAGER_NODE_NAME", "JIANMANAGER_NAME", "JIANMANAGER_ENROLL_TOKEN_FILE", "JIANMANAGER_ENROLL_TOKEN"} {
		t.Setenv(k, "")
	}
	const node = "worker-a"
	const service = "jianmanager-test-worker-a"
	dir := filepath.Join(root, "workers", node)
	data := filepath.Join(dir, "data")
	etc := filepath.Join(data, "etc")
	require.NoError(t, os.MkdirAll(etc, 0700))
	path := filepath.Join(dir, "worker.yml")
	token := filepath.Join(etc, "jmctl-enroll.token")
	require.NoError(t, os.WriteFile(token, []byte("test-value"), 0600))
	t.Setenv(managedsvc.WorkDirEnv, dir)
	t.Setenv("JIANMANAGER_DATA_DIR", data)
	t.Setenv("JIANMANAGER_JMCTL_SERVICE", service)
	config := fmt.Sprintf("name: %s\ncontrol_plane: %q\ndata_dir: %q\nenroll_token_file: %q\n", node, addr, data, token)
	mode := "plaintext"
	if encrypted {
		mode = "tls"
		srv := httptest.NewTLSServer(http.NotFoundHandler())
		srv.Close()
		ca := filepath.Join(dir, "root.crt")
		body := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.TLS.Certificates[0].Certificate[0]})
		require.NoError(t, os.WriteFile(ca, body, 0600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "changed.crt"), append(body, '\n'), 0600))
		config += fmt.Sprintf("grpc:\n  tls:\n    enabled: true\n    server_name: example.com\n    ca_file: %q\n", ca)
	}
	require.NoError(t, os.WriteFile(path, []byte(config), 0600))
	cfg, err := workercfg.Load(path)
	require.NoError(t, err)
	target, err := register.NewBinding(addr, cfg.GRPC.TLS)
	require.NoError(t, err)
	manifest, err := json.Marshal(map[string]any{
		"schemaVersion": 1, "installRoot": root, "components": []any{map[string]any{
			"nodeName": node, "serviceName": service, "managed": true, "role": "worker", "installPhase": "pending-enrollment",
			"configPath": "workers/worker-a/worker.yml", "dataPath": "workers/worker-a/data",
			"controlPlaneAddress": target.ControlPlane, "tlsMode": mode, "tlsServerName": target.ServerName, "tlsMaterialFingerprint": target.CAFingerprint,
		}},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "install.json"), manifest, 0600))
	return etc, token, cfg
}

// 在独立进程走真实的配置加载与启动顺序，隔离 Worker 的全局日志和启动参数。
func TestManagedEnrollmentStopsBeforeRequest(t *testing.T) {
	const helperEnv = "JM_TEST_MANAGED_BINDING_CONFIG"
	if path := os.Getenv(helperEnv); path != "" {
		os.Args = []string{os.Args[0], path}
		defer closeProcessLogger()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		require.ErrorContains(t, runWorker(ctx, cancel), "面板绑定")
		return
	}
	var calls atomic.Int32
	other := testRegistrationServer(t, func(context.Context) (*workerpb.RegisterResponse, error) {
		calls.Add(1)
		return &workerpb.RegisterResponse{}, nil
	})
	etc, token, cfg := managedBindingFixture(t, t.TempDir(), "127.0.0.1:9100", false)
	t.Setenv(helperEnv, cfg.ConfigPath())
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "1")
	t.Setenv("JIANMANAGER_CONTROL_PLANE_GRPC", other)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestManagedEnrollmentStopsBeforeRequest$")
	cmd.Dir = filepath.Dir(cfg.ConfigPath())
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.Zero(t, calls.Load())
	require.FileExists(t, token)
	require.NoFileExists(t, token+".inflight")
	require.NoFileExists(t, register.IdentityPath(etc))
}

func TestManagedEnrollmentRejectsEffectiveBindingDrift(t *testing.T) {
	for _, tc := range []struct {
		name, key, value string
		encrypted        bool
	}{
		{"address", "JIANMANAGER_CONTROL_PLANE_GRPC", "127.0.0.1:19001", false},
		{"legacy-address", "JIANMANAGER_CONTROL_PLANE", "127.0.0.1:19001", false},
		{"node", "JIANMANAGER_NODE_NAME", "another", false},
		{"mode", "JIANMANAGER_GRPC_TLS_ENABLED", "false", true},
		{"server-name", "JIANMANAGER_GRPC_TLS_SERVER_NAME", "other.example.test", true},
		{"ca", "JIANMANAGER_GRPC_TLS_CA_FILE", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			etc, token, original := managedBindingFixture(t, t.TempDir(), "127.0.0.1:9100", tc.encrypted)
			_, err := checkManagedBinding(etc, original.ControlPlane, original, false)
			require.NoError(t, err)
			value := tc.value
			if tc.name == "ca" {
				value = filepath.Join(filepath.Dir(original.ConfigPath()), "changed.crt")
			}
			t.Setenv(tc.key, value)
			cfg, err := workercfg.Load(original.ConfigPath())
			require.NoError(t, err)
			_, err = checkManagedBinding(etc, cfg.ControlPlane, cfg, false)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "test-value")
			require.FileExists(t, token)
			require.NoFileExists(t, token+".inflight")
			require.NoFileExists(t, register.BindingPath(etc))
		})
	}
}

func TestManagedEnrollmentRejectsOtherServiceOrDirectory(t *testing.T) {
	root := t.TempDir()
	etc, token, cfg := managedBindingFixture(t, root, "127.0.0.1:9100", false)
	path := cfg.ConfigPath()
	require.NoError(t, validateManagedWorkerPaths(path, cfg))
	t.Run("identity-directory", func(t *testing.T) {
		t.Setenv("JIANMANAGER_DATA_DIR", t.TempDir())
		drifted, err := workercfg.Load(path)
		require.NoError(t, err)
		require.Error(t, validateManagedWorkerPaths(path, drifted))
	})
	t.Run("work-directory", func(t *testing.T) {
		t.Setenv(managedsvc.WorkDirEnv, t.TempDir())
		require.Error(t, validateManagedWorkerPaths(path, cfg))
	})
	t.Run("credential-file", func(t *testing.T) {
		other := *cfg
		misplaced := filepath.Join(t.TempDir(), filepath.Base(cfg.EnrollTokenFile))
		other.EnrollTokenFile = misplaced
		require.Error(t, validateManagedWorkerPaths(path, &other))
		require.NoFileExists(t, misplaced)
	})
	t.Run("service", func(t *testing.T) {
		t.Setenv("JIANMANAGER_JMCTL_SERVICE", "wrong-service")
		_, err := checkManagedBinding(etc, cfg.ControlPlane, cfg, false)
		require.Error(t, err)
	})
	t.Run("manifest", func(t *testing.T) {
		file := filepath.Join(root, "install.json")
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		var record map[string]any
		require.NoError(t, json.Unmarshal(raw, &record))
		components := record["components"].([]any)
		record["components"] = append(components, components[0])
		duplicate, err := json.Marshal(record)
		require.NoError(t, err)
		for _, invalid := range [][]byte{duplicate, []byte("{}"), []byte("invalid")} {
			require.NoError(t, os.WriteFile(file, invalid, 0600))
			_, err = checkManagedBinding(etc, cfg.ControlPlane, cfg, false)
			require.Error(t, err)
		}
		require.NoError(t, os.Remove(file))
		_, err = checkManagedBinding(etc, cfg.ControlPlane, cfg, false)
		require.Error(t, err)
	})
	require.FileExists(t, token)
	require.NoFileExists(t, token+".inflight")
	require.NoFileExists(t, register.BindingPath(etc))
}

func TestManagedEnrollmentUsesTransportSnapshot(t *testing.T) {
	etc, _, loaded := managedBindingFixture(t, t.TempDir(), "127.0.0.1:9100", true)
	ca := loaded.GRPC.TLS.CAFile
	original, err := os.ReadFile(ca)
	require.NoError(t, err)
	expected, err := register.NewBinding(loaded.ControlPlane, loaded.GRPC.TLS)
	require.NoError(t, err)
	// 模拟创建传输后、首次注册或重连前运维轮换 CA。
	require.NoError(t, os.WriteFile(ca, append(original, '\n'), 0600))
	rotated, err := workercfg.Load(loaded.ConfigPath())
	require.NoError(t, err)
	got, err := checkManagedBinding(etc, loaded.ControlPlane, loaded, false)
	require.NoError(t, err)
	require.Equal(t, expected.CAFingerprint, got.CAFingerprint)
	require.NoError(t, register.SaveBinding(etc, expected))
	_, err = checkManagedBinding(etc, loaded.ControlPlane, loaded, true)
	require.NoError(t, err)
	// 反向轮换同样不能让使用另一份证书的连接通过。
	require.NoError(t, os.WriteFile(ca, original, 0600))
	_, err = checkManagedBinding(etc, rotated.ControlPlane, rotated, true)
	require.Error(t, err)
	require.NoError(t, os.Remove(register.BindingPath(etc)))
	_, err = checkManagedBinding(etc, rotated.ControlPlane, rotated, false)
	require.Error(t, err)
}
