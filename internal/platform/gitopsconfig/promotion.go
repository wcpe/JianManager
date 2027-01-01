package gitopsconfig

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"reflect"
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

// Only promote a change to the same keys with the same new values. Read the
// full production document from its own Git path, never transplant test text.
var localSetting = regexp.MustCompile(`(?i)(^|[-_.])(?:server|bind|listen|port|address|ip|host|redis|sql|database|jdbc|network|servers|forwarding|proxy|proxies|namespace|zone|region|identity|cluster|routing|storage|user|url|uri|auth|secret|token|key|password|world|seed|uuid)([-_.]|$)`)

func promotionValue(name, body string) (map[string]any, bool) {
	if ValidateSampleText(body) != nil || ValueReference.MatchString(body) {
		return nil, false
	}
	var parsed any
	var ok bool
	switch {
	case name == Properties:
		m, valid := propertiesMap(body)
		if !valid {
			return nil, false
		}
		out := map[string]any{}
		for k, v := range m {
			out[k] = v
		}
		return out, true
	case path.Ext(name) == ".toml":
		var m map[string]any
		if toml.Unmarshal([]byte(body), &m) != nil {
			return nil, false
		}
		parsed, ok = tomlValue(m, 0)
	case path.Ext(name) == ".yml" || path.Ext(name) == ".yaml":
		var doc yaml.Node
		d := yaml.NewDecoder(strings.NewReader(body))
		if d.Decode(&doc) != nil || len(doc.Content) != 1 || d.Decode(new(any)) != io.EOF {
			return nil, false
		}
		parsed, ok = yamlValue(doc.Content[0], 0)
	default:
		return nil, false
	}
	root, valid := parsed.(map[string]any)
	return root, ok && valid
}

type promotedValue struct {
	Delete bool
	Value  any
}

func promotionDiff(keys []string, a, b map[string]any, changes map[string]promotedValue) bool {
	for k, old := range a {
		v, exists := b[k]
		if exists && reflect.DeepEqual(old, v) {
			continue
		}
		if localSetting.MatchString(k) {
			return false
		}
		nestedA, left := old.(map[string]any)
		nestedB, right := v.(map[string]any)
		next := append(keys, k)
		if left || right {
			if !left || !right || !promotionDiff(next, nestedA, nestedB, changes) {
				return false
			}
			continue
		}
		key, _ := json.Marshal(next)
		changes[string(key)] = promotedValue{!exists, v}
	}
	for k, v := range b {
		if _, present := a[k]; present {
			continue
		}
		if localSetting.MatchString(k) {
			return false
		}
		if _, nested := v.(map[string]any); nested {
			return false
		}
		key, _ := json.Marshal(append(keys, k))
		changes[string(key)] = promotedValue{false, v}
	}
	return true
}

func SamePromotion(name, testBefore, testAfter, prodBefore, prodAfter string) bool {
	if !ValidPath(name) {
		return false
	}
	a, ok := promotionValue(name, testBefore)
	if !ok {
		return false
	}
	b, ok := promotionValue(name, testAfter)
	if !ok {
		return false
	}
	c, ok := promotionValue(name, prodBefore)
	if !ok {
		return false
	}
	d, ok := promotionValue(name, prodAfter)
	if !ok {
		return false
	}
	test, prod := map[string]promotedValue{}, map[string]promotedValue{}
	return promotionDiff(nil, a, b, test) && promotionDiff(nil, c, d, prod) && reflect.DeepEqual(test, prod)
}

// PromotionDigest signs only the edited keys and typed new values, not the
// surrounding environment. An empty result is never a valid comparison.
func PromotionDigest(name, before, after string) string {
	if !ValidPath(name) {
		return ""
	}
	a, ok := promotionValue(name, before)
	if !ok {
		return ""
	}
	b, ok := promotionValue(name, after)
	if !ok {
		return ""
	}
	delta := map[string]promotedValue{}
	if !promotionDiff(nil, a, b, delta) {
		return ""
	}
	raw, err := json.Marshal(delta)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
