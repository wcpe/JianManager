package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

type routeFiles map[string]string

func (f routeFiles) ReadFileWindow(_ uint, path string, _ int64) (*FileReadResult, error) {
	return &FileReadResult{Content: []byte(f[path])}, nil
}

func TestBotRouteChecksRegistrationAndFiles(t *testing.T) {
	db := newBotStressSessionTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ServerRegistration{}))
	backend := createBotStressInstance(t, db)
	require.NoError(t, db.Model(backend).Updates(map[string]any{"status": "RUNNING", "role": "backend", "server_port": 25566}).Error)
	require.NoError(t, db.Model(&model.Node{}).Where("id = ?", backend.NodeID).Update("host", "mc.example.com").Error)
	proxy := model.Instance{NodeID: backend.NodeID, Name: "demo-gateway", Role: model.InstanceRoleProxy, ServerPort: 25565, Status: model.InstanceStatusRunning}
	require.NoError(t, db.Create(&proxy).Error)
	reg := model.ServerRegistration{ProxyID: proxy.ID, BackendID: backend.ID, Alias: "zone", Enabled: true}
	require.NoError(t, db.Create(&reg).Error)
	svc := newBotStressSessionService(t, db)
	f := routeFiles{"config.yml": `ip_forward: true
online_mode: false
connection_throttle: 4000
listeners:
- host: 0.0.0.0:25565
  priorities: [lobby, zone]
  force_default_server: true
servers:
  zone:
    address: 127.0.0.1:25566
`, "server.properties": "server-port=25566\nonline-mode=false\n", "spigot.yml": "settings:\n  bungeecord: true\n"}
	check := func() *BotRouteCheck {
		got, err := svc.CheckBotRoute(f, proxy.ID, backend.ID)
		require.NoError(t, err)
		return got
	}
	route := check()
	require.True(t, route.Ready, route.Blockers)
	require.Equal(t, "lobby", route.DefaultAlias)
	require.Contains(t, route.Warnings, "differentDefault")
	require.Contains(t, route.Warnings, "throttle")
	require.Equal(t, "mc.example.com", route.Server)
	require.Zero(t, route.LocalNodeID)
	f["config.yml"] = strings.Replace(f["config.yml"], "0.0.0.0:25565", "127.0.0.1:25565", 1)
	loopback := check()
	require.True(t, loopback.Ready)
	require.Equal(t, "127.0.0.1", loopback.Server)
	require.Equal(t, proxy.NodeID, loopback.LocalNodeID)
	f["config.yml"] = "online_mode: true\nip_forward: false\nlisteners: [{host: '0.0.0.0:25560'}]\nservers: {zone: {address: '127.0.0.1:25561'}}"
	f["spigot.yml"] = "settings: {bungeecord: false}"
	bad := check()
	for _, code := range []string{"online", "forwarding", "listener", "wrongBackend", "backendForwarding"} {
		require.Contains(t, bad.Blockers, code)
	}
	require.False(t, bad.Ready)
	delete(f, "config.yml")
	require.Contains(t, check().Blockers, "config")
	f["velocity.toml"] = `bind="127.0.0.1:25565"
online-mode=false
player-info-forwarding-mode="LEGACY"
[servers]
zone="127.0.0.1:25566"
try=["zone"]
`
	v := check()
	require.True(t, v.Ready, v.Blockers)
	require.Equal(t, proxy.NodeID, v.LocalNodeID)
	require.Equal(t, "zone", v.DefaultAlias)
	// 旧版误写的 BC 文件不得盖过显式标记的 Velocity。
	f["config.yml"] = "listeners: [{host: '0.0.0.0:25565'}]"
	require.Contains(t, check().Blockers, "config")
	require.NoError(t, db.Model(&proxy).Update("tags", `["platform:velocity"]`).Error)
	selected := check()
	require.True(t, selected.Ready, selected.Blockers)
	require.Equal(t, "Velocity", selected.Kind)
	require.Equal(t, "127.0.0.1", selected.Server)
	require.NoError(t, db.Model(&reg).Update("enabled", false).Error)
	require.Contains(t, check().Blockers, "disabled")
}

func TestBotRouteOfflineSnapshot(t *testing.T) {
	out, err := normalizeV2OfflineConfig(json.RawMessage(`{"auth":"offline","port":25565,"server":"mc.example.com","proxyId":3,"proxyAlias":"arena-test"}`))
	require.NoError(t, err)
	require.Contains(t, out, `"proxyId":3`)
	require.Contains(t, out, `"proxyAlias":"arena-test"`)
	_, err = normalizeV2OfflineConfig(json.RawMessage(`{"auth":"offline","port":25565,"server":"mc.example.com","proxyId":3,"proxyAlias":"zone xyz"}`))
	require.Error(t, err)
}
