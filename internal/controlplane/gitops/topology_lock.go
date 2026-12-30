package gitops

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const topologyLockPrefix = "topology-config-"

// TopologyLockRequest 只接受已同步的 Git 修订和受管实例，摘要由服务端从固定提交生成。
type TopologyLockRequest struct {
	SourceCommit     string `json:"sourceCommit"`
	Environment      string `json:"environment"`
	TargetIDs        []uint `json:"targetIds"`
	ExpectedRevision uint64 `json:"expectedRevision"`
}

// CreateTopologyLock 为不交付二进制的拓扑发布生成实例配置锁。制品目录和其他类型的制品锁保持原有校验。
func (s *ManifestService) CreateTopologyLock(ctx context.Context, in TopologyLockRequest) (string, error) {
	if s.remote == nil || in.ExpectedRevision == 0 || !manifestObjectPattern.MatchString(in.SourceCommit) || in.Environment == "" || strings.ContainsAny(in.Environment, "/\\") || len(in.TargetIDs) == 0 || len(in.TargetIDs) > 256 {
		return "", ErrInvalidRequest
	}
	for _, id := range in.TargetIDs {
		if !manifestTargetAllowed(ctx, id) {
			return "", ErrTargetUnsupported
		}
	}
	var src model.GitOpsSource
	if err := s.db.WithContext(ctx).First(&src, singletonID).Error; err != nil || !src.Enabled {
		return "", ErrSourceUnavailable
	}
	if src.Revision != in.ExpectedRevision || src.Commit != in.SourceCommit {
		return "", ErrInputChanged
	}
	prefix := "environments/" + in.Environment + "/"
	files, err := s.remote.ReadRemoteFiles(ctx, src, src.Commit, src.Tree, func(p string) bool {
		return p == prefix+"base/entry.yaml" || strings.HasPrefix(p, prefix) && (IsTopologyPath(p) || strings.HasPrefix(p, prefix+"instances/") && strings.HasSuffix(p, "/instance.yaml"))
	})
	if err != nil {
		return "", ErrSourceUnavailable
	}
	lock, err := s.topologyLock(ctx, in, files)
	if err != nil {
		return "", err
	}
	if err = s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&lock).Error; err != nil {
		return "", err
	}
	current, err := s.artifactLock(ctx, lock.ID)
	if err != nil || current.Digest != lock.Digest || current.Entries != lock.Entries {
		return "", ErrMissingArtifactDigest
	}
	return lock.ID, nil
}

func (s *ManifestService) topologyLock(ctx context.Context, in TopologyLockRequest, files map[string]string) (model.ReleaseArtifactLock, error) {
	var empty model.ReleaseArtifactLock
	declaration, item, err := topologyFromFiles(files, in.Environment)
	if err != nil {
		return empty, err
	}
	if item.Kind == "" {
		return empty, ErrTopologyMissing
	}
	if err := validateTopologyLobby(declaration, files); err != nil {
		return empty, err
	}
	var instances []model.Instance
	if err = s.db.WithContext(ctx).Where("id IN ?", in.TargetIDs).Order("id ASC").Find(&instances).Error; err != nil {
		return empty, err
	}
	if len(instances) != len(in.TargetIDs) || len(instances) == 0 {
		return empty, ErrTargetUnsupported
	}
	selectedNames := make(map[string]bool, len(instances))
	for _, inst := range instances {
		selectedNames[inst.Name] = true
	}
	if len(declaration.Spec.Servers) != len(selectedNames) {
		return empty, ErrTargetUnsupported
	}
	for _, server := range declaration.Spec.Servers {
		if !selectedNames[server.InstanceRef] {
			return empty, ErrTargetUnsupported
		}
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	var items []model.ReleaseManifestItem
	var entries []artifactLockEntry
	for _, inst := range instances {
		path := "environments/" + in.Environment + "/instances/" + inst.Name + "/instance.yaml"
		body, ok := files[path]
		if !ok || names[inst.Name] || strings.ContainsAny(inst.Name, "/\\") {
			return empty, ErrTargetUnsupported
		}
		var file topologyInstance
		dec := yaml.NewDecoder(strings.NewReader(body))
		if dec.Decode(&file) != nil || dec.Decode(new(any)) != io.EOF || file.APIVersion != "jianmanager.io/v1alpha1" || file.Kind != "MinecraftInstance" ||
			file.Metadata.ID != inst.Name || file.Metadata.Environment != in.Environment || file.Metadata.Namespace != in.Environment || file.Spec.Beacon.Namespace != in.Environment ||
			file.Metadata.Role != string(inst.Role) || strings.TrimSpace(file.Spec.Beacon.ServerID) == "" || ids[file.Spec.Beacon.ServerID] {
			return empty, ErrTopologyInvalid
		}
		ids[file.Spec.Beacon.ServerID] = true
		names[inst.Name] = true
		digest := ManifestDigest([]byte(body))
		entries = append(entries, artifactLockEntry{TargetID: inst.ID, Kind: "instance_identity", Path: path, Digest: digest, Version: in.SourceCommit, Source: "git"})
		items = append(items, model.ReleaseManifestItem{TargetID: inst.ID, Kind: "config", Path: path, Digest: digest, Source: "git"})
	}
	if err := validateTopologyInstances(declaration, files, items); err != nil {
		return empty, err
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return empty, err
	}
	digest := ManifestDigest(data)
	return model.ReleaseArtifactLock{ID: topologyLockPrefix + digest, Digest: digest, Entries: string(data), Available: true}, nil
}

// 配额采样、健康上报也会修改 UpdatedAt。拓扑冻结身份、进程生命周期和实际启动配置，忽略观测值。
func topologySnapshot(i model.Instance) string {
	d, _ := digestJSON([]any{
		i.ID, i.UUID, i.NodeID, i.Name, i.Kind, i.Role, i.Type, i.ProcessType, i.ServerPort, i.WorkDir, i.WorkDirInPlace,
		i.LifecycleRevision, i.Status, i.PID, i.StartedAt, i.StartCommand, i.JDKID, i.JavaMajorVersion, i.LaunchSpec,
		i.ProvisionSpec, i.Image, i.ContainerID, i.EnvVars, i.CPULimit, i.MemLimitMB, i.DiskLimitMB, i.AutoRestart, i.AutoStart, i.Tags,
	})
	return d
}

// TargetMatches 兼容既有发布快照。新配置锁还要校验不可伪造的实例内容摘要。
func TargetMatches(lockID string, i model.Instance, snap model.ReleaseManifestTargetSnapshot) bool {
	if !strings.HasPrefix(lockID, topologyLockPrefix) && !strings.HasPrefix(lockID, instanceConfigLockPrefix) {
		return uint64(i.UpdatedAt.UnixNano()) == snap.InstanceRevision
	}
	return snap.TargetID == i.ID && snap.InstanceRevision == i.LifecycleRevision && snap.SnapshotDigest == topologySnapshot(i) &&
		snap.Status == string(i.Status) && snap.Online && snap.Authorized
}

func (s *ManifestService) checkTopologyLock(ctx context.Context, in ManifestCreateRequest, files map[string]string, entries []artifactLockEntry) error {
	if !strings.HasPrefix(in.ArtifactLockID, topologyLockPrefix) {
		return nil
	}
	want, err := s.topologyLock(ctx, TopologyLockRequest{SourceCommit: in.SourceCommit, Environment: in.Environment, TargetIDs: in.TargetIDs}, files)
	if err != nil {
		return err
	}
	if want.ID != in.ArtifactLockID {
		return ErrInputChanged
	}
	actual, err := parseArtifactLock(want)
	if err != nil || !slices.Equal(actual, entries) {
		return ErrInputChanged
	}
	return nil
}

// IsTopologyLock 区分冻结了整个拓扑的配置锁和仅用于文件交付的实例锁。
func IsTopologyLock(id string) bool {
	d, ok := strings.CutPrefix(id, topologyLockPrefix)
	return ok && manifestDigestPattern.MatchString(d)
}
