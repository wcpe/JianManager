package gitops

import (
	"context"
	"io"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

func releaseDigest(m model.ReleaseManifest, items []model.ReleaseManifestItem) (string, error) {
	views := make([]ManifestItemView, len(items))
	for i, item := range items {
		views[i] = ManifestItemView{TargetID: item.TargetID, Kind: item.Kind, Path: item.Path, Version: item.Version, Digest: item.Digest, SecretReference: item.SecretReference, Source: item.Source}
	}
	var revision uint64
	if manifestDigestPattern.MatchString(m.ArtifactLockID) {
		revision = m.Revision
	}
	canonical, err := canonicalManifestJSON(revision, m.SourceCommit, m.SourceTree, m.Environment, m.ConfigDigest, m.ArtifactLockDigest, m.TargetSnapshotDigest, views)
	if err != nil {
		return "", err
	}
	return ManifestDigest(canonical), nil
}

// 审批和应用前都重新计算持久化条目与目标快照的摘要，防止删改条目绕过校验。
func (s *ManifestService) frozenItems(ctx context.Context, m model.ReleaseManifest, snaps []model.ReleaseManifestTargetSnapshot) ([]model.ReleaseManifestItem, error) {
	if digest, err := snapshotDigest(snaps); err != nil || digest != m.TargetSnapshotDigest {
		return nil, ErrInputChanged
	}
	var items []model.ReleaseManifestItem
	if err := s.db.WithContext(ctx).Where("manifest_id = ?", m.ID).Order("id ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	if digest, err := releaseDigest(m, items); err != nil || digest != m.Digest {
		return nil, ErrInputChanged
	}
	return items, nil
}

// LoadTopology 只读取已验证、仍有权查看的发布清单。允许分支前进，但仓库绑定、提交和树必须保持冻结。
func (s *ManifestService) LoadTopology(ctx context.Context, actor, id uint) (topology.Manifest, error) {
	var zero topology.Manifest
	m, snaps, err := s.visibleManifest(ctx, actor, id)
	if err != nil {
		return zero, err
	}
	if m.State != ManifestStateVerified {
		return zero, ErrManifestImmutable
	}
	items, err := s.frozenItems(ctx, *m, snaps)
	if err != nil {
		return zero, err
	}
	var expected model.ReleaseManifestItem
	for _, item := range items {
		if item.Kind != BeaconTopologyKind && !IsTopologyPath(item.Path) {
			continue
		}
		if expected.Kind != "" || item.Kind != BeaconTopologyKind || !IsTopologyPath(item.Path) || item.TargetID != 0 || item.Source != "git" || item.SecretReference != "" || item.Version != "" {
			return zero, ErrTopologyInvalid
		}
		expected = item
	}
	if expected.Kind == "" {
		return zero, ErrTopologyMissing
	}
	var src model.GitOpsSource
	if s.remote == nil || s.db.WithContext(ctx).First(&src, singletonID).Error != nil || !src.Enabled {
		return zero, ErrSourceUnavailable
	}
	if src.Revision != m.Revision {
		return zero, ErrInputChanged
	}
	prefix := "environments/" + m.Environment + "/"
	files, err := s.remote.ReadRemoteFiles(ctx, src, m.SourceCommit, m.SourceTree, func(name string) bool {
		return name == prefix+"base/entry.yaml" || strings.HasPrefix(name, prefix) && (IsTopologyPath(name) ||
			strings.HasPrefix(name, prefix+"instances/") && strings.HasSuffix(name, "/instance.yaml"))
	})
	if err != nil {
		return zero, ErrSourceUnavailable
	}
	declaration, actual, err := topologyFromFiles(files, m.Environment)
	if err != nil {
		return zero, err
	}
	if actual.Path != expected.Path || actual.Digest != expected.Digest {
		return zero, ErrInputChanged
	}
	if strings.HasPrefix(m.ArtifactLockID, topologyLockPrefix) {
		lock, err := s.artifactLock(ctx, m.ArtifactLockID)
		if err != nil {
			return zero, err
		}
		entries, err := parseArtifactLock(lock)
		if err != nil || !lockMatches(lock, entries, m.ArtifactLockDigest) {
			return zero, ErrMissingArtifactDigest
		}
		input := ManifestCreateRequest{Environment: m.Environment, ArtifactLockID: m.ArtifactLockID, SourceCommit: m.SourceCommit}
		for _, target := range snaps {
			input.TargetIDs = append(input.TargetIDs, target.TargetID)
		}
		if err = s.checkTopologyLock(ctx, input, files, entries); err != nil {
			return zero, err
		}
	}
	if err := validateTopologyInstances(declaration, files, items); err != nil {
		return zero, err
	}
	// 远程读取期间权限可能撤回，清单也可能已被替代。
	current, targets, err := s.visibleManifest(ctx, actor, id)
	if err != nil {
		return zero, err
	}
	if current.State != ManifestStateVerified || current.Digest != m.Digest || current.Revision != m.Revision {
		return zero, ErrManifestImmutable
	}
	if _, err := s.frozenItems(ctx, *current, targets); err != nil {
		return zero, err
	}
	return declaration, nil
}

// 只投影身份字段。实例文件的其他部署参数不参与 Beacon 发布。
type topologyInstance struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string
	Metadata   struct {
		ID, Environment, Namespace, Role string
	}
	Spec struct {
		Beacon struct {
			Namespace string
			ServerID  string `yaml:"serverId"`
		}
	}
}

func validateTopologyInstances(declaration topology.Manifest, files map[string]string, items []model.ReleaseManifestItem) error {
	if len(declaration.Spec.Servers) == 0 {
		return nil
	}
	digests := make(map[string]string)
	for _, item := range items {
		// Identity entries come from the topology artifact lock. Config entries
		// for instance.yaml may be projected to runtime paths, so use the lock
		// path here to retain the frozen-source check.
		if item.Source == "git" && (item.Kind == "instance_identity" || item.Kind == "config") && strings.HasSuffix(item.Path, "/instance.yaml") {
			digests[item.Path] = item.Digest
		}
	}
	bindings := make(map[string]topology.InstanceBinding)
	for _, server := range declaration.Spec.Servers {
		name := "environments/" + declaration.Metadata.Environment + "/instances/" + server.InstanceRef + "/instance.yaml"
		text, ok := files[name]
		if !ok {
			return ErrTopologyInvalid
		}
		if expected := digests[name]; expected == "" || ManifestDigest([]byte(text)) != expected {
			return ErrInputChanged
		}
		var instance topologyInstance
		decoder := yaml.NewDecoder(strings.NewReader(text))
		if decoder.Decode(&instance) != nil || decoder.Decode(new(any)) != io.EOF ||
			instance.APIVersion != "jianmanager.io/v1alpha1" || instance.Kind != "MinecraftInstance" ||
			instance.Metadata.ID != server.InstanceRef || instance.Metadata.Environment != declaration.Metadata.Environment ||
			instance.Metadata.Namespace != declaration.Metadata.Namespace || instance.Spec.Beacon.Namespace != declaration.Metadata.Namespace {
			return ErrTopologyInvalid
		}
		bindings[server.InstanceRef] = topology.InstanceBinding{
			InstanceRef: instance.Metadata.ID, Role: instance.Metadata.Role,
			Namespace: instance.Spec.Beacon.Namespace, ServerID: instance.Spec.Beacon.ServerID,
		}
	}
	if err := declaration.ValidateBindings(bindings); err != nil {
		return ErrTopologyInvalid
	}
	return nil
}

// validateTopologyLobby 核对 Git 中已有的公共入口声明，保留未声明大厅引用的旧版本。
func validateTopologyLobby(m topology.Manifest, files map[string]string) error {
	var poolID uint
	members := map[string]bool{}
	proxies := map[string]bool{}
	for _, s := range m.Spec.Servers {
		if s.Kind == "proxy" {
			proxies[s.ServerID] = true
		}
		if s.LobbyClusterID == 0 {
			continue
		}
		if poolID != 0 && poolID != s.LobbyClusterID {
			return ErrTopologyInvalid
		}
		poolID = s.LobbyClusterID
		members[s.ServerID] = true
	}
	if poolID == 0 {
		return nil
	}
	var entry struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string
		Metadata   struct{ Namespace string }
		Spec       struct {
			LobbyClusterID uint `yaml:"lobbyClusterId"`
			Initial, Proxy string
			Members        []string
		}
	}
	decoder := yaml.NewDecoder(strings.NewReader(files["environments/"+m.Metadata.Environment+"/base/entry.yaml"]))
	if decoder.Decode(&entry) != nil || decoder.Decode(new(any)) != io.EOF || entry.APIVersion != "jianmanager.io/v1alpha1" || entry.Kind != "LobbyCluster" || entry.Metadata.Namespace != m.Metadata.Namespace || entry.Spec.LobbyClusterID != poolID ||
		!proxies[entry.Spec.Proxy] || !members[entry.Spec.Initial] || len(members) != len(entry.Spec.Members) {
		return ErrTopologyInvalid
	}
	for _, id := range entry.Spec.Members {
		if !members[id] {
			return ErrTopologyInvalid
		}
		delete(members, id)
	}
	return nil
}
