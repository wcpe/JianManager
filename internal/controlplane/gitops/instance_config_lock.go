package gitops

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
)

const instanceConfigLockPrefix = "instance-config-"
const pluginLockPrefix = instanceConfigLockPrefix + "plugins-"

func lockPrefix(plugins bool) string {
	if plugins {
		return pluginLockPrefix
	}
	return instanceConfigLockPrefix
}

// 仅允许接管成功的精确文件集合。不允许混入环境声明、未接管的同名配置或缺少文件的目标。
func (s *ManifestService) instanceConfigInputs(ctx context.Context, src model.GitOpsSource, env string, ids []uint, plugins bool, entryIDs []uint) ([]artifactLockEntry, map[uint]instanceImportBinding, error) {
	if s.remote == nil || !managedFileTableAvailable(s.db) {
		return nil, nil, ErrSourceUnavailable
	}
	db := s.db.WithContext(ctx)
	var selected []instanceImportBinding
	if err := db.Model(&model.Instance{}).Where("id IN ?", ids).Find(&selected).Error; err != nil {
		return nil, nil, err
	}
	if len(selected) != len(ids) {
		return nil, nil, ErrTargetUnsupported
	}
	bindings := make(map[uint]instanceImportBinding, len(ids))
	for _, b := range selected {
		if !b.matchesEnvironment(env) {
			return nil, nil, ErrTargetUnsupported
		}
		bindings[b.ID] = b
	}
	var managed []model.GitOpsManagedFile
	query := db.Where("instance_id IN ? AND environment = ?", ids, env)
	if len(entryIDs) != 0 {
		query = query.Where("entry_id IN ?", entryIDs)
	}
	if err := query.Order("instance_id ASC, path ASC").Find(&managed).Error; err != nil {
		return nil, nil, err
	}
	seen := make(map[uint]bool)
	entries := make([]artifactLockEntry, 0, len(managed))
	for _, r := range managed {
		if pluginconfig.ValidPath(r.Path) != plugins {
			continue
		}
		b, ok := bindings[r.InstanceID]
		if !ok || r.SourceID != src.ID || r.BindingRevision != src.Revision || r.SourceCommit != src.Commit || r.SourceTree != src.Tree ||
			!b.acceptsConfig(env, r.RepoPath, r.Path) || IsTopologyPath(r.Path) || !manifestDigestPattern.MatchString(r.ExpectedHash) {
			return nil, nil, ErrInputChanged
		}
		seen[r.InstanceID] = true
		entry := artifactLockEntry{TargetID: r.InstanceID, Kind: "config", Path: r.Path, Version: src.Commit, Digest: r.ExpectedHash, Source: "git"}
		if plugins {
			if r.EntryID == 0 || !sampleDigest.MatchString(r.PluginBaseline) || importDigest(r.PluginPlan) != r.ExpectedHash {
				return nil, nil, ErrInputChanged
			}
			entry.PluginEntryID, entry.PluginBaseline = r.EntryID, r.PluginBaseline
		}
		entries = append(entries, entry)
	}
	if len(entryIDs) > 0 && len(entries) != len(entryIDs) {
		return nil, nil, ErrInputChanged
	}
	if len(seen) != len(ids) {
		return nil, nil, ErrTargetUnsupported
	}
	return entries, bindings, nil
}

func (s *ManifestService) ensureInstanceConfigLock(ctx context.Context, src model.GitOpsSource, env string, ids []uint, plugins bool, entryIDs []uint) (string, error) {
	entries, _, err := s.instanceConfigInputs(ctx, src, env, ids, plugins, entryIDs)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return "", err
	}
	digest := ManifestDigest(raw)
	lock := model.ReleaseArtifactLock{ID: lockPrefix(plugins) + digest, Digest: digest, Entries: string(raw), Available: true}
	if err = s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&lock).Error; err != nil {
		return "", err
	}
	return lock.ID, nil
}

// 按同一提交一次读取受管文件及实例声明。漂移允许修复，来源变化、身份变化或漏项须重新生成。
func (s *ManifestService) instanceConfigItems(ctx context.Context, src model.GitOpsSource, in ManifestCreateRequest, locks []artifactLockEntry) ([]model.ReleaseManifestItem, string, error) {
	plugins := strings.HasPrefix(in.ArtifactLockID, pluginLockPrefix)
	entries, bindings, err := s.instanceConfigInputs(ctx, src, in.Environment, in.TargetIDs, plugins, pluginEntryIDs(locks))
	if err != nil {
		return nil, "", err
	}
	digest, err := digestJSON(entries)
	if err != nil || in.ArtifactLockID != lockPrefix(plugins)+digest || !slices.Equal(entries, locks) {
		return nil, "", ErrInputChanged
	}
	paths := make(map[string]bool)
	for _, e := range entries {
		root := bindings[e.TargetID].root(in.Environment)
		paths[root+"instance.yaml"] = true
		if plugins {
			paths[pluginconfig.RepoPath(e.Path)] = true
		} else {
			paths[root+"files/"+e.Path] = true
		}
	}
	files, err := s.remote.ReadRemoteFiles(ctx, src, src.Commit, src.Tree, func(path string) bool { return paths[path] })
	if err != nil {
		return nil, "", ErrSourceUnavailable
	}
	for _, b := range bindings {
		if err := b.validate(in.Environment, files[b.root(in.Environment)+"instance.yaml"]); err != nil {
			return nil, "", err
		}
	}
	items := make([]model.ReleaseManifestItem, 0, len(entries))
	for _, e := range entries {
		body, ok := files[bindings[e.TargetID].root(in.Environment)+"files/"+e.Path]
		if plugins {
			body, err = renderPlugin(in.Environment, bindings[e.TargetID], e.Path, files)
			ok = err == nil
		}
		if !ok || validateImportText(body) != nil || ManifestDigest([]byte(body)) != e.Digest {
			return nil, "", ErrInputChanged
		}
		items = append(items, model.ReleaseManifestItem{TargetID: e.TargetID, Kind: e.Kind, Path: e.Path, Version: e.Version, Digest: e.Digest, Source: e.Source})
	}
	configDigest, err := digestJSON(sortedManifestConfigItems(items))
	return items, configDigest, err
}

func pluginEntryIDs(entries []artifactLockEntry) []uint {
	var ids []uint
	for _, e := range entries {
		if e.PluginEntryID != 0 {
			ids = append(ids, e.PluginEntryID)
		}
	}
	return ids
}
