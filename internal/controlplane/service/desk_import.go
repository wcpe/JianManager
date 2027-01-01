package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"gopkg.in/yaml.v3"
)

const DeskMaxUpload = 256 << 20
const maxDeskEntries = 256

var ErrDeskBlocked = errors.New("发布条件不满足，请重新核对范围和基线")
var deskName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,126}$`)

type DeskUpload struct {
	Path string
	Data []byte
}
type DeskJar struct {
	Plugin  string `json:"plugin"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}
type DeskDifference struct {
	Path     string   `json:"path"`
	RepoPath string   `json:"repoPath"`
	Kind     string   `json:"kind"`
	Before   string   `json:"before,omitempty"`
	After    string   `json:"after,omitempty"`
	Jar      *DeskJar `json:"jar,omitempty"`
}
type DeskPreview struct {
	Items    []DeskDifference `json:"items"`
	Ignored  int              `json:"ignored"`
	Digest   string           `json:"digest"`
	Revision uint64           `json:"revision"`
}

func deskPath(name string) bool {
	if !fs.ValidPath(name) || len(name) > 1024 || strings.ContainsAny(name, "\\:\x00") || strings.Count(name, "/") > 12 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "." || strings.TrimSpace(part) != part || len(part) > 255 {
			return false
		}
	}
	return true
}

func expandUploads(src []DeskUpload) ([]DeskUpload, error) {
	out := []DeskUpload{}
	var total, entries int
	add := func(name string, data []byte) error {
		if !deskPath(name) || len(out) >= maxDeskEntries || len(data) > DeskMaxUpload-total {
			return gitops.ErrPayloadTooLarge
		}
		total += len(data)
		out = append(out, DeskUpload{name, data})
		return nil
	}
	for _, item := range src {
		if !deskPath(item.Path) {
			return nil, gitops.ErrInvalidPath
		}
		if !strings.EqualFold(path.Ext(item.Path), ".zip") {
			if err := add(item.Path, item.Data); err != nil {
				return nil, err
			}
			continue
		}
		z, err := zip.NewReader(bytes.NewReader(item.Data), int64(len(item.Data)))
		if err != nil || len(z.File) == 0 || len(z.File) > 1024 {
			return nil, gitops.ErrInvalidPath
		}
		for _, f := range z.File {
			entries++
			if entries > 1024 || !deskPath(strings.TrimSuffix(f.Name, "/")) || f.NonUTF8 || f.Mode()&fs.ModeSymlink != 0 || f.Flags&1 != 0 {
				return nil, gitops.ErrInvalidPath
			}
			if f.FileInfo().IsDir() {
				continue
			}
			limit := gitopsconfig.MaxFileBytes
			if strings.EqualFold(path.Ext(f.Name), ".jar") {
				limit = MaxPluginUploadBytes
			}
			if !f.Mode().IsRegular() || strings.EqualFold(path.Ext(f.Name), ".zip") || f.UncompressedSize64 > uint64(min(limit, DeskMaxUpload-total)) {
				return nil, gitops.ErrPayloadTooLarge
			}
			r, err := f.Open()
			if err != nil {
				return nil, gitops.ErrInvalidPath
			}
			data, err := io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)+1))
			r.Close()
			if err != nil || len(data) != int(f.UncompressedSize64) {
				return nil, gitops.ErrInvalidPath
			}
			if err = add(f.Name, data); err != nil {
				return nil, err
			}
		}
	}
	// Dragging a server directory adds a single wrapper. Do not strip a known
	// runtime directory, or turn a file inside logs or backups into a config.
	if len(out) > 0 {
		dir, _, nested := strings.Cut(out[0].Path, "/")
		if nested && deskName.MatchString(dir) && !slices.Contains([]string{"plugins", "config", "plugin-config", "environments", "logs", "data", "world", "backups", "backup", "cache", "playerdata"}, strings.ToLower(dir)) {
			for _, x := range out {
				if !strings.HasPrefix(x.Path, dir+"/") {
					nested = false
					break
				}
			}
			if nested {
				for _, x := range out {
					suffix := strings.TrimPrefix(x.Path, dir+"/")
					if !strings.HasPrefix(suffix, "plugins/") && !strings.HasPrefix(suffix, "config/") && !strings.HasPrefix(suffix, "logs/") && !gitopsconfig.SamplePath(suffix) {
						nested = false
						break
					}
				}
				if nested {
					for i := range out {
						out[i].Path = strings.TrimPrefix(out[i].Path, dir+"/")
					}
				}
			}
		}
	}
	return out, nil
}

// Inspect descriptors only. An uploaded plugin is never loaded by the panel.
func identifyDeskJar(data []byte) (DeskJar, error) {
	var v DeskJar
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 60000 {
		return v, ErrInvalidPluginAsset
	}
	for _, f := range z.File {
		if !slices.Contains([]string{"plugin.yml", "paper-plugin.yml", "velocity-plugin.json", "bungee.yml"}, f.Name) {
			continue
		}
		b, ok := readMetadataEntry(f)
		if !ok {
			return v, ErrInvalidPluginAsset
		}
		var meta struct{ Name, Version, ID string }
		if f.Name == "velocity-plugin.json" {
			err = json.Unmarshal(b, &meta)
		} else {
			err = yaml.Unmarshal(b, &meta)
		}
		if meta.Name == "" {
			meta.Name = meta.ID
		}
		if err != nil || !safeRuntimePluginField(meta.Name) || !safeRuntimePluginField(meta.Version) || !catalogKey.MatchString(strings.ToLower(meta.Name)) {
			return v, ErrInvalidPluginAsset
		}
		if v.Plugin != "" && (v.Plugin != meta.Name || v.Version != meta.Version) {
			return v, ErrInvalidPluginAsset
		}
		v.Plugin, v.Version = meta.Name, meta.Version
	}
	if v.Plugin == "" {
		return v, ErrInvalidPluginAsset
	}
	v.SHA256 = gitops.ManifestDigest(data)
	return v, nil
}

func deskConfig(name, body string) error {
	if !gitopsconfig.SamplePath(name) && !pluginconfig.ValidPath(name) {
		return gitops.ErrInvalidPath
	}
	if gitopsconfig.ValidateSampleText(body) != nil || gitopsconfig.ValueReference.MatchString(body) {
		return gitops.ErrInvalidReference
	}
	switch path.Ext(name) {
	case ".yml", ".yaml":
		var v map[string]any
		dec := yaml.NewDecoder(strings.NewReader(body))
		if dec.Decode(&v) != nil || v == nil || dec.Decode(new(any)) != io.EOF {
			return gitops.ErrInvalidRequest
		}
	case ".toml":
		if toml.Unmarshal([]byte(body), new(map[string]any)) != nil {
			return gitops.ErrInvalidRequest
		}
	case ".json":
		if !json.Valid([]byte(body)) {
			return gitops.ErrInvalidRequest
		}
	}
	return nil
}
func repoConfig(env, instance, name string) string {
	if pluginconfig.ValidPath(name) {
		return pluginconfig.RepoPath(name)
	}
	return "environments/" + env + "/instances/" + instance + "/files/" + name
}
func repoJar(env, instance, name string) string {
	return "release-artifacts/" + env + "/" + instance + "/" + name + ".json"
}
func pluginBody(name, body, env, instance string) (string, error) {
	target := env + "/" + instance
	var node yaml.Node
	if yaml.Unmarshal([]byte(body), &node) != nil || len(node.Content) != 1 {
		return "", gitops.ErrInvalidRequest
	}
	declaration := map[string]any{"apiVersion": "jianmanager.io/v1alpha1", "kind": "PluginConfig", "targets": []string{target}, "mode": "file", "instances": map[string]any{target: map[string]any{"values": node.Content[0]}}}
	raw, err := yaml.Marshal(declaration)
	if err != nil {
		return "", gitops.ErrInvalidRequest
	}
	if _, err = pluginconfig.Parse(name, string(raw)); err != nil {
		return "", gitops.ErrInvalidReference
	}
	return string(raw), nil
}

func (s *ReleaseDesk) ingestJar(ctx context.Context, actor uint, name string, blob []byte, jar DeskJar) error {
	a, err := s.assets.Ingest(bytes.NewReader(blob), IngestParams{Type: model.AssetTypePlugin, Name: jar.Plugin, Version: jar.Version, Filename: path.Base(name), ExpectedSHA256: jar.SHA256})
	if err != nil || a.SHA256 != jar.SHA256 {
		return ErrInvalidPluginAsset
	}
	_, _, err = s.catalog.Register(ctx, CatalogRegister{AssetID: a.ID, Type: a.Type, PackageKey: strings.ToLower(jar.Plugin), SourceKey: "workspace-" + jar.SHA256[:20], Version: jar.Version, SHA256: jar.SHA256}, actor)
	return err
}

func (s *ReleaseDesk) Import(ctx context.Context, actor, wsID, target uint, rev uint64, src []DeskUpload, expected string, selected []string) (DeskPreview, error) {
	var out DeskPreview
	inst, env, err := s.target(actor, target, false)
	if err != nil {
		return out, err
	}
	ws, err := s.ws.GetWorkspace(ctx, wsID, actor)
	if err != nil {
		return out, err
	}
	if ws.Revision != rev || ws.State == "conflict" {
		return out, gitops.ErrRevisionConflict
	}
	rows, err := s.ws.Files(ctx, wsID, actor, "")
	if err != nil {
		return out, err
	}
	prior := map[string]model.GitOpsWorkspaceFile{}
	for _, r := range rows {
		prior[r.Path] = r
	}
	input, err := expandUploads(src)
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	jars := map[string][]byte{}
	size := 0
	out.Revision = rev
	for _, entry := range input {
		name := entry.Path
		lower := strings.ToLower(name)
		root, _, _ := strings.Cut(lower, "/")
		if slices.Contains([]string{"world", "world_nether", "world_the_end", "logs", "backup", "backups", "cache", "playerdata", "libraries", "data", ".git"}, root) || slices.Contains([]string{".log", ".db", ".sqlite", ".dat", ".lock", ".pid", ".gz"}, path.Ext(lower)) {
			out.Ignored++
			continue
		}
		if strings.HasPrefix(name, "environments/") {
			p := repoConfig(env, inst.Name, "")
			if !strings.HasPrefix(name, p) {
				return DeskPreview{}, gitops.ErrInvalidPath
			}
			name = strings.TrimPrefix(name, p)
		}
		change := DeskDifference{Path: name, Kind: "added"}
		if strings.HasSuffix(lower, ".jar") {
			if !strings.Contains(name, "/") {
				name = "plugins/" + name
			}
			if path.Dir(name) != "plugins" || validatePluginFileName("plugins", path.Base(name)) != nil {
				return DeskPreview{}, gitops.ErrInvalidPath
			}
			jar, err := identifyDeskJar(entry.Data)
			if err != nil {
				return DeskPreview{}, err
			}
			if seen["plugin:"+strings.ToLower(jar.Plugin)] {
				return DeskPreview{}, gitops.ErrInvalidRequest
			}
			seen["plugin:"+strings.ToLower(jar.Plugin)] = true
			change.Path = name
			change.Jar = &jar
			change.RepoPath = repoJar(env, inst.Name, name)
			raw, _ := json.MarshalIndent(jar, "", "  ")
			change.After = string(raw) + "\n"
			jars[change.RepoPath] = entry.Data
		} else {
			size += len(entry.Data)
			if size > gitopsconfig.MaxBytes {
				return DeskPreview{}, gitops.ErrPayloadTooLarge
			}
			body := string(entry.Data)
			if err = deskConfig(name, body); err != nil {
				return DeskPreview{}, err
			}
			change.RepoPath = repoConfig(env, inst.Name, name)
			if pluginconfig.ValidPath(name) {
				if old, ok := prior[change.RepoPath]; ok {
					if !singlePluginFile(name, old.Content, env+"/"+inst.Name) {
						return DeskPreview{}, gitops.ErrMergeConflict
					}
				}
				body, err = pluginBody(name, body, env, inst.Name)
				if err != nil {
					return DeskPreview{}, err
				}
			}
			change.After = body
		}
		key := strings.ToLower(change.RepoPath)
		if seen[key] || !gitops.ValidRemotePath(change.RepoPath) || gitops.ValidateRemoteText(change.After) != nil {
			return DeskPreview{}, gitops.ErrInvalidPath
		}
		seen[key] = true
		if old, ok := prior[change.RepoPath]; ok {
			change.Before = old.Content
			change.Kind = "modified"
			if change.After == old.Content {
				change.Kind = "unchanged"
			} else if !old.BaseExists || old.Content != old.BaseContent {
				change.Kind = "conflict"
			}
		}
		out.Items = append(out.Items, change)
	}
	if len(out.Items) == 0 {
		return out, gitops.ErrInvalidRequest
	}
	slices.SortFunc(out.Items, func(a, b DeskDifference) int { return strings.Compare(a.RepoPath, b.RepoPath) })
	raw, _ := json.Marshal([]any{actor, wsID, ws.HeadCommit, rev, target, inst.UUID, env, out.Items})
	out.Digest = gitops.ManifestDigest(raw)
	if expected == "" {
		return out, nil
	}
	if expected != out.Digest || len(selected) == 0 {
		return DeskPreview{}, gitops.ErrRevisionConflict
	}
	want := map[string]bool{}
	for _, p := range selected {
		want[p] = true
	}
	changes := map[string]string{}
	for _, c := range out.Items {
		if !want[c.RepoPath] || c.Kind == "unchanged" {
			continue
		}
		changes[c.RepoPath] = c.After
	}
	if len(changes) != len(selected) {
		return DeskPreview{}, gitops.ErrInvalidRequest
	}
	current, currentEnv, e := s.target(actor, target, false)
	if e != nil || currentEnv != env || current.UUID != inst.UUID || current.Name != inst.Name || current.NodeID != inst.NodeID {
		return DeskPreview{}, gitops.ErrInputChanged
	}
	for _, c := range out.Items {
		if c.Jar != nil && want[c.RepoPath] {
			if err = s.ingestJar(ctx, actor, c.Path, jars[c.RepoPath], *c.Jar); err != nil {
				return DeskPreview{}, err
			}
		}
	}
	updated, err := s.ws.WriteDraftSet(ctx, wsID, actor, rev, changes)
	if err != nil {
		return DeskPreview{}, err
	}
	return DeskPreview{Digest: out.Digest, Revision: updated.Revision}, nil
}

func singlePluginFile(name, body, target string) bool {
	decl, err := pluginconfig.Parse(name, body)
	if err != nil || !slices.Equal(decl.Targets(), []string{target}) {
		return false
	}
	var shape struct {
		Mode                        string
		Global, Types, Environments any
		Instances                   map[string]any
	}
	return yaml.Unmarshal([]byte(body), &shape) == nil && shape.Mode == pluginconfig.File && shape.Global == nil && shape.Types == nil && shape.Environments == nil && len(shape.Instances) == 1
}
