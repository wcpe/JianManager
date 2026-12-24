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
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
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
	SourceCommit     string `json:"sourceCommit"`
	Environment      string `json:"environment"`
	ArtifactLockID   string `json:"artifactLockId"`
	TargetIDs        []uint `json:"targetIds"`
	ExpectedRevision uint64 `json:"expectedRevision"`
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
	db        *gorm.DB
	remote    *Service
	workspace *WorkspaceService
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
		SourceCommit         string             `json:"sourceCommit"`
		SourceTree           string             `json:"sourceTree"`
		Environment          string             `json:"environment"`
		ConfigDigest         string             `json:"configDigest"`
		ArtifactLockDigest   string             `json:"artifactLockDigest"`
		TargetSnapshotDigest string             `json:"targetSnapshotDigest"`
		Items                []ManifestItemView `json:"items"`
	}{1, sourceCommit, sourceTree, environment, configDigest, artifactLockDigest, targetSnapshotDigest, ordered})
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
	if actor == 0 || in.ExpectedRevision == 0 || !manifestObjectPattern.MatchString(strings.ToLower(in.SourceCommit)) || strings.TrimSpace(in.Environment) == "" || len(in.Environment) > 128 || in.ArtifactLockID == "" || len(in.TargetIDs) == 0 || len(in.TargetIDs) > 256 {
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

	lock, err := s.artifactLock(ctx, in.ArtifactLockID)
	if err != nil {
		return ManifestCreateResult{}, err
	}
	lockItems, err := parseArtifactLock(lock)
	if err != nil {
		return ManifestCreateResult{}, err
	}
	items, configDigest, err := s.collectItems(ctx, actor, src, in, lockItems)
	if err != nil {
		return ManifestCreateResult{}, err
	}
	targetDigest, snapshots, err := s.collectTargets(ctx, in.TargetIDs)
	if err != nil {
		return ManifestCreateResult{}, err
	}
	lockDigest := strings.ToLower(lock.Digest)
	views := make([]ManifestItemView, len(items))
	for i, item := range items {
		views[i] = ManifestItemView{TargetID: item.TargetID, Kind: item.Kind, Path: item.Path, Version: item.Version, Digest: item.Digest, SecretReference: item.SecretReference, Source: item.Source}
	}
	canonical, err := CanonicalManifestJSON(src.Commit, src.Tree, in.Environment, configDigest, lockDigest, targetDigest, views)
	if err != nil {
		return ManifestCreateResult{}, err
	}
	digest := ManifestDigest(canonical)
	var existing model.ReleaseManifest
	if err := s.db.WithContext(ctx).Where("digest = ?", digest).First(&existing).Error; err == nil {
		return ManifestCreateResult{Manifest: &existing, Reused: true}, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return ManifestCreateResult{}, err
	}

	manifest := &model.ReleaseManifest{Revision: in.ExpectedRevision, SourceCommit: src.Commit, SourceTree: src.Tree, Environment: in.Environment, ArtifactLockID: in.ArtifactLockID, ConfigDigest: configDigest, ArtifactLockDigest: lockDigest, TargetSnapshotDigest: targetDigest, Digest: digest, State: ManifestStateCandidate, CreatedBy: actor}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
		return nil
	})
	if err != nil {
		return ManifestCreateResult{}, err
	}
	return ManifestCreateResult{Manifest: manifest}, nil
}

func (s *ManifestService) artifactLock(ctx context.Context, id string) (model.ReleaseArtifactLock, error) {
	var lock model.ReleaseArtifactLock
	if err := s.db.WithContext(ctx).First(&lock, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return lock, ErrMissingArtifactDigest
		}
		return lock, err
	}
	if !lock.Available || !manifestDigestPattern.MatchString(strings.ToLower(lock.Digest)) {
		return lock, ErrMissingArtifactDigest
	}
	return lock, nil
}

func parseArtifactLock(lock model.ReleaseArtifactLock) ([]artifactLockEntry, error) {
	var entries []artifactLockEntry
	if err := json.Unmarshal([]byte(lock.Entries), &entries); err != nil || len(entries) == 0 {
		return nil, ErrMissingArtifactDigest
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].TargetID != entries[j].TargetID {
			return entries[i].TargetID < entries[j].TargetID
		}
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind < entries[j].Kind
		}
		return entries[i].Path < entries[j].Path
	})
	for _, e := range entries {
		if e.Kind == "" || e.Path == "" || !manifestDigestPattern.MatchString(strings.ToLower(e.Digest)) {
			return nil, ErrMissingArtifactDigest
		}
	}
	return entries, nil
}

func (s *ManifestService) collectItems(ctx context.Context, actor uint, src model.GitOpsSource, in ManifestCreateRequest, locks []artifactLockEntry) ([]model.ReleaseManifestItem, string, error) {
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
	files, err := s.remote.ReadRemoteFiles(ctx, src, src.Commit, src.Tree, nil)
	if err != nil {
		return nil, "", ErrSourceUnavailable
	}
	filePaths := make([]string, 0, len(files))
	for p := range files {
		filePaths = append(filePaths, p)
	}
	sort.Strings(filePaths)
	for _, target := range in.TargetIDs {
		for _, p := range filePaths {
			sum := sha256.Sum256([]byte(files[p]))
			items = append(items, model.ReleaseManifestItem{TargetID: target, Kind: "config", Path: p, Digest: hex.EncodeToString(sum[:]), Source: "git"})
		}
		if s.workspace != nil {
			preview, e := s.workspace.EffectiveConfigByType(ctx, actor, in.Environment, "", target, "")
			if e != nil {
				return nil, "", e
			}
			for _, effective := range preview.Items {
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
		for _, status := range result.References {
			if !status.Available {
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
	configItems := sortedManifestConfigItems(items)
	configDigest, err := digestJSON(configItems)
	return items, configDigest, err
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
	if err := db.Where("instance_id IN ?", targets).Find(&overrides).Error; err != nil {
		return nil, err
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

func (s *ManifestService) collectTargets(ctx context.Context, ids []uint) (string, []model.ReleaseManifestTargetSnapshot, error) {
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
	views := make([]map[string]any, 0, len(ids))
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
		views = append(views, map[string]any{"targetId": id, "status": status, "online": online, "capabilitiesDigest": capDigest, "snapshotDigest": snapDigest})
		out = append(out, model.ReleaseManifestTargetSnapshot{TargetID: id, InstanceRevision: uint64(i.UpdatedAt.UnixNano()), Status: status, Online: online, Authorized: true, CapabilitiesDigest: capDigest, SnapshotDigest: snapDigest, DriftState: "unknown"})
	}
	sort.Slice(views, func(i, j int) bool { return views[i]["targetId"].(uint) < views[j]["targetId"].(uint) })
	digest, err := digestJSON(views)
	return digest, out, err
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
	manifest, err := s.Get(ctx, id)
	if err != nil || actor == 0 || manifest.CreatedBy != actor {
		return nil, ErrNotFound
	}
	var targets []model.ReleaseManifestTargetSnapshot
	if err := s.db.WithContext(ctx).Where("manifest_id = ?", id).Find(&targets).Error; err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, ErrNotFound
	}
	for _, target := range targets {
		if !manifestTargetAllowed(ctx, target.TargetID) {
			return nil, ErrNotFound
		}
	}
	return manifest, nil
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
	manifest, err := s.GetVisible(ctx, actor, id)
	if err != nil {
		return ManifestVerification{}, err
	}
	var snaps []model.ReleaseManifestTargetSnapshot
	if err := s.db.WithContext(ctx).Where("manifest_id = ?", id).Find(&snaps).Error; err != nil {
		return ManifestVerification{}, err
	}
	reasons := make([]ManifestReason, 0)
	var src model.GitOpsSource
	if err := s.db.WithContext(ctx).First(&src, singletonID).Error; err != nil || src.Commit != manifest.SourceCommit || src.Tree != manifest.SourceTree || src.Revision != manifest.Revision {
		reasons = append(reasons, ManifestReason{Code: string(ErrInputChanged), Message: "来源提交或修订已变化"})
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
		if uint64(inst.UpdatedAt.UnixNano()) != snap.InstanceRevision {
			reasons = append(reasons, ManifestReason{TargetID: snap.TargetID, Code: string(ErrInputChanged), Message: "目标快照已漂移"})
		}
	}
	state := "verified"
	if len(reasons) > 0 {
		state = ManifestStateInvalid
	}
	raw, _ := json.Marshal(reasons)
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.ReleaseManifest{}).Where("id = ?", id).Update("state", state).Error; err != nil {
			return err
		}
		return tx.Create(&model.ReleaseManifestVerification{ManifestID: id, State: state, Reasons: string(raw), VerifiedBy: actor, VerifiedAt: time.Now().UTC()}).Error
	}); err != nil {
		return ManifestVerification{}, err
	}
	return ManifestVerification{ManifestID: id, State: state, Reasons: reasons, VerifiedAt: time.Now().UTC()}, nil
}

func (s *ManifestService) Supersede(ctx context.Context, actor, id uint, reason string) (*model.ReleaseManifest, error) {
	if actor == 0 || strings.TrimSpace(reason) == "" || len(reason) > 512 {
		return nil, ErrInvalidRequest
	}
	manifest, err := s.GetVisible(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if manifest.State == ManifestStateSuperseded {
		return manifest, nil
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.ReleaseManifest{}).Where("id = ? AND state <> ?", id, ManifestStateSuperseded).Update("state", ManifestStateSuperseded).Error; err != nil {
			return err
		}
		return tx.Create(&model.ReleaseManifestSupersession{ManifestID: id, SupersedesID: manifest.SupersedesID, Reason: reason, CreatedBy: actor, CreatedAt: time.Now().UTC()}).Error
	})
	if err != nil {
		return nil, err
	}
	manifest.State = ManifestStateSuperseded
	return manifest, nil
}

func manifestErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprint(err)
}
