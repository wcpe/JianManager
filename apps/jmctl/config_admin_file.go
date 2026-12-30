package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxConfigSize = 1 << 20

type configDocument struct {
	root      *yaml.Node
	cp        installCPConfig
	worker    installWorkerConfig
	values    configAdminValues
	protected map[string]any
}

func readConfigAdminFile(path string) ([]byte, error) {
	if err := rejectInstallLinks(path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxConfigSize+256 {
		return nil, errors.New("配置文件类型或大小异常")
	}
	return os.ReadFile(path)
}

// Viper 会折叠键名大小写并解析点分路径。禁止有歧义的输入和可能联动修改其他字段的别名。
func checkConfigKeys(node *yaml.Node, depth int) bool {
	if node.Kind == yaml.AliasNode || node.Anchor != "" || depth > 100 {
		return false
	}
	for i, child := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 {
			key := child.Value
			if child.Tag != "!!str" || depth <= 2 && (strings.ToLower(key) != key || strings.Contains(key, ".")) {
				return false
			}
		}
		if !checkConfigKeys(child, depth+1) {
			return false
		}
	}
	return true
}

func parseConfigDocument(role string, raw []byte) (*configDocument, error) {
	invalid := errors.New("受管 YAML 配置无效，请检查字段、重复键、锚点和多文档")
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	if len(raw) > maxConfigSize || dec.Decode(&doc) != nil || len(doc.Content) != 1 || dec.Decode(new(yaml.Node)) != io.EOF {
		return nil, invalid
	}
	d := &configDocument{root: doc.Content[0]}
	if d.root.Kind != yaml.MappingNode || !checkConfigKeys(d.root, 0) || d.root.Decode(&d.protected) != nil {
		return nil, invalid
	}
	var logCfg struct {
		Log struct{ Level, Format string }
	}
	logCfg.Log.Level, logCfg.Log.Format = "info", "json"
	if role == "worker" {
		logCfg.Log.Format = "text"
		if d.root.Decode(&d.worker) != nil {
			return nil, invalid
		}
		d.values.WSPort, d.values.GRPCTLS = d.worker.WS.Port, d.worker.GRPC.TLS.Enabled
	} else {
		if d.root.Decode(&d.cp) != nil {
			return nil, invalid
		}
		d.values.HTTPPort, d.values.GRPCPort, d.values.GRPCTLS = d.cp.Server.Port, d.cp.GRPC.Port, d.cp.GRPC.TLS.Enabled
	}
	if d.root.Decode(&logCfg) != nil || !validConfigLog(logCfg.Log.Level, logCfg.Log.Format) {
		return nil, errors.New("log.level 或 log.format 无效")
	}
	d.values.LogLevel, d.values.LogFormat = logCfg.Log.Level, logCfg.Log.Format
	if _, err := overviewConfiguredPorts(bytes.NewReader(raw), role); err != nil {
		return nil, errors.New("监听端口无效、缺失或重复")
	}
	// 变更后再逐项比较白名单以外的所有值，包括未知配置、TLS、DSN 和注册凭据引用。
	for _, section := range []string{"server", "grpc", "ws", "log"} {
		group, ok := d.protected[section].(map[string]any)
		if !ok {
			continue
		}
		if section == "log" {
			delete(group, "level")
			delete(group, "format")
			if len(group) == 0 {
				delete(d.protected, "log")
			}
		} else if (role == "worker") == (section == "ws") {
			delete(group, "port")
		}
	}
	return d, nil
}

// 修改语法树而非重新序列化安装结构体，保留注释及由用户配置的其他选项。
func (d *configDocument) update(changes map[string]any) ([]byte, error) {
	for _, key := range []string{"server.port", "grpc.port", "ws.port", "log.level", "log.format"} {
		value, ok := changes[key]
		if !ok {
			continue
		}
		section, field, _ := strings.Cut(key, ".")
		group := configChild(d.root, section)
		if group.Kind != yaml.MappingNode {
			return nil, errors.New("配置分组不是映射，拒绝覆盖")
		}
		node := configChild(group, field)
		var replacement yaml.Node
		if err := replacement.Encode(value); err != nil {
			return nil, errors.New("配置项编码失败")
		}
		node.Kind, node.Tag, node.Value, node.Style = replacement.Kind, replacement.Tag, replacement.Value, 0
		node.Content = nil
	}
	raw, err := yaml.Marshal(d.root)
	if err != nil {
		return nil, errors.New("配置编码失败")
	}
	return raw, nil
}

func configChild(group *yaml.Node, key string) *yaml.Node {
	for i := 0; i < len(group.Content); i += 2 {
		if group.Content[i].Value == key {
			return group.Content[i+1]
		}
	}
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	group.Content = append(group.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, node)
	return node
}

// 备份位于组件的私有 data/etc 目录。两份摘要分别保护备份完整性和备份后的人工修改。
func configBackupHeader(before, after []byte) []byte {
	return fmt.Appendf(nil, "# jmctl-config-v1 %x %x\n", sha256.Sum256(before), sha256.Sum256(after))
}

// 只在改端口前确认了原监听归属时记录进程代次。摘要同时保护原配置、当前配置和归属信息。
func (owner configPortOwner) header(before, after []byte) []byte {
	if owner.pid == 0 {
		return configBackupHeader(before, after)
	}
	meta := fmt.Appendf(nil, "# jmctl-config-v2 %d %d %d %d %d ", owner.pid, owner.generation, owner.ports[0], owner.ports[1], owner.ports[2])
	hash := sha256.New()
	hash.Write(meta)
	hash.Write(configBackupHeader(before, after))
	return fmt.Appendf(meta, "%x\n", hash.Sum(nil))
}

func previousConfig(path string, current []byte) ([]byte, configPortOwner, error) {
	data, err := readConfigAdminFile(path)
	if err != nil {
		return nil, configPortOwner{}, errors.New("上次配置备份不存在或不可读")
	}
	header, prior, ok := bytes.Cut(data, []byte("\n"))
	var owner configPortOwner
	if ok && len(header) <= 256 && bytes.HasPrefix(header, []byte("# jmctl-config-v2 ")) {
		_, err = fmt.Sscanf(string(header), "# jmctl-config-v2 %d %d %d %d %d", &owner.pid, &owner.generation, &owner.ports[0], &owner.ports[1], &owner.ports[2])
	}
	if !ok || err != nil || !bytes.HasPrefix(data, owner.header(prior, current)) {
		return nil, configPortOwner{}, errors.New("备份损坏或当前配置已被修改，拒绝恢复")
	}
	return prior, owner, nil
}

func writeConfigWithBackup(path, backup string, before, next []byte, owner configPortOwner, write func(string, []byte, os.FileMode) error) error {
	oldBackup, err := readConfigAdminFile(backup)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: 原备份路径不安全或不可读", errRefused)
	}
	contents := append(owner.header(before, next), before...)
	if err := write(backup, contents, 0600); err != nil {
		return fmt.Errorf("无法备份配置，未写入新配置: %w", err)
	}
	// atomicWrite 直到同目录 rename 才替换目标，失败时原配置仍在。恢复之前的备份供后续重试。
	rollback := func(cause error) error {
		var err error
		if oldBackup == nil {
			err = os.Remove(backup)
		} else {
			err = write(backup, oldBackup, 0600)
		}
		if err != nil {
			return fmt.Errorf("%w: %v，原备份恢复失败: %w", errPartial, cause, err)
		}
		return cause
	}
	if saved, err := readConfigAdminFile(backup); err != nil || !bytes.Equal(saved, contents) {
		return rollback(fmt.Errorf("%w: 配置备份校验失败", errRefused))
	}
	if current, err := readConfigAdminFile(path); err != nil || !bytes.Equal(current, before) {
		return rollback(fmt.Errorf("%w: 配置已被修改，拒绝覆盖", errRefused))
	}
	if err := write(path, next, 0600); err != nil {
		return rollback(fmt.Errorf("配置替换失败，原配置未变: %w", err))
	}
	return nil
}
