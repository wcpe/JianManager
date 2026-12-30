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
	if db.First(&inst, targetID).Error != nil || !TargetMatches(m.ArtifactLockID, inst, target) {
		return nil, ErrInputChanged
	}
	return []byte(body), nil
}
