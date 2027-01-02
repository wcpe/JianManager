package gitops

import (
	"context"
	"strconv"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
)

// ResolveContent 只为实例配置清单解析正文。拓扑声明、控制面元数据和未接管的路径均不可下发。
func (s *ManifestService) ResolveContent(ctx context.Context, manifestID string, targetID uint, path string) ([]byte, error) {
	return s.resolveContent(ctx, manifestID, targetID, path, nil)
}

// JarTransition 只接受本次审批绑定的身份和一次受控停服，不把原快照改成新进程。
type JarTransition struct {
	Identity string
	Revision uint64
}

// RuntimeIdentity 保留节点、目录、启动参数、平台和角色，仅去掉受控启停会改变的运行字段。
func RuntimeIdentity(i model.Instance) string {
	i.LifecycleRevision = 0
	i.PID = 0
	i.StartedAt = nil
	i.Status = ""
	return topologySnapshot(i)
}

// ResolveStoppedJarContent 在控制面已核准安全停服后，从同一份冻结 Git 清单复核原文。
func (s *ManifestService) ResolveStoppedJarContent(ctx context.Context, manifestID string, targetID uint, path string, transition JarTransition) ([]byte, error) {
	return s.resolveContent(ctx, manifestID, targetID, path, &transition)
}

func (s *ManifestService) resolveContent(ctx context.Context, manifestID string, targetID uint, path string, transition *JarTransition) ([]byte, error) {
	if s == nil || s.db == nil || s.remote == nil {
		return nil, ErrSourceUnavailable
	}
	id, err := strconv.ParseUint(manifestID, 10, 64)
	if err != nil || id == 0 || targetID == 0 || !gitopsconfig.SamplePath(path) || IsTopologyPath(path) {
		return nil, ErrInvalidRequest
	}
	db := s.db.WithContext(ctx)
	m, err := s.Get(ctx, uint(id))
	if err != nil || m.State != ManifestStateVerified || !strings.HasPrefix(m.ArtifactLockID, instanceConfigLockPrefix) {
		return nil, ErrManifestImmutable
	}
	var snaps []model.ReleaseManifestTargetSnapshot
	if err := db.Where("manifest_id = ?", m.ID).Find(&snaps).Error; err != nil {
		return nil, err
	}
	items, err := s.frozenItems(ctx, *m, snaps)
	if err != nil {
		return nil, err
	}
	var target model.ReleaseManifestTargetSnapshot
	for _, snap := range snaps {
		if snap.TargetID == targetID {
			target = snap
		}
	}
	var digest string
	for _, item := range items {
		if item.TargetID == targetID && item.Path == path {
			if item.Source != "git" || item.Kind != "config" || item.Version != m.SourceCommit || item.SecretReference != "" || digest != "" {
				return nil, ErrInputChanged
			}
			digest = item.Digest
		}
	}
	if target.TargetID == 0 || !manifestDigestPattern.MatchString(digest) {
		return nil, ErrTargetUnsupported
	}
	var src model.GitOpsSource
	if err := db.First(&src, singletonID).Error; err != nil {
		return nil, ErrSourceUnavailable
	}
	if !src.Enabled || src.Revision != m.Revision || src.Commit != m.SourceCommit || src.Tree != m.SourceTree {
		return nil, ErrInputChanged
	}
	var row model.GitOpsManagedFile
	if err := db.Where("instance_id = ? AND environment = ? AND path = ?", targetID, m.Environment, path).First(&row).Error; err != nil {
		return nil, ErrInputChanged
	}
	if row.SourceID != src.ID || row.BindingRevision != m.Revision || row.SourceCommit != m.SourceCommit || row.SourceTree != m.SourceTree || row.ExpectedHash != digest {
		return nil, ErrInputChanged
	}
	binding, err := instanceBinding(db, targetID, false)
	if err != nil || !binding.matchesEnvironment(m.Environment) || (binding.Role == model.InstanceRoleProxy) != (path == gitopsconfig.Velocity) || row.RepoPath != binding.root(m.Environment)+"files/"+path {
		return nil, ErrTargetUnsupported
	}
	files, err := s.remote.ReadRemoteFiles(ctx, src, m.SourceCommit, m.SourceTree, func(name string) bool { return name == row.RepoPath })
	if err != nil {
		return nil, ErrSourceUnavailable
	}
	body, ok := files[row.RepoPath]
	if !ok || ManifestDigest([]byte(body)) != digest || validateImportText(body) != nil {
		return nil, ErrInputChanged
	}
	var inst model.Instance
	if db.First(&inst, targetID).Error != nil {
		return nil, ErrInputChanged
	}
	if transition != nil {
		if m.Environment != "test" || !target.Authorized || !target.Online || target.Status != string(model.InstanceStatusRunning) ||
			target.InstanceRevision != transition.Revision || inst.Status != model.InstanceStatusStopped || inst.PID != 0 ||
			inst.LifecycleRevision != transition.Revision+1 || RuntimeIdentity(inst) != transition.Identity {
			return nil, ErrInputChanged
		}
	} else if !TargetMatches(m.ArtifactLockID, inst, target) {
		return nil, ErrInputChanged
	}
	return []byte(body), nil
}
