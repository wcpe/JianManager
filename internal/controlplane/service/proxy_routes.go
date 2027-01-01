package service

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
	"gopkg.in/yaml.v3"
)

// 仅替换注册表管理的键，不能用精简的搭建模板重新序列化已有监听器。
func proxyYAMLField(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setProxyRoutes(m *yaml.Node, key string, value any) error {
	var node yaml.Node
	if err := node.Encode(value); err != nil {
		return err
	}
	if old := proxyYAMLField(m, key); old != nil {
		if old.Anchor != "" || old.Kind == yaml.AliasNode {
			return fmt.Errorf("路由字段 %s 使用 YAML 引用，无法安全更新", key)
		}
		node.HeadComment, node.LineComment, node.FootComment = old.HeadComment, old.LineComment, old.FootComment
		*old = node
	} else {
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &node)
	}
	return nil
}

// 复用已有后端的节点以保留 motd 和扩展项。注册表只接管地址、访问限制和路由。
func mergeBungeeServers(root *yaml.Node, servers map[string]bungeeServerCfg, retain map[string]bool) error {
	current := proxyYAMLField(root, "servers")
	if current == nil {
		return setProxyRoutes(root, "servers", servers)
	}
	if current.Kind != yaml.MappingNode || current.Anchor != "" {
		return errors.New("servers 必须是独立的映射")
	}
	var entries []*yaml.Node
	for i := 0; i < len(current.Content); i += 2 {
		key, entry := current.Content[i], current.Content[i+1]
		if entry.Kind != yaml.MappingNode || entry.Anchor != "" {
			return errors.New("后端配置必须是独立的映射")
		}
		if want, ok := servers[key.Value]; ok {
			if err := setProxyRoutes(entry, "address", want.Address); err != nil {
				return err
			}
			if err := setProxyRoutes(entry, "restricted", want.Restricted); err != nil {
				return err
			}
			delete(servers, key.Value)
		} else if !retain[key.Value] {
			continue
		}
		entries = append(entries, key, entry)
	}
	var added yaml.Node
	if err := added.Encode(servers); err != nil {
		return err
	}
	current.Content = append(entries, added.Content...)
	current.Style = 0
	return nil
}

func mergeBungeeRoutes(content string, port int, entries []proxyServerEntry) (string, proxyForwarding, error) {
	var doc, next yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(content))
	var cfg bungeeConfigCfg
	if dec.Decode(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode || dec.Decode(&next) != io.EOF || doc.Decode(&cfg) != nil {
		return "", 0, errors.New("需要一份有效的 YAML 配置")
	}
	root := doc.Content[0]
	listeners := proxyYAMLField(root, "listeners")
	if listeners == nil || listeners.Kind != yaml.SequenceNode || len(listeners.Content) != len(cfg.Listeners) {
		return "", 0, errors.New("缺少有效的 listeners 列表")
	}
	servers, priorities, forced := bungeeRoutes(proxyMotd, entries)
	matched := false
	retain := make(map[string]bool)
	for i, l := range listeners.Content {
		if l.Kind != yaml.MappingNode {
			return "", 0, errors.New("监听器格式无效")
		}
		host := proxyYAMLField(l, "host")
		if host == nil || host.Kind != yaml.ScalarNode || host.ShortTag() != "!!str" {
			return "", 0, errors.New("缺少监听地址 host")
		}
		n, err := listenerPort(host.Value)
		if err != nil {
			return "", 0, err
		}
		if n != port {
			// servers 为多个监听器共用。不能删掉其它端口的优先级或强制主机仍在引用的后端。
			for _, alias := range cfg.Listeners[i].Priorities {
				retain[alias] = true
			}
			for _, alias := range cfg.Listeners[i].ForcedHosts {
				retain[alias] = true
			}
			continue
		}
		matched = true
		if err := setProxyRoutes(l, "priorities", priorities); err != nil {
			return "", 0, err
		}
		if err := setProxyRoutes(l, "forced_hosts", forced); err != nil {
			return "", 0, err
		}
	}
	if !matched {
		return "", 0, fmt.Errorf("listeners 中没有已登记的端口 %d", port)
	}
	if err := mergeBungeeServers(root, servers, retain); err != nil {
		return "", 0, err
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return "", 0, errors.New("无法生成代理路由")
	}
	if err := enc.Close(); err != nil {
		return "", 0, err
	}
	forward := forwardingExternal
	if cfg.IPForward {
		forward = forwardingBungee
	}
	return out.String(), forward, nil
}

func mergeVelocityRoutes(content string, port int, entries []proxyServerEntry, managed bool) (string, proxyForwarding, error) {
	var cfg struct {
		Bind       string `toml:"bind"`
		Mode       string `toml:"player-info-forwarding-mode"`
		SecretFile string `toml:"forwarding-secret-file"`
	}
	if toml.Unmarshal([]byte(content), &cfg) != nil {
		return "", 0, errors.New("Velocity 配置无效")
	}
	if n, err := listenerPort(cfg.Bind); err != nil || n != port {
		return "", 0, fmt.Errorf("bind 无效或与登记端口 %d 不符", port)
	}
	routes, err := velocityRoutes(entries)
	if err != nil {
		return "", 0, err
	}
	updated, err := replaceVelocityTables(content, routes)
	if err != nil {
		return "", 0, err
	}
	forward := forwardingExternal
	switch strings.ToLower(cfg.Mode) {
	case "legacy":
		forward = forwardingBungee
	case "modern":
		if managed && (cfg.SecretFile == "" || cfg.SecretFile == "forwarding.secret") {
			forward = forwardingModern
		}
	}
	return updated, forward, nil
}

// 由 TOML 解析器定位真实表头，避免误命中多行字符串中的 [servers]。
// 其余原文保留，尤其是 bind、转发方式和 advanced 下的限流设置。
func replaceVelocityTables(content, routes string) (string, error) {
	var parser unstable.Parser
	parser.Reset([]byte(content))
	var out strings.Builder
	start := 0
	skip := false
	for parser.NextExpression() {
		expr := parser.Expression()
		if expr.Kind != unstable.Table && expr.Kind != unstable.ArrayTable {
			continue
		}
		key := expr.Key()
		if !key.Next() {
			return "", errors.New("无法解析 TOML 表头")
		}
		name := string(key.Node().Data)
		offset := int(key.Node().Raw.Offset)
		line := strings.LastIndexByte(content[:offset], '\n') + 1
		if !skip {
			out.WriteString(content[start:line])
		}
		start = line
		skip = name == "servers" || name == "forced-hosts"
		if skip && (expr.Kind != unstable.Table || !key.IsLast()) {
			return "", errors.New("请将代理路由配置为独立的 TOML 表")
		}
	}
	if parser.Error() != nil {
		return "", errors.New("无法解析 TOML 配置")
	}
	if !skip {
		out.WriteString(content[start:])
	}
	text := strings.TrimRight(out.String(), "\r\n") + "\n\n" + routes
	var after map[string]any
	if toml.Unmarshal([]byte(text), &after) != nil {
		return "", errors.New("生成的路由与现有 TOML 配置冲突，请核对 servers 和 forced-hosts")
	}
	return text, nil
}
