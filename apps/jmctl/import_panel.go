package main

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"strings"

	cpconfig "github.com/wcpe/JianManager/internal/controlplane/config"
	"gopkg.in/yaml.v3"
)

// Viper 读取配置时不区分键的大小写。必须先消除歧义，再合并环境覆盖及重写路径。
func legacyPanelDocument(raw []byte) (map[string]any, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var document yaml.Node
	if decoder.Decode(&document) != nil || len(document.Content) != 1 || decoder.Decode(new(yaml.Node)) != io.EOF {
		return nil, errors.New("旧面板需要单份有效的 YAML 配置")
	}
	var doc map[string]any
	if !normalizePanelKeys(document.Content[0]) || document.Decode(&doc) != nil || doc == nil {
		return nil, errors.New("旧面板配置存在重复键、歧义或不支持的 YAML 结构")
	}
	return doc, nil
}

func normalizePanelKeys(n *yaml.Node) bool {
	switch n.Kind {
	case yaml.MappingNode:
		seen := make(map[string]bool, len(n.Content)/2)
		for i := 0; i < len(n.Content); i += 2 {
			key := n.Content[i]
			name := strings.ToLower(key.Value)
			if key.ShortTag() != "!!str" || name == "" || strings.Contains(name, ".") || seen[name] {
				return false
			}
			seen[name] = true
			if name == "business_action_policy" {
				// 这是面板严格按原始大小写解码的授权配置，交回原解码器校验。
				if name != key.Value {
					return false
				}
				continue
			}
			key.Value = name
			if !normalizePanelKeys(n.Content[i+1]) {
				return false
			}
		}
	case yaml.SequenceNode:
		for _, child := range n.Content {
			if !normalizePanelKeys(child) {
				return false
			}
		}
	case yaml.AliasNode:
		return false
	}
	return true
}

// 确认面板读取新配置时只会打开目标根的标准数据库。禁止依赖 YAML 键的覆盖顺序。
func validateImportedDatabase(raw []byte, dest string) error {
	cfg, err := cpconfig.ParseYAML(raw)
	want := filepath.Join(dest, "cp", "data", "jianmanager.db")
	if err != nil || cfg.Database.Driver != "sqlite" || !filepath.IsAbs(cfg.Database.DSN) || cfg.Database.DSN != want {
		return errors.New("导入后面板数据库未指向新目录，已阻止发布")
	}
	return nil
}
