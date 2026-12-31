// Package pluginconfig renders explicitly assigned plugin YAML on the control
// plane and enforces the same path and value constraints on the worker.
package pluginconfig

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"gopkg.in/yaml.v3"
)

const (
	Prefix    = "plugin-config/"
	Fields    = "fields"
	File      = "file"
	Version   = 1
	maxFields = 2048
	maxLevels = 24
	maxNodes  = 32000
)

// Never include YAML diagnostics or configuration text in errors.
var (
	ErrInvalid    = errors.New("插件配置声明无效")
	ErrForbidden  = errors.New("禁止接管该插件配置")
	ErrConflict   = errors.New("插件字段类型或范围冲突")
	ErrMissing    = errors.New("插件配置缺少受管字段或节点引用")
	ErrChanged    = errors.New("插件配置现场已变化")
	id            = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	number        = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)
	forbiddenPart = regexp.MustCompile(`(?i)^(?:data|userdata|users?|player(s|data|s-data)?|cache(s)?|logs?|temp|tmp|backups?|queue(s)?|runtime|sessions?|state|stats|scripts?|commands?|metrics|banned|inventory|trades?|identity|identities|plugins?|bukkit|permissions|permissions?[-_]data|credentials?|keys?|auth|aliases|secrets?|storage|database|config[-_]backup|debug[-_]dump|uuid(s)?|uuid[-_]cache|whitelist|worlds?|region|entities|poi|advancements|ssh|topology)([_.-].*)?$`)
	secretKey     = regexp.MustCompile(`(?i)passwd|pwd|password|token|secret|privatekey|accesskey|apikey|authorization|credential|webhook|passphrase|authkey|signingkey|encryptionkey|proxykey|clientkey`) // privacy-guard:allow generic-secret-assign，字段名拒绝规则，不含凭据
	protectedKey  = regexp.MustCompile(`^(?:id|nameuuid|server|serverid|servername|serveruuid|uuid|identity|namespace|region|zone|zoneid|gamezone|lobbyzone|datagroup|groupid|storagegroup|syncgroup|partition|beacon|beaconconfigdataid|physicalzone|virtualzone|nodeid|noderole|messaging|coordination|proxy|proxyreturn|allincoreuiswitchallowedservers|connection|connections|database|db|datasource|datasources|storage|redis|sql|sqlite|mysql|postgres|postgresql|mongodb|jdbc|host|port|address|endpoint|username|user|url|uri|auth|authentication|key|private|permission|permissions|command|commands|script|scripts|exec|execute|shell|eval|file|path|directory|filesystem|playerdata|players|queue|cache|runtime|profile|topology|routing|routinggroup|bindings|bind|listen|network|mcp|devdebug|web)$`)
	unsafeValue   = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://|jdbc:|-----BEGIN |(?:^|[^\d])(?:[0-9]{1,3}\.){3}[0-9]{1,3}(?:$|[^\d])|/home/|/Users/|[A-Za-z]:\\|gh[pousr]_|github_pat_|bearer\s|(?:password|secret|token|passwd|api[-_]?key)\s*[:=])`)
)

func ValidPath(p string) bool {
	if !strings.HasPrefix(p, "plugins/") || !gitopsconfig.ValidPath(p) || !slices.Contains([]string{".yml", ".yaml"}, path.Ext(p)) || strings.Count(p, "/") > gitopsconfig.MaxDepth {
		return false
	}
	parts := strings.Split(p, "/")
	if len(parts) < 3 || !id.MatchString(parts[1]) {
		return false
	}
	for _, s := range parts[2:] {
		if forbiddenPart.MatchString(s) || sensitive(s) || strings.ContainsAny(s, "[]{}$") {
			return false
		}
	}
	return true
}
func TargetPath(repo string) string {
	suffix, ok := strings.CutPrefix(repo, Prefix)
	if !ok || !ValidPath("plugins/"+suffix) || !gitopsconfig.ValidPath(repo) {
		return ""
	}
	return "plugins/" + suffix
}
func RepoPath(target string) string {
	if !ValidPath(target) {
		return ""
	}
	return Prefix + strings.TrimPrefix(target, "plugins/")
}
func validID(k string) bool { return id.MatchString(k) && gitopsconfig.ValidPath(k+"/config.yml") }
func validTarget(k string) bool {
	env, instance, ok := strings.Cut(k, "/")
	return ok && validID(env) && validID(instance)
}
func normalize(s string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsLetter(c) || unicode.IsDigit(c) {
			return unicode.ToLower(c)
		}
		return -1
	}, s)
}
func sensitive(s string) bool { return secretKey.MatchString(normalize(s)) }
func safeKey(k string) bool {
	if k == "" || len(k) > 192 || strings.TrimSpace(k) != k || strings.ContainsAny(k, "./~\\:{}[]$#%") || strings.IndexFunc(k, unicode.IsControl) >= 0 {
		return false
	}
	return !sensitive(k) && !protectedKey.MatchString(normalize(k))
}

// Paths use the unescaped, unambiguous subset of JSON Pointer. Lists are atomic.
func validPointer(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 512 || strings.Count(p, "/") > maxLevels {
		return false
	}
	for k := range strings.SplitSeq(p[1:], "/") {
		if !safeKey(k) {
			return false
		}
	}
	return true
}
func checkDisjoint(keys []string) error {
	if len(keys) > maxFields {
		return ErrInvalid
	}
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		if !validPointer(k) || seen[k] {
			return ErrForbidden
		}
		seen[k] = true
	}
	for _, k := range keys {
		for parent := path.Dir(k); parent != "/"; parent = path.Dir(parent) {
			if seen[parent] {
				return ErrConflict
			}
		}
	}
	return nil
}
func Digest(body []byte) string { sum := sha256.Sum256(body); return hex.EncodeToString(sum[:]) }

// Read nodes before decoding typed structs. Reject aliased/merged maps, custom
// tags, duplicate keys and implicit numeric or boolean dialects across parsers.
func document(raw []byte, live bool) (*yaml.Node, error) {
	if len(raw) == 0 || len(raw) > gitopsconfig.MaxFileBytes || !utf8.Valid(raw) || bytes.ContainsRune(raw, 0) {
		return nil, ErrInvalid
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var root yaml.Node
	if dec.Decode(&root) != nil || dec.Decode(&yaml.Node{}) != io.EOF || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, ErrInvalid
	}
	count := 0
	var check func(*yaml.Node, int) error
	check = func(n *yaml.Node, depth int) error {
		count++
		if depth > maxLevels || count > maxNodes || n.Anchor != "" || n.Alias != nil || n.Style&yaml.TaggedStyle != 0 {
			return ErrInvalid
		}
		switch n.Kind {
		case yaml.MappingNode:
			seen := map[string]bool{}
			for i := 0; i < len(n.Content); i += 2 {
				k := n.Content[i]
				if k.Kind != yaml.ScalarNode || (k.Tag != "!!str" && !(live && k.Tag == "!!int" && number.MatchString(k.Value))) || k.Value == "" || k.Value == "<<" || seen[k.Value] || k.Style&yaml.TaggedStyle != 0 || k.Anchor != "" {
					return ErrInvalid
				}
				seen[k.Value] = true
				if err := check(n.Content[i+1], depth+1); err != nil {
					return err
				}
			}
		case yaml.SequenceNode:
			for _, child := range n.Content {
				if err := check(child, depth+1); err != nil {
					return err
				}
			}
		case yaml.ScalarNode:
			if !live {
				if _, err := scalar(n); err != nil {
					return err
				}
			}
		default:
			return ErrInvalid
		}
		return nil
	}
	if err := check(root.Content[0], 0); err != nil {
		return nil, err
	}
	return root.Content[0], nil
}

func scalar(n *yaml.Node) (any, error) {
	switch n.Tag {
	case "!!str":
		if n.Style == 0 && slices.Contains([]string{"yes", "no", "on", "off", "y", "n"}, strings.ToLower(n.Value)) {
			return nil, ErrInvalid
		}
		return n.Value, nil
	case "!!bool":
		if n.Value == "true" || n.Value == "false" {
			return n.Value == "true", nil
		}
	case "!!int", "!!float":
		if !number.MatchString(n.Value) {
			return nil, ErrInvalid
		}
		if n.Tag == "!!int" {
			i, err := strconv.ParseInt(n.Value, 10, 64)
			if err != nil {
				return nil, ErrInvalid
			}
			return json.Number(strconv.FormatInt(i, 10)), nil
		}
		f, err := strconv.ParseFloat(n.Value, 64)
		if err != nil {
			return nil, ErrInvalid
		}
		s := strconv.FormatFloat(f, 'g', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		return json.Number(s), nil
	}
	return nil, ErrInvalid
}
func value(n *yaml.Node) (any, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		return scalar(n)
	case yaml.SequenceNode:
		a := make([]any, len(n.Content))
		for i, item := range n.Content {
			v, err := value(item)
			if err != nil {
				return nil, err
			}
			a[i] = v
		}
		return a, nil
	case yaml.MappingNode:
		m := map[string]any{}
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Tag != "!!str" {
				return nil, ErrInvalid
			}
			v, err := value(n.Content[i+1])
			if err != nil {
				return nil, err
			}
			m[n.Content[i].Value] = v
		}
		return m, nil
	}
	return nil, ErrInvalid
}
func safeValue(v any, depth int) bool {
	if depth > maxLevels {
		return false
	}
	switch val := v.(type) {
	case bool:
		return true
	case json.Number:
		if !number.MatchString(val.String()) {
			return false
		}
		if strings.ContainsAny(val.String(), ".eE") {
			_, err := val.Float64()
			return err == nil
		}
		_, err := val.Int64()
		return err == nil
	case string:
		return !unsafeValue.MatchString(val) && !strings.Contains(val, "${") && !strings.Contains(val, "JM_GITOPS_") && gitopsconfig.ValidateSampleText(val) == nil
	case []any:
		for _, el := range val {
			if !safeValue(el, depth+1) {
				return false
			}
		}
		return true
	case map[string]any:
		if depth == 0 {
			return false
		}
		for k, el := range val {
			if !safeKey(k) || !safeValue(el, depth+1) {
				return false
			}
		}
		return true
	}
	return false
}
