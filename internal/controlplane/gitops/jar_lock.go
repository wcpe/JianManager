package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

// JarOption 仅展示当前清单目标可选的单插件制品锁。不返回资产渠道和存储位置。
type JarOption struct {
	JarLockID     string `json:"jarLockId"`
	JarLockDigest string `json:"jarLockDigest"`
	Plugin        string `json:"plugin"`
	Version       string `json:"version"`
	SHA256        string `json:"sha256"`
	TargetID      uint   `json:"targetId"`
}

var jarFilename = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,126})\.jar$`)

// VerifyJarLock 供已完成目标授权的交付及回退流程调用。先实读存储，再在短事务中
// 核对目录、资产及节点绑定。只接收申请人冻结的单目标、单插件目录锁。
func (s *ManifestService) VerifyJarLock(ctx context.Context, actor, target uint, id, digest string) (model.ArtifactCatalogVersion, error) {
	var empty model.ArtifactCatalogVersion
	if actor == 0 || target == 0 || !manifestDigestPattern.MatchString(id) || !manifestDigestPattern.MatchString(digest) {
		return empty, ErrArtifactUnavailable
	}
	snapshot, err := s.prepareManifestLock(ctx, actor, id, []uint{target}, &digest)
	if err != nil || snapshot.legacy || len(snapshot.versions) != 1 || len(snapshot.items) != 1 || snapshot.versions[0].Type != model.AssetTypePlugin {
		return empty, ErrArtifactUnavailable
	}
	if err = s.db.WithContext(ctx).Transaction(snapshot.recheck); err != nil {
		return empty, ErrArtifactUnavailable
	}
	return snapshot.versions[0], nil
}

// jarOption 预览只查元数据。任一字段不完整或不一致时不展示，交付时仍须核验实际字节。
func jarOption(db *gorm.DB, actor, target uint, lock model.ReleaseArtifactLock) (JarOption, error) {
	var empty JarOption
	var envelope lockEnvelope
	if !lock.Available || len(lock.Entries) > maxLockBytes || json.Unmarshal([]byte(lock.Entries), &envelope) != nil ||
		envelope.Schema != 2 || envelope.OwnerID != actor || len(envelope.Entries) != 1 ||
		envelope.Entries[0].TargetID != target || envelope.Entries[0].Kind != model.AssetTypePlugin {
		return empty, ErrArtifactUnavailable
	}
	canonical, err := canonicalLock(actor, envelope.Entries)
	if err != nil || canonical.Entries != lock.Entries || canonical.ID != lock.ID || canonical.Digest != lock.Digest {
		return empty, ErrArtifactUnavailable
	}
	versions, err := resolveLockVersions(db, envelope.Entries)
	if err != nil || len(versions) != 1 {
		return empty, ErrArtifactUnavailable
	}
	v := versions[0]
	var a model.Asset
	if db.First(&a, v.AssetID).Error != nil || !artifactAssetAvailable(a) || a.Type != v.Type || a.SHA256 != v.SHA256 ||
		(a.StorageBackend == model.AssetBackendLocal && (a.StorageState != model.AssetStorageHot || a.StorageChannelID != 0)) {
		return empty, ErrArtifactUnavailable
	}
	name := jarFilename.FindStringSubmatch(a.Filename)
	if name == nil || strings.HasSuffix(name[1], ".") || reservedLockName.MatchString(strings.ToLower(name[1])) {
		return empty, ErrArtifactUnavailable
	}
	return JarOption{JarLockID: lock.ID, JarLockDigest: lock.Digest, Plugin: name[1], Version: string(v.Version), SHA256: v.SHA256, TargetID: target}, nil
}

func jarScope(m model.ReleaseManifest, ids []uint) bool {
	return len(ids) == 1 && ids[0] != 0 && m.Environment == "test" && m.State == ManifestStateVerified &&
		strings.HasPrefix(m.ArtifactLockID, instanceConfigLockPrefix) && !strings.HasPrefix(m.ArtifactLockID, pluginLockPrefix)
}

// JarOptions 在读取历史清单时不向浏览器提供其他操作者或其他实例的制品。
func (s *ManifestService) JarOptions(ctx context.Context, actor, manifestID uint) ([]JarOption, error) {
	m, snaps, err := s.visibleManifest(ctx, actor, manifestID)
	if err != nil {
		return nil, err
	}
	result := []JarOption{}
	if len(snaps) != 1 || !jarScope(*m, []uint{snaps[0].TargetID}) {
		return result, nil
	}
	target := snaps[0].TargetID
	if _, err = s.replaySelection(ctx, *m, []uint{target}); err != nil {
		return nil, err
	}
	db := s.db.WithContext(ctx)
	var locks []model.ReleaseArtifactLock
	// V2 目录锁使用规范编码，先按 owner/target 前缀缩小范围，再核验完整内容。
	prefix := fmt.Sprintf(`{"schema":2,"ownerId":%d,"entries":[{"targetId":%d,"kind":"plugin",%%`, actor, target)
	if err = db.Where("available = ? AND entries LIKE ?", true, prefix).Order("created_at DESC,id DESC").Find(&locks).Error; err != nil {
		return nil, err
	}
	for _, lock := range locks {
		option, err := jarOption(db, actor, target, lock)
		if err == nil {
			result = append(result, option)
		}
	}
	if !recheckArtifactAccess(ctx, []uint{target}) {
		return nil, ErrForbidden
	}
	return result, nil
}
