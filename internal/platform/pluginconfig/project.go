package pluginconfig

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"gopkg.in/yaml.v3"
)

// Projection never leaves the node. Only the digest and the names of changed
// managed keys are sent back. Next can contain site-specific information.
type Projection struct {
	Hash    string
	Changed []string
	Next    []byte
}

type position struct{ parent, key, val *yaml.Node }

func find(root *yaml.Node, ptr string) (position, error) {
	parts := strings.Split(ptr[1:], "/")
	for j, key := range parts {
		if root.Kind != yaml.MappingNode {
			return position{}, ErrConflict
		}
		var pair position
		pair.parent = root
		for i := 0; i < len(root.Content); i += 2 {
			if root.Content[i].Value == key {
				if root.Content[i].Tag != "!!str" {
					return position{}, ErrConflict
				}
				pair.key, pair.val = root.Content[i], root.Content[i+1]
				break
			}
		}
		if j == len(parts)-1 {
			return pair, nil
		}
		if pair.val == nil {
			return position{}, ErrMissing
		}
		root = pair.val
	}
	return position{}, ErrInvalid
}

func inspect(p Plan, root *yaml.Node, lookup func(string) (string, bool)) (Projection, error) {
	for k, ref := range p.RequiredRefs {
		item, err := find(root, k)
		if err != nil || item.val == nil || item.val.Tag != "!!str" || lookup == nil {
			return Projection{}, ErrMissing
		}
		expected, ok := lookup(ref[2 : len(ref)-1])
		if !ok || expected == "" || expected != item.val.Value {
			return Projection{}, ErrMissing
		}
	}
	if p.Mode == File {
		// Do not discard an unexpected key written by a newer plugin or a local
		// operator. Ownership of a removed key must be explicit.
		actual := map[string]any{}
		if len(root.Content) > 0 {
			if err := flatten(root, "", actual); err != nil {
				return Projection{}, err
			}
		}
		for k := range actual {
			if _, owned := p.Values[k]; !owned && !slices.Contains(p.Remove, k) {
				return Projection{}, ErrConflict
			}
		}
	}
	var out Projection
	current := map[string]any{}
	for _, k := range append(slices.Collect(maps.Keys(p.Values)), p.Remove...) {
		expected, present := p.Values[k]
		pair, err := find(root, k)
		if err != nil && !(err == ErrMissing && p.Mode == File) {
			return Projection{}, err
		}
		if pair.val == nil {
			if !present {
				continue
			}
			if p.Mode == Fields && !slices.Contains(p.AllowCreate, k) {
				return Projection{}, ErrMissing
			}
		} else {
			v, err := value(pair.val)
			if err != nil || !safeValue(v, 0) {
				return Projection{}, ErrForbidden
			}
			if present && !sameType(v, expected) {
				return Projection{}, ErrConflict
			}
			current[k] = v
			if present && reflect.DeepEqual(v, expected) {
				continue
			}
		}
		out.Changed = append(out.Changed, k)
	}
	slices.Sort(out.Changed)
	actual := p
	if len(out.Changed) > 0 {
		actual.Values = current
	}
	buf, err := json.Marshal(actual)
	if err != nil {
		return Projection{}, ErrInvalid
	}
	out.Hash = Digest(buf)
	return out, nil
}

func Project(p Plan, raw []byte, lookup func(string) (string, bool)) (Projection, error) {
	if err := p.validate(); err != nil {
		return Projection{}, err
	}
	root, err := document(raw, true)
	if err != nil {
		return Projection{}, err
	}
	result, err := inspect(p, root, lookup)
	if err != nil {
		return Projection{}, err
	}
	if len(result.Changed) == 0 {
		result.Next = raw
		return result, nil
	}
	if p.Mode == File {
		if gitopsconfig.ValidateSampleText(string(raw)) != nil {
			return Projection{}, ErrForbidden
		}
		result.Next, err = whole(p)
	} else {
		result.Next, err = patchFields(p, root, raw, result.Changed)
	}
	if err != nil {
		return Projection{}, err
	}
	after, err := document(result.Next, true)
	if err != nil {
		return Projection{}, err
	}
	check, err := inspect(p, after, lookup)
	if err != nil || len(check.Changed) != 0 {
		return Projection{}, ErrConflict
	}
	if p.Mode == Fields {
		// Exclude only the exact keys we touched. The rest of the node tree,
		// including nulls, local tags and scalar types, must round-trip unchanged.
		for _, k := range result.Changed {
			strip(root, k)
			strip(after, k)
		}
		if !equivalent(root, after) {
			return Projection{}, ErrConflict
		}
	}
	return result, nil
}

func strip(root *yaml.Node, k string) {
	pos, err := find(root, k)
	if err != nil || pos.key == nil {
		return
	}
	list := pos.parent.Content
	for i := 0; i < len(list); i += 2 {
		if list[i] == pos.key {
			pos.parent.Content = slices.Delete(list, i, i+2)
			return
		}
	}
}
func equivalent(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.Tag != b.Tag || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i, n := range a.Content {
		if !equivalent(n, b.Content[i]) {
			return false
		}
	}
	return true
}
func whole(p Plan) ([]byte, error) {
	obj := map[string]any{}
	for k, v := range p.Values {
		parts := strings.Split(k[1:], "/")
		m := obj
		for _, field := range parts[:len(parts)-1] {
			if m[field] == nil {
				m[field] = map[string]any{}
			}
			m = m[field].(map[string]any)
		}
		m[parts[len(parts)-1]] = v
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return nil, ErrInvalid
	}
	// Retain numeric types by converting canonical JSON into YAML nodes.
	root, err := document(b, false)
	if err != nil {
		return nil, err
	}
	var format func(*yaml.Node)
	format = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
			n.Style = 0
		}
		for _, child := range n.Content {
			format(child)
		}
	}
	format(root)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if enc.Encode(root) != nil || enc.Close() != nil {
		return nil, ErrInvalid
	}
	return buf.Bytes(), nil
}

type edit struct {
	start, end int
	body       string
}

// Replace a leaf's token range instead of serializing the entire node tree.
// Flow-style parent maps and ambiguous multiline scalars require manual review.
func patchFields(p Plan, root *yaml.Node, raw []byte, changed []string) ([]byte, error) {
	text := string(raw)
	bom := ""
	if strings.HasPrefix(text, "\uFEFF") {
		bom = "\uFEFF"
		text = strings.TrimPrefix(text, bom)
	}
	nl := "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
		text = strings.ReplaceAll(text, nl, "\n")
	}
	if strings.Contains(text, "\r") || nl == "\r\n" && strings.Count(string(raw), "\n") != strings.Count(string(raw), "\r\n") {
		return nil, ErrInvalid
	}
	lines := strings.Split(text, "\n")
	edits := make([]edit, 0, len(changed))
	for _, k := range changed {
		pos, err := find(root, k)
		if err != nil || pos.parent.Style&yaml.FlowStyle != 0 || len(pos.parent.Content) == 0 {
			return nil, ErrConflict
		}
		desired, exists := p.Values[k]
		encoded, err := json.Marshal(desired)
		if err != nil {
			return nil, ErrInvalid
		}
		if pos.key == nil {
			first := pos.parent.Content[0]
			index := first.Line - 1
			if index < 0 || index >= len(lines) || first.Column < 1 {
				return nil, ErrConflict
			}
			key, _ := json.Marshal(k[strings.LastIndexByte(k, '/')+1:])
			// Quoting keys avoids YAML 1.1 implicit booleans on older readers.
			keyText := string(key)
			if id.MatchString(string(key[1:len(key)-1])) && !slices.Contains([]string{"true", "false", "null", "yes", "no", "on", "off", "y", "n"}, strings.ToLower(string(key[1:len(key)-1]))) {
				keyText = string(key[1 : len(key)-1])
			}
			edits = append(edits, edit{index, index, strings.Repeat(" ", first.Column-1) + keyText + ": " + string(encoded)})
			continue
		}
		start := pos.key.Line - 1
		if start < 0 || start >= len(lines) {
			return nil, ErrInvalid
		}
		line := []rune(lines[start])
		indent := pos.key.Column - 1
		if indent < 0 || indent >= len(line) || strings.TrimSpace(string(line[:indent])) != "" {
			return nil, ErrConflict
		}
		colon := strings.IndexRune(string(line[indent:]), ':')
		if colon < 0 {
			return nil, ErrConflict
		}
		base := string(line[:indent]) + string(line[indent:])[:colon+1]
		suffix := ""
		end := start + 1
		if pos.val.Line == pos.key.Line {
			if pos.val.Column < 1 || pos.val.Column > len(line) || strings.ContainsRune(pos.val.Value, '\n') && pos.val.Style != yaml.DoubleQuotedStyle {
				return nil, ErrConflict
			}
			base = string(line[:pos.val.Column-1])
			if c := pos.val.LineComment; c != "" {
				rawLine := lines[start]
				at := strings.LastIndex(rawLine, c)
				if at < len(base) {
					return nil, ErrConflict
				}
				suffix = rawLine[len(strings.TrimRight(rawLine[:at], " \t")):]
			}
		} else {
			if pos.val.Kind != yaml.SequenceNode || pos.val.Style&yaml.FlowStyle != 0 {
				return nil, ErrConflict
			}
			suffix = strings.TrimPrefix(lines[start], base)
			base += " "
			for i := start + 1; i < len(lines); i++ {
				body := strings.TrimLeft(lines[i], " ")
				n := len(lines[i]) - len(body)
				if body == "" || strings.HasPrefix(body, "#") {
					continue
				}
				if n < indent || n == indent && body != "-" && !strings.HasPrefix(body, "- ") {
					break
				}
				end = i + 1
			}
		}
		body := ""
		if exists {
			body = base + string(encoded) + suffix
		}
		edits = append(edits, edit{start, end, body})
	}
	sort.SliceStable(edits, func(i, j int) bool {
		a, b := edits[i], edits[j]
		if a.start == b.start {
			return a.end > b.end
		}
		return a.start > b.start
	})
	limit := len(lines)
	for _, ed := range edits {
		if ed.start < 0 || ed.end > limit || ed.start > ed.end {
			return nil, ErrConflict
		}
		if ed.body == "" {
			lines = slices.Delete(lines, ed.start, ed.end)
		} else {
			lines = slices.Replace(lines, ed.start, ed.end, ed.body)
		}
		limit = ed.start
	}
	return []byte(bom + strings.Join(lines, nl)), nil
}
