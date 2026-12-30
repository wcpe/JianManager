package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	cpconfig "github.com/wcpe/JianManager/internal/controlplane/config"
	worker "github.com/wcpe/JianManager/internal/worker"
)

func installTestRequest(t *testing.T) InstallRequest {
	t.Helper()
	request := InstallRequest{Source: t.TempDir(), Destination: filepath.Join(t.TempDir(), "部署 根"), Mode: InstallAll, WorkerName: "lobby"}
	manifest := ArtifactManifest{FormatVersion: 1, Version: "1.2.3"}
	for _, role := range []string{"jmctl", "control-plane", "worker"} {
		filename := "release-" + role
		data := []byte(role)
		require.NoError(t, os.WriteFile(filepath.Join(request.Source, filename), data, 0o600))
		manifest.Artifacts = append(manifest.Artifacts, ArtifactEntry{Role: role, Version: manifest.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, File: filename, SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
	}
	data, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(request.Source, "manifest.json"), data, 0o600))
	return request
}

func readInstalledFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func TestInstallGeneratedConfigLoadsWithProductionReaders(t *testing.T) {
	req := installTestRequest(t)
	root := req.Destination
	bot := filepath.Join(req.Source, installBinaryName("mcbot"))
	require.NoError(t, os.WriteFile(bot, []byte("local bot"), 0o755))
	req.Options = InstallOptions{HTTPPort: 18080, GRPCPort: 19100, WSPort: 19102, MCBot: bot, NoAutostart: true}
	result, err := InstallFromSource(req)
	require.NoError(t, err)
	m, err := loadJmctlManifest(root)
	require.NoError(t, err)
	require.Equal(t, "system", m.ServiceScope)
	require.Len(t, m.Components, 3)
	cp, wn := m.Components[1], m.Components[2]
	require.Equal(t, "jianmanager-"+m.DeploymentID+"-cp", cp.ServiceName)
	require.Equal(t, "jianmanager-"+m.DeploymentID+"-worker-lobby", wn.ServiceName)
	require.False(t, cp.AutoStart)
	require.False(t, wn.AutoStart)
	require.True(t, wn.DisableAutostart)
	require.Equal(t, "pending-enrollment", wn.InstallPhase)
	require.Equal(t, "127.0.0.1:19100", wn.ControlPlaneAddress)
	cpFile := filepath.Join(root, "cp", "control-plane.yml")
	workerRoot := filepath.Join(root, "workers", "lobby")
	workerFile := filepath.Join(workerRoot, "worker.yml")
	secretFile := filepath.Join(root, "cp", "data", "etc", "jmctl-jwt.key")
	secret := readInstalledFile(t, secretFile)
	require.Len(t, secret, 64)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(secretFile)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	for _, path := range append(result.ServicePlans, cpFile, workerFile, result.Manifest) {
		if bytes.Contains(readInstalledFile(t, path), secret) {
			t.Fatalf("secret leaked to %s", path)
		}
	}
	c, err := cpconfig.Load(cpFile)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", c.Server.Host)
	require.Equal(t, 18080, c.Server.Port)
	require.Equal(t, 19100, c.GRPC.Port)
	require.Equal(t, filepath.Join(root, "cp", "data", "jianmanager.db"), c.Database.DSN)
	w, err := worker.Load(workerFile)
	require.NoError(t, err)
	require.Equal(t, "lobby", w.Name)
	require.Equal(t, filepath.Join(workerRoot, "data"), w.DataDir)
	require.Equal(t, "127.0.0.1:19100", w.ControlPlane)
	require.Equal(t, 19102, w.WS.Port)
	require.Equal(t, filepath.Join(w.DataDir, "etc", "jmctl-enroll.token"), w.EnrollTokenFile)
	require.NoFileExists(t, w.EnrollTokenFile)
	require.Equal(t, filepath.Join(workerRoot, "bin", installBinaryName("mcbot")), w.BotWorker.Binary)
	require.Equal(t, readInstalledFile(t, bot), readInstalledFile(t, w.BotWorker.Binary))
	require.Equal(t, readInstalledFile(t, filepath.Join(root, installBinaryName("jmctl"))), readInstalledFile(t, filepath.Join(workerRoot, "versions", "1.2.3", "bin", installBinaryName("jmctl"))))
}

func TestInstallResumesSameVersionAndAddsNodes(t *testing.T) {
	req := installTestRequest(t)
	req.Mode = InstallWorker
	root := req.Destination
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	original := filepath.Join(root, "workers", "lobby", "worker.yml")
	first := readInstalledFile(t, original)
	req.Mode = InstallCP
	req.Options.GRPCPort = 19100
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	jwtPath := filepath.Join(root, "cp", "data", "etc", "jmctl-jwt.key")
	secret := readInstalledFile(t, jwtPath)
	req.Mode, req.WorkerName = InstallWorker, "survival"
	req.Options = InstallOptions{}
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	m, err := loadJmctlManifest(root)
	require.NoError(t, err)
	require.Equal(t, int64(3), m.Revision)
	require.Len(t, m.Components, 4)
	require.True(t, m.Components[2].AutoStart)
	require.Equal(t, "127.0.0.1:19100", m.Components[3].ControlPlaneAddress)
	var node installWorkerConfig
	require.NoError(t, readInstallConfig(root, m.Components[3], &node))
	require.Equal(t, 9103, node.WS.Port)
	require.Equal(t, first, readInstalledFile(t, original))
	req.Mode = InstallAll
	before := readInstalledFile(t, jmctlManifestPath(root))
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	require.Equal(t, before, readInstalledFile(t, jmctlManifestPath(root)))
	m.Components[2].InstallPhase = "detached"
	m.Components[2].Managed = false
	m.Components[3].InstallPhase = "detached"
	m.Components[3].Managed = false
	require.NoError(t, writeJmctlManifest(root, m))
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	m, err = loadJmctlManifest(root)
	require.NoError(t, err)
	require.True(t, m.Components[2].Managed)
	require.True(t, m.Components[3].Managed)
	require.Equal(t, "pending-enrollment", m.Components[3].InstallPhase)
	require.True(t, bytes.Equal(secret, readInstalledFile(t, jwtPath)))
	require.NoError(t, os.Remove(jwtPath))
	_, err = InstallFromSource(req)
	require.Error(t, err)
	require.NoFileExists(t, jwtPath)
}

func TestInstallPreflightRejectsAmbiguousOrConflictingTargets(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*InstallRequest)
	}{
		{"bad-name", func(req *InstallRequest) { req.WorkerName = "../other" }},
		{"reserved-name", func(req *InstallRequest) { req.WorkerName = "aux" }},
		{"conflict", func(req *InstallRequest) { req.Options.GRPCPort = 8080 }},
		{"worker-conflict", func(req *InstallRequest) { req.Options.WSPort = 9100 }},
		{"invalid-port", func(req *InstallRequest) { req.Options.WSPort = 65536 }},
		{"remote-plaintext", func(req *InstallRequest) {
			req.Mode = InstallWorker
			req.Options.TLS.ControlPlane = "panel.example.com:9100"
		}},
		{"bad-endpoint", func(req *InstallRequest) { req.Options.TLS.ControlPlane = "http://localhost:9100" }},
		{"missing-key", func(req *InstallRequest) { req.Options.TLS.Enabled = true }},
		{"force", func(req *InstallRequest) { req.Replace = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := installTestRequest(t)
			tc.edit(&req)
			_, err := InstallFromSource(req)
			require.Error(t, err)
			require.NoDirExists(t, req.Destination)
		})
	}
	req := installTestRequest(t)
	require.NoError(t, os.Mkdir(req.Destination, 0o700))
	legacy := filepath.Join(req.Destination, "worker.yml")
	require.NoError(t, os.WriteFile(legacy, []byte("original"), 0o600))
	_, err := InstallFromSource(req)
	require.Error(t, err)
	require.NoFileExists(t, jmctlManifestPath(req.Destination))
	require.Equal(t, "original", string(readInstalledFile(t, legacy)))
}

func TestInstallDetectsChangedSourceBeforePublishing(t *testing.T) {
	req := installTestRequest(t)
	plan, err := PlanLocalInstall(req)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(plan.Artifacts[2].SourcePath, []byte("changed"), 0o600))
	_, err = ExecuteLocalInstall(plan)
	require.ErrorContains(t, err, "摘要")
	entries, err := os.ReadDir(req.Destination)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestInstallTLSWorkerRetainsBinding(t *testing.T) {
	req := installTestRequest(t)
	req.Mode = InstallWorker
	req.Options.TLS = TLSInstallOptions{ControlPlane: "Panel.example.com:9100", Enabled: true, ServerName: "panel.example.com"}
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	c := m.Components[1]
	require.Equal(t, "tls", c.TLSMode)
	require.Equal(t, "panel.example.com:9100", c.ControlPlaneAddress)
	cfg, err := worker.Load(filepath.Join(req.Destination, c.ConfigPath))
	require.NoError(t, err)
	require.True(t, cfg.GRPC.TLS.Enabled)
	require.Equal(t, c.TLSServerName, cfg.GRPC.TLS.ServerName)
	req.Options.TLS.ControlPlane = "other.example.com:9100"
	_, err = InstallFromSource(req)
	require.ErrorContains(t, err, "重新绑定")
}

func TestInstallTLSAllSeparatesServerKeyAndWorkerTrust(t *testing.T) {
	req := installTestRequest(t)
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	fixture.Close()
	pair := fixture.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	tls := TLSInstallOptions{Enabled: true, CertFile: filepath.Join(req.Source, "cp.crt"), KeyFile: filepath.Join(req.Source, "cp.key"), ServerName: "example.com"}
	tls.CAFile = tls.CertFile
	require.NoError(t, os.WriteFile(tls.CertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), 0o600))
	require.NoError(t, os.WriteFile(tls.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0o600))
	req.Options.TLS = tls
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	c, err := cpconfig.Load(filepath.Join(req.Destination, "cp", "control-plane.yml"))
	require.NoError(t, err)
	require.True(t, c.GRPC.TLS.Enabled)
	require.Equal(t, tls.CertFile, c.GRPC.TLS.CertFile)
	require.Equal(t, tls.KeyFile, c.GRPC.TLS.KeyFile)
	_, err = c.GRPC.TLS.ServerOptions()
	require.NoError(t, err)
	workerPath := filepath.Join(req.Destination, "workers", "lobby", "worker.yml")
	w, err := worker.Load(workerPath)
	require.NoError(t, err)
	require.True(t, w.GRPC.TLS.Enabled)
	require.Equal(t, tls.CAFile, w.GRPC.TLS.CAFile)
	require.Equal(t, tls.ServerName, w.GRPC.TLS.ServerName)
	require.NotContains(t, string(readInstalledFile(t, workerPath)), tls.KeyFile)
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	require.Len(t, m.Components[2].TLSMaterialFingerprint, 64)
}

func TestInstallRejectsVersionDriftAndRollbackKeepsExistingPlans(t *testing.T) {
	req := installTestRequest(t)
	root := req.Destination
	req.Mode = InstallCP
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	before := readInstalledFile(t, jmctlManifestPath(root))
	meta := filepath.Join(req.Source, "manifest.json")
	release := readInstalledFile(t, meta)
	require.NoError(t, os.WriteFile(meta, bytes.ReplaceAll(release, []byte("1.2.3"), []byte("1.2.4")), 0o600))
	for _, mode := range []InstallMode{InstallCP, InstallWorker} {
		req.Mode = mode
		_, err = InstallFromSource(req)
		require.ErrorContains(t, err, "版本")
	}
	req.Mode = InstallWorker
	require.NoError(t, os.WriteFile(meta, release, 0o600))
	planPath := filepath.Join(root, "services", "jianmanager-"+deploymentID(root)+"-worker-lobby.json")
	require.NoError(t, os.WriteFile(planPath, []byte("keep"), 0o600))
	_, err = InstallFromSource(req)
	require.Error(t, err)
	require.Equal(t, "keep", string(readInstalledFile(t, planPath)))
	require.NoDirExists(t, filepath.Join(root, "workers"))
	require.Equal(t, before, readInstalledFile(t, jmctlManifestPath(root)))
}

func TestInstallReusesPrivateImportedJWTWithoutRewriting(t *testing.T) {
	req := installTestRequest(t)
	req.Mode = InstallCP
	_, err := InstallFromSource(req)
	require.NoError(t, err)
	key := filepath.Join(req.Destination, "cp", "data", "etc", "jmctl-jwt.key")
	generated := readInstalledFile(t, key)
	require.Len(t, generated, 64)
	require.True(t, isLowerHex(string(generated)))
	before := readInstalledFile(t, jmctlManifestPath(req.Destination))
	for _, tc := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"legacy", []byte(" test-key-from-import "), true},
		{"limit", bytes.Repeat([]byte("a"), 4096), true},
		{"empty", nil, false},
		{"blank", []byte("   "), false},
		{"nul", append(bytes.Repeat([]byte("a"), 63), 0), false},
		{"cr", []byte("bad\rkey"), false},
		{"lf", []byte("bad\nkey"), false},
		{"too-long", bytes.Repeat([]byte("a"), 4097), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(key, tc.data, 0o600))
			_, err := InstallFromSource(req)
			if tc.ok {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.True(t, bytes.Equal(tc.data, readInstalledFile(t, key)))
			require.Equal(t, before, readInstalledFile(t, jmctlManifestPath(req.Destination)))
		})
	}
}

func TestInstallServiceScopeIsDeploymentWide(t *testing.T) {
	req := installTestRequest(t)
	req.Mode = InstallCP
	req.Options.Scope = "unknown"
	_, err := PlanLocalInstall(req)
	require.Error(t, err)
	req.Options.Scope = "user"
	if runtime.GOOS != "linux" {
		_, err := PlanLocalInstall(req)
		require.Error(t, err)
		req.Options.Scope = "system"
	}
	scope := req.Options.Scope
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	req.Mode, req.Options.Scope = InstallWorker, ""
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	require.Equal(t, scope, m.ServiceScope)
	for _, c := range m.Components {
		require.Equal(t, scope, c.ServiceScope)
	}
	req.Options.Scope = "system"
	if scope == "system" {
		req.Options.Scope = "user"
	}
	_, err = PlanLocalInstall(req)
	require.Error(t, err)
}

func TestInstallLocksPanelGRPCBindAndUsesItForLocalWorkers(t *testing.T) {
	req := installTestRequest(t)
	req.Mode = InstallCP
	req.Options.GRPCBind = "panel.example.com"
	_, err := PlanLocalInstall(req)
	require.Error(t, err)
	req.Options.GRPCBind = "::1"
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	req.Options.GRPCBind = "127.0.0.1"
	_, err = PlanLocalInstall(req)
	require.ErrorContains(t, err, "监听")
	req.Options.GRPCBind = ""
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	req.Mode = InstallWorker
	_, err = InstallFromSource(req)
	require.NoError(t, err)
	m, err := loadJmctlManifest(req.Destination)
	require.NoError(t, err)
	require.Equal(t, "::1", m.Components[1].GRPCBind)
	require.Empty(t, m.Components[2].GRPCBind)
	require.Equal(t, "[::1]:9100", m.Components[2].ControlPlaneAddress)
	req.Options.GRPCBind = "::1"
	_, err = PlanLocalInstall(req)
	require.Error(t, err)
}
