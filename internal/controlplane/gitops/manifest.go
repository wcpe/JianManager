package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
)

const (
	ManifestStateCandidate  = "candidate"
	ManifestStateVerified   = "verified"
	ManifestStateSuperseded = "superseded"
	ManifestStateInvalid    = "invalid"
)

var (
	ErrManifestImmutable     Code = "MANIFEST_IMMUTABLE"
	ErrInputChanged          Code = "INPUT_CHANGED"
	ErrMissingArtifactDigest Code = "MISSING_ARTIFACT_DIGEST"
	ErrSecretUnavailable     Code = "SECRET_UNAVAILABLE"
	ErrTargetUnsupported     Code = "TARGET_UNSUPPORTED"
	ErrSourceUnavailable     Code = "SOURCE_UNAVAILABLE"
)

// ManifestCreateRequest 是清单生成的最小输入；正文和密钥均不接受客户端上传。
type ManifestCreateRequest struct {
	// ConfigScope 缺省仅发布基础配置。插件配置必须显式选择。
	ConfigScope      string `json:"configScope,omitempty"`
	PluginEntryIDs   []uint `json:"pluginEntryIds,omitempty"`
	SourceCommit     string `json:"sourceCommit"`
	Environment      string `json:"environment"`
	ArtifactLockID   string `json:"artifactLockId"`
	TargetIDs        []uint `json:"targetIds"`
	ExpectedRevision uint64 `json:"expectedRevision"`
	// SupersedesID 可选，表示本清单准备替代的旧清单；实际状态切换由 supersede 接口完成。
	SupersedesID uint `json:"supersedesId,omitempty"`
}

// ManifestItemView 是清单条目的安全响应视图。
type ManifestItemView struct {
	TargetID        uint   `json:"targetId"`
	Kind            string `json:"kind"`
	Path            string `json:"path"`
	Version         string `json:"version,omitempty"`
	Digest          string `json:"digest"`
	SecretReference string `json:"secretReference,omitempty"`
	Source          string `json:"source"`
}

type ManifestVerification struct {
	ManifestID uint             `json:"manifestId"`
	State      string           `json:"state"`
	Reasons    []ManifestReason `json:"reasons"`
	VerifiedAt time.Time        `json:"verifiedAt"`
}

type ManifestReason struct {
	TargetID uint   `json:"targetId,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Code     string `json:"code"`
	Message  string `json:"message,omitempty"`
}

type ManifestCreateResult struct {
	Manifest *model.ReleaseManifest
	Reused   bool
}

type ManifestService struct {
	artifactReader func(context.Context, model.Asset) error
	db             *gorm.DB
	remote         *Service
	workspace      *WorkspaceService
}

// ReleaseManifestService 是面向装配层的语义别名。
type ReleaseManifestService = ManifestService

func NewManifestService(db *gorm.DB, remote *Service, workspace *WorkspaceService) *ManifestService {
	return &ManifestService{db: db, remote: remote, workspace: workspace}
}

// NewReleaseManifestService 保留完整领域名称，便于外部装配与测试使用。
func NewReleaseManifestService(db *gorm.DB, remote *Service, workspace *WorkspaceService) *ReleaseManifestService {
	return NewManifestService(db, remote, workspace)
}

type manifestAccessKey struct{}

// WithManifestTargetAccess 注入当前请求的实时实例授权判据，服务层再次复核。
func WithManifestTargetAccess(ctx context.Context, check func(uint) bool) context.Context {
	return context.WithValue(ctx, manifestAccessKey{}, check)
}

func manifestTargetAllowed(ctx context.Context, id uint) bool {
	check, _ := ctx.Value(manifestAccessKey{}).(func(uint) bool)
	return check != nil && id != 0 && check(id)
}

var manifestDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var manifestObjectPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
var manifestSecretPattern = regexp.MustCompile(`JM_GITOPS_VALUE_[A-Z0-9_]{1,239}`)

type artifactLockEntry struct {
	PluginEntryID   uint   `json:"pluginEntryId,omitempty"`
	PluginBaseline  string `json:"pluginBaseline,omitempty"`
	TargetID        uint   `json:"targetId"`
	Kind            string `json:"kind"`
	Path            string `json:"path"`
	Version         string `json:"version,omitempty"`
	Digest          string `json:"digest"`
	SecretReference string `json:"secretReference,omitempty"`
	Source          string `json:"source"`
}

// CanonicalManifestJSON 返回不含自增编号、时间和操作者的稳定规范化 JSON。
func CanonicalManifestJSON(sourceCommit, sourceTree, environment, configDigest, artifactLockDigest, targetSnapshotDigest string, items []ManifestItemView) ([]byte, error) {
	return canonicalManifestJSON(0, sourceCommit, sourceTree, environment, configDigest, artifactLockDigest, targetSnapshotDigest, items)
}

// 已有清单保留原规范化字节；使用有主锁的新清单同时冻结来源修订，避免同提交被旧修订复用。
func canonicalManifestJSON(sourceRevision uint64, sourceCommit, sourceTree, environment, configDigest, artifactLockDigest, targetSnapshotDigest string, items []ManifestItemView) ([]byte, error) {
	schema := 1
	if sourceRevision != 0 {
		schema = 2
	}
	ordered := append([]ManifestItemView(nil), items...)
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if a.TargetID != b.TargetID {
			return a.TargetID < b.TargetID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Path < b.Path
	})
	return json.Marshal(struct {
		Schema               int                `json:"schema"`
		SourceRevision       uint64             `json:"sourceRevision,omitempty"`
		SourceCommit         string             `json:"sourceCommit"`
		SourceTree           string             `json:"sourceTree"`
		Environment          string             `json:"environment"`
		ConfigDigest         string             `json:"configDigest"`
		ArtifactLockDigest   string             `json:"artifactLockDigest"`
		TargetSnapshotDigest string             `json:"targetSnapshotDigest"`
		Items                []ManifestItemView `json:"items"`
	}{schema, sourceRevision, sourceCommit, sourceTree, environment, configDigest, artifactLockDigest, targetSnapshotDigest, ordered})
}

func ManifestDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func digestJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return ManifestDigest(b), nil
}

func (s *ManifestService) Create(ctx context.Context, actor uint, in ManifestCreateRequest) (ManifestCreateResult, error) {
	if actor == 0 || in.ExpectedRevision == 0 || !manifestObjectPattern.MatchString(strings.ToLower(in.SourceCommit)) || strings.TrimSpace(in.Environment) == "" || len(in.Environment) > 128 || len(in.TargetIDs) == 0 || len(in.TargetIDs) > 256 {
		return ManifestCreateResult{}, ErrInvalidRequest
	}
	seen := map[uint]bool{}
	for _, id := range in.TargetIDs {
		if id == 0 || seen[id] || !manifestTargetAllowed(ctx, id) {
			return ManifestCreateResult{}, ErrTargetUnsupported
		}
		seen[id] = true
	}
	var src model.GitOpsSource
	if err := s.db.WithContext(ctx).Where("id = ?", singletonID).First(&src).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ManifestCreateResult{}, ErrSourceUnavailable
		}
		return ManifestCreateResult{}, err
	}
	if !src.Enabled || src.Revision != in.ExpectedRevision || strings.ToLower(src.Commit) != strings.ToLower(in.SourceCommit) || !manifestObjectPattern.MatchString(src.Commit) || !manifestObjectPattern.MatchString(src.Tree) {
		return ManifestCreateResult{}, ErrInputChanged
	}
	plugins := in.ConfigScope == "plugins"
	if in.PluginEntryIDs != nil && (!plugins || len(in.PluginEntryIDs) == 0 || len(in.PluginEntryIDs) > importMaxFiles || in.ArtifactLockID != "") {
		return ManifestCreateResult{}, ErrInvalidRequest
	}
	if in.ConfigScope != "" && !plugins || strings.TrimSpace(in.ArtifactLockID) != "" && strings.HasPrefix(strings.TrimSpace(in.ArtifactLockID), pluginLockPrefix) != plugins {
		return ManifestCreateResult{}, ErrInvalidRequest
	}
	if strings.TrimSpace(in.ArtifactLockID) == "" {
		lockID, lockErr := s.ensureInstanceConfigLock(ctx, src, in.Environment, in.TargetIDs, plugins, in.PluginEntryIDs)
		if lockErr != nil {
			return ManifestCreateResult{}, lockErr
		}
		in.ArtifactLockID = lockID
	}

	prepared, err := s.prepareManifestLock(ctx, actor, in.ArtifactLockID, in.TargetIDs, nil)
	if err != nil {
		return ManifestCreateResult{}, err
	}
	lockDigest, lockItems := prepared.lock.Digest, prepared.items
	if in.SupersedesID != 0 {
		previous, getErr := s.GetVisible(ctx, actor, in.SupersedesID)
		if getErr != nil || previous.ID == 0 || previous.State == ManifestStateSuperseded {
			return ManifestCreateResult{}, ErrManifestImmutable
		}
	}
	items, configDigest, err := s.collectItems(ctx, actor, src, in, lockItems)
	if err != nil {
		return ManifestCreateResult{}, err
	}
	targetDigest, snapshots, err := s.collectTargets(ctx, actor, in.Environment, in.TargetIDs, in.ArtifactLockID)
	if err != nil {
		return ManifestCreateResult{}, err
	}
	manifest := &model.ReleaseManifest{Revision: in.ExpectedRevision, SourceCommit: src.Commit, SourceTree: src.Tree, Environment: in.Environment, ArtifactLockID: in.ArtifactLockID, ConfigDigest: configDigest, ArtifactLockDigest: lockDigest, TargetSnapshotDigest: targetDigest, State: ManifestStateCandidate, CreatedBy: actor, SupersedesID: in.SupersedesID}
	digest, err := releaseDigest(*manifest, items)
	if err != nil {
		return ManifestCreateResult{}, err
	}
	manifest.Digest = digest
	if !recheckArtifactAccess(ctx, in.TargetIDs) {
		return ManifestCreateResult{}, ErrInputChanged
	}
	var reused bool

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := prepared.recheck(tx); err != nil {
			return err
		}
		if err := recheckManifestSource(tx, src); err != nil {
			return err
		}
		var existing model.ReleaseManifest
		if err := tx.Where("created_by = ? AND digest = ?", actor, digest).First(&existing).Error; err == nil {
			if existing.Revision != src.Revision || existing.ArtifactLockID != prepared.lock.ID || existing.ArtifactLockDigest != lockDigest {
				return ErrInputChanged
			}
			manifest, reused = &existing, true
			return recheckManifestTargets(tx, existing.ID, in.TargetIDs)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Create(manifest).Error; err != nil {
			return err
		}
		for i := range items {
			items[i].ManifestID = manifest.ID
			if err := tx.Create(&items[i]).Error; err != nil {
				return err
			}
		}
		for i := range snapshots {
			snapshots[i].ManifestID = manifest.ID
			if err := tx.Create(&snapshots[i]).Error; err != nil {
				return err
			}
		}
		if in.SupersedesID != 0 {
			if err := tx.Create(&model.ReleaseManifestSupersession{ManifestID: manifest.ID, SupersedesID: in.SupersedesID, Reason: "created as replacement", CreatedBy: actor, CreatedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ManifestCreateResult{}, err
	}
	return ManifestCreateResult{Manifest: manifest, Reused: reused}, nil
}

func (s *ManifestService) artifactLock(ctx context.Context, id string) (model.ReleaseArtifactLock, error) {
	var lock model.ReleaseArtifactLock
	if err := s.db.WithContext(ctx).First(&lock, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return lock, ErrMissingArtifactDigest
		}
		return lock, err
	}
	if !lock.Available || !manifestDigestPattern.MatchString(strings.ToLower(strings.TrimSpace(lock.Digest))) {
		return lock, ErrMissingArtifactDigest
	}
	return lock, nil
}

func parseArtifactLock(lock model.ReleaseArtifactLock) ([]artifactLockEntry, error) {
	var entries []artifactLockEntry
	if err := json.Unmarshal([]byte(lock.Entries), &entries); err != nil || len(entries) == 0 {
		return nil, ErrMissingArtifactDigest
	}
	seen := make(map[string]struct{}, len(entries))
	for i := range entries {
		entries[i].Kind = strings.ToLower(strings.TrimSpace(entries[i].Kind))
		entries[i].Path = strings.TrimSpace(entries[i].Path)
		entries[i].Version = strings.TrimSpace(entries[i].Version)
		entries[i].Digest = strings.ToLower(strings.TrimSpace(entries[i].Digest))
		entries[i].SecretReference = strings.TrimSpace(entries[i].SecretReference)
		entries[i].Source = strings.ToLower(strings.TrimSpace(entries[i].Source))
		if entries[i].Kind == "" || entries[i].Kind == BeaconTopologyKind || entries[i].Path == "" || IsTopologyPath(entries[i].Path) || !manifestDigestPattern.MatchString(entries[i].Digest) {
			return nil, ErrMissingArtifactDigest
		}
		key, err := digestJSON(entries[i])
		if err != nil {
			return nil, ErrMissingArtifactDigest
		}
		if _, ok := seen[key]; ok {
			return nil, ErrMissingArtifactDigest
		}
		seen[key] = struct{}{}
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.TargetID != b.TargetID {
			return a.TargetID < b.TargetID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Version != b.Version {
			return a.Version < b.Version
		}
		if a.Digest != b.Digest {
			return a.Digest < b.Digest
		}
		if a.SecretReference != b.SecretReference {
			return a.SecretReference < b.SecretReference
		}
		return a.Source < b.Source
	})
	return entries, nil
}

func lockMatches(lock model.ReleaseArtifactLock, items []artifactLockEntry, expected string) bool {
	digest, err := digestJSON(items)
	return err == nil && digest == expected && strings.EqualFold(strings.TrimSpace(lock.Digest), expected)
}

func artifactLockEntryRequiresCatalog(entry artifactLockEntry) bool {
	switch entry.Kind {
	case "artifact", "core", "plugin":
		return true
	}
	switch entry.Source {
	case "artifact", "catalog", "asset":
		return true
	default:
		return false
	}
}

func artifactAssetAvailable(asset model.Asset) bool {
	if asset.ID == 0 || asset.Size <= 0 || asset.RelPath == "" || !manifestDigestPattern.MatchString(strings.ToLower(asset.SHA256)) || asset.StorageState == model.AssetStorageLost {
		return false
	}
	switch asset.StorageBackend {
	case model.AssetBackendLocal:
		return asset.StorageState == model.AssetStorageHot || asset.StorageState == model.AssetStorageArchived
	case model.AssetBackendS3:
		return asset.StorageState == model.AssetStorageExternal && asset.StorageChannelID != 0
	default:
		return false
	}
}

// 配置源的后台观测可能只更新提交或树而不增修订，落库前需同时锁定并比较三者。
func recheckManifestSource(tx *gorm.DB, expected model.GitOpsSource) error {
	var current model.GitOpsSource
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id", "revision", "enabled", "commit_sha", "tree_sha").Take(&current, singletonID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrInputChanged
	}
	if err != nil {
		return err
	}
	if !current.Enabled || current.Revision != expected.Revision || current.Commit != expected.Commit || current.Tree != expected.Tree {
		return ErrInputChanged
	}
	return nil
}

func (s *ManifestService) collectItems(ctx context.Context, actor uint, src model.GitOpsSource, in ManifestCreateRequest, locks []artifactLockEntry) ([]model.ReleaseManifestItem, string, error) {
	// 实例文件发布与 Beacon 拓扑分别锁定。文件清单仅接受已确认的受管路径。
	if strings.HasPrefix(in.ArtifactLockID, instanceConfigLockPrefix) {
		return s.instanceConfigItems(ctx, src, in, locks)
	}
	items := make([]model.ReleaseManifestItem, 0, len(locks)+len(in.TargetIDs))
	for _, e := range locks {
		targets := []uint{e.TargetID}
		if e.TargetID == 0 {
			targets = in.TargetIDs
		}
		for _, target := range targets {
			if !containsTarget(in.TargetIDs, target) {
				return nil, "", ErrTargetUnsupported
			}
			items = append(items, model.ReleaseManifestItem{TargetID: target, Kind: e.Kind, Path: e.Path, Version: e.Version, Digest: strings.ToLower(e.Digest), SecretReference: e.SecretReference, Source: e.Source})
		}
	}
	if s.remote == nil {
		return nil, "", ErrSourceUnavailable
	}
	prefix := "environments/" + in.Environment + "/"
	files, err := s.remote.ReadRemoteFiles(ctx, src, src.Commit, src.Tree, func(name string) bool {
		return strings.HasPrefix(name, prefix) && (ValidRemotePath(name) || IsTopologyPath(name))
	})
	if err != nil {
		return nil, "", ErrSourceUnavailable
	}
	files = filterEnvironmentFiles(files, in.Environment)
	if err := s.checkTopologyLock(ctx, in, files, locks); err != nil {
		return nil, "", err
	}
	topologyManifest, declaration, err := topologyFromFiles(files, in.Environment)
	if err != nil {
		return nil, "", err
	}
	// 拓扑由 Beacon 按环境应用，不参与 Worker 的配置分发、漂移检查或密钥注入。
	delete(files, declaration.Path)
	if err := s.validateP4State(ctx, actor, in.Environment, in.TargetIDs, files); err != nil {
		return nil, "", err
	}
	filePaths := make([]string, 0, len(files))
	for p := range files {
		filePaths = append(filePaths, p)
	}
	sort.Strings(filePaths)
	owners, err := s.instanceConfigOwners(ctx, in, files)
	if err != nil {
		return nil, "", err
	}
	// instance_git 的实例文件只能投影到它自己的运行目录。环境中的 base、types
	// 和其他实例声明是 GitOps 输入，不能当成某个实例的可写运行文件下发。
	var managedCount int64
	if s.db.Migrator().HasTable(&model.GitOpsManagedFile{}) {
		if err := s.db.WithContext(ctx).Model(&model.GitOpsManagedFile{}).
			Where("instance_id IN ? AND environment = ?", in.TargetIDs, in.Environment).Count(&managedCount).Error; err != nil {
			return nil, "", err
		}
	}
	identityLocked := make(map[string]bool)
	for _, lock := range locks {
		if lock.Kind == "instance_identity" {
			identityLocked[fmt.Sprintf("%d:%s", lock.TargetID, lock.Path)] = true
		}
	}
	var selectedInstances []model.Instance
	if err := s.db.WithContext(ctx).Where("id IN ?", in.TargetIDs).Find(&selectedInstances).Error; err != nil {
		return nil, "", err
	}
	selectedNames := make(map[uint]string, len(selectedInstances))
	for _, instance := range selectedInstances {
		selectedNames[instance.ID] = instance.Name
	}
	for _, target := range in.TargetIDs {
		for _, p := range filePaths {
			itemPath := p
			if owner, scoped := owners[p]; scoped {
				// owner=0 表示文件属于本次发布之外的实例，不能退化成环境级文件。
				if owner == 0 || owner != target {
					continue
				}
				prefix := "environments/" + in.Environment + "/instances/"
				rel, ok := strings.CutPrefix(p, prefix)
				if !ok {
					return nil, "", ErrInvalidPath
				}
				_, runtimePath, ok := strings.Cut(rel, "/files/")
				if !ok || runtimePath == "" || IsTopologyPath(runtimePath) {
					continue
				}
				itemPath = runtimePath
			} else {
				// instance.yaml is an identity assertion used by topology
				// validation. It is recorded as identity metadata and is never
				// treated as a writable runtime configuration file.
				prefix := "environments/" + in.Environment + "/instances/"
				if rel, ok := strings.CutPrefix(p, prefix); ok {
					name, rest, split := strings.Cut(rel, "/")
					if split && rest == "instance.yaml" {
						if managedCount == 0 {
							// Legacy topology releases may not carry identity entries in
							// their artifact lock. Keep one source assertion in the
							// manifest without making it a runtime delivery target.
							if !identityLocked[fmt.Sprintf("0:%s", p)] {
								sum := sha256.Sum256([]byte(files[p]))
								items = append(items, model.ReleaseManifestItem{Kind: "instance_identity", Path: p, Digest: hex.EncodeToString(sum[:]), Source: "git"})
								identityLocked[fmt.Sprintf("0:%s", p)] = true
							}
							continue
						}
						if selectedNames[target] != name {
							continue
						}
						if !identityLocked[fmt.Sprintf("%d:%s", target, p)] {
							sum := sha256.Sum256([]byte(files[p]))
							items = append(items, model.ReleaseManifestItem{TargetID: target, Kind: "instance_identity", Path: p, Digest: hex.EncodeToString(sum[:]), Source: "git"})
						}
						continue
					}
				}
				// 有实例纳管记录时，本次发布是 instance_git 发布，只纳入纳管文件。
				// 旧的平铺 Git 配置没有纳管记录，继续保留原有环境级行为。
				if managedCount > 0 {
					continue
				}
				if strings.Contains(p, "/instances/") && strings.HasSuffix(p, "/instance.yaml") {
					continue
				}
			}
			sum := sha256.Sum256([]byte(files[p]))
			items = append(items, model.ReleaseManifestItem{TargetID: target, Kind: "config", Path: itemPath, Digest: hex.EncodeToString(sum[:]), Source: "git"})
		}
		if s.workspace != nil {
			preview, e := s.workspace.EffectiveConfigByType(ctx, actor, in.Environment, "", target, "")
			if e != nil {
				return nil, "", e
			}
			for _, effective := range preview.Items {
				if IsTopologyPath(effective.Path) {
					continue
				}
				sum := sha256.Sum256([]byte(effective.ValueMasked))
				items = append(items, model.ReleaseManifestItem{TargetID: target, Kind: "effective_config", Path: effective.Path, Digest: hex.EncodeToString(sum[:]), Source: effective.Source})
			}
		}
	}
	refs, err := collectSecretReferences(s.db.WithContext(ctx), in.Environment, in.TargetIDs)
	if err != nil {
		return nil, "", err
	}
	if len(refs) > 0 {
		if s.workspace == nil {
			return nil, "", ErrSecretUnavailable
		}
		result, e := s.workspace.SecretPreflight(ctx, refs, in.TargetIDs)
		if e != nil {
			return nil, "", e
		}
		available := make(map[string]bool, len(result.References))
		for _, status := range result.References {
			available[status.Name] = status.Available
		}
		for _, ref := range refs {
			if !available[ref] {
				return nil, "", ErrSecretUnavailable
			}
		}
		for i := range items {
			if items[i].SecretReference == "" && len(refs) == 1 {
				items[i].SecretReference = refs[0]
			}
		}
	}
	for i := range items {
		if !manifestDigestPattern.MatchString(items[i].Digest) {
			return nil, "", ErrMissingArtifactDigest
		}
	}
	if declaration.Kind != "" {
		if err := validateTopologyInstances(topologyManifest, files, items); err != nil {
			return nil, "", err
		}
		items = append(items, declaration)
	}
	configItems := sortedManifestConfigItems(items)
	configDigest, err := digestJSON(configItems)
	return items, configDigest, err
}

func filterEnvironmentFiles(files map[string]string, environment string) map[string]string {
	prefix := "environments/" + strings.TrimSpace(environment) + "/"
	filtered := make(map[string]string)
	for name, content := range files {
		if strings.HasPrefix(name, prefix) {
			filtered[name] = content
		}
	}
	return filtered
}

func remoteFileForPath(files map[string]string, targetPath string) (string, bool) {
	if content, ok := files[targetPath]; ok {
		return content, true
	}
	var matched string
	for name, content := range files {
		if strings.HasSuffix(name, "/"+targetPath) {
			if matched != "" {
				return "", false
			}
			matched = content
		}
	}
	return matched, matched != ""
}

func (s *ManifestService) validateP4State(ctx context.Context, actor uint, environment string, targets []uint, files map[string]string) error {
	var managed []model.GitOpsManagedFile
	if s.db.Migrator().HasTable(&model.GitOpsManagedFile{}) {
		if err := s.db.WithContext(ctx).Where("instance_id IN ? AND environment = ?", targets, environment).Find(&managed).Error; err != nil {
			return err
		}
	}
	type slot struct {
		id   uint
		path string
	}
	managedPaths := make(map[slot]model.GitOpsManagedFile, len(managed))
	for _, row := range managed {
		managedPaths[slot{row.InstanceID, row.Path}] = row
		if !manifestDigestPattern.MatchString(strings.ToLower(row.ExpectedHash)) {
			return ErrInputChanged
		}
		content, ok := remoteFileForPath(files, row.RepoPath)
		if !ok {
			content, ok = remoteFileForPath(files, row.Path)
		}
		if !ok {
			return ErrInputChanged
		}
		sum := sha256.Sum256([]byte(content))
		if !strings.EqualFold(hex.EncodeToString(sum[:]), row.ExpectedHash) {
			return ErrInputChanged
		}
	}

	var drift []model.GitOpsDrift
	if s.db.Migrator().HasTable(&model.GitOpsDrift{}) {
		if err := visibleDrift(s.db.WithContext(ctx), actor).
			Where("instance_id IN ? AND environment = ?", targets, environment).
			Find(&drift).Error; err != nil {
			return err
		}
	}
	for _, row := range drift {
		if row.State == DriftStateEquivalent {
			if invalidDriftReason(row, time.Now().UTC()) != "" {
				return ErrInputChanged
			}
			var text string
			var found bool
			if mf, managed := managedPaths[slot{row.InstanceID, row.Path}]; managed {
				if mf.ExpectedHash != row.ExpectedHash || mf.SourceCommit != row.SourceRevision {
					return ErrInputChanged
				}
				text, found = files[mf.RepoPath]
			} else {
				text, found = remoteFileForPath(files, row.Path)
			}
			if !found || importDigest(text) != row.ExpectedHash || gitopsconfig.SemanticDigest(row.Path, text) != row.ExpectedSemanticHash {
				return ErrInputChanged
			}
			continue
		}
		if row.State != DriftStateChecked || !manifestDigestPattern.MatchString(strings.ToLower(row.ExpectedHash)) || !strings.EqualFold(row.ExpectedHash, row.ActualHash) {
			return ErrInputChanged
		}
		if content, ok := remoteFileForPath(files, row.Path); ok {
			sum := sha256.Sum256([]byte(content))
			if !strings.EqualFold(hex.EncodeToString(sum[:]), row.ActualHash) {
				return ErrInputChanged
			}
		}
	}
	return nil
}

// sortedManifestConfigItems 统一按稳定顺序投影配置项，避免远端文件或覆写遍历顺序影响摘要。
func sortedManifestConfigItems(items []model.ReleaseManifestItem) []ManifestItemView {
	configItems := make([]ManifestItemView, 0)
	for _, item := range items {
		if item.Kind == "config" || item.Kind == "effective_config" {
			configItems = append(configItems, ManifestItemView{TargetID: item.TargetID, Kind: item.Kind, Path: item.Path, Digest: item.Digest, SecretReference: item.SecretReference, Source: item.Source})
		}
	}
	sort.Slice(configItems, func(i, j int) bool {
		a, b := configItems[i], configItems[j]
		if a.TargetID != b.TargetID {
			return a.TargetID < b.TargetID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Digest != b.Digest {
			return a.Digest < b.Digest
		}
		if a.SecretReference != b.SecretReference {
			return a.SecretReference < b.SecretReference
		}
		return a.Source < b.Source
	})
	return configItems
}

func collectSecretReferences(db *gorm.DB, environment string, targets []uint) ([]string, error) {
	var bases []model.GitOpsBaseline
	if err := db.Where("environment = ?", environment).Find(&bases).Error; err != nil {
		return nil, err
	}
	var overrides []model.GitOpsInstanceOverride
	if err := db.Table("gitops_instance_overrides AS o").
		Select("o.*").
		Joins("JOIN gitops_baselines AS b ON b.id = o.baseline_id").
		Where("o.instance_id IN ? AND b.environment = ?", targets, environment).
		Scan(&overrides).Error; err != nil {
		return nil, err
	}
	var declared []model.GitOpsSecretReference
	if db.Migrator().HasTable(&model.GitOpsSecretReference{}) {
		if err := db.Where("environment = ?", environment).Find(&declared).Error; err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	for _, b := range bases {
		for _, ref := range manifestSecretPattern.FindAllString(b.Content, -1) {
			seen[ref] = true
		}
	}
	for _, o := range overrides {
		for _, ref := range manifestSecretPattern.FindAllString(o.Content, -1) {
			seen[ref] = true
		}
	}
	for _, ref := range declared {
		if manifestSecretPattern.MatchString(ref.Name) {
			seen[ref.Name] = true
		}
	}
	refs := make([]string, 0, len(seen))
	for ref := range seen {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	return refs, nil
}

func containsTarget(ids []uint, id uint) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

func (s *ManifestService) collectTargets(ctx context.Context, actor uint, environment string, ids []uint, lockID string) (string, []model.ReleaseManifestTargetSnapshot, error) {
	var instances []model.Instance
	if err := s.db.WithContext(ctx).Where("id IN ?", ids).Find(&instances).Error; err != nil {
		return "", nil, err
	}
	if len(instances) != len(ids) {
		return "", nil, ErrTargetUnsupported
	}
	byID := map[uint]model.Instance{}
	for _, i := range instances {
		byID[i.ID] = i
	}
	var driftRows []model.GitOpsDrift
	if err := visibleDrift(s.db.WithContext(ctx), actor).Where("instance_id IN ? AND environment = ?", ids, environment).Find(&driftRows).Error; err != nil {
		return "", nil, err
	}
	driftByTarget := make(map[uint]string, len(ids))
	for _, row := range driftRows {
		// 一个实例可能有多个文件，不能让最后一行覆盖其他文件的漂移。
		old := driftByTarget[row.InstanceID]
		state := row.State
		if state == DriftStateEquivalent {
			state = DriftStateChecked
		}
		if old == "" || old == DriftStateChecked || state == DriftStateMismatch {
			driftByTarget[row.InstanceID] = state
		}
	}
	out := make([]model.ReleaseManifestTargetSnapshot, 0, len(ids))
	for _, id := range ids {
		i := byID[id]
		status := string(i.Status)
		online := i.Status == model.InstanceStatusRunning || i.Status == model.InstanceStatusStarting
		if !online || !model.ValidInstanceType(i.Type) || !model.ValidInstanceRole(i.Role) || i.Status == model.InstanceStatusDamaged {
			return "", nil, ErrTargetUnsupported
		}
		capDigest, _ := digestJSON(map[string]any{"type": i.Type, "role": i.Role, "processType": i.ProcessType, "kind": i.KindOrInfer()})
		snapDigest, _ := digestJSON(map[string]any{"id": i.ID, "uuid": i.UUID, "nodeId": i.NodeID, "status": i.Status, "revision": i.UpdatedAt.UnixNano()})
		revision := uint64(i.UpdatedAt.UnixNano())
		if strings.HasPrefix(lockID, topologyLockPrefix) || strings.HasPrefix(lockID, instanceConfigLockPrefix) {
			snapDigest = topologySnapshot(i)
			revision = i.LifecycleRevision
		}
		driftState := driftByTarget[id]
		if driftState == "" {
			driftState = "unknown"
		}
		out = append(out, model.ReleaseManifestTargetSnapshot{TargetID: id, InstanceRevision: revision, Status: status, Online: online, Authorized: true, CapabilitiesDigest: capDigest, SnapshotDigest: snapDigest, DriftState: driftState})
	}
	digest, err := snapshotDigest(out)
	return digest, out, err
}

func snapshotDigest(snapshots []model.ReleaseManifestTargetSnapshot) (string, error) {
	views := make([]map[string]any, 0, len(snapshots))
	for _, snap := range snapshots {
		views = append(views, map[string]any{"targetId": snap.TargetID, "status": snap.Status, "online": snap.Online, "capabilitiesDigest": snap.CapabilitiesDigest, "snapshotDigest": snap.SnapshotDigest, "driftState": snap.DriftState})
	}
	sort.Slice(views, func(i, j int) bool { return views[i]["targetId"].(uint) < views[j]["targetId"].(uint) })
	return digestJSON(views)
}

func (s *ManifestService) Get(ctx context.Context, id uint) (*model.ReleaseManifest, error) {
	var out model.ReleaseManifest
	if id == 0 {
		return nil, ErrNotFound
	}
	if err := s.db.WithContext(ctx).First(&out, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &out, nil
}

// GetVisible 只返回当前操作者创建且所有目标仍在授权范围内的清单。
func (s *ManifestService) GetVisible(ctx context.Context, actor, id uint) (*model.ReleaseManifest, error) {
	manifest, _, err := s.visibleManifest(ctx, actor, id)
	return manifest, err
}

func (s *ManifestService) visibleManifest(ctx context.Context, actor, id uint) (*model.ReleaseManifest, []model.ReleaseManifestTargetSnapshot, error) {
	manifest, err := s.Get(ctx, id)
	if err != nil || actor == 0 || manifest.CreatedBy != actor {
		return nil, nil, ErrNotFound
	}
	var targets []model.ReleaseManifestTargetSnapshot
	if err := s.db.WithContext(ctx).Where("manifest_id = ?", id).Find(&targets).Error; err != nil {
		return nil, nil, err
	}
	if len(targets) == 0 {
		return nil, nil, ErrNotFound
	}
	for _, target := range targets {
		if !manifestTargetAllowed(ctx, target.TargetID) {
			return nil, nil, ErrNotFound
		}
	}
	return manifest, targets, nil
}

// List 按操作者和目标授权先过滤，再计算分页和总数，避免越权泄漏数量。
func (s *ManifestService) List(ctx context.Context, actor uint, environment, state string, page, pageSize int) ([]model.ReleaseManifest, int64, error) {
	if actor == 0 || page < 1 || pageSize < 1 || pageSize > 100 {
		return nil, 0, ErrInvalidRequest
	}
	q := s.db.WithContext(ctx).Model(&model.ReleaseManifest{})
	if environment != "" {
		q = q.Where("environment = ?", environment)
	}
	if state != "" {
		q = q.Where("state = ?", state)
	}
	var candidates []model.ReleaseManifest
	if err := q.Order("id DESC").Find(&candidates).Error; err != nil {
		return nil, 0, err
	}
	visible := make([]model.ReleaseManifest, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.CreatedBy != actor {
			continue
		}
		var targets []model.ReleaseManifestTargetSnapshot
		if err := s.db.WithContext(ctx).Where("manifest_id = ?", candidate.ID).Find(&targets).Error; err != nil {
			return nil, 0, err
		}
		if len(targets) == 0 {
			continue
		}
		allowed := true
		for _, target := range targets {
			if !manifestTargetAllowed(ctx, target.TargetID) {
				allowed = false
				break
			}
		}
		if allowed {
			visible = append(visible, candidate)
		}
	}
	total := int64(len(visible))
	start := (page - 1) * pageSize
	if start >= len(visible) {
		return []model.ReleaseManifest{}, total, nil
	}
	end := start + pageSize
	if end > len(visible) {
		end = len(visible)
	}
	return visible[start:end], total, nil
}

func (s *ManifestService) Items(ctx context.Context, id uint, kind, path string) ([]model.ReleaseManifestItem, int64, error) {
	q := s.db.WithContext(ctx).Where("manifest_id = ?", id)
	if kind != "" {
		q = q.Where("kind = ?", kind)
	}
	if path != "" {
		q = q.Where("path = ?", path)
	}
	var total int64
	if err := q.Model(&model.ReleaseManifestItem{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.ReleaseManifestItem
	err := q.Order("target_id ASC, kind ASC, path ASC").Find(&rows).Error
	return rows, total, err
}

func (s *ManifestService) ItemsVisible(ctx context.Context, actor, id uint, kind, path string) ([]model.ReleaseManifestItem, int64, error) {
	if _, err := s.GetVisible(ctx, actor, id); err != nil {
		return nil, 0, err
	}
	return s.Items(ctx, id, kind, path)
}

func (s *ManifestService) Verify(ctx context.Context, actor, id uint) (ManifestVerification, error) {
	manifest, snaps, err := s.visibleManifest(ctx, actor, id)
	if err != nil {
		return ManifestVerification{}, err
	}
	if manifest.State == ManifestStateSuperseded {
		return ManifestVerification{}, ErrManifestImmutable
	}
	reasons := make([]ManifestReason, 0)
	if _, err := s.frozenItems(ctx, *manifest, snaps); err != nil {
		if !errors.Is(err, ErrInputChanged) {
			return ManifestVerification{}, err
		}
		reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "清单条目或目标快照与冻结摘要不符"})
	}
	var src model.GitOpsSource
	sourceCurrent := s.db.WithContext(ctx).First(&src, singletonID).Error == nil && src.Commit == manifest.SourceCommit && src.Tree == manifest.SourceTree && src.Revision == manifest.Revision && src.Enabled
	if !sourceCurrent {
		reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "来源提交、树、修订或启用状态已变化"})
	}
	targetIDs := make([]uint, 0, len(snaps))
	for _, snap := range snaps {
		targetIDs = append(targetIDs, snap.TargetID)
	}
	var prepared *artifactSnapshot
	if sourceCurrent {
		prepared, err = s.prepareManifestLock(ctx, actor, manifest.ArtifactLockID, targetIDs, &manifest.ArtifactLockDigest)
		if err != nil {
			reasons = append(reasons, ManifestReason{Code: string(ErrorCode(err)), Message: "制品锁、目标范围或目录内容与冻结清单不符"})
		} else {
			input := ManifestCreateRequest{SourceCommit: manifest.SourceCommit, Environment: manifest.Environment, ArtifactLockID: manifest.ArtifactLockID, TargetIDs: targetIDs, ExpectedRevision: manifest.Revision}
			items, configDigest, itemErr := s.collectItems(ctx, actor, src, input, prepared.items)
			if itemErr != nil {
				reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "有效配置、漂移或密钥状态已变化"})
			} else if configDigest != manifest.ConfigDigest {
				reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "配置摘要已变化"})
			} else if digest, err := releaseDigest(*manifest, items); err != nil || digest != manifest.Digest {
				reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "发布内容或拓扑与冻结摘要不符"})
			}
			if targetDigest, _, targetErr := s.collectTargets(ctx, actor, manifest.Environment, targetIDs, manifest.ArtifactLockID); targetErr != nil {
				reasons = append(reasons, ManifestReason{Code: string(ErrTargetUnsupported), Message: "目标能力、在线状态或漂移状态不满足"})
			} else if targetDigest != manifest.TargetSnapshotDigest {
				reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "目标快照摘要已变化"})
			}
		}
	}
	for _, snap := range snaps {
		if !manifestTargetAllowed(ctx, snap.TargetID) {
			reasons = append(reasons, ManifestReason{TargetID: snap.TargetID, Code: "TARGET_UNAUTHORIZED"})
			continue
		}
		var inst model.Instance
		if s.db.WithContext(ctx).First(&inst, snap.TargetID).Error != nil {
			reasons = append(reasons, ManifestReason{TargetID: snap.TargetID, Code: string(ErrTargetUnsupported)})
			continue
		}
		if !TargetMatches(manifest.ArtifactLockID, inst, snap) {
			reasons = append(reasons, ManifestReason{TargetID: snap.TargetID, Code: string(ErrInputChanged), Message: "目标快照已漂移"})
		}
	}
	if !recheckArtifactAccess(ctx, targetIDs) {
		reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "操作者或目标授权已变化"})
	}
	state := ManifestStateVerified
	verifiedAt := time.Now().UTC()
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(reasons) == 0 {
			err := prepared.recheck(tx)
			if err == nil {
				err = recheckManifestTargets(tx, id, targetIDs)
			}
			if err != nil {
				if !errors.Is(err, ErrInputChanged) {
					return err
				}
				reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "制品锁、目录绑定或目标已变化"})
			}
		}
		var current model.ReleaseManifest
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND created_by = ?", id, actor).Take(&current).Error; err != nil {
			return err
		}
		if current.State == ManifestStateSuperseded || current.State != manifest.State || current.Digest != manifest.Digest {
			return ErrManifestImmutable
		}
		if current.ArtifactLockID != manifest.ArtifactLockID || current.ArtifactLockDigest != manifest.ArtifactLockDigest || current.Revision != manifest.Revision || current.SourceCommit != manifest.SourceCommit || current.SourceTree != manifest.SourceTree {
			reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "清单冻结的来源或制品锁已变化"})
		}
		if sourceCurrent {
			if err := recheckManifestSource(tx, src); err != nil {
				if !errors.Is(err, ErrInputChanged) {
					return err
				}
				reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "复核期间来源提交、树、修订或启用状态已变化"})
			}
		}
		if len(reasons) > 0 {
			state = ManifestStateInvalid
		}
		raw, err := json.Marshal(reasons)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.ReleaseManifest{}).Where("id = ?", id).Update("state", state).Error; err != nil {
			return err
		}
		return tx.Create(&model.ReleaseManifestVerification{ManifestID: id, State: state, Reasons: string(raw), VerifiedBy: actor, VerifiedAt: verifiedAt}).Error
	}); err != nil {
		return ManifestVerification{}, err
	}
	return ManifestVerification{ManifestID: id, State: state, Reasons: reasons, VerifiedAt: verifiedAt}, nil
}

func (s *ManifestService) Supersede(ctx context.Context, actor, id uint, reason string) (*model.ReleaseManifest, error) {
	if actor == 0 || strings.TrimSpace(reason) == "" || len(reason) > 512 {
		return nil, ErrInvalidRequest
	}
	requested, err := s.GetVisible(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if requested.State == ManifestStateSuperseded {
		return requested, nil
	}

	old := requested
	replacement := requested
	var candidate model.ReleaseManifest
	query := s.db.WithContext(ctx).Where("created_by = ? AND supersedes_id = ? AND id <> ?", actor, id, id).Order("id DESC")
	if err := query.First(&candidate).Error; err == nil {
		if _, visibleErr := s.GetVisible(ctx, actor, candidate.ID); visibleErr != nil {
			return nil, visibleErr
		}
		replacement = &candidate
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	} else if requested.SupersedesID != 0 {
		previous, previousErr := s.GetVisible(ctx, actor, requested.SupersedesID)
		if previousErr != nil {
			return nil, previousErr
		}
		old = previous
	} else {
		return nil, ErrInvalidRequest
	}
	if old.State == ManifestStateSuperseded {
		return old, nil
	}
	if replacement.ID == 0 || replacement.ID == old.ID {
		return nil, ErrManifestImmutable
	}

	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.ReleaseManifest{}).Where("id = ? AND created_by = ? AND state <> ?", old.ID, actor, ManifestStateSuperseded).Update("state", ManifestStateSuperseded).Error; err != nil {
			return err
		}
		var relation model.ReleaseManifestSupersession
		relationErr := tx.Where("manifest_id = ?", replacement.ID).First(&relation).Error
		if relationErr == nil {
			if relation.SupersedesID != old.ID {
				return ErrManifestImmutable
			}
			return nil
		}
		if !errors.Is(relationErr, gorm.ErrRecordNotFound) {
			return relationErr
		}
		return tx.Create(&model.ReleaseManifestSupersession{ManifestID: replacement.ID, SupersedesID: old.ID, Reason: reason, CreatedBy: actor, CreatedAt: time.Now().UTC()}).Error
	})
	if err != nil {
		return nil, err
	}
	old.State = ManifestStateSuperseded
	return old, nil
}

func manifestErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprint(err)
}

// FrozenDeliveryFiles 只复核不可变清单，不用当前分支头替代历史版本，也不授予交付权限。
func FrozenDeliveryFiles(db *gorm.DB, batch model.DeliveryBatch) (model.ReleaseManifest, []model.ReleaseManifestItem, error) {
	var m model.ReleaseManifest
	id, err := strconv.ParseUint(batch.ManifestID, 10, 32)
	if err != nil || id == 0 || db.First(&m, uint(id)).Error != nil || m.CreatedBy == 0 || m.CreatedBy != batch.CreatedBy ||
		m.State != ManifestStateVerified || m.Digest != batch.ManifestDigest || !manifestObjectPattern.MatchString(m.SourceCommit) || !manifestObjectPattern.MatchString(m.SourceTree) {
		return m, nil, ErrInputChanged
	}
	var snapshots []model.ReleaseManifestTargetSnapshot
	if err := db.Where("manifest_id=?", m.ID).Find(&snapshots).Error; err != nil {
		return m, nil, err
	}
	if len(snapshots) == 0 {
		return m, nil, ErrInputChanged
	}
	items, err := (&ManifestService{db: db}).frozenItems(db.Statement.Context, m, snapshots)
	return m, items, err
}
