package gitops

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"gopkg.in/yaml.v3"
)

// PluginReview contains only paths and source levels. Neither node values nor
// other targets named in the same declaration are exposed to the operator.
type PluginReview struct {
	Mode        string            `json:"mode"`
	ServerType  string            `json:"serverType"`
	Origins     map[string]string `json:"origins"`
	Changed     []string          `json:"changed"`
	Remove      []string          `json:"remove,omitempty"`
	AllowCreate []string          `json:"allowCreate,omitempty"`
}

func decodePluginReview(raw string) *PluginReview {
	if raw == "" {
		return nil
	}
	var review PluginReview
	if json.Unmarshal([]byte(raw), &review) != nil {
		return nil
	}
	return &review
}

func (b instanceImportBinding) pluginType(env, text string) (string, error) {
	if err := b.validate(env, text); err != nil {
		return "", err
	}
	var doc struct{ Spec struct{ Type string } }
	if yaml.Unmarshal([]byte(text), &doc) != nil || !importSegment(doc.Spec.Type) {
		return "", ErrSourceChanged
	}
	return doc.Spec.Type, nil
}
func renderPlugin(env string, b instanceImportBinding, targetPath string, files map[string]string) (string, error) {
	typ, err := b.pluginType(env, files[b.root(env)+"instance.yaml"])
	if err != nil {
		return "", err
	}
	d, err := pluginconfig.Parse(targetPath, files[pluginconfig.RepoPath(targetPath)])
	if err != nil {
		return "", ErrAllowlistViolation
	}
	r, err := d.Render(env+"/"+b.Name, typ)
	if err != nil {
		return "", ErrInputChanged
	}
	return string(r.Body), nil
}

func (s *ImportDriftService) readPluginGit(ctx context.Context, p *importPlan) error {
	b, err := instanceBinding(s.db.WithContext(ctx), p.batch.InstanceID, false)
	if err != nil {
		return importDBError(err)
	}
	if !b.matchesEnvironment(p.batch.Environment) {
		return ErrTargetUnsupported
	}
	decl := b.root(p.batch.Environment) + "instance.yaml"
	files, err := s.gitReader.ReadImportFiles(ctx, p.source, func(name string) bool { return name == decl || strings.HasPrefix(name, pluginconfig.Prefix) })
	if err != nil {
		return err
	}
	return s.renderPluginImport(ctx, p, b, files)
}

func (s *ImportDriftService) renderPluginImport(ctx context.Context, p *importPlan, b instanceImportBinding, files map[string]string) error {
	p.instance = &b
	env := p.batch.Environment
	typ, err := b.pluginType(env, files[b.root(env)+"instance.yaml"])
	if err != nil {
		return err
	}
	target := env + "/" + b.Name
	plans := map[string][]byte{}
	reviews := map[string]PluginReview{}
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !strings.HasPrefix(name, pluginconfig.Prefix) {
			continue
		}
		path := pluginconfig.TargetPath(name)
		if path == "" || IsTopologyPath(path) {
			return ErrAllowlistViolation
		}
		d, err := pluginconfig.Parse(path, files[name])
		if err != nil {
			return ErrAllowlistViolation
		}
		if !d.Applies(target) {
			continue
		}
		if seen[strings.ToLower(path)] {
			return ErrAllowlistViolation
		}
		seen[strings.ToLower(path)] = true
		r, err := d.Render(target, typ)
		if err != nil {
			return ErrPluginConflict
		}
		if err = p.add(path, ImportSourcePluginGit, string(r.Body), nil); err != nil {
			return err
		}
		plans[path] = r.Body
		reviews[path] = PluginReview{Mode: r.Plan.Mode, ServerType: typ, Origins: r.Origins, Remove: r.Plan.Remove, AllowCreate: r.Plan.AllowCreate}
	}
	if len(plans) == 0 {
		return ErrTargetUnsupported
	}
	current, err := pluginBatch(ctx, s.db, s.pool, b.ID, plans, nil)
	if err != nil {
		return err
	}
	// The same commit may need a fresh preview after a real change on disk.
	// Use only owned values so unrelated local edits do not invalidate review.
	identity := []string{p.batch.IdempotencyKey}
	for _, file := range current.Files {
		f := p.files[file.Path]
		proof := reviews[file.Path]
		proof.Changed = append([]string{}, file.ChangedFields...)
		raw, err := json.Marshal(proof)
		if err != nil {
			return ErrInvalidRequest
		}
		f.entry.PluginReview = string(raw)
		f.entry.InstanceHash = file.Sha256
		identity = append(identity, file.Path, f.entry.SourceHash, file.Sha256, importDigest(string(raw)))
	}
	p.batch.IdempotencyKey = importDigest(strings.Join(identity, "\x00"))
	return nil
}

func (b instanceImportBinding) acceptsConfig(env, repo, p string) bool {
	if pluginconfig.ValidPath(p) {
		return repo == pluginconfig.RepoPath(p)
	}
	return gitopsconfig.SamplePath(p) && repo == b.root(env)+"files/"+p && (b.Role == model.InstanceRoleProxy) == (p == gitopsconfig.Velocity)
}

// PluginImpactItem records only authorized instance identifiers and the
// projected field paths. Impact calculation never creates import or job rows.
type PluginImpactItem struct {
	InstanceID uint                    `json:"instanceId"`
	Name       string                  `json:"name"`
	ServerType string                  `json:"serverType"`
	Entries    map[string]PluginReview `json:"entries"`
	Changed    int                     `json:"changed"`
	ErrorCode  string                  `json:"errorCode,omitempty"`
}

// PluginImpact reads one immutable snapshot for all selected targets. A node
// issue is reported as blocked, never as an unchanged configuration.
func (s *ImportDriftService) PluginImpact(ctx context.Context, owner uint, env, revision string, ids []uint) ([]PluginImpactItem, error) {
	if owner == 0 || env == "" || !importSegment(env) || !objectID.MatchString(revision) || len(ids) == 0 || len(ids) > 64 || s.gitReader == nil {
		return nil, ErrInvalidRequest
	}
	access := importAccess(ctx, instanceAccessKey)
	if err := s.CheckImportTargets(ctx, ids, access); err != nil {
		return nil, err
	}
	db := s.db.WithContext(ctx)
	var src model.GitOpsSource
	if err := db.First(&src, singletonID).Error; err != nil {
		return nil, importDBError(err)
	}
	if !src.Enabled || src.Commit != revision || !objectID.MatchString(src.Tree) {
		return nil, ErrSourceChanged
	}
	var targets []instanceImportBinding
	if err := db.Model(&model.Instance{}).Where("id IN ?", ids).Order("id ASC").Find(&targets).Error; err != nil {
		return nil, err
	}
	selected := map[string]bool{}
	for _, b := range targets {
		if !b.matchesEnvironment(env) || selected[b.root(env)+"instance.yaml"] {
			return nil, ErrTargetUnsupported
		}
		selected[b.root(env)+"instance.yaml"] = true
	}
	if len(selected) != len(ids) {
		return nil, ErrSourceChanged
	}
	files, err := s.gitReader.ReadImportFiles(ctx, src, func(name string) bool { return selected[name] || strings.HasPrefix(name, pluginconfig.Prefix) })
	if err != nil {
		return nil, err
	}
	out := make([]PluginImpactItem, 0, len(targets))
	for _, b := range targets {
		if !access(b.ID) {
			return nil, ErrNotFound
		}
		typ, err := b.pluginType(env, files[b.root(env)+"instance.yaml"])
		if err != nil {
			return nil, err
		}
		item := PluginImpactItem{InstanceID: b.ID, Name: b.Name, ServerType: typ, Entries: map[string]PluginReview{}}
		p := &importPlan{batch: model.GitOpsImportBatch{InstanceID: b.ID, Environment: env, SourceType: ImportSourcePluginGit}, files: map[string]*importFile{}}
		if err = s.renderPluginImport(ctx, p, b, files); err != nil {
			item.ErrorCode = string(ErrorCode(err))
		} else {
			for _, path := range p.paths {
				review := decodePluginReview(p.files[path].entry.PluginReview)
				if review == nil {
					return nil, ErrInputChanged
				}
				item.Entries[path] = *review
				item.Changed += len(review.Changed)
			}
		}
		out = append(out, item)
	}
	if err := s.CheckImportTargets(ctx, ids, access); err != nil {
		return nil, err
	}
	var latest model.GitOpsSource
	if err := db.First(&latest, singletonID).Error; err != nil || latest.GitOpsBinding != src.GitOpsBinding || latest.Commit != src.Commit || latest.Tree != src.Tree {
		return nil, ErrSourceChanged
	}
	return out, nil
}
