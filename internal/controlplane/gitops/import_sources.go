package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
)

const (
	importMaxFiles       = maxRemoteFiles
	importMaxFileBytes   = maxRemoteFileSize
	importMaxBytes       = maxRemoteBytes
	importSourceTarget   = "target"
	importSourceInstance = "instance"
	importSourceManual   = "manual"
)

// 未确认的原文只在一次请求内存在；数据库只需要足够在下一次读取时复核的身份信息。
type importPlan struct {
	instance          *instanceImportBinding
	batch             model.GitOpsImportBatch
	source            model.GitOpsSource
	paths             []string
	files             map[string]*importFile
	legacy            []legacyInput
	snapshots         []SnapshotResponse
	topologyPath      string
	allowlistRevision uint64
	bytes             int
}

type importFile struct {
	entry model.GitOpsImportEntry
	texts map[string]string
}

type legacyInput struct {
	id, fileID, refID uint
	scope             model.ConfigScopeLevel
	version           int
	name, content     string
}

func importDigest(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

func checkImportPath(name string) error {
	if err := validateImportPath(name); err != nil {
		return err
	}
	if !ValidRemotePath(name) || strings.Contains("/"+strings.ToLower(name), "/logs/") {
		return ErrInvalidPath
	}
	return nil
}

func validateImportText(text string) error {
	switch gitopsconfig.ValidateSampleText(text) {
	case nil:
		return nil
	case gitopsconfig.ErrTooLarge:
		return ErrPayloadTooLarge
	case gitopsconfig.ErrSensitive:
		return ErrSensitivePath
	default:
		return ErrInvalidPath
	}
}

func importSegment(name string) bool {
	return !strings.Contains(name, "/") && utf8.RuneCountInString(name) <= 128 && ValidRemotePath(name+"/config.yml")
}

func (p *importPlan) add(name, kind, text string, layer *legacyInput) error {
	if err := checkImportPath(name); err != nil {
		return err
	}
	if err := validateImportText(text); err != nil {
		return err
	}
	if err := ValidateTopologyDocument(name, text, p.batch.Environment); err != nil {
		return err
	}
	if IsTopologyPath(name) {
		if (kind != ImportSourceFlatGit && kind != importSourceTarget) || (p.topologyPath != "" && p.topologyPath != name) {
			return ErrTopologyInvalid
		}
		p.topologyPath = name
	}
	p.bytes += len(text)
	if p.bytes > importMaxBytes {
		return ErrPayloadTooLarge
	}
	f := p.files[name]
	if f == nil {
		if len(p.files) >= importMaxFiles {
			return ErrPayloadTooLarge
		}
		f = &importFile{entry: model.GitOpsImportEntry{InstanceID: p.batch.InstanceID, RepoPath: name, TargetPath: name,
			Environment: p.batch.Environment, State: ImportStatePreview, TargetKind: "type_baseline"}, texts: make(map[string]string)}
		p.files[name] = f
		p.paths = append(p.paths, name)
	}
	if _, ok := f.texts[kind]; ok {
		// 同一路径若有两条旧层，单个“选择旧平台”没有唯一含义，不能擅自按版本覆盖。
		return ErrInvalidRequest
	}
	f.texts[kind] = text
	e, digest := &f.entry, importDigest(text)
	switch kind {
	case ImportSourceFlatGit, ImportSourceInstanceGit, ImportSourcePluginGit:
		e.GitHash = digest
	case ImportSourceLegacy:
		e.LegacyHash, e.LegacyVersionID, e.ScopeLevel, e.ScopeRefID = digest, layer.id, layer.scope, layer.refID
		if layer.scope == model.ConfigScopeInstance {
			if e.InstanceID != 0 && e.InstanceID != layer.refID {
				return ErrInvalidRequest
			}
			e.InstanceID = layer.refID
		}
	case importSourceInstance:
		e.InstanceHash = digest
	case importSourceTarget:
		e.TargetHash = digest
	}
	prefix := "environments/" + p.batch.Environment + "/"
	switch {
	case IsTopologyPath(name):
		e.InstanceID, e.TargetKind, e.RepoPath = 0, BeaconTopologyKind, prefix+name
	case p.batch.SourceType == ImportSourcePluginGit:
		e.TargetKind, e.RepoPath = "plugin_config", pluginconfig.RepoPath(name)
	case p.instance != nil:
		e.TargetKind, e.RepoPath = "instance_override", p.instance.root(e.Environment)+"files/"+name
	case e.InstanceID != 0:
		e.TargetKind, e.RepoPath = "instance_override", prefix+"instances/"+fmt.Sprint(e.InstanceID)+"/"+name
	case p.batch.Type != "":
		e.TargetKind, e.RepoPath = "type_baseline", prefix+"types/"+p.batch.Type+"/"+name
	default:
		e.TargetKind, e.RepoPath = "environment_baseline", prefix+"base/"+name
	}
	if !ValidRemotePath(e.RepoPath) {
		return ErrInvalidPath
	}
	if len(f.texts) == 1 {
		e.SourceKind, e.SourceHash, e.SizeBytes = kind, digest, int64(len(text))
	} else if e.SourceHash != digest {
		// 差异没有缺省获胜者，原始摘要全部保留给裁决界面。
		e.State, e.SourceKind, e.SourceHash, e.SizeBytes = ConflictStateOpen, "", "", 0
	}
	return nil
}

func (p *importPlan) matches(entries []model.GitOpsImportEntry) bool {
	if len(entries) == 0 || len(entries) != len(p.paths) {
		return false
	}
	for i, e := range entries {
		f := p.files[p.paths[i]].entry
		if e.TargetPath != f.TargetPath || e.RepoPath != f.RepoPath || e.TargetKind != f.TargetKind || e.Environment != f.Environment ||
			e.InstanceID != f.InstanceID || e.LegacyVersionID != f.LegacyVersionID || e.ScopeLevel != f.ScopeLevel || e.ScopeRefID != f.ScopeRefID ||
			e.GitHash != f.GitHash || e.TargetHash != f.TargetHash || e.LegacyHash != f.LegacyHash || e.InstanceHash != f.InstanceHash || e.PluginReview != f.PluginReview ||
			(e.ConflictID != 0) != (f.State == ConflictStateOpen) {
			return false
		}
	}
	return true
}

func (s *ImportDriftService) readImportSources(ctx context.Context, ownerID uint, in ImportPreviewRequest) (*importPlan, error) {
	instanceOnly := in.SourceType == ImportSourceInstanceGit || in.SourceType == ImportSourcePluginGit
	if instanceOnly && (in.Environment == "" || in.InstanceID == 0 || in.Type != "" || in.CollectionID != "" || len(in.LegacyVersionIDs) != 0) {
		return nil, ErrInvalidRequest
	}
	topologyOnly := in.SourceType == ImportSourceTopologyGit
	if topologyOnly && (in.Environment == "" || in.Type != "" || in.InstanceID != 0 || in.CollectionID != "" || len(in.LegacyVersionIDs) > 0) {
		return nil, ErrInvalidRequest
	}
	if in.Environment == "" {
		in.Environment = "default"
	}
	if ownerID == 0 || in.SourceID == 0 || !importSegment(in.Environment) || (in.Type != "" && !importSegment(in.Type)) || len(in.CollectionID) > 64 {
		return nil, ErrInvalidRequest
	}
	if len(in.LegacyVersionIDs) > importMaxFiles {
		return nil, ErrPayloadTooLarge
	}
	in.LegacyVersionIDs = slices.Clone(in.LegacyVersionIDs)
	slices.Sort(in.LegacyVersionIDs)
	legacyIDs := slices.Clone(in.LegacyVersionIDs)
	var primary uint
	switch in.SourceType {
	case ImportSourceFlatGit, ImportSourceTopologyGit, ImportSourceInstanceGit, ImportSourcePluginGit:
		if in.SourceID != singletonID || !objectID.MatchString(in.Revision) {
			return nil, ErrInvalidRequest
		}
	case ImportSourceLegacy:
		n, err := strconv.ParseUint(in.Revision, 10, 32)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != in.Revision {
			return nil, ErrInvalidRequest
		}
		primary = uint(n)
		legacyIDs = append(legacyIDs, primary)
		slices.Sort(legacyIDs)
	default:
		return nil, ErrInvalidRequest
	}
	if len(legacyIDs) != 0 && (legacyIDs[0] == 0 || len(legacyIDs) > importMaxFiles || len(slices.Compact(legacyIDs)) != len(legacyIDs)) {
		return nil, ErrInvalidRequest
	}
	r := repository{s.db.WithContext(ctx)}
	p := &importPlan{files: make(map[string]*importFile)}
	if in.CollectionID != "" {
		collection, err := s.GetCollectionScoped(ctx, ownerID, in.CollectionID, importAccess(ctx, instanceAccessKey))
		if err != nil {
			return nil, err
		}
		if collection.State != "finished" || collection.ErrorCode != "" || len(collection.Snapshots) == 0 {
			return nil, ErrSourceChanged
		}
		if in.InstanceID == 0 {
			in.InstanceID = collection.Snapshots[0].InstanceID
			for _, snap := range collection.Snapshots {
				if snap.InstanceID != in.InstanceID {
					return nil, ErrInvalidRequest
				}
			}
		}
		p.allowlistRevision = collection.AllowlistRevision
		if s.Allowlist(ctx, in.InstanceID).Revision != p.allowlistRevision {
			return nil, ErrAllowlistViolation
		}
		for _, snap := range collection.Snapshots {
			if snap.InstanceID == in.InstanceID {
				p.snapshots = append(p.snapshots, snap)
			}
		}
		if len(p.snapshots) == 0 {
			return nil, ErrSourceChanged
		}
	}
	var err error
	p.legacy, err = r.importLayers(legacyIDs)
	if err != nil {
		return nil, err
	}
	scopes := make([]model.GitOpsImportEntry, 0, len(p.legacy))
	for _, layer := range p.legacy {
		if layer.id == primary && layer.fileID != in.SourceID {
			return nil, ErrNotFound
		}
		scopes = append(scopes, model.GitOpsImportEntry{LegacyVersionID: layer.id, ScopeLevel: layer.scope, ScopeRefID: layer.refID})
	}
	if err := s.authorizeImportScopes(ctx, in.InstanceID, scopes); err != nil {
		return nil, err
	}
	if err := r.db.First(&p.source, singletonID).Error; err != nil {
		return nil, importDBError(err)
	}
	if !p.source.Enabled || !objectID.MatchString(p.source.Commit) || !objectID.MatchString(p.source.Tree) ||
		((instanceOnly || topologyOnly || in.SourceType == ImportSourceFlatGit) && in.Revision != p.source.Commit) {
		return nil, ErrSourceChanged
	}
	ids, err := json.Marshal(in.LegacyVersionIDs)
	if err != nil {
		return nil, err
	}
	// “同修订”还包括目标仓库身份、所选旧层、实例和审查环境，不能拼接未经转义的分隔符。
	identity, err := json.Marshal([]any{ownerID, in, p.source.Owner, p.source.Repo, p.source.Branch, p.source.Revision, p.source.Commit, p.source.Tree})
	if err != nil {
		return nil, err
	}
	p.batch = model.GitOpsImportBatch{OwnerID: ownerID, CreatedBy: ownerID, SourceType: in.SourceType, SourceID: in.SourceID,
		SourceRevision: in.Revision, SourceCommit: p.source.Commit, SourceTree: p.source.Tree, BindingRevision: p.source.Revision,
		LegacyVersionIDs: string(ids), InstanceID: in.InstanceID, CollectionID: in.CollectionID, Environment: in.Environment, Type: in.Type,
		State: ImportStatePreview, Revision: 1, IdempotencyKey: importDigest(string(identity))}
	if s.gitReader == nil {
		return nil, errUnavailable
	}
	if in.SourceType == ImportSourcePluginGit {
		if err := s.readPluginGit(ctx, p); err != nil {
			return nil, err
		}
	} else if instanceOnly {
		if err := s.readInstanceGit(ctx, p); err != nil {
			return nil, err
		}
	} else if topologyOnly || in.SourceType == ImportSourceFlatGit {
		// 已分层目录只读取本环境的拓扑声明，普通配置仍按平铺来源导入。
		prefix := "environments/" + in.Environment + "/"
		files, err := s.gitReader.ReadImportFiles(ctx, p.source, func(name string) bool {
			if topologyOnly {
				return strings.HasPrefix(name, prefix) && IsTopologyPath(name)
			}
			if strings.HasPrefix(name, "environments/") {
				return strings.HasPrefix(name, prefix) && IsTopologyPath(name)
			}
			return !strings.HasPrefix(name, pluginconfig.Prefix) && checkImportPath(name) == nil
		})
		if err != nil {
			if errors.Is(err, ErrInvalidReference) {
				return nil, ErrSensitivePath
			}
			return nil, err
		}
		if len(files) == 0 {
			return nil, ErrSourceChanged
		}
		for name, text := range files {
			if topologyOnly && (!strings.HasPrefix(name, prefix) || !IsTopologyPath(name)) {
				return nil, ErrInvalidPath
			}
			if relative, found := strings.CutPrefix(name, prefix); found {
				// 已有平铺来源时，环境中的同名文件由 readImportTargets 读取并生成冲突。
				if _, exists := files[relative]; exists {
					continue
				}
				name = relative
			}
			if err := p.add(name, ImportSourceFlatGit, text, nil); err != nil {
				return nil, err
			}
		}
	}
	for i := range p.legacy {
		layer := &p.legacy[i]
		if err := p.add(layer.name, ImportSourceLegacy, layer.content, layer); err != nil {
			return nil, err
		}
	}
	for _, snap := range p.snapshots {
		if snap.Status != DriftStateChecked || snap.ErrorCode != "" || snap.Source != "worker" || snap.SampledAt.IsZero() || snap.SizeBytes < 0 || snap.SizeBytes > importMaxFileBytes {
			return nil, ErrSourceChanged
		}
		text, err := s.readImportInstance(ctx, in.InstanceID, snap.Path)
		if err != nil {
			return nil, err
		}
		if int64(len(text)) != snap.SizeBytes || importDigest(text) != snap.SHA256 {
			return nil, ErrSourceChanged
		}
		if err := p.add(snap.Path, importSourceInstance, text, nil); err != nil {
			return nil, err
		}
	}
	if len(p.files) == 0 {
		return nil, ErrSourceChanged
	}
	slices.Sort(p.paths)
	if instanceOnly {
		// 只读当前绑定提交，同一份 Git 对象既是来源也是工作区基线。
		for _, name := range p.paths {
			if err = p.add(name, importSourceTarget, p.files[name].texts[in.SourceType], nil); err != nil {
				return nil, err
			}
		}
	} else if err := s.readImportTargets(ctx, p); err != nil {
		return nil, err
	}
	// 外部读取耗时不可预测，写入前以当前身份再次核实授权。
	if err := s.authorizeImportScopes(ctx, in.InstanceID, scopes); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *ImportDriftService) readImportTargets(ctx context.Context, p *importPlan) error {
	targets := make(map[string]string, len(p.paths))
	for _, name := range p.paths {
		targets[p.files[name].entry.RepoPath] = name
	}
	files, err := s.gitReader.ReadImportFiles(ctx, p.source, func(repoPath string) bool { return targets[repoPath] != "" })
	if err != nil {
		if errors.Is(err, ErrInvalidReference) {
			return ErrSensitivePath
		}
		return err
	}
	for repoPath, text := range files {
		name, ok := targets[repoPath]
		if !ok {
			return ErrSourceChanged
		}
		if err := p.add(name, importSourceTarget, text, nil); err != nil {
			return err
		}
	}
	return nil
}

// importLayers 读取各文件独立作用域的当前层；历史版本只可追溯，不能在层已经前进后静默导入。
func (r repository) importLayers(ids []uint) ([]legacyInput, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	lock := clause.Locking{Strength: "UPDATE"}
	var layers []model.ConfigLayerVersion
	if err := r.db.Clauses(lock).Where("id IN ?", ids).Order("id ASC").Find(&layers).Error; err != nil {
		return nil, err
	}
	if len(layers) != len(ids) {
		return nil, ErrNotFound
	}
	out := make([]legacyInput, 0, len(layers))
	for _, layer := range layers {
		if !model.ValidConfigScopeLevel(layer.ScopeLevel) || layer.ScopeRefID == 0 || layer.VersionNo < 1 || importDigest(layer.Content) != layer.ContentHash {
			return nil, ErrSourceChanged
		}
		var file model.ConfigFile
		if err := r.db.Clauses(lock).Select("id", "name", "format", "sensitive_paths").First(&file, layer.ConfigFileID).Error; err != nil {
			return nil, importDBError(err)
		}
		if !model.ValidConfigFileFormat(file.Format) {
			return nil, ErrInvalidRequest
		}
		if value := strings.TrimSpace(file.SensitivePaths); value != "" {
			var sensitive []string
			if json.Unmarshal([]byte(value), &sensitive) != nil || len(sensitive) != 0 {
				return nil, ErrSensitivePath
			}
		}
		if layer.ScopeLevel == model.ConfigScopeGroup {
			var group model.InstanceGroupNode
			if err := r.db.Clauses(lock).Select("id").First(&group, layer.ScopeRefID).Error; err != nil {
				return nil, importDBError(err)
			}
		}
		var head model.ConfigLayerVersion
		if err := r.db.Clauses(lock).Select("id").Where("config_file_id = ? AND scope_level = ? AND scope_ref_id = ?", file.ID, layer.ScopeLevel, layer.ScopeRefID).
			Order("version_no DESC").Take(&head).Error; err != nil {
			return nil, importDBError(err)
		}
		if head.ID != layer.ID {
			return nil, ErrSourceChanged
		}
		out = append(out, legacyInput{id: layer.ID, fileID: file.ID, refID: layer.ScopeRefID, scope: layer.ScopeLevel, version: layer.VersionNo, name: file.Name, content: layer.Content})
	}
	return out, nil
}

func (p *importPlan) selectedSource(e model.GitOpsImportEntry, conflict model.GitOpsImportConflict) (string, string, string, error) {
	f := p.files[e.TargetPath]
	kind := f.entry.SourceKind
	if f.entry.State == ConflictStateOpen {
		if conflict.ID != e.ConflictID || conflict.State != ConflictStateResolved || conflict.ResolvedBy != p.batch.OwnerID ||
			conflict.Path != e.TargetPath || conflict.GitHash != e.GitHash || conflict.TargetHash != e.TargetHash ||
			conflict.LegacyHash != e.LegacyHash || conflict.InstanceHash != e.InstanceHash {
			return "", "", "", ErrConflictUnresolved
		}
		kind = conflict.Decision
		if kind == "git" {
			kind = ImportSourceFlatGit
		}
	}
	if kind == importSourceManual {
		if conflict.ManualContent == "" {
			return "", "", "", ErrConflictUnresolved
		}
		if err := ValidateTopologyDocument(e.TargetPath, conflict.ManualContent, p.batch.Environment); err != nil {
			return "", "", "", err
		}
		return kind, fmt.Sprintf("%d:%d", conflict.ID, conflict.Revision), conflict.ManualContent, validateImportText(conflict.ManualContent)
	}
	text, ok := f.texts[kind]
	if !ok {
		return "", "", "", ErrConflictUnresolved
	}
	revision := p.batch.SourceCommit
	switch kind {
	case ImportSourceLegacy:
		revision = fmt.Sprint(e.LegacyVersionID)
	case importSourceInstance:
		revision = p.batch.CollectionID
	}
	return kind, revision, text, nil
}
