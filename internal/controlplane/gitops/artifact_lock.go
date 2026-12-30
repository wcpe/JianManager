package gitops

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// ErrForbidden 表示当前操作者未获全部目标实例的访问权限。
const ErrForbidden Code = "FORBIDDEN"

const (
	maxLockEntries = 256
	maxLockBytes   = 60 << 10
)

// ArtifactLockRequest 只接受目录登记和目标引用，不信任调用方提供的路径或摘要。
type ArtifactLockRequest struct {
	Entries []ArtifactLockInput `json:"entries"`
}

// ArtifactLockInput 指定单台实例所需的一个目录版本。
type ArtifactLockInput struct {
	TargetID  uint `json:"targetId"`
	VersionID uint `json:"versionId"`
}

// ArtifactLockResult 只返回可用于清单生成的引用和校验信息。
type ArtifactLockResult struct {
	ID         string `json:"id"`
	Digest     string `json:"digest"`
	EntryCount int    `json:"entryCount"`
}

// SetArtifactReader 在启动时注入按资产所在渠道实读并校验长度与摘要的函数。
func (s *ManifestService) SetArtifactReader(fn func(context.Context, model.Asset) error) {
	s.artifactReader = fn
}

type lockEnvelope struct {
	Schema  int                `json:"schema"`
	OwnerID uint               `json:"ownerId,omitempty"`
	Entries []catalogLockEntry `json:"entries"`
}

type catalogLockEntry struct {
	TargetID   uint            `json:"targetId"`
	Kind       model.AssetType `json:"kind"`
	Path       string          `json:"path"`
	PackageKey string          `json:"packageKey"`
	SourceKey  string          `json:"sourceKey"`
	Version    string          `json:"version"`
	Digest     string          `json:"digest"`
}

var (
	lockCatalogKey     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	lockCatalogVersion = regexp.MustCompile(`^[!-~]([ -~]{0,126}[!-~])?$`)
	reservedLockName   = regexp.MustCompile(`^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\.|$)`)
)

func catalogEntry(target uint, v model.ArtifactCatalogVersion) (catalogLockEntry, error) {
	version := string(v.Version)
	if !model.IsCatalogAssetType(v.Type) || !lockCatalogKey.MatchString(v.SourceKey) || !lockCatalogVersion.MatchString(version) ||
		v.VersionDigest != model.IdentityDigest(version) || !manifestDigestPattern.MatchString(v.SHA256) || v.AssetID == 0 {
		return catalogLockEntry{}, ErrMissingArtifactDigest
	}
	if !lockCatalogKey.MatchString(v.PackageKey) || reservedLockName.MatchString(v.PackageKey) || strings.HasSuffix(v.PackageKey, ".") {
		return catalogLockEntry{}, ErrInvalidRequest
	}
	path := "server.jar"
	if v.Type == model.AssetTypePlugin {
		path = "plugins/" + v.PackageKey + ".jar"
	}
	return catalogLockEntry{target, v.Type, path, v.PackageKey, v.SourceKey, version, v.SHA256}, nil
}

func canonicalLock(actor uint, entries []catalogLockEntry) (model.ReleaseArtifactLock, error) {
	// 同目标路径唯一，因而前三个排序键已经确定全序；其余目录坐标也按原文写入摘要。
	slices.SortFunc(entries, func(a, b catalogLockEntry) int {
		if a.TargetID < b.TargetID {
			return -1
		}
		if a.TargetID > b.TargetID {
			return 1
		}
		if a.Kind != b.Kind {
			return strings.Compare(string(a.Kind), string(b.Kind))
		}
		return strings.Compare(a.Path, b.Path)
	})
	for i, e := range entries {
		if i > 0 && entries[i-1].TargetID == e.TargetID && entries[i-1].Path == e.Path {
			return model.ReleaseArtifactLock{}, ErrInvalidRequest
		}
	}
	envelope := lockEnvelope{Schema: 2, Entries: entries}
	digest, err := digestJSON(envelope)
	if err != nil {
		return model.ReleaseArtifactLock{}, err
	}
	envelope.OwnerID = actor
	data, err := json.Marshal(envelope)
	if err != nil {
		return model.ReleaseArtifactLock{}, err
	}
	if len(data) > maxLockBytes {
		return model.ReleaseArtifactLock{}, ErrInvalidRequest
	}
	id := ManifestDigest([]byte(fmt.Sprintf("v2:%d:%s", actor, digest)))
	return model.ReleaseArtifactLock{ID: id, Digest: digest, Entries: string(data), Available: true}, nil
}

// CreateArtifactLock 先按登记读取实际内容，再短事务复查，重复请求也不能跳过校验。
func (s *ManifestService) CreateArtifactLock(ctx context.Context, actor uint, in ArtifactLockRequest) (ArtifactLockResult, bool, error) {
	if actor == 0 {
		return ArtifactLockResult{}, false, ErrSignature
	}
	if len(in.Entries) == 0 || len(in.Entries) > maxLockEntries {
		return ArtifactLockResult{}, false, ErrInvalidRequest
	}
	seen := make(map[ArtifactLockInput]bool)
	var ids, targets []uint
	for _, item := range in.Entries {
		if item.TargetID == 0 || item.VersionID == 0 || seen[item] {
			return ArtifactLockResult{}, false, ErrInvalidRequest
		}
		seen[item] = true
		ids = append(ids, item.VersionID)
		targets = append(targets, item.TargetID)
	}
	slices.Sort(targets)
	targets = slices.Compact(targets)
	if !lockTargetsAllowed(ctx, targets) {
		return ArtifactLockResult{}, false, ErrForbidden
	}
	db := s.db.WithContext(ctx)
	var prepared artifactSnapshot
	if err := db.Where("id IN ?", ids).Order("id").Find(&prepared.versions).Error; err != nil {
		return ArtifactLockResult{}, false, err
	}
	byID := make(map[uint]model.ArtifactCatalogVersion, len(prepared.versions))
	for _, v := range prepared.versions {
		byID[v.ID] = v
	}
	entries := make([]catalogLockEntry, 0, len(in.Entries))
	for _, item := range in.Entries {
		e, err := catalogEntry(item.TargetID, byID[item.VersionID])
		if err != nil {
			return ArtifactLockResult{}, false, err
		}
		entries = append(entries, e)
	}
	lock, err := canonicalLock(actor, entries)
	if err != nil {
		return ArtifactLockResult{}, false, err
	}
	prepared.lock = lock
	if err := s.readLockAssets(ctx, &prepared, targets); err != nil {
		return ArtifactLockResult{}, false, err
	}
	if !recheckArtifactAccess(ctx, targets) {
		return ArtifactLockResult{}, false, ErrInputChanged
	}
	var reused bool
	err = db.Transaction(func(tx *gorm.DB) error {
		// 以主键仲裁并发，插入先取得写锁，避免 SQLite 读事务升级时冲突。任何复查失败均回滚。
		if err := tx.Create(&lock).Error; err != nil {
			if !isUniqueViolation(err) && !errors.Is(err, gorm.ErrDuplicatedKey) {
				return err
			}
			reused = true
		}
		return prepared.recheck(tx)
	})
	if err != nil {
		return ArtifactLockResult{}, false, err
	}
	return ArtifactLockResult{lock.ID, lock.Digest, len(entries)}, reused, nil
}

type artifactRecheckKey struct{}

// WithArtifactLockRecheck 由装配层注入慢读后的身份复查，不替代原有逐目标权限范围。
func WithArtifactLockRecheck(ctx context.Context, check func() bool) context.Context {
	return context.WithValue(ctx, artifactRecheckKey{}, check)
}

// 权限回调可能查询外层数据库，必须在开启短事务之前调用，以免占用池中唯一连接后自锁。
func recheckArtifactAccess(ctx context.Context, ids []uint) bool {
	check, _ := ctx.Value(artifactRecheckKey{}).(func() bool)
	return (check == nil || check()) && lockTargetsAllowed(ctx, ids)
}

func lockTargetsAllowed(ctx context.Context, ids []uint) bool {
	for _, id := range ids {
		if !manifestTargetAllowed(ctx, id) {
			return false
		}
	}
	return true
}

// prepareManifestLock 的冻结摘要仅由已存在的清单提供。配置锁与制品目录锁按用途分开校验。
func (s *ManifestService) prepareManifestLock(ctx context.Context, actor uint, id string, targets []uint, frozen *string) (*artifactSnapshot, error) {
	lock, err := s.artifactLock(ctx, id)
	if err != nil {
		return nil, err
	}
	if lock.ID != id {
		return nil, ErrMissingArtifactDigest
	}
	p := &artifactSnapshot{lock: lock}
	if strings.HasPrefix(strings.TrimSpace(lock.Entries), "[") {
		items, err := parseArtifactLock(lock)
		if err != nil {
			return nil, err
		}
		digest, err := digestJSON(items)
		if err != nil || !strings.EqualFold(strings.TrimSpace(lock.Digest), digest) || (frozen != nil && digest != *frozen) {
			return nil, ErrMissingArtifactDigest
		}
		if frozen == nil {
			for _, item := range items {
				if artifactLockEntryRequiresCatalog(item) || (item.Kind != "config" && !(IsTopologyLock(id) && item.Kind == "instance_identity")) {
					return nil, ErrMissingArtifactDigest
				}
			}
		}
		p.items, p.legacy = items, true
		p.versions, err = resolveLegacyVersions(s.db.WithContext(ctx), items, false)
		if err != nil {
			return nil, err
		}
		if len(p.versions) > 0 {
			if err := s.readLockAssets(ctx, p, targets); err != nil {
				return nil, err
			}
		}
		return p, nil
	}
	var envelope lockEnvelope
	if len(lock.Entries) > maxLockBytes || json.Unmarshal([]byte(lock.Entries), &envelope) != nil || envelope.Schema != 2 || envelope.OwnerID != actor ||
		len(envelope.Entries) == 0 || len(envelope.Entries) > maxLockEntries {
		return nil, ErrMissingArtifactDigest
	}
	canonical, err := canonicalLock(actor, envelope.Entries)
	if err != nil || canonical.ID != lock.ID || canonical.Entries != lock.Entries || canonical.Digest != lock.Digest || (frozen != nil && canonical.Digest != *frozen) {
		return nil, ErrMissingArtifactDigest
	}
	var ids []uint
	for _, e := range envelope.Entries {
		ids = append(ids, e.TargetID)
	}
	ids = slices.Compact(ids)
	want := slices.Clone(targets)
	slices.Sort(want)
	if ids[0] == 0 || !slices.Equal(ids, want) {
		return nil, ErrTargetUnsupported
	}
	p.versions, err = resolveLockVersions(s.db.WithContext(ctx), envelope.Entries)
	if err != nil {
		return nil, err
	}
	if err := s.readLockAssets(ctx, p, targets); err != nil {
		return nil, err
	}
	for _, e := range envelope.Entries {
		p.items = append(p.items, artifactLockEntry{TargetID: e.TargetID, Kind: string(e.Kind), Path: e.Path, Version: e.Version, Digest: e.Digest, Source: "catalog"})
	}
	return p, nil
}

// 批量走目录唯一索引，再用逐字节比较复核原文、类型、派生路径和摘要，不依赖数据库排序规则。
func resolveLockVersions(db *gorm.DB, entries []catalogLockEntry) ([]model.ArtifactCatalogVersion, error) {
	wanted := make(map[catalogLockEntry]bool)
	var keys [][]any
	for _, e := range entries {
		e.TargetID = 0
		if wanted[e] {
			continue
		}
		wanted[e] = true
		keys = append(keys, []any{e.Kind, e.PackageKey, e.SourceKey, model.IdentityDigest(e.Version)})
	}
	var versions []model.ArtifactCatalogVersion
	for batch := range slices.Chunk(keys, 128) {
		var found []model.ArtifactCatalogVersion
		if err := db.Where("(type, package_key, source_key, version_digest) IN ?", batch).Find(&found).Error; err != nil {
			return nil, err
		}
		for _, v := range found {
			e, err := catalogEntry(0, v)
			if err != nil || !wanted[e] {
				return nil, ErrMissingArtifactDigest
			}
			delete(wanted, e)
			versions = append(versions, v)
		}
	}
	if len(wanted) != 0 {
		return nil, ErrMissingArtifactDigest
	}
	slices.SortFunc(versions, func(a, b model.ArtifactCatalogVersion) int { return cmp.Compare(a.ID, b.ID) })
	return versions, nil
}

// 旧数组没有包键和来源键，不能靠第一条同摘要资产猜测。只接受精确版本和已知类型唯一指向的登记；
// 事务内按相同条件重新解析，防止实读期间出现同内容的第二个来源。
func resolveLegacyVersions(db *gorm.DB, items []artifactLockEntry, locked bool) ([]model.ArtifactCatalogVersion, error) {
	type identity struct {
		kind            model.AssetType
		version, digest string
	}
	wanted := make(map[identity]bool)
	candidates := make(map[identity]bool)
	for _, item := range items {
		if !artifactLockEntryRequiresCatalog(item) {
			continue
		}
		if !lockCatalogVersion.MatchString(item.Version) {
			return nil, ErrMissingArtifactDigest
		}
		key := identity{model.AssetType(item.Kind), item.Version, item.Digest}
		if model.IsCatalogAssetType(key.kind) {
			candidates[key] = true
		} else {
			key.kind = ""
			candidates[identity{model.AssetTypeCore, item.Version, item.Digest}] = true
			candidates[identity{model.AssetTypePlugin, item.Version, item.Digest}] = true
		}
		wanted[key] = true
	}
	var keys [][]any
	for key := range candidates {
		keys = append(keys, []any{key.kind, key.digest, model.IdentityDigest(key.version)})
	}
	var versions []model.ArtifactCatalogVersion
	matched := make(map[identity]int)
	for batch := range slices.Chunk(keys, 128) {
		var rows []model.ArtifactCatalogVersion
		query := db.Where("(type, sha256, version_digest) IN ?", batch).Order("id").Limit(len(batch) + 1)
		if locked {
			query = query.Clauses(clause.Locking{Strength: "SHARE"})
		}
		if err := query.Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) > len(batch) {
			return nil, ErrMissingArtifactDigest
		}
		for _, v := range rows {
			key := identity{v.Type, string(v.Version), v.SHA256}
			if !candidates[key] || v.VersionDigest != model.IdentityDigest(key.version) || v.AssetID == 0 {
				return nil, ErrMissingArtifactDigest
			}
			matched[key]++
			key.kind = ""
			matched[key]++
			versions = append(versions, v)
		}
	}
	for key := range wanted {
		if matched[key] != 1 {
			return nil, ErrMissingArtifactDigest
		}
	}
	slices.SortFunc(versions, func(a, b model.ArtifactCatalogVersion) int { return cmp.Compare(a.ID, b.ID) })
	return versions, nil
}

type artifactSnapshot struct {
	legacy   bool
	channels []model.ArtifactStorageChannel
	items    []artifactLockEntry
	lock     model.ReleaseArtifactLock
	versions []model.ArtifactCatalogVersion
	assets   []model.Asset
	targets  []model.Instance
}

func lockTargets(db *gorm.DB, ids []uint, targets *[]model.Instance) error {
	return db.Select("id", "uuid", "node_id", "type", "role", "kind", "process_type", "status", "updated_at").Where("id IN ?", ids).Order("id").Find(targets).Error
}

func lockAssets(db *gorm.DB, versions []model.ArtifactCatalogVersion, assets *[]model.Asset) error {
	ids := make([]uint, 0, len(versions))
	for _, v := range versions {
		ids = append(ids, v.AssetID)
	}
	return db.Select("id", "type", "sha256", "size", "rel_path", "storage_backend", "storage_state", "storage_channel_id").Where("id IN ?", ids).Order("id").Find(assets).Error
}

// 渠道允许原位改桶或端点。只在校验期间持有定位字段，不读密文，也不把存储位置写入锁。
func lockChannels(db *gorm.DB, assets []model.Asset, channels *[]model.ArtifactStorageChannel) error {
	var ids []uint
	for _, asset := range assets {
		if asset.StorageBackend == model.AssetBackendS3 {
			ids = append(ids, asset.StorageChannelID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if err := db.Select("id", "type", "endpoint", "bucket", "region", "prefix", "use_ssl").Where("id IN ?", ids).Order("id").Find(channels).Error; err != nil {
		return err
	}
	if len(*channels) != len(ids) {
		return ErrMissingArtifactDigest
	}
	for _, channel := range *channels {
		if channel.Type != model.ArtifactStorageS3 || channel.Endpoint == "" || channel.Bucket == "" {
			return ErrMissingArtifactDigest
		}
	}
	return nil
}

func (s *ManifestService) readLockAssets(ctx context.Context, p *artifactSnapshot, targets []uint) error {
	db := s.db.WithContext(ctx)
	if err := lockTargets(db, targets, &p.targets); err != nil {
		return err
	}
	if len(p.targets) != len(targets) {
		return ErrTargetUnsupported
	}
	for _, target := range p.targets {
		if !model.ValidInstanceType(target.Type) || !model.ValidInstanceRole(target.Role) {
			return ErrTargetUnsupported
		}
	}
	if s.artifactReader == nil {
		return ErrMissingArtifactDigest
	}
	if err := lockAssets(db, p.versions, &p.assets); err != nil {
		return err
	}
	byID := make(map[uint]model.Asset, len(p.assets))
	for _, a := range p.assets {
		if !artifactAssetAvailable(a) || (a.StorageBackend == model.AssetBackendLocal && (a.StorageState != model.AssetStorageHot || a.StorageChannelID != 0)) {
			return ErrMissingArtifactDigest
		}
		byID[a.ID] = a
	}
	for _, v := range p.versions {
		a := byID[v.AssetID]
		if a.Type != v.Type || a.SHA256 != v.SHA256 {
			return ErrMissingArtifactDigest
		}
	}
	if err := lockChannels(db, p.assets, &p.channels); err != nil {
		return err
	}
	for _, a := range p.assets {
		if err := s.artifactReader(ctx, a); err != nil {
			return ErrMissingArtifactDigest
		}
	}
	return nil
}

// 重试和复核使用已冻结的目标行，不能仅凭清单头部的摘要推断所有行仍在。
func recheckManifestTargets(tx *gorm.DB, manifestID uint, ids []uint) error {
	var actual []uint
	if err := tx.Model(&model.ReleaseManifestTargetSnapshot{}).Clauses(clause.Locking{Strength: "SHARE"}).Where("manifest_id = ?", manifestID).Order("target_id").Pluck("target_id", &actual).Error; err != nil {
		return err
	}
	want := slices.Clone(ids)
	slices.Sort(want)
	if !slices.Equal(actual, want) {
		return ErrInputChanged
	}
	return nil
}

func (p *artifactSnapshot) recheck(tx *gorm.DB) error {
	update := clause.Locking{Strength: "UPDATE"}
	var lock model.ReleaseArtifactLock
	// 唯一键冲突的事务已持有共享锁，复用时不升级独占锁，避免并发重试互相等待。
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ?", p.lock.ID).Take(&lock).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrInputChanged
		}
		return err
	}
	if lock.ID != p.lock.ID || !lock.Available || lock.Digest != p.lock.Digest || lock.Entries != p.lock.Entries {
		return ErrInputChanged
	}
	if p.legacy && len(p.versions) == 0 {
		// 只有配置的旧锁没有制品绑定。
		return nil
	}
	var ids []uint
	for _, target := range p.targets {
		ids = append(ids, target.ID)
	}
	var targets []model.Instance
	if err := lockTargets(tx.Clauses(update), ids, &targets); err != nil {
		return err
	}
	if !slices.Equal(targets, p.targets) {
		return ErrInputChanged
	}
	var versions []model.ArtifactCatalogVersion
	if p.legacy {
		var err error
		versions, err = resolveLegacyVersions(tx, p.items, true)
		if errors.Is(err, ErrMissingArtifactDigest) {
			return ErrInputChanged
		}
		if err != nil {
			return err
		}
	} else {
		ids = ids[:0]
		for _, v := range p.versions {
			ids = append(ids, v.ID)
		}
		if err := tx.Clauses(update).Where("id IN ?", ids).Order("id").Find(&versions).Error; err != nil {
			return err
		}
	}
	if !slices.Equal(versions, p.versions) {
		return ErrInputChanged
	}
	var assets []model.Asset
	if err := lockAssets(tx.Clauses(update), versions, &assets); err != nil {
		return err
	}
	if !slices.Equal(assets, p.assets) {
		return ErrInputChanged
	}
	var channels []model.ArtifactStorageChannel
	if err := lockChannels(tx.Clauses(clause.Locking{Strength: "SHARE"}), assets, &channels); err != nil {
		if errors.Is(err, ErrMissingArtifactDigest) {
			return ErrInputChanged
		}
		return err
	}
	if !slices.Equal(channels, p.channels) {
		return ErrInputChanged
	}
	return nil
}
