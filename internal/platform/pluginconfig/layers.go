package pluginconfig

import (
	"bytes"
	"encoding/json"
	"gopkg.in/yaml.v3"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
)

type layer struct {
	Values yaml.Node `yaml:"values"`
	Remove []string  `yaml:"remove"`
}
type declaration struct {
	APIVersion   string            `yaml:"apiVersion"`
	Kind         string            `yaml:"kind"`
	Mode         string            `yaml:"mode"`
	Targets      []string          `yaml:"targets"`
	Fields       []string          `yaml:"fields"`
	AllowCreate  []string          `yaml:"allowCreate"`
	RequiredRefs map[string]string `yaml:"requiredRefs"`
	Global       layer             `yaml:"global"`
	Environments map[string]layer  `yaml:"environments"`
	Types        map[string]layer  `yaml:"types"`
	Instances    map[string]layer  `yaml:"instances"`
}
type delta struct {
	set    map[string]any
	remove []string
}

// Declaration is validated before choosing a target. No layer can hide an
// unsafe key by shadowing it with an override.
type Declaration struct {
	path   string
	src    declaration
	layers map[string]delta
}

// Plan is an immutable representation of the effective, owned fields only.
// It is never a complete runtime document. Origins are intentionally separate.
type Plan struct {
	Version      int               `json:"version"`
	Path         string            `json:"path"`
	Mode         string            `json:"mode"`
	Values       map[string]any    `json:"values"`
	Remove       []string          `json:"remove,omitempty"`
	AllowCreate  []string          `json:"allowCreate,omitempty"`
	RequiredRefs map[string]string `json:"requiredRefs,omitempty"`
}
type Result struct {
	Plan    Plan
	Origins map[string]string
	Body    []byte
}

func Parse(targetPath, text string) (*Declaration, error) {
	if !ValidPath(targetPath) || gitopsconfig.ValidateSampleText(text) != nil {
		return nil, ErrForbidden
	}
	if _, err := document([]byte(text), false); err != nil {
		return nil, err
	}
	d := &Declaration{path: targetPath, layers: map[string]delta{}}
	dec := yaml.NewDecoder(strings.NewReader(text))
	dec.KnownFields(true)
	if dec.Decode(&d.src) != nil {
		return nil, ErrInvalid
	}
	s := &d.src
	if s.APIVersion != "jianmanager.io/v1alpha1" || s.Kind != "PluginConfig" || len(s.Targets) == 0 || len(s.Targets) > maxFields {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	envs := map[string]bool{}
	for _, t := range s.Targets {
		if !validTarget(t) || seen[t] {
			return nil, ErrInvalid
		}
		seen[t] = true
		env, _, _ := strings.Cut(t, "/")
		envs[env] = true
	}
	if s.Mode == Fields {
		if len(s.Fields) == 0 {
			return nil, ErrInvalid
		}
		if err := checkDisjoint(s.Fields); err != nil {
			return nil, err
		}
	} else if s.Mode != File || s.Fields != nil || s.AllowCreate != nil || s.RequiredRefs != nil {
		return nil, ErrInvalid
	}
	if err := checkDisjoint(s.AllowCreate); err != nil {
		return nil, err
	}
	for _, k := range s.AllowCreate {
		if !slices.Contains(s.Fields, k) {
			return nil, ErrForbidden
		}
	}
	if err := checkRefs(s.RequiredRefs); err != nil {
		return nil, err
	}
	add := func(name string, l layer) error {
		patch := delta{set: map[string]any{}, remove: l.Remove}
		if l.Values.Kind != 0 {
			if err := flatten(&l.Values, "", patch.set); err != nil {
				return err
			}
		}
		keys := append(slices.Collect(maps.Keys(patch.set)), l.Remove...)
		if len(keys) == 0 || name == "global" && len(l.Remove) != 0 {
			return ErrInvalid
		}
		if err := checkDisjoint(keys); err != nil {
			return err
		}
		for _, k := range keys {
			if s.Mode == Fields && !slices.Contains(s.Fields, k) {
				return ErrForbidden
			}
		}
		d.layers[name] = patch
		return nil
	}
	if s.Global.Values.Kind != 0 || s.Global.Remove != nil {
		if err := add("global", s.Global); err != nil {
			return nil, err
		}
	}
	for env, l := range s.Environments {
		if !envs[env] {
			return nil, ErrInvalid
		}
		if err := add("environment/"+env, l); err != nil {
			return nil, err
		}
	}
	for typ, l := range s.Types {
		if !validID(typ) {
			return nil, ErrInvalid
		}
		if err := add("type/"+typ, l); err != nil {
			return nil, err
		}
	}
	for target, l := range s.Instances {
		if !seen[target] {
			return nil, ErrInvalid
		}
		if err := add("instance/"+target, l); err != nil {
			return nil, err
		}
	}
	if len(d.layers) == 0 {
		return nil, ErrInvalid
	}
	return d, nil
}

func flatten(n *yaml.Node, prefix string, out map[string]any) error {
	if n.Kind != yaml.MappingNode || len(n.Content) == 0 {
		return ErrInvalid
	}
	for i := 0; i < len(n.Content); i += 2 {
		k, child := n.Content[i].Value, n.Content[i+1]
		if n.Content[i].Tag != "!!str" || !safeKey(k) {
			return ErrForbidden
		}
		ptr := prefix + "/" + k
		if child.Kind == yaml.MappingNode {
			if err := flatten(child, ptr, out); err != nil {
				return err
			}
		} else {
			val, err := value(child)
			if err != nil || !safeValue(val, 0) {
				return ErrForbidden
			}
			out[ptr] = val
		}
	}
	return nil
}
func checkRefs(refs map[string]string) error {
	if len(refs) > 64 {
		return ErrForbidden
	}
	for k, ref := range refs {
		parent := path.Dir(k)
		if !strings.HasPrefix(k, "/") || len(k) > 512 || strings.ContainsAny(k, "~\\\r\n") || !id.MatchString(path.Base(k)) || !sensitive(path.Base(k)) || (parent != "/" && !validPointer(parent)) || gitopsconfig.ValueReference.FindString(ref) != ref || ref == "" {
			return ErrForbidden
		}
	}
	return nil
}
func (d *Declaration) Targets() []string          { return slices.Clone(d.src.Targets) }
func (d *Declaration) Applies(target string) bool { return slices.Contains(d.src.Targets, target) }
func sameType(a, b any) bool {
	if reflect.TypeOf(a) != reflect.TypeOf(b) {
		return false
	}
	if n, ok := a.(json.Number); ok {
		return strings.ContainsAny(n.String(), ".eE") == strings.ContainsAny(b.(json.Number).String(), ".eE")
	}
	return true
}

func (d *Declaration) Render(target, typ string) (Result, error) {
	if !d.Applies(target) || !validID(typ) {
		return Result{}, ErrForbidden
	}
	p := Plan{Version: Version, Path: d.path, Mode: d.src.Mode, Values: map[string]any{}, RequiredRefs: maps.Clone(d.src.RequiredRefs)}
	if len(p.RequiredRefs) == 0 {
		p.RequiredRefs = nil
	}
	origins := map[string]string{}
	history := map[string]any{}
	env, _, _ := strings.Cut(target, "/")
	for _, key := range []string{"global", "environment/" + env, "type/" + typ, "instance/" + target} {
		patch, ok := d.layers[key]
		if !ok {
			continue
		}
		source, _, _ := strings.Cut(key, "/")
		for k, v := range patch.set {
			if old, exists := history[k]; exists && !sameType(old, v) {
				return Result{}, ErrConflict
			}
			history[k], p.Values[k], origins[k] = v, v, source
		}
		for _, k := range patch.remove {
			if _, ok := p.Values[k]; !ok {
				return Result{}, ErrConflict
			}
			delete(p.Values, k)
			origins[k] = source
		}
		if err := checkDisjoint(slices.Collect(maps.Keys(history))); err != nil {
			return Result{}, err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(origins)) {
		if _, present := p.Values[k]; !present {
			p.Remove = append(p.Remove, k)
		} else if slices.Contains(d.src.AllowCreate, k) {
			p.AllowCreate = append(p.AllowCreate, k)
		}
	}
	if err := p.validate(); err != nil {
		return Result{}, err
	}
	body, err := json.Marshal(p)
	if err != nil || gitopsconfig.ValidateSampleText(string(body)) != nil {
		return Result{}, ErrForbidden
	}
	return Result{p, origins, body}, nil
}
func (p Plan) validate() error {
	if p.Version != Version || !ValidPath(p.Path) || p.Values == nil || len(p.Values)+len(p.Remove) == 0 {
		return ErrInvalid
	}
	if p.Mode != Fields && (p.Mode != File || len(p.Values) == 0 || len(p.AllowCreate) != 0 || len(p.RequiredRefs) != 0) {
		return ErrForbidden
	}
	if err := checkRefs(p.RequiredRefs); err != nil {
		return err
	}
	if err := checkDisjoint(append(slices.Collect(maps.Keys(p.Values)), p.Remove...)); err != nil {
		return err
	}
	if err := checkDisjoint(p.AllowCreate); err != nil {
		return err
	}
	if !slices.IsSorted(p.Remove) || !slices.IsSorted(p.AllowCreate) {
		return ErrInvalid
	}
	for _, k := range p.AllowCreate {
		if _, ok := p.Values[k]; !ok {
			return ErrForbidden
		}
	}
	for k, v := range p.Values {
		if !safeValue(v, 0) {
			return ErrForbidden
		}
		for ref := range p.RequiredRefs {
			if strings.HasPrefix(ref, k+"/") {
				return ErrForbidden
			}
		}
	}
	for _, k := range p.Remove {
		for ref := range p.RequiredRefs {
			if strings.HasPrefix(ref, k+"/") {
				return ErrForbidden
			}
		}
	}
	return nil
}

// Decode validates untrusted RPC bytes independently. The canonical encoding
// also rejects duplicate keys, trailing documents and alternate encodings.
func Decode(targetPath string, body []byte) (Plan, error) {
	if gitopsconfig.ValidateSampleText(string(body)) != nil {
		return Plan{}, ErrForbidden
	}
	var p Plan
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || p.Path != targetPath {
		return Plan{}, ErrInvalid
	}
	if err := p.validate(); err != nil {
		return Plan{}, err
	}
	expected, err := json.Marshal(p)
	if err != nil || !bytes.Equal(expected, body) {
		return Plan{}, ErrInvalid
	}
	return p, nil
}
