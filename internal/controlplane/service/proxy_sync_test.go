package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"gopkg.in/yaml.v3"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func (f *fakeProxyWorkerCore) ListConfigFiles(_ context.Context, req *workerpb.ListConfigFilesRequest, _ ...grpc.CallOption) (*workerpb.ListConfigFilesResponse, error) {
	result := &workerpb.ListConfigFilesResponse{}
	for name, content := range f.configs[req.InstanceUuid] {
		result.Files = append(result.Files, &workerpb.ConfigFileInfo{Path: name, Size: int64(len(content))})
	}
	return result, nil
}

type proxySyncWorker struct {
	fakeProxyWorkerCore
	readErr     error
	listErr     error
	beforeWrite func()
	proxyWrites int
}

func (f *proxySyncWorker) ListConfigFiles(ctx context.Context, req *workerpb.ListConfigFilesRequest, opts ...grpc.CallOption) (*workerpb.ListConfigFilesResponse, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.fakeProxyWorkerCore.ListConfigFiles(ctx, req, opts...)
}

func (f *proxySyncWorker) WriteConfig(ctx context.Context, req *workerpb.WriteConfigRequest, opts ...grpc.CallOption) (*workerpb.WriteConfigResponse, error) {
	if req.Path == "config.yml" || req.Path == "velocity.toml" {
		f.proxyWrites++
		if f.beforeWrite != nil {
			f.beforeWrite()
		}
		base := ""
		if old, ok := f.configs[req.InstanceUuid][req.Path]; ok {
			base = fmt.Sprintf("%x", sha256.Sum256([]byte(old)))
		}
		if req.ExpectedBaseSha256 == nil || *req.ExpectedBaseSha256 != base {
			return &workerpb.WriteConfigResponse{Success: false, Error: "CAS_CONFLICT"}, nil
		}
	}
	return f.fakeProxyWorkerCore.WriteConfig(ctx, req, opts...)
}

func (f *proxySyncWorker) ReadConfig(ctx context.Context, r *workerpb.ReadConfigRequest, opts ...grpc.CallOption) (*workerpb.ReadConfigResponse, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.fakeProxyWorkerCore.ReadConfig(ctx, r, opts...)
}

func proxySyncFixture(t *testing.T, secret string, files map[string]string) (*ProxyService, *proxySyncWorker, uint, uint) {
	t.Helper()
	w := &proxySyncWorker{}
	s, _, node, shutdown := newAsyncProxyService(t, w)
	t.Cleanup(shutdown)
	proxy := &model.Instance{
		UUID: "proxy-example", Name: "proxy", Role: model.InstanceRoleProxy, NodeID: node.ID,
		Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDaemon,
		ServerPort: 25565, ForwardingSecret: secret, StartCommand: "java -jar server.jar",
	}
	backend := &model.Instance{
		UUID: "backend-example", Name: "backend", Role: model.InstanceRoleBackend, NodeID: node.ID,
		Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDaemon, ServerPort: 25566,
	}
	require.NoError(t, s.db.Create(proxy).Error)
	require.NoError(t, s.db.Create(backend).Error)
	w.configs = map[string]map[string]string{proxy.UUID: files}
	return s, w, proxy.ID, backend.ID
}

func TestProxySyncPreservesBungeeListeners(t *testing.T) {
	files := map[string]string{"config.yml": `# local
online_mode: false
ip_forward: true
connection_throttle: 4200
listeners:
  - host: '127.0.0.1:25565'
    proxy_protocol: true
    priorities: [old]
  - host: '[::1]:25567'
    priorities: [private]
servers:
  private:
    address: "127.0.0.1:25568"
    motd: second
  lobby:
    address: "127.0.0.1:25569"
    motd: custom
    extra: keep
`}
	s, _, p, b := proxySyncFixture(t, "", files)
	r, err := s.reg.Create(p, CreateRegistrationRequest{BackendID: b, Alias: "lobby", ForcedHost: "play.example.org"})
	require.NoError(t, err)
	var cfg struct {
		Listeners []bungeeListenerCfg
		Servers   map[string]bungeeServerCfg
		Online    bool `yaml:"online_mode"`
		Throttle  int  `yaml:"connection_throttle"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(files["config.yml"]), &cfg))
	require.Len(t, cfg.Listeners, 2)
	require.Equal(t, "127.0.0.1:25565", cfg.Listeners[0].Host)
	require.True(t, cfg.Listeners[0].ProxyProtocol)
	require.Equal(t, "[::1]:25567", cfg.Listeners[1].Host)
	require.Equal(t, []string{"private"}, cfg.Listeners[1].Priorities)
	require.False(t, cfg.Online)
	require.Equal(t, 4200, cfg.Throttle)
	require.Equal(t, []string{"lobby"}, cfg.Listeners[0].Priorities)
	require.Equal(t, "lobby", cfg.Listeners[0].ForcedHosts["play.example.org"])
	require.Equal(t, "127.0.0.1:25566", cfg.Servers["lobby"].Address)
	require.Equal(t, "custom", cfg.Servers["lobby"].Motd)
	require.Equal(t, "127.0.0.1:25568", cfg.Servers["private"].Address)
	require.Contains(t, files["config.yml"], "extra: keep")
	require.Contains(t, files["config.yml"], "# local")
	before := files["config.yml"]
	require.NoError(t, s.SyncProxy(p))
	require.Equal(t, before, files["config.yml"])
	require.NoError(t, s.reg.Delete(p, r.ID))
	require.Contains(t, files["config.yml"], "127.0.0.1:25565")
	require.NotContains(t, files["config.yml"], "lobby")
}

func TestProxySyncPreservesVelocityBind(t *testing.T) {
	for label, secret := range map[string]string{"manual": "", "managed": "example"} {
		t.Run(label, func(t *testing.T) {
			files := map[string]string{"velocity.toml": `bind = "[::1]:25565"
online-mode = false
[servers]
old = "localhost:1234"
try = ["old"]
[advanced]
login-ratelimit = 3000 # keep
`}
			s, worker, p, b := proxySyncFixture(t, secret, files)
			_, err := s.reg.Create(p, CreateRegistrationRequest{BackendID: b, Alias: "lobby"})
			require.NoError(t, err)
			require.NotContains(t, files, "config.yml")
			require.Contains(t, files["velocity.toml"], "login-ratelimit = 3000 # keep")
			var out map[string]any
			require.NoError(t, toml.Unmarshal([]byte(files["velocity.toml"]), &out))
			require.Equal(t, "[::1]:25565", out["bind"])
			require.Equal(t, false, out["online-mode"])
			require.Equal(t, "127.0.0.1:25566", out["servers"].(map[string]any)["lobby"])
			require.NotContains(t, out["servers"], "old")
			require.Contains(t, out, "forced-hosts")
			if secret == "" {
				require.NotContains(t, files, "forwarding.secret")
			}
			before := files["velocity.toml"]
			require.NoError(t, s.SyncProxy(p))
			require.Equal(t, before, files["velocity.toml"])
			require.Equal(t, 1, worker.proxyWrites)
		})
	}
}

func TestProxySyncReadErrorDoesNotOverwrite(t *testing.T) {
	const before = "listeners: [{host: '127.0.0.1:25565'}]"
	files := map[string]string{"config.yml": before}
	s, w, p, _ := proxySyncFixture(t, "", files)
	w.readErr = errors.New("read failed")
	require.Error(t, s.SyncProxy(p))
	require.Equal(t, before, files["config.yml"])
}

func TestProxySyncInvalidSourceNeverWrites(t *testing.T) {
	for _, tc := range []struct{ name, path, text string }{
		{"blank", "config.yml", ""},
		{"no-listener", "config.yml", "servers: {}"},
		{"invalid-yaml", "config.yml", "listeners: ["},
		{"multi-document", "config.yml", "listeners: [{host: '127.0.0.1:25565'}]\n---\nother: true"},
		{"duplicate-host", "config.yml", "listeners: [{host: '127.0.0.1:25565', host: '0.0.0.0:25565'}]"},
		{"no-host", "config.yml", "listeners: [{max_players: 5}]"},
		{"wrong-port", "config.yml", "listeners: [{host: '127.0.0.1:25566'}]"},
		{"invalid-toml", "velocity.toml", "bind = ["},
		{"no-bind", "velocity.toml", "[servers]\ntry=[]"},
		{"bad-bind", "velocity.toml", "bind = '::1:25565'"},
		{"wrong-bind", "velocity.toml", "bind = '127.0.0.1:25566'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{tc.path: tc.text}
			s, w, p, b := proxySyncFixture(t, "", files)
			reg, err := s.reg.Create(p, CreateRegistrationRequest{BackendID: b, Alias: "lobby"})
			require.Error(t, err)
			require.NotNil(t, reg)
			require.Equal(t, map[string]string{tc.path: tc.text}, files)
			require.NotContains(t, w.configs, "backend-example")
		})
	}
}

func TestProxySyncAmbiguousPlatform(t *testing.T) {
	files := map[string]string{"config.yml": "listeners: [{host: '127.0.0.1:25565'}]", "velocity.toml": "bind = '127.0.0.1:25565'"}
	s, _, id, _ := proxySyncFixture(t, "", files)
	require.Error(t, s.SyncProxy(id))
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id = ?", id).Update("tags", `["platform:velocity"]`).Error)
	require.NoError(t, s.SyncProxy(id))
	require.Contains(t, files["velocity.toml"], "[servers]")
	require.NotContains(t, files["config.yml"], "servers")
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id = ?", id).Update("launch_spec", `{"coreKind":"waterfall"}`).Error)
	require.Error(t, s.SyncProxy(id))
}

func TestProxySyncNoImplicitWildcard(t *testing.T) {
	s, w, id, _ := proxySyncFixture(t, "", map[string]string{})
	require.Error(t, s.SyncProxy(id))
	_, bootErr := s.syncProxyRoutes(id, "waterfall")
	require.NoError(t, bootErr)
	require.Contains(t, w.configs["proxy-example"]["config.yml"], "0.0.0.0:25565")
	_, _, err := s.Resync(id)
	require.NoError(t, err)
}

func TestProxySyncVelocityRoutesOnly(t *testing.T) {
	const cfg = `# custom
bind = 'localhost:25565'
motd = """
[servers]
unrelated = "line"
"""
online-mode = false
player-info-forwarding-mode = "LEGACY"
[advanced]
login-ratelimit = 3456
[forced-hosts]
"old.example.org"=["old"]
[servers]
try = ["old"]
old = "127.0.0.1:25599"
[query]
enabled = false
`
	files := map[string]string{"velocity.toml": cfg}
	s, w, id, backend := proxySyncFixture(t, "", files)
	v, err := s.reg.Create(id, CreateRegistrationRequest{BackendID: backend, Alias: "lobby"})
	require.NoError(t, err)
	alias := "game"
	_, err = s.reg.Update(id, v.ID, UpdateRegistrationRequest{Alias: &alias})
	require.NoError(t, err)
	res := files["velocity.toml"]
	require.Contains(t, res, "bind = 'localhost:25565'")
	require.Contains(t, res, `unrelated = "line"`)
	require.Contains(t, res, "[query]\nenabled = false")
	require.Contains(t, res, `game = "127.0.0.1:25566"`)
	require.NotContains(t, res, "old.example.org")
	require.NotContains(t, res, "lobby")
	require.NotContains(t, files, "forwarding.secret")
	require.Contains(t, w.configs["backend-example"]["spigot.yml"], "bungeecord: true")
	require.NoError(t, s.reg.Delete(id, v.ID))
	require.NotContains(t, files["velocity.toml"], "game =")
	require.Contains(t, files["velocity.toml"], "login-ratelimit = 3456")
}

func TestProxySyncPreservesConcurrentEdit(t *testing.T) {
	const before = "listeners: [{host: '0.0.0.0:25565'}]"
	const local = "listeners: [{host: '127.0.0.1:25565'}]"
	files := map[string]string{"config.yml": before}
	s, w, id, b := proxySyncFixture(t, "", files)
	w.beforeWrite = func() { files["config.yml"] = local }
	v, err := s.reg.Create(id, CreateRegistrationRequest{BackendID: b, Alias: "lobby"})
	require.ErrorContains(t, err, "CAS_CONFLICT")
	require.NotNil(t, v)
	require.Equal(t, local, files["config.yml"])
	require.NotContains(t, w.configs, "backend-example")
	w.beforeWrite = nil
	_, _, err = s.Resync(id)
	require.NoError(t, err)
	require.Contains(t, files["config.yml"], "127.0.0.1:25565")
	require.Contains(t, files["config.yml"], "lobby")
}

func TestProxySyncDiscoveryFailureAndImports(t *testing.T) {
	files := map[string]string{"config.yml": "listeners: [{host: '127.0.0.1:25565'}]"}
	s, w, id, _ := proxySyncFixture(t, "", files)
	w.listErr = errors.New("unavailable")
	_, err := s.syncProxyRoutes(id, "bungeecord")
	require.Error(t, err)
	w.listErr = nil
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id = ?", id).Update("imported_proxy_kind", "bungeecord").Error)
	require.ErrorContains(t, s.SyncProxy(id), "外部代理")
	require.Zero(t, w.proxyWrites)
}

func TestProxySyncBindVariants(t *testing.T) {
	for _, address := range []string{"127.0.0.1:25565", "localhost:25565", "192.0.2.10:25565", "[::1]:25565", "[::]:25565", "0.0.0.0:25565"} {
		t.Run(address, func(t *testing.T) {
			before := fmt.Sprintf("listeners: [{host: %q}]\nip_forward: false\n", address)
			result, mode, err := mergeBungeeRoutes(before, 25565, nil)
			require.NoError(t, err)
			require.Equal(t, forwardingExternal, mode)
			var bc bungeeConfigCfg
			require.NoError(t, yaml.Unmarshal([]byte(result), &bc))
			require.Equal(t, address, bc.Listeners[0].Host)
			vel := fmt.Sprintf("bind = '%s'\nplayer-info-forwarding-mode = 'modern'\n", address)
			result, mode, err = mergeVelocityRoutes(vel, 25565, nil, true)
			require.NoError(t, err)
			require.Equal(t, forwardingModern, mode)
			require.Contains(t, result, vel)
		})
	}
}

func TestProxySyncVelocityExternalForwarding(t *testing.T) {
	for _, tc := range []struct{ name, mode, secret, file string }{
		{"managed-custom-path", "modern", "example", "custom.key"},
		{"manual", "modern", "", "forwarding.secret"},
		{"disabled", "NONE", "example", "forwarding.secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"velocity.toml": fmt.Sprintf("bind = '127.0.0.1:25565'\nplayer-info-forwarding-mode = '%s'\nforwarding-secret-file = '%s'\n", tc.mode, tc.file)}
			s, w, p, b := proxySyncFixture(t, tc.secret, files)
			_, err := s.reg.Create(p, CreateRegistrationRequest{BackendID: b, Alias: "lobby"})
			require.NoError(t, err)
			require.Len(t, files, 1)
			require.Contains(t, files["velocity.toml"], tc.file)
			require.Contains(t, files["velocity.toml"], "lobby")
			require.NotContains(t, w.configs, "backend-example")
		})
	}
}
