package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var (
	// ErrArtifactPackageNotFound 表示制品包不存在。
	ErrArtifactPackageNotFound = errors.New("制品包不存在")
	// ErrArtifactSourceNotFound 表示制品来源不存在。
	ErrArtifactSourceNotFound = errors.New("制品来源不存在")
	// ErrArtifactVersionNotFound 表示制品版本不存在。
	ErrArtifactVersionNotFound = errors.New("制品版本不存在")
	// ErrArtifactVersionNotCached 表示版本尚未由 CP 校验并缓存。
	ErrArtifactVersionNotCached = errors.New("制品版本尚未缓存")
	// ErrArtifactVersionInUse 表示版本仍被默认项或运行对象引用。
	ErrArtifactVersionInUse = errors.New("制品版本仍被引用")
	// ErrArtifactProviderUnsupported 表示来源类型尚未实现。
	ErrArtifactProviderUnsupported = errors.New("制品来源类型不受支持")
	// ErrArtifactSourceNotSyncable 表示该来源不支持手动同步。
	ErrArtifactSourceNotSyncable = errors.New("制品来源不支持同步")
	// ErrArtifactReleaseInvalid 表示来源返回的版本元数据不满足部署要求。
	ErrArtifactReleaseInvalid = errors.New("制品发布元数据无效")
	// ErrArtifactLocalUploadInvalid 表示本地上传参数不满足 ServerProbe 制品要求。
	ErrArtifactLocalUploadInvalid = errors.New("本地上传制品参数无效")
	// ErrArtifactLocalUploadTooLarge 表示本地上传文件超过大小限制。
	ErrArtifactLocalUploadTooLarge = errors.New("本地上传制品超过大小限制")
	// ErrArtifactVersionAlreadyExists 表示同一来源中已存在同名版本。
	ErrArtifactVersionAlreadyExists = errors.New("制品版本已存在")
	// ErrArtifactBootstrapNoVersion 表示来源里没有任何可用于部署的正式版本。
	ErrArtifactBootstrapNoVersion = errors.New("没有可用的 ServerProbe 正式版本")
	// ErrArtifactBootstrapMissingDigest 表示来源版本缺少 SHA-256，无法校验下载内容。
	ErrArtifactBootstrapMissingDigest = errors.New("ServerProbe 版本缺少 SHA-256 摘要")
)

// ServerProbeUploadMaxSize 限制单个本地上传的 ServerProbe jar 为 64 MiB。
const ServerProbeUploadMaxSize int64 = 64 << 20

// serverProbeCacheTimeout 是单次缓存下载的自限上限。
// 缓存下载脱离 HTTP 请求生命周期后必须自带边界，否则异常慢的源会无限占用连接与 goroutine。
// ServerProbe jar 为数十 MB 量级（v0.3.0 约 39MB），慢链路上实测可达十分钟量级，
// 故与备份等长耗时操作同取 30 分钟口径，既覆盖极慢链路也避免请求无限悬挂。
const serverProbeCacheTimeout = 30 * time.Minute

// ArtifactRelease 是 provider 归一后的一个可下载发布资产。
type ArtifactRelease struct {
	Version    string
	ReleaseRef string
	AssetName  string
	URL        string
	SHA256     string
}

// ArtifactVersionProvider 将外部来源归一为可入库的发布列表。
type ArtifactVersionProvider interface {
	ListVersions(ctx context.Context, source model.ArtifactSource) ([]ArtifactRelease, error)
}

// ProbeVersionOrigin 标识实例版本的解析层级，供 API 和 UI 解释继承状态。
type ProbeVersionOrigin string

const (
	ProbeVersionOriginGlobal   ProbeVersionOrigin = "global"
	ProbeVersionOriginNode     ProbeVersionOrigin = "node"
	ProbeVersionOriginInstance ProbeVersionOrigin = "instance"
)

// ArtifactVersionService 管理逻辑制品包、来源和版本，并复用 AssetService 保存校验后的字节。
type ArtifactVersionService struct {
	db            *gorm.DB
	assets        *AssetService
	mu            sync.RWMutex
	providers     map[string]ArtifactVersionProvider
	cacheMu       sync.Mutex
	probeTokenMu  sync.Mutex
	probeTokenKey []byte
}

// NewArtifactVersionService 创建制品版本库服务。
func NewArtifactVersionService(db *gorm.DB, assets *AssetService) *ArtifactVersionService {
	return &ArtifactVersionService{
		db:        db,
		assets:    assets,
		providers: map[string]ArtifactVersionProvider{},
	}
}

// SetProvider 注册或替换一个来源 provider；主要供主程序装配与测试使用。
func (s *ArtifactVersionService) SetProvider(name string, provider ArtifactVersionProvider) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if provider == nil {
		delete(s.providers, name)
		return
	}
	s.providers[name] = provider
}

// EnsureDefaultServerProbe 幂等创建首个 ServerProbe 包和官方 GitHub 来源。
func (s *ArtifactVersionService) EnsureDefaultServerProbe() (*model.ArtifactPackage, *model.ArtifactSource, error) {
	if s.db == nil {
		return nil, nil, errors.New("制品版本库未配置数据库")
	}
	var pkg model.ArtifactPackage
	err := s.db.Where("artifact_packages.key = ?", model.ServerProbePackageKey).First(&pkg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		pkg = model.ArtifactPackage{
			Key:       model.ServerProbePackageKey,
			Name:      "ServerProbe",
			AssetType: model.AssetTypeServerProbe,
		}
		if err := s.db.Create(&pkg).Error; err != nil {
			return nil, nil, fmt.Errorf("创建 ServerProbe 制品包失败: %w", err)
		}
	} else if err != nil {
		return nil, nil, fmt.Errorf("查询 ServerProbe 制品包失败: %w", err)
	}

	config, _ := json.Marshal(githubReleaseSourceConfig{Repository: "wcpe/ServerProbe"})
	var source model.ArtifactSource
	err = s.db.Where("package_id = ? AND name = ?", pkg.ID, "官方 GitHub Releases").First(&source).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		source = model.ArtifactSource{
			PackageID: pkg.ID,
			Provider:  model.ArtifactProviderGitHubRelease,
			Name:      "官方 GitHub Releases",
			Config:    string(config),
			Enabled:   true,
		}
		if err := s.db.Create(&source).Error; err != nil {
			return nil, nil, fmt.Errorf("创建 ServerProbe 默认来源失败: %w", err)
		}
	} else if err != nil {
		return nil, nil, fmt.Errorf("查询 ServerProbe 默认来源失败: %w", err)
	}
	if _, err := s.ensureLocalServerProbeSource(pkg.ID); err != nil {
		return nil, nil, err
	}
	return &pkg, &source, nil
}

// UploadLocalServerProbe 将平台管理员上传的 jar 直接写入 CAS，并登记为可立即选择的本地版本。
func (s *ArtifactVersionService) UploadLocalServerProbe(version, filename string, reader io.Reader) (*model.ArtifactVersion, error) {
	version = strings.TrimSpace(version)
	filename = localUploadFilename(filename)
	if version == "" || len(version) > 128 || filename == "" || !strings.EqualFold(filepath.Ext(filename), ".jar") {
		return nil, ErrArtifactLocalUploadInvalid
	}
	if reader == nil {
		return nil, ErrArtifactLocalUploadInvalid
	}
	if s.assets == nil {
		return nil, errors.New("制品版本库未配置 CAS 服务")
	}

	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	pkg, _, err := s.EnsureDefaultServerProbe()
	if err != nil {
		return nil, err
	}
	source, err := s.ensureLocalServerProbeSource(pkg.ID)
	if err != nil {
		return nil, err
	}
	var existing model.ArtifactVersion
	err = s.db.Where("source_id = ? AND version = ?", source.ID, version).First(&existing).Error
	if err == nil {
		return nil, ErrArtifactVersionAlreadyExists
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("查询本地上传版本失败: %w", err)
	}

	asset, err := s.assets.Ingest(&serverProbeUploadReader{reader: reader, remaining: ServerProbeUploadMaxSize}, IngestParams{
		Type:        pkg.AssetType,
		Name:        pkg.Name,
		Version:     version,
		Filename:    filename,
		ContentType: "application/java-archive",
		SourceURL:   "local://upload",
	})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	entry := &model.ArtifactVersion{
		PackageID:      pkg.ID,
		SourceID:       source.ID,
		Version:        version,
		ReleaseRef:     "local-upload",
		AssetName:      filename,
		ExpectedSHA256: asset.SHA256,
		SourceURL:      fmt.Sprintf("local://upload/%d", asset.ID),
		AssetID:        asset.ID,
		CachedAt:       &now,
	}
	if err := s.db.Create(entry).Error; err != nil {
		return nil, fmt.Errorf("登记本地上传版本失败: %w", err)
	}
	return s.versionByID(entry.ID)
}

func (s *ArtifactVersionService) ensureLocalServerProbeSource(packageID uint) (*model.ArtifactSource, error) {
	var source model.ArtifactSource
	err := s.db.Where("package_id = ? AND name = ?", packageID, "本地上传").First(&source).Error
	if err == nil {
		if source.Provider != model.ArtifactProviderLocalUpload {
			return nil, fmt.Errorf("本地上传来源名称冲突")
		}
		return &source, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("查询 ServerProbe 本地上传来源失败: %w", err)
	}
	source = model.ArtifactSource{
		PackageID: packageID,
		Provider:  model.ArtifactProviderLocalUpload,
		Name:      "本地上传",
		Config:    "{}",
		Enabled:   true,
	}
	if err := s.db.Create(&source).Error; err != nil {
		return nil, fmt.Errorf("创建 ServerProbe 本地上传来源失败: %w", err)
	}
	return &source, nil
}

func localUploadFilename(filename string) string {
	return filepath.Base(strings.ReplaceAll(strings.TrimSpace(filename), "\\", "/"))
}

type serverProbeUploadReader struct {
	reader    io.Reader
	remaining int64
}

func (r *serverProbeUploadReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		var probe [1]byte
		n, err := r.reader.Read(probe[:])
		if n > 0 {
			return 0, ErrArtifactLocalUploadTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.reader.Read(p)
	r.remaining -= int64(n)
	return n, err
}

// SyncSource 同步来源元数据；同步不下载 jar，也不自动改变默认版本。
func (s *ArtifactVersionService) SyncSource(ctx context.Context, sourceID uint) (int, error) {
	source, err := s.sourceByID(sourceID)
	if err != nil {
		return 0, err
	}
	if !source.Enabled {
		return 0, errors.New("制品来源已禁用")
	}
	if source.Provider != model.ArtifactProviderGitHubRelease {
		return 0, ErrArtifactSourceNotSyncable
	}
	provider := s.provider(source.Provider)
	if provider == nil {
		return 0, fmt.Errorf("%w: %s", ErrArtifactProviderUnsupported, source.Provider)
	}
	releases, err := provider.ListVersions(ctx, *source)
	if err != nil {
		s.recordSourceError(source.ID, err)
		return 0, err
	}
	created := 0
	for _, release := range releases {
		if err := validateArtifactRelease(release); err != nil {
			s.recordSourceError(source.ID, err)
			return 0, err
		}
		// GitHub 的摘要可能带 sha256: 前缀，登记、更新和缓存复核必须使用同一种表示。
		digest := normalizeSHA256(release.SHA256)
		var existing model.ArtifactVersion
		err := s.db.Where("source_id = ? AND version = ?", source.ID, release.Version).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			entry := model.ArtifactVersion{
				PackageID:      source.PackageID,
				SourceID:       source.ID,
				Version:        release.Version,
				ReleaseRef:     release.ReleaseRef,
				AssetName:      release.AssetName,
				ExpectedSHA256: digest,
				SourceURL:      release.URL,
			}
			if err := s.db.Create(&entry).Error; err != nil {
				return created, fmt.Errorf("登记制品版本失败: %w", err)
			}
			created++
			continue
		}
		if err != nil {
			return created, fmt.Errorf("查询制品版本失败: %w", err)
		}
		if existing.AssetID != 0 && normalizeSHA256(existing.ExpectedSHA256) != digest {
			return created, fmt.Errorf("%w: 已缓存版本 %s 的来源摘要发生变化", ErrArtifactReleaseInvalid, existing.Version)
		}
		if existing.AssetID == 0 {
			if err := s.db.Model(&existing).Updates(map[string]any{
				"release_ref":     release.ReleaseRef,
				"asset_name":      release.AssetName,
				"expected_sha256": digest,
				"source_url":      release.URL,
				"last_error":      "",
			}).Error; err != nil {
				return created, fmt.Errorf("更新制品版本元数据失败: %w", err)
			}
		}
	}
	now := time.Now()
	if err := s.db.Model(&model.ArtifactSource{}).Where("id = ?", source.ID).Updates(map[string]any{"last_synced_at": now, "last_error": ""}).Error; err != nil {
		return created, fmt.Errorf("更新来源同步状态失败: %w", err)
	}
	return created, nil
}

// ServerProbeBootstrapResult 是一次「一键准备 ServerProbe」的结果，供 API 与任务中心直接展示。
//
// 只描述可核验的事实：选了哪个版本、摘要、字节是否已在 CAS、默认版本是否被本次改动。
// 「公共基址/插件桥是否就绪」属于部署条件，由调用方（API 层）另行补充，不在这里猜测。
type ServerProbeBootstrapResult struct {
	PackageID uint `json:"packageId"`
	VersionID uint `json:"versionId"`
	// Version 是版本号（如 0.9.0），AssetName 是 jar 文件名。
	Version   string `json:"version"`
	AssetName string `json:"assetName"`
	SHA256    string `json:"sha256"`
	// SourceProvider 记录版本来自哪类来源（github-release / local-upload）。
	SourceProvider string `json:"sourceProvider"`
	// Reused 为 true 表示字节早已在 CAS，本次只做了校验与解析，没有重新下载。
	Reused bool `json:"reused"`
	// DefaultVersionSet 为 true 表示本次顺带设置了全局默认；已有默认时恒为 false。
	DefaultVersionSet bool `json:"defaultVersionSet"`
	// DefaultVersionID 是执行后的全局默认版本（可能来自本次设置，也可能是管理员原有选择）。
	DefaultVersionID uint `json:"defaultVersionId"`
}

// EnsureServerProbeReady 幂等地把 ServerProbe 准备到「可立即部署」：包与来源存在、
// 版本元数据已同步、目标版本已校验并写入 CAS、全局默认为空时补一个默认。
//
// ## 为什么不直接复用现有操作序列
// 首次使用需要手工点四次（同步来源 → 选版本 → 缓存 → 设默认），任何一步漏掉，
// 建服时要么没有版本可下发、要么下载地址拼不出来。本方法把这条链收拢成一个幂等入口，
// 内部仍只调用既有方法（SyncSource / CacheVersion / SetPackageDefaultVersion），
// 不引入第二套制品存储或下载通道。
//
// ## 版本选择
// - requestedVersion 非空：按版本号精确匹配（可带或不带 v 前缀）。
// - 为空：取最新合法的正式非预发布版本；预发布/快照只在不指定版本时才被跳过。
//
// ## 默认版本
// 只在全局默认为空时设置——管理员已有的默认是显式决定，绝不静默改写。
func (s *ArtifactVersionService) EnsureServerProbeReady(ctx context.Context, requestedVersion string) (*ServerProbeBootstrapResult, error) {
	pkg, source, err := s.EnsureDefaultServerProbe()
	if err != nil {
		return nil, err
	}
	// 同步失败不直接终止：已有版本记录（此前同步过）时仍可继续准备；
	// 但没有任何版本时，同步错误就是唯一可解释的原因，原样返回。
	//
	// 例外是元数据本身无效（缺摘要/缺字段/已缓存版本摘要变化）：这代表来源当前发布的内容
	// 不可部署，继续只会拿着旧记录装作准备好了，必须如实失败。
	if _, err := s.SyncSource(ctx, source.ID); err != nil {
		if errors.Is(err, ErrArtifactReleaseInvalid) {
			return nil, err
		}
		var count int64
		if countErr := s.db.Model(&model.ArtifactVersion{}).Where("package_id = ?", pkg.ID).Count(&count).Error; countErr != nil {
			return nil, countErr
		}
		if count == 0 {
			// 包装一层说明是哪一步失败：调用方（建服任务/前端）据此直接给出下一步动作。
			return nil, fmt.Errorf("同步 ServerProbe 版本失败: %w", err)
		}
	}
	version, err := s.selectServerProbeVersion(pkg.ID, requestedVersion)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(version.ExpectedSHA256) == "" {
		return nil, fmt.Errorf("%w: %s", ErrArtifactBootstrapMissingDigest, version.Version)
	}
	reused := version.AssetID != 0
	cached, err := s.CacheVersion(ctx, version.ID)
	if err != nil {
		return nil, err
	}
	defaultSet := false
	var current model.ArtifactPackage
	if err := s.db.First(&current, pkg.ID).Error; err != nil {
		return nil, fmt.Errorf("查询 ServerProbe 制品包失败: %w", err)
	}
	if current.DefaultVersionID == 0 {
		if err := s.SetPackageDefaultVersion(pkg.ID, cached.ID); err != nil {
			return nil, err
		}
		defaultSet = true
		current.DefaultVersionID = cached.ID
	}
	return &ServerProbeBootstrapResult{
		PackageID:         pkg.ID,
		VersionID:         cached.ID,
		Version:           cached.Version,
		AssetName:         cached.AssetName,
		SHA256:            normalizeSHA256(cached.ExpectedSHA256),
		SourceProvider:    source.Provider,
		Reused:            reused,
		DefaultVersionSet: defaultSet,
		DefaultVersionID:  current.DefaultVersionID,
	}, nil
}

// PlatformPublicBaseURL 返回平台公共基址设置（未配置或非法时为空串）。
//
// 供准备探针的 API 预检「Worker 能否回拉下载地址」：没有基址时部署必然失败，
// 与其让建服任务到探针阶段才报错，不如在准备阶段就说清楚。
func (s *ArtifactVersionService) PlatformPublicBaseURL() string {
	if s.db == nil {
		return ""
	}
	var setting model.PlatformSetting
	if err := s.db.First(&setting, "key = ?", SettingKeyPlatformPublicBaseURL).Error; err != nil {
		return ""
	}
	value := strings.TrimSpace(setting.Value)
	if validatePublicBaseURL(value) != nil {
		return ""
	}
	return value
}

// selectServerProbeVersion 在指定版本号时精确匹配，否则取最新正式（非预发布）版本。
func (s *ArtifactVersionService) selectServerProbeVersion(packageID uint, requestedVersion string) (*model.ArtifactVersion, error) {
	var versions []model.ArtifactVersion
	if err := s.db.Where("package_id = ?", packageID).Order("id DESC").Find(&versions).Error; err != nil {
		return nil, fmt.Errorf("查询制品版本失败: %w", err)
	}
	wanted := strings.TrimPrefix(strings.TrimSpace(requestedVersion), "v")
	if wanted != "" {
		for index := range versions {
			if strings.TrimPrefix(versions[index].Version, "v") == wanted {
				return &versions[index], nil
			}
		}
		return nil, fmt.Errorf("%w: %s", ErrArtifactVersionNotFound, requestedVersion)
	}
	for index := range versions {
		if !isPrereleaseVersion(versions[index].Version) {
			return &versions[index], nil
		}
	}
	return nil, ErrArtifactBootstrapNoVersion
}

// isPrereleaseVersion 判定预发布/快照版本（如 0.9.0-rc1、0.0.0-dev.59234a3f）。
//
// 依据：正式版本号是纯数字与点（可带 v 前缀）。建服自动安装只应挑这种版本，
// 预发布可能不可运行或已被后续正式版取代。
func isPrereleaseVersion(version string) bool {
	trimmed := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if trimmed == "" {
		return true
	}
	for _, segment := range strings.Split(trimmed, ".") {
		if segment == "" {
			return true
		}
		for _, r := range segment {
			if r < '0' || r > '9' {
				return true
			}
		}
	}
	return false
}

// ListVersions 按版本入库时间倒序返回某包的版本，并携带已缓存的 CAS asset。
func (s *ArtifactVersionService) ListVersions(packageID uint) ([]model.ArtifactVersion, error) {
	var versions []model.ArtifactVersion
	if err := s.db.Preload("Asset").Where("package_id = ?", packageID).Order("id DESC").Find(&versions).Error; err != nil {
		return nil, fmt.Errorf("查询制品版本失败: %w", err)
	}
	return versions, nil
}

// ServerProbeCatalog 返回首个接入制品包及其来源和版本列表。
func (s *ArtifactVersionService) ServerProbeCatalog() (*model.ArtifactPackage, []model.ArtifactSource, []model.ArtifactVersion, error) {
	pkg, _, err := s.EnsureDefaultServerProbe()
	if err != nil {
		return nil, nil, nil, err
	}
	var sources []model.ArtifactSource
	if err := s.db.Where("package_id = ?", pkg.ID).Order("id ASC").Find(&sources).Error; err != nil {
		return nil, nil, nil, fmt.Errorf("查询制品来源失败: %w", err)
	}
	versions, err := s.ListVersions(pkg.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	return pkg, sources, versions, nil
}

// NodeProbeVersion 返回 Worker 为后续新实例指定的版本 ID；0 表示继承全局默认。
func (s *ArtifactVersionService) NodeProbeVersion(nodeID uint) (uint, error) {
	var node model.Node
	if err := s.db.Select("probe_version_id").First(&node, nodeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, ErrNodeNotFound
		}
		return 0, fmt.Errorf("查询 Worker 探针版本失败: %w", err)
	}
	return node.ProbeVersionID, nil
}

// InstanceProbeVersion 返回实例显式覆盖的版本 ID；0 表示继承 Worker 或全局默认。
func (s *ArtifactVersionService) InstanceProbeVersion(instanceID uint) (uint, error) {
	var instance model.Instance
	if err := s.db.Select("probe_version_id").First(&instance, instanceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, ErrInstanceNotFound
		}
		return 0, fmt.Errorf("查询实例探针版本失败: %w", err)
	}
	return instance.ProbeVersionID, nil
}

// CacheVersion 下载、校验并把指定版本写入 CAS；已缓存版本直接返回。
func (s *ArtifactVersionService) CacheVersion(ctx context.Context, versionID uint) (*model.ArtifactVersion, error) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	version, err := s.versionByID(versionID)
	if err != nil {
		return nil, err
	}
	if version.AssetID != 0 {
		return s.versionByID(versionID)
	}
	if s.assets == nil {
		return nil, errors.New("制品版本库未配置 CAS 服务")
	}
	pkg, err := s.packageByID(version.PackageID)
	if err != nil {
		return nil, err
	}
	// 下载不绑定调用方（HTTP 请求）生命周期：ServerProbe jar 数十 MB，耗时常超浏览器侧
	// 超时，客户端一断连就会取消请求 ctx，沿用它会把已开始的下载掐断成
	// 「写入临时文件失败: context canceled」，版本永远停在「尚未缓存」。
	// 脱离取消链后客户端断连只影响响应回传，下载仍会跑完并落库；同时用自有超时兜底。
	downloadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), serverProbeCacheTimeout)
	defer cancel()
	asset, err := s.assets.IngestFromURL(downloadCtx, version.SourceURL, IngestParams{
		Type:           pkg.AssetType,
		Name:           pkg.Name,
		Version:        version.Version,
		Filename:       version.AssetName,
		ContentType:    "application/java-archive",
		SourceURL:      version.SourceURL,
		ExpectedSHA256: version.ExpectedSHA256,
	})
	if err != nil {
		s.recordVersionError(version.ID, err)
		return nil, err
	}
	now := time.Now()
	if err := s.db.Model(&model.ArtifactVersion{}).Where("id = ?", version.ID).Updates(map[string]any{
		"asset_id":   asset.ID,
		"cached_at":  now,
		"last_error": "",
	}).Error; err != nil {
		return nil, fmt.Errorf("登记制品缓存失败: %w", err)
	}
	return s.versionByID(version.ID)
}

// SetPackageDefaultVersion 设置包的全局默认版本；版本必须已缓存且属于该包。
func (s *ArtifactVersionService) SetPackageDefaultVersion(packageID, versionID uint) error {
	if _, err := s.cachedVersionInPackage(packageID, versionID); err != nil {
		return err
	}
	if err := s.db.Model(&model.ArtifactPackage{}).Where("id = ?", packageID).Update("default_version_id", versionID).Error; err != nil {
		return fmt.Errorf("设置制品包默认版本失败: %w", err)
	}
	return nil
}

// SetNodeProbeVersion 设置 Worker 后续新实例的默认版本；0 表示继承全局。
func (s *ArtifactVersionService) SetNodeProbeVersion(nodeID, versionID uint) error {
	if versionID != 0 {
		pkg, _, err := s.EnsureDefaultServerProbe()
		if err != nil {
			return err
		}
		if _, err := s.cachedVersionInPackage(pkg.ID, versionID); err != nil {
			return err
		}
	}
	result := s.db.Model(&model.Node{}).Where("id = ?", nodeID).Update("probe_version_id", versionID)
	if result.Error != nil {
		return fmt.Errorf("设置 Worker 探针版本失败: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrNodeNotFound
	}
	return nil
}

// SetInstanceProbeVersion 设置实例显式版本；0 表示切回继承。
// 部署编排由调用方在保存成功后按 ResolveInstanceProbeVersion 的结果发起。
func (s *ArtifactVersionService) SetInstanceProbeVersion(instanceID, versionID uint) error {
	if versionID != 0 {
		pkg, _, err := s.EnsureDefaultServerProbe()
		if err != nil {
			return err
		}
		if _, err := s.cachedVersionInPackage(pkg.ID, versionID); err != nil {
			return err
		}
	}
	result := s.db.Model(&model.Instance{}).Where("id = ?", instanceID).Update("probe_version_id", versionID)
	if result.Error != nil {
		return fmt.Errorf("设置实例探针版本失败: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// ResolveInstanceProbeVersion 按实例 → Worker → 全局顺序解析一个已缓存的有效版本。
func (s *ArtifactVersionService) ResolveInstanceProbeVersion(instanceID uint) (*model.ArtifactVersion, ProbeVersionOrigin, error) {
	var inst model.Instance
	if err := s.db.First(&inst, instanceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", ErrInstanceNotFound
		}
		return nil, "", fmt.Errorf("查询实例失败: %w", err)
	}
	if inst.ProbeVersionID != 0 {
		version, err := s.cachedVersion(inst.ProbeVersionID)
		return version, ProbeVersionOriginInstance, err
	}
	var node model.Node
	if err := s.db.First(&node, inst.NodeID).Error; err != nil {
		return nil, "", fmt.Errorf("查询实例所属 Worker 失败: %w", err)
	}
	if node.ProbeVersionID != 0 {
		version, err := s.cachedVersion(node.ProbeVersionID)
		return version, ProbeVersionOriginNode, err
	}
	pkg, _, err := s.EnsureDefaultServerProbe()
	if err != nil {
		return nil, "", err
	}
	if pkg.DefaultVersionID == 0 {
		return nil, "", ErrArtifactVersionNotCached
	}
	version, err := s.cachedVersion(pkg.DefaultVersionID)
	return version, ProbeVersionOriginGlobal, err
}

// DeleteVersion 删除未被默认项、Worker 或实例引用的版本记录；CAS 文件由既有制品生命周期管理。
func (s *ArtifactVersionService) DeleteVersion(versionID uint) error {
	version, err := s.versionByID(versionID)
	if err != nil {
		return err
	}
	var count int64
	if err := s.db.Model(&model.ArtifactPackage{}).Where("default_version_id = ?", version.ID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrArtifactVersionInUse
	}
	if err := s.db.Model(&model.Node{}).Where("probe_version_id = ?", version.ID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrArtifactVersionInUse
	}
	if err := s.db.Model(&model.Instance{}).Where("probe_version_id = ?", version.ID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrArtifactVersionInUse
	}
	if err := s.db.Delete(&model.ArtifactVersion{}, version.ID).Error; err != nil {
		return fmt.Errorf("删除制品版本失败: %w", err)
	}
	return nil
}

func (s *ArtifactVersionService) sourceByID(id uint) (*model.ArtifactSource, error) {
	var source model.ArtifactSource
	if err := s.db.First(&source, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrArtifactSourceNotFound
		}
		return nil, fmt.Errorf("查询制品来源失败: %w", err)
	}
	return &source, nil
}

func (s *ArtifactVersionService) packageByID(id uint) (*model.ArtifactPackage, error) {
	var pkg model.ArtifactPackage
	if err := s.db.First(&pkg, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrArtifactPackageNotFound
		}
		return nil, fmt.Errorf("查询制品包失败: %w", err)
	}
	return &pkg, nil
}

func (s *ArtifactVersionService) versionByID(id uint) (*model.ArtifactVersion, error) {
	var version model.ArtifactVersion
	if err := s.db.Preload("Asset").First(&version, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrArtifactVersionNotFound
		}
		return nil, fmt.Errorf("查询制品版本失败: %w", err)
	}
	return &version, nil
}

func (s *ArtifactVersionService) cachedVersionInPackage(packageID, versionID uint) (*model.ArtifactVersion, error) {
	version, err := s.cachedVersion(versionID)
	if err != nil {
		return nil, err
	}
	if version.PackageID != packageID {
		return nil, fmt.Errorf("%w: 版本不属于目标制品包", ErrArtifactVersionNotFound)
	}
	return version, nil
}

func (s *ArtifactVersionService) cachedVersion(versionID uint) (*model.ArtifactVersion, error) {
	version, err := s.versionByID(versionID)
	if err != nil {
		return nil, err
	}
	if version.AssetID == 0 || version.Asset == nil {
		return nil, ErrArtifactVersionNotCached
	}
	return version, nil
}

func (s *ArtifactVersionService) provider(name string) ArtifactVersionProvider {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.providers[name]
}

func (s *ArtifactVersionService) recordSourceError(sourceID uint, cause error) {
	_ = s.db.Model(&model.ArtifactSource{}).Where("id = ?", sourceID).Update("last_error", truncateArtifactError(cause)).Error
}

func (s *ArtifactVersionService) recordVersionError(versionID uint, cause error) {
	_ = s.db.Model(&model.ArtifactVersion{}).Where("id = ?", versionID).Update("last_error", truncateArtifactError(cause)).Error
}

func validateArtifactRelease(release ArtifactRelease) error {
	if strings.TrimSpace(release.Version) == "" || strings.TrimSpace(release.ReleaseRef) == "" || strings.TrimSpace(release.AssetName) == "" || strings.TrimSpace(release.URL) == "" {
		return ErrArtifactReleaseInvalid
	}
	sha := normalizeSHA256(release.SHA256)
	if len(sha) != 64 {
		return ErrArtifactReleaseInvalid
	}
	for _, char := range sha {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
			return ErrArtifactReleaseInvalid
		}
	}
	return nil
}

func normalizeSHA256(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	return strings.TrimPrefix(value, "sha256:")
}

func truncateArtifactError(cause error) string {
	if cause == nil {
		return ""
	}
	value := cause.Error()
	if len(value) > 512 {
		return value[:512]
	}
	return value
}
