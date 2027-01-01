package service

import (
	"errors"
	"net"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// BotRouteFiles 只读固定路径；不把配置正文、转发密钥或节点错误回显给浏览器。
type BotRouteFiles interface {
	ReadFileWindow(instanceID uint, path string, tailBytes int64) (*FileReadResult, error)
}

type BotRouteCheck struct {
	LocalNodeID   uint     `json:"localNodeId,omitempty"`
	BackendNodeID uint     `json:"backendNodeId"`
	ProxyID       uint     `json:"proxyId"`
	ProxyName     string   `json:"proxyName"`
	InstanceID    uint     `json:"instanceId"`
	InstanceName  string   `json:"instanceName"`
	Alias         string   `json:"alias"`
	Kind          string   `json:"kind"`
	Server        string   `json:"server"`
	Port          int      `json:"port"`
	DefaultAlias  string   `json:"defaultAlias,omitempty"`
	Ready         bool     `json:"ready"`
	Blockers      []string `json:"blockers"`
	Warnings      []string `json:"warnings"`
}

func (r *BotRouteCheck) block(code string) { r.Blockers = append(r.Blockers, code) }
func (r *BotRouteCheck) warn(code string)  { r.Warnings = append(r.Warnings, code) }

func (s *BotStressSessionService) CheckBotRoute(files BotRouteFiles, proxyID, instanceID uint) (*BotRouteCheck, error) {
	var proxy, backend model.Instance
	var reg model.ServerRegistration
	if files == nil || proxyID == 0 || instanceID == 0 {
		return nil, ErrBotStressSessionInvalid
	}
	for _, item := range []struct {
		id   uint
		dest *model.Instance
		role model.InstanceRole
	}{
		{proxyID, &proxy, model.InstanceRoleProxy}, {instanceID, &backend, model.InstanceRoleBackend},
	} {
		if err := s.db.Preload("Node").Where("role = ?", item.role).First(item.dest, item.id).Error; err != nil {
			return nil, err
		}
	}
	if err := s.db.Where("proxy_id = ? AND backend_id = ?", proxyID, instanceID).First(&reg).Error; err != nil {
		return nil, err
	}
	r := &BotRouteCheck{
		BackendNodeID: backend.NodeID, ProxyID: proxy.ID, ProxyName: proxy.Name, InstanceID: backend.ID, InstanceName: backend.Name,
		Alias: reg.Alias, Server: strings.TrimSpace(proxy.Node.Host), Port: proxy.ServerPort,
		Kind: "Proxy", Blockers: []string{}, Warnings: []string{},
	}
	if !reg.Enabled || !aliasRe.MatchString(reg.Alias) {
		r.block("disabled")
	}
	if reg.Restricted {
		r.block("restricted")
	}
	if proxy.Status != model.InstanceStatusRunning {
		r.block("proxyDown")
	}
	if backend.Status != model.InstanceStatusRunning {
		r.block("backendDown")
	}
	if r.Port <= 0 || backend.ServerPort <= 0 {
		r.block("address")
	}
	if len(r.Blockers) != 0 {
		return r, nil
	}
	read := func(id uint, path string) []byte {
		const limit = 256 << 10
		res, err := files.ReadFileWindow(id, path, limit)
		if err != nil || res == nil || res.Truncated || len(res.Content) > limit {
			return nil
		}
		return res.Content
	}
	var destination string
	path, err := proxyConfigHint(&proxy, "")
	if err != nil {
		r.block("config")
		return r, nil
	}
	var content []byte
	if path == "" {
		bc, vel := read(proxy.ID, bungeeConfigPath), read(proxy.ID, velocityConfigPath)
		switch {
		case len(bc) > 0 && len(vel) == 0:
			path, content = bungeeConfigPath, bc
		case len(vel) > 0 && len(bc) == 0:
			path, content = velocityConfigPath, vel
		default:
			r.block("config")
			return r, nil
		}
	} else {
		content = read(proxy.ID, path)
	}
	velocity := path == velocityConfigPath
	if velocity {
		if len(content) > 0 {
			r.Kind = "Velocity"
		}
		destination = r.checkVelocity(content)
	} else {
		r.Kind = "BungeeCord"
		destination = r.checkBungee(content)
	}
	// 回环地址只能由代理所在节点使用，不能以机器的内网地址代替。
	if strings.EqualFold(r.Server, "localhost") || net.ParseIP(r.Server).IsLoopback() {
		r.LocalNodeID = proxy.NodeID
		r.warn("localOnly")
	}
	if r.Server == "" {
		r.block("address")
	}
	if destination != "" && !matchesBackend(destination, &proxy, &backend) {
		r.block("wrongBackend")
	}
	if r.DefaultAlias != "" && r.DefaultAlias != r.Alias {
		r.warn("differentDefault")
	}
	props := read(backend.ID, "server.properties")
	if len(props) == 0 {
		r.warn("unknownProperties")
	} else {
		values := map[string]string{}
		for _, line := range strings.Split(string(props), "\n") {
			k, v, ok := strings.Cut(line, "=")
			if ok {
				values[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		if values["online-mode"] == "true" {
			r.block("backendOnline")
		}
		if port := values["server-port"]; port != "" && port != strconv.Itoa(backend.ServerPort) {
			r.block("backendPort")
		}
		if values["white-list"] == "true" {
			r.warn("whitelist")
		}
	}
	if !velocity {
		var cfg struct {
			Settings struct {
				Bungee *bool `yaml:"bungeecord"`
			} `yaml:"settings"`
		}
		if yaml.Unmarshal(read(backend.ID, "spigot.yml"), &cfg) != nil || cfg.Settings.Bungee == nil {
			r.warn("unknownForwarding")
		} else if !*cfg.Settings.Bungee {
			r.block("backendForwarding")
		}
	}
	r.Ready = len(r.Blockers) == 0
	return r, nil
}

func matchesBackend(address string, proxy, backend *model.Instance) bool {
	host, port, err := net.SplitHostPort(strings.TrimSpace(address))
	if err != nil || port != strconv.Itoa(backend.ServerPort) {
		return false
	}
	if proxy.NodeID == backend.NodeID && (strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()) {
		return true
	}
	return host != "" && strings.EqualFold(host, backend.Node.Host)
}

func (r *BotRouteCheck) listenerHost(host string) {
	ip := net.ParseIP(host)
	switch {
	case strings.EqualFold(host, "localhost"), ip.IsLoopback():
		r.Server = host
	case host == "", ip.IsUnspecified(), strings.EqualFold(host, r.Server):
		// 通配监听使用注册节点地址。
	default:
		r.block("listener")
	}
}

func (r *BotRouteCheck) checkBungee(content []byte) string {
	var cfg struct {
		Listeners []bungeeListenerCfg        `yaml:"listeners"`
		Servers   map[string]bungeeServerCfg `yaml:"servers"`
		IPForward bool                       `yaml:"ip_forward"`
		Throttle  int                        `yaml:"connection_throttle"`
		Online    *bool                      `yaml:"online_mode"`
	}
	if yaml.Unmarshal(content, &cfg) != nil || len(cfg.Listeners) == 0 {
		r.block("config")
		return ""
	}
	if cfg.Online == nil || *cfg.Online {
		r.block("online")
	}
	if !cfg.IPForward {
		r.block("forwarding")
	}
	if cfg.Throttle > 0 {
		r.warn("throttle")
	}
	matched := false
	for _, listener := range cfg.Listeners {
		host, port, err := net.SplitHostPort(listener.Host)
		if err != nil || port != strconv.Itoa(r.Port) {
			continue
		}
		r.listenerHost(host)
		matched = true
		if listener.ProxyProtocol {
			r.block("proxyProtocol")
		}
		if len(listener.Priorities) > 0 {
			r.DefaultAlias = listener.Priorities[0]
		}
		if len(listener.ForcedHosts) > 0 || !listener.ForceDefaultServer {
			r.warn("dynamic")
		}
		break
	}
	if !matched {
		r.block("listener")
	}
	entry, ok := cfg.Servers[r.Alias]
	if !ok || entry.Address == "" {
		r.block("missingAlias")
		return ""
	}
	if entry.Restricted {
		r.block("restricted")
	}
	return entry.Address
}

func (r *BotRouteCheck) checkVelocity(content []byte) string {
	var cfg struct {
		Bind    string         `toml:"bind"`
		Online  *bool          `toml:"online-mode"`
		Forward string         `toml:"player-info-forwarding-mode"`
		Servers map[string]any `toml:"servers"`
		Forced  map[string]any `toml:"forced-hosts"`
	}
	if toml.Unmarshal(content, &cfg) != nil || cfg.Bind == "" {
		r.block("config")
		return ""
	}
	if cfg.Online == nil || *cfg.Online {
		r.block("online")
	}
	if cfg.Forward == "" || strings.EqualFold(cfg.Forward, "none") {
		r.warn("unknownForwarding")
	}
	host, port, err := net.SplitHostPort(cfg.Bind)
	if err != nil || port != strconv.Itoa(r.Port) {
		r.block("listener")
	}
	if err == nil {
		r.listenerHost(host)
	}
	if defaults, ok := cfg.Servers["try"].([]any); ok && len(defaults) > 0 {
		r.DefaultAlias, _ = defaults[0].(string)
	}
	if len(cfg.Forced) > 0 {
		r.warn("dynamic")
	}
	addr, _ := cfg.Servers[r.Alias].(string)
	if addr == "" {
		r.block("missingAlias")
	}
	return addr
}

var ErrBotRouteChanged = errors.New("代理入口、转发配置或子服映射已变化，请重新核对链路")
