package gitopsconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

// SemanticDigest 仅用于漂移比对。无法无歧义地解释文件时返回空串，不能把两个空串视为相同。
func SemanticDigest(name, text string) string {
	if !SamplePath(name) || ValidateSampleText(text) != nil {
		return ""
	}
	var value any
	var ok bool
	switch {
	case name == Properties:
		value, ok = propertiesMap(text)
	case name == Velocity:
		var v map[string]any
		if toml.Unmarshal([]byte(text), &v) == nil {
			value, ok = tomlValue(v, 0)
		}
	case path.Ext(name) == ".yaml" || path.Ext(name) == ".yml":
		var doc yaml.Node
		d := yaml.NewDecoder(strings.NewReader(text))
		if d.Decode(&doc) == nil && len(doc.Content) == 1 && d.Decode(new(yaml.Node)) == io.EOF && doc.Content[0].Kind == yaml.MappingNode {
			value, ok = yamlValue(doc.Content[0], 0)
			if ok && name == "config/paper-global.yml" {
				normalizePaper(value)
			}
		}
	}
	if !ok {
		return ""
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	sum := sha256.New()
	sum.Write([]byte("jm-config-v1\x00" + name + "\x00"))
	sum.Write(raw)
	return hex.EncodeToString(sum.Sum(nil))
}

// 只处理服务端生成的单行属性。保留值末尾空白和转义原文，拒绝续行、重复键和带转义的键。
func propertiesMap(text string) (map[string]string, bool) {
	m := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.ContainsRune(line, '\r') {
			return nil, false
		}
		line = strings.TrimLeft(line, " \t")
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		i := strings.IndexAny(line, "=:")
		if i < 1 {
			return nil, false
		}
		k := strings.TrimRight(line[:i], " \t")
		val := strings.TrimLeft(line[i+1:], " \t")
		if k == "" || strings.ContainsAny(k, "\\ \t") || (len(val)-len(strings.TrimRight(val, "\\")))%2 != 0 {
			return nil, false
		}
		if _, found := m[k]; found {
			return nil, false
		}
		m[k] = val
	}
	return m, len(m) > 0
}

type scalar struct{ Tag, Text string }

func yamlValue(n *yaml.Node, level int) (any, bool) {
	if level > 64 || n.Anchor != "" || n.Style&yaml.TaggedStyle != 0 {
		return nil, false
	}
	switch n.Kind {
	case yaml.MappingNode:
		if len(n.Content)%2 != 0 {
			return nil, false
		}
		values := make(map[string]any, len(n.Content)/2)
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" || k.Anchor != "" || k.Style&yaml.TaggedStyle != 0 {
				return nil, false
			}
			if _, dup := values[k.Value]; dup {
				return nil, false
			}
			v, ok := yamlValue(n.Content[i+1], level+1)
			if !ok {
				return nil, false
			}
			values[k.Value] = v
		}
		return values, true
	case yaml.SequenceNode:
		seq := make([]any, len(n.Content))
		for i, c := range n.Content {
			v, ok := yamlValue(c, level+1)
			if !ok {
				return nil, false
			}
			seq[i] = v
		}
		return seq, true
	case yaml.ScalarNode:
		tag := n.ShortTag()
		switch tag {
		case "!!str", "!!bool", "!!int", "!!float", "!!null", "!!timestamp":
			// 不把 YAML 1.1 读者可能当作布尔值的裸词与带引号的字符串折叠。
			if tag == "!!str" && n.Style == 0 {
				switch strings.ToLower(n.Value) {
				case "y", "n", "yes", "no", "on", "off":
					tag = "plain-word"
				}
			}
			return scalar{tag, n.Value}, true
		}
	}
	return nil, false
}

// Paper 关闭现代转发时会补一个空字段。只有明确关闭且为空字符串才等价于未设置。
func normalizePaper(v any) {
	root, _ := v.(map[string]any)
	proxies, _ := root["proxies"].(map[string]any)
	velocity, _ := proxies["velocity"].(map[string]any)
	if velocity["enabled"] == (scalar{"!!bool", "false"}) && velocity["secret"] == (scalar{"!!str", ""}) {
		delete(velocity, "secret")
	}
}

func tomlValue(v any, level int) (any, bool) {
	if level > 64 {
		return nil, false
	}
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, child := range val {
			value, ok := tomlValue(child, level+1)
			if !ok {
				return nil, false
			}
			out[k] = value
		}
		return out, true
	case []any:
		out := make([]any, len(val))
		for i, child := range val {
			value, ok := tomlValue(child, level+1)
			if !ok {
				return nil, false
			}
			out[i] = value
		}
		return out, true
	case int64, float64, string, bool:
		return scalar{fmt.Sprintf("%T", val), fmt.Sprint(val)}, true
	default:
		return nil, false
	}
}
