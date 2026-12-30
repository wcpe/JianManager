package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	cpconfig "github.com/wcpe/JianManager/internal/controlplane/config"
	workerconfig "github.com/wcpe/JianManager/internal/worker"
	"github.com/wcpe/JianManager/internal/worker/register"
)

func configAdminOutput(t *testing.T, role string, args ...string) string {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "output")
	require.NoError(t, err)
	prev := os.Stdout
	os.Stdout = out
	defer func() {
		os.Stdout = prev
		_ = out.Close()
	}()
	require.NoError(t, runConfigAdmin(role, args))
	return string(readInstalledFile(t, out.Name()))
}

func configAdminListener(t *testing.T) (net.Listener, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	return ln, strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

func TestConfigAdminRestoreOwnedListener(t *testing.T) {
	prev := configPortProbe
	defer func() { configPortProbe = prev }()
	for _, role := range []string{"control-plane", "worker"} {
		t.Run(role, func(t *testing.T) {
			ln, _ := configAdminListener(t)
			originalPort := ln.Addr().(*net.TCPAddr).Port
			req := installTestRequest(t)
			flag := "--http-port"
			if role == "worker" {
				req.Mode, req.Options.WSPort, flag = InstallWorker, originalPort, "--ws-port"
			} else {
				req.Mode, req.WorkerName, req.Options.HTTPPort = InstallCP, "", originalPort
			}
			_, err := InstallFromSource(req)
			require.NoError(t, err)
			target, err := (targetSelection{root: req.Destination}).resolve(role)
			require.NoError(t, err)
			path := componentConfigPath(target)
			before := readInstalledFile(t, path)
			pid, generation := os.Getpid(), uint64(71)
			registered := true
			configPortProbe = overviewProbe{
				registration: func(context.Context, string, jmctlManifestComponent) (registrationState, error) {
					if !registered {
						return registrationState{}, ErrServiceNotManaged
					}
					return registrationState{}, nil
				},
				service: func(context.Context, serviceTarget) (serviceStatus, error) {
					return serviceStatus{Running: true, PID: pid}, nil
				},
				ipc: func(_ context.Context, c componentTarget, _ int, _ uint64, action string, _ any, out any) (uint64, error) {
					require.Equal(t, "status", action)
					*out.(*overviewStatus) = overviewStatus{Role: c.Role, Version: c.Component.Version}
					return generation, nil
				},
			}
			newListener, newPort := configAdminListener(t)
			require.NoError(t, newListener.Close())
			require.NoError(t, runConfigAdmin(role, []string{"set", "--dir", req.Destination, flag, newPort}))
			updated := readInstalledFile(t, path)
			require.ErrorIs(t, runConfigAdmin(role, []string{"set", "--dir", req.Destination, flag, strconv.Itoa(originalPort)}), errRefused)
			restore := []string{"restore", "--dir", req.Destination}
			generation++
			require.ErrorIs(t, runConfigAdmin(role, restore), errRefused)
			generation--
			pid++
			require.ErrorIs(t, runConfigAdmin(role, restore), errRefused)
			pid--
			registered = false
			require.ErrorIs(t, runConfigAdmin(role, restore), errRefused)
			registered = true
			require.NoError(t, runConfigAdmin(role, append(restore, "--dry-run")))
			require.Equal(t, updated, readInstalledFile(t, path))
			require.NoError(t, runConfigAdmin(role, restore))
			require.Equal(t, before, readInstalledFile(t, path))
		})
	}
}

func TestConfigAdminBackupBindsListenerEvidence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "previous.yml")
	before, current := []byte("before"), []byte("current")
	owner := configPortOwner{pid: 132, generation: 71, ports: [3]int{8080, 9100}}
	saved := append(owner.header(before, current), before...)
	require.NoError(t, os.WriteFile(path, saved, 0600))
	raw, prior, err := previousConfig(path, current)
	require.NoError(t, err)
	require.Equal(t, before, raw)
	require.Equal(t, owner, prior)
	tampered := bytes.Replace(saved, []byte(" 71 "), []byte(" 72 "), 1)
	require.NoError(t, os.WriteFile(path, tampered, 0600))
	_, _, err = previousConfig(path, current)
	require.ErrorContains(t, err, "备份损坏")
}

func TestConfigAdminPanelPreservesPrivateAndUnknownFields(t *testing.T) {
	req := installTestRequest(t)
	req.Mode = InstallCP
	originalPort, httpPort := configAdminListener(t)
	req.Options.HTTPPort = originalPort.Addr().(*net.TCPAddr).Port
	if runtime.GOOS == "linux" {
		req.Options.Scope = "user"
	}
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	root := req.Destination
	cfg := filepath.Join(root, "cp", "control-plane.yml")
	etc := filepath.Join(root, "cp", "data", "etc")
	backup := filepath.Join(etc, "jmctl-config.previous.yml")
	key := filepath.Join(etc, "jmctl-jwt.key")
	db := filepath.Join(root, "cp", "data", "jianmanager.db")
	require.NoError(t, os.WriteFile(db, []byte("untouched"), 0600))
	original := append(readInstalledFile(t, cfg), []byte("# 保留注释\ncustom:\n  password: test-secret-cfg\n  items: [one, two]\n")...)
	require.NoError(t, os.WriteFile(cfg, original, 0600))
	before := readInstalledFile(t, jmctlManifestPath(root))
	secret := readInstalledFile(t, key)

	show := configAdminOutput(t, "cp", "--dir", root, "--json")
	require.JSONEq(t, `{"httpPort":`+httpPort+`,"grpcPort":9100,"grpcTLS":false,"logLevel":"info","logFormat":"json"}`, configAdminJSON(t, show))
	require.NotContains(t, show, "test-secret-cfg")
	require.NotContains(t, show, string(secret))
	require.NoError(t, runConfigAdmin("cp", []string{"check", "--dir", root}))
	require.ErrorIs(t, runConfigAdmin("cp", []string{"restore", "--dir", root}), errRefused)
	ln, port := configAdminListener(t)
	require.NoError(t, ln.Close())
	args := []string{"set", "--dir", root, "--http-port", port, "--log-level", "warn", "--log-format", "text"}
	dry := configAdminOutput(t, "cp", append(args, "--dry-run")...)
	require.Contains(t, dry, "仅预览")
	require.NotContains(t, dry, "test-secret-cfg")
	require.NoFileExists(t, backup)
	require.Equal(t, original, readInstalledFile(t, cfg))

	result := configAdminOutput(t, "control-plane", append(args, "--json")...)
	require.Contains(t, result, "重启")
	require.NotContains(t, result, "test-secret-cfg")
	loaded, err := cpconfig.Load(cfg)
	require.NoError(t, err)
	require.Equal(t, port, strconv.Itoa(loaded.Server.Port))
	require.Equal(t, "warn", loaded.Log.Level)
	require.Equal(t, "text", loaded.Log.Format)
	require.Equal(t, db, loaded.Database.DSN)
	updated := readInstalledFile(t, cfg)
	require.Contains(t, string(updated), "test-secret-cfg")
	require.Contains(t, string(updated), "# 保留注释")
	saved, _, err := previousConfig(backup, updated)
	require.NoError(t, err)
	require.Equal(t, original, saved)
	require.NoError(t, runConfigAdmin("cp", args))
	require.NoError(t, originalPort.Close())
	require.NoError(t, runConfigAdmin("cp", []string{"restore", "--dir", root, "--dry-run"}))
	require.Equal(t, updated, readInstalledFile(t, cfg))
	require.NoError(t, runConfigAdmin("cp", []string{"restore", "--dir", root}))
	require.Equal(t, original, readInstalledFile(t, cfg))
	require.Equal(t, secret, readInstalledFile(t, key))
	require.Equal(t, "untouched", string(readInstalledFile(t, db)))
	require.Equal(t, before, readInstalledFile(t, jmctlManifestPath(root)))
}

func configAdminJSON(t *testing.T, output string) string {
	t.Helper()
	var result struct {
		Config json.RawMessage `json:"config"`
	}
	require.NoError(t, json.Unmarshal([]byte(output), &result))
	return string(result.Config)
}

func TestConfigAdminWorkerBindingAndPortConflicts(t *testing.T) {
	req := installTestRequest(t)
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	root := req.Destination
	workerDir := filepath.Join(root, "workers", "lobby")
	path := filepath.Join(workerDir, "worker.yml")
	etc := filepath.Join(workerDir, "data", "etc")
	cp := filepath.Join(root, "cp", "control-plane.yml")
	before, panel := readInstalledFile(t, path), readInstalledFile(t, cp)
	ln, port := configAdminListener(t)
	for _, tc := range []struct{ role, flag, value, why string }{
		{"cp", "--grpc-port", port, "绑定"},
		{"cp", "--http-port", "9100", "端口"},
		{"cp", "--http-port", "9102", "冲突"},
		{"worker", "--ws-port", "8080", "冲突"},
		{"worker", "--ws-port", port, "监听"},
	} {
		err := runConfigAdmin(tc.role, []string{"set", "--dir", root, tc.flag, tc.value})
		require.ErrorIs(t, err, errRefused)
		require.ErrorContains(t, err, tc.why)
	}
	require.NoError(t, ln.Close())
	require.Equal(t, before, readInstalledFile(t, path))
	require.Equal(t, panel, readInstalledFile(t, cp))
	require.NoFileExists(t, filepath.Join(etc, "jmctl-config.previous.yml"))
	require.NoError(t, runConfigAdmin("worker", []string{"check", "--dir", root}))
	require.NoError(t, register.SaveIdentity(etc, &register.Identity{NodeUUID: "lobby-id", NodeName: "Lobby", NodeSecret: "test-secret-bot"}))
	args := []string{"set", "--dir", root, "--name", "lobby", "--ws-port", port, "--log-level", "debug"}
	require.ErrorIs(t, runConfigAdmin("worker", args), errRefused)
	w, err := workerconfig.Load(path)
	require.NoError(t, err)
	binding, err := register.NewBinding(w.ControlPlane, w.GRPC.TLS)
	require.NoError(t, err)
	require.NoError(t, register.SaveBinding(etc, binding))
	id, bound := readInstalledFile(t, register.IdentityPath(etc)), readInstalledFile(t, register.BindingPath(etc))
	message := configAdminOutput(t, "worker", args...)
	require.Contains(t, message, "ServerProbe")
	require.NotContains(t, message, "test-secret-bot")
	w, err = workerconfig.Load(path)
	require.NoError(t, err)
	require.Equal(t, port, strconv.Itoa(w.WS.Port))
	require.Equal(t, "debug", w.Log.Level)
	require.Equal(t, id, readInstalledFile(t, register.IdentityPath(etc)))
	require.Equal(t, bound, readInstalledFile(t, register.BindingPath(etc)))
	binding.ControlPlane = "other.example.com:9100"
	require.NoError(t, register.SaveBinding(etc, binding))
	err = runConfigAdmin("worker", []string{"restore", "--dir", root})
	require.ErrorIs(t, err, errRefused)
	require.NotContains(t, err.Error(), binding.ControlPlane)
}

func TestConfigAdminPanelGRPCRestoreRejectsNewBinding(t *testing.T) {
	req := installTestRequest(t)
	req.Mode = InstallCP
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	ln, port := configAdminListener(t)
	require.NoError(t, ln.Close())
	require.NoError(t, runConfigAdmin("cp", []string{"set", "--dir", req.Destination, "--grpc-port", port}))
	req.Mode = InstallWorker
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	err = runConfigAdmin("cp", []string{"restore", "--dir", req.Destination})
	require.ErrorContains(t, err, "绑定")
}

func TestConfigAdminRollbackAndDriftProtection(t *testing.T) {
	req := installTestRequest(t)
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	root := req.Destination
	cfg := filepath.Join(root, "cp", "control-plane.yml")
	backup := filepath.Join(root, "cp", "data", "etc", "jmctl-config.previous.yml")
	raw := readInstalledFile(t, cfg)
	args := []string{"set", "--dir", root, "--log-level", "warn"}
	unlock, err := lockDeployment(root)
	require.NoError(t, err)
	err = runConfigAdmin("cp", args)
	unlock()
	require.ErrorIs(t, err, errRefused)
	require.NoError(t, runConfigAdmin("cp", args))
	updated, previous := readInstalledFile(t, cfg), readInstalledFile(t, backup)
	writeErr := errors.New("fixture write failure")
	write := func(path string, data []byte, mode os.FileMode) error {
		if path == cfg {
			return writeErr
		}
		return atomicWrite(path, data, mode)
	}
	require.ErrorIs(t, writeConfigWithBackup(cfg, backup, updated, raw, configPortOwner{}, write), writeErr)
	require.Equal(t, updated, readInstalledFile(t, cfg))
	require.Equal(t, previous, readInstalledFile(t, backup))
	manual := append(bytes.Clone(updated), []byte("# manual edit\n")...)
	require.NoError(t, os.WriteFile(cfg, manual, 0600))
	restore := []string{"restore", "--dir", root}
	require.ErrorIs(t, runConfigAdmin("cp", restore), errRefused)
	require.Equal(t, manual, readInstalledFile(t, cfg))
	forged := append(bytes.Clone(raw), []byte("jwt:\n  secret: test-secret-cfg\n")...)
	require.NoError(t, os.WriteFile(backup, append(configBackupHeader(forged, manual), forged...), 0600))
	err = runConfigAdmin("cp", restore)
	require.ErrorContains(t, err, "以外")
	require.NotContains(t, err.Error(), "test-secret-cfg")
	require.Equal(t, manual, readInstalledFile(t, cfg))
}

func TestConfigAdminTLSCheck(t *testing.T) {
	req := installTestRequest(t)
	s := httptest.NewTLSServer(http.NotFoundHandler())
	s.Close()
	pair := s.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	certFile, keyFile := filepath.Join(req.Source, "server.crt"), filepath.Join(req.Source, "server.key")
	require.NoError(t, os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), 0600))
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	req.Options.TLS = TLSInstallOptions{Enabled: true, CertFile: certFile, KeyFile: keyFile, CAFile: certFile, ServerName: "example.com"}
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	args := []string{"check", "--dir", req.Destination}
	require.NoError(t, runConfigAdmin("cp", args))
	require.NoError(t, runConfigAdmin("worker", args))
	var cp installCPConfig
	var worker installWorkerConfig
	require.NoError(t, readInstallConfig(req.Destination, jmctlManifestComponent{ConfigPath: "cp/control-plane.yml"}, &cp))
	require.NoError(t, readInstallConfig(req.Destination, jmctlManifestComponent{ConfigPath: "workers/lobby/worker.yml"}, &worker))
	worker.GRPC.TLS.ServerName = "other.example.org"
	require.ErrorContains(t, checkLoopbackTLS(req.Destination, cp, worker), "服务名")
	require.NoError(t, os.WriteFile(certFile, []byte("fixture-malformed"), 0600))
	for _, role := range []string{"cp", "worker"} {
		err = runConfigAdmin(role, args)
		require.ErrorContains(t, err, "TLS")
		require.NotContains(t, err.Error(), certFile)
		require.NotContains(t, err.Error(), "fixture-malformed")
	}
}

func TestConfigAdminRejectsAmbiguousOrSecretInput(t *testing.T) {
	for _, args := range [][]string{
		{"set"}, {"show", "--http-port", "1212"}, {"set", "--ws-port", "9101"}, {"set", "--http-port", "0"}, {"set", "--http-port", "65536"},
		{"set", "--http-port", "1212", "--http-port", "1234"}, {"set", "--log-level", "test-secret-cfg"}, {"set", "--jwt-secret", "test-secret-cfg"},
		{"restore", "--log-level", "warn"}, {"check", "--dry-run"}, {"check", "--dir", "a", "--dir", "b"},
	} {
		err := runConfigAdmin("cp", args)
		require.ErrorIs(t, err, errUsage)
		require.NotContains(t, err.Error(), "test-secret-cfg")
	}
	for _, tail := range []string{"server: {port: 80}", "SERVER: {port: 90}", "server.port: 90", "alias: &s test-secret-cfg\nref: *s", "---\nfield: value", "log: {level: test-secret-cfg}"} {
		_, err := parseConfigDocument("control-plane", []byte("server: {port: 100}\ngrpc: {port: 101}\n"+tail))
		require.Error(t, err)
		require.NotContains(t, err.Error(), "test-secret-cfg")
	}
}
