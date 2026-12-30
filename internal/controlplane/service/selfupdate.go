package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	cpembed "github.com/wcpe/JianManager/internal/controlplane/embed"
	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/platform/httpclient"
	"github.com/wcpe/JianManager/internal/platform/selfupdate"
	"github.com/wcpe/JianManager/internal/version"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var (
	// ErrUpdateNotConfigured 未配置更新源（feed_url 为空），无法检查/执行更新。
	ErrUpdateNotConfigured = errors.New("未配置更新源")
	// ErrUpdateNoArtifact feed 中无匹配目标平台（component+os+arch）的制品。
	ErrUpdateNoArtifact = errors.New("更新源无匹配本平台的制品")
	// ErrUpdateAlreadyLatest 目标已是最新版本（无更高版本可升）。
	ErrUpdateAlreadyLatest = errors.New("已是最新版本")
	// ErrNoBackup 无可回滚的备份（CP/节点从未升级过，或备份缺失）。
	ErrNoBackup = selfupdate.ErrNoBackup
)

// errNodeNoBackup 是 Worker 回报「无备份」时 error 文案的前缀标记，
// CP 据此把节点回滚的「无备份」映射为 ErrNoBackup 透出友好码。
const workerNoBackupMarker = "NO_BACKUP"

// errNodeNoBackup 是节点回滚无备份的内部哨兵（测试桩与映射用）。
var errNodeNoBackup = errors.New(workerNoBackupMarker + ": 节点无备份可回滚")

// 自更新组件标识（feed artifact.component 取值）。
const (
	ComponentControlPlane = "control-plane"
	ComponentWorker       = "worker"
)

// Feed 是 release feed 的 JSON 结构（见 spec api.md 契约）。
type Feed struct {
	Version   string         `json:"version"`
	Notes     string         `json:"notes"`
	Artifacts []FeedArtifact `json:"artifacts"`
}

// FeedArtifact 是 feed 中单个平台制品的下载信息。
type FeedArtifact struct {
	Component string `json:"component"` // control-plane | worker
	OS        string `json:"os"`        // runtime.GOOS
	Arch      string `json:"arch"`      // runtime.GOARCH
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
}

// SelfUpdateConfig 是注入自更新服务的更新源配置（对齐 config.UpdateConfig）。
type SelfUpdateConfig struct {
	// GitHubRepo owner/repo；非空即启用 GitHub Releases 源。
	GitHubRepo string
	// Channel GitHub 源渠道：stable（取 /releases/latest）| prerelease（取 /releases/tags/latest）。空=stable。
	Channel string
	// GitHubToken 可选 GitHub API token；非空时请求带 Authorization 提升限流额度。
	GitHubToken string
	// GitHubAPIBase GitHub API 基址（默认 https://api.github.com）；仅测试经 httptest 覆盖。
	GitHubAPIBase string
	// FeedURL release feed JSON 地址（可选回退）：github_repo 为空且 feed_url 非空时走原 feed 路径。
	FeedURL       string
	BinaryBaseURL string
	AllowInsecure bool
}

// SelfUpdateService 面板自更新编排。
// CP 统一编排：检查更新（CP + 各节点版本对比）、CP 自升级、经 gRPC 令 Worker 升级、全网逐节点编排。
type SelfUpdateService struct {
	db             *gorm.DB
	pool           *cpgrpc.ClientPool
	cfg            SelfUpdateConfig
	managedByJmctl bool
	// githubTokenFunc 运行时令牌读取器（settings.github.token 生效值），
	// 非空返回值优先于 cfg.GitHubToken 基线；使设置面板改令牌即时生效。由 main 注入。
	githubTokenFunc func() string
	root            *dataroot.Root
	// httpClient 出站 client（经进程级代理）：拉 feed 与 CP 自身二进制下载共用。
	// 为 nil 时回退 http.DefaultClient（向后兼容）。
	httpClient     *http.Client
	artifactPolicy httpclient.ArtifactPolicy
	// httpProvider 运行时出站持有者：非 nil 时每次取当前 client，
	// 使设置面板改全局代理后立即生效。优先于 httpClient。
	httpProvider func() *http.Client

	// rolloutMu 保护 rollout（全网编排为单例：同一时刻只跑一次全网升级）。
	rolloutMu sync.Mutex
	rollout   *Rollout

	// workerAssetTokenKey 是进程内 Worker 资产短 token 签名密钥；CP 重启后旧 token 自然失效。
	workerAssetTokenKey []byte
	workerAssetTokenMu  sync.Mutex

	// 以下为可注入测试桩；生产为 nil 时走真实现。
	feedFetcher    func(ctx context.Context) (*Feed, error)                      // 覆盖 FetchFeed
	cpUpgradeFn    func(art *FeedArtifact) error                                 // 覆盖 CP 自身下载替换重启
	restartCPFn    func()                                                        // 覆盖 CP 重启动作
	nodeUpgradeFn  func(nodeID uint, wantVersion string) (string, string, error) // 覆盖 rollout 内单节点升级
	cpRollbackFn   func() (toVersion string, err error)                          // 覆盖 CP 自身回滚
	nodeRollbackFn func(nodeID uint) (from, to string, err error)                // 覆盖单节点回滚
	// 内嵌 Worker 资产源；生产为 nil 走 cpembed 真实现。
	embeddedWorkerManifestFn func() *cpembed.WorkerAssetManifest
	embeddedWorkerBinaryFn   func(cpembed.WorkerAssetManifestEntry) []byte
}

// NewSelfUpdateService 创建自更新服务。root 用于 CP 自身下载落 cache/，可为 nil（回退临时目录）。
func NewSelfUpdateService(db *gorm.DB, pool *cpgrpc.ClientPool, cfg SelfUpdateConfig, root *dataroot.Root) *SelfUpdateService {
	return &SelfUpdateService{db: db, pool: pool, cfg: cfg, root: root}
}

// SetHTTPClient 注入出站 client（经进程级代理），供拉 feed 与 CP 自身下载使用。
// 由 main 装配；不调用则回退 http.DefaultClient（向后兼容，测试不受影响）。
func (s *SelfUpdateService) SetHTTPClient(c *http.Client) {
	s.httpClient = c
}

// SetArtifactPolicy 在启动时设置外部制品取件范围。
func (s *SelfUpdateService) SetArtifactPolicy(p httpclient.ArtifactPolicy) { s.artifactPolicy = p }

// SetHTTPClientProvider 注入运行时出站持有者：每次拉 feed/下载取当前 client，
// 使全局代理改动即时生效（CP「检查更新」立即走新代理）。优先于固定 client。
func (s *SelfUpdateService) SetHTTPClientProvider(p func() *http.Client) {
	s.httpProvider = p
}

// SetGitHubTokenProvider 注入运行时令牌读取器（settings.github.token 生效值）：
// 非空返回值优先于启动基线 cfg.GitHubToken，使设置面板改令牌即时生效。由 main 装配。
func (s *SelfUpdateService) SetGitHubTokenProvider(fn func() string) {
	if s == nil {
		return
	}
	s.githubTokenFunc = fn
}

// effectiveGitHubToken 解析当前生效令牌：运行时读取器 > 启动基线；`${ENV_VAR}` 引用经环境变量展开。
func (s *SelfUpdateService) effectiveGitHubToken() string {
	value := ""
	if s != nil && s.githubTokenFunc != nil {
		value = strings.TrimSpace(s.githubTokenFunc())
	}
	if value == "" && s != nil {
		value = strings.TrimSpace(s.cfg.GitHubToken)
	}
	return resolveGitHubTokenValue(value)
}

// outboundClient 返回出站 client：优先运行时持有者（取当前），其次固定注入，再回退 DefaultClient。
func (s *SelfUpdateService) outboundClient() *http.Client {
	if s.httpProvider != nil {
		if c := s.httpProvider(); c != nil {
			return c
		}
	}
	if s.httpClient != nil {
		return s.httpClient
	}
	return http.DefaultClient
}

// Configured 报告是否已配置更新源：github_repo 非空 或 feed_url 非空。
func (s *SelfUpdateService) Configured() bool {
	return strings.TrimSpace(s.cfg.GitHubRepo) != "" || strings.TrimSpace(s.cfg.FeedURL) != ""
}

// sourceLabel 返回当前更新源标识（CheckResult.Source 用）：
// github:owner/repo@channel（GitHub 源）| feed（feed_url 回退）| 空（未配置）。
func (s *SelfUpdateService) sourceLabel() string {
	if repo := strings.TrimSpace(s.cfg.GitHubRepo); repo != "" {
		return fmt.Sprintf("github:%s@%s", repo, s.channel())
	}
	if strings.TrimSpace(s.cfg.FeedURL) != "" {
		return "feed"
	}
	return ""
}

// resolveRelease 取归一 *Feed：feedFetcher 桩优先 → github_repo→GitHub Releases API →
// feed_url→原 feed JSON → 都空 ErrUpdateNotConfigured。
// 替代既有 FetchFeed 作为「取 Feed」的统一入口；FetchFeed 保留为 feed_url 专用实现供回退调用。
func (s *SelfUpdateService) resolveRelease(ctx context.Context) (*Feed, error) {
	if s.feedFetcher != nil {
		return s.feedFetcher(ctx)
	}
	if strings.TrimSpace(s.cfg.GitHubRepo) != "" {
		return s.fetchGitHubRelease(ctx)
	}
	if strings.TrimSpace(s.cfg.FeedURL) != "" {
		return s.FetchFeed(ctx)
	}
	return nil, ErrUpdateNotConfigured
}

// FetchFeed 拉取并解析 feed_url 指向的 release feed JSON（回退路径）。
// GitHub 源走 fetchGitHubRelease；统一入口是 resolveRelease。feed_url 为空返回 ErrUpdateNotConfigured。
func (s *SelfUpdateService) FetchFeed(ctx context.Context) (*Feed, error) {
	if s.feedFetcher != nil {
		return s.feedFetcher(ctx)
	}
	if strings.TrimSpace(s.cfg.FeedURL) == "" {
		return nil, ErrUpdateNotConfigured
	}
	if !s.cfg.AllowInsecure && !strings.HasPrefix(strings.ToLower(s.cfg.FeedURL), "https://") {
		return nil, selfupdate.ErrInsecureURL
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.FeedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("构造 feed 请求失败: %w", httpclient.ArtifactError(err))
	}
	client, closeClient := s.updateClient(req.URL.String())
	defer closeClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉取更新源失败: %w", httpclient.ArtifactError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("拉取更新源失败: HTTP %d", resp.StatusCode)
	}
	var feed Feed
	if err := json.NewDecoder(resp.Body).Decode(&feed); err != nil {
		return nil, fmt.Errorf("解析更新源失败: %w", err)
	}
	return &feed, nil
}

// SelectArtifact 从 feed 精确匹配 component+os+arch 的制品。无匹配返回 (nil,false)。
func SelectArtifact(feed *Feed, component, goos, goarch string) (*FeedArtifact, bool) {
	if feed == nil {
		return nil, false
	}
	for i := range feed.Artifacts {
		a := &feed.Artifacts[i]
		if strings.EqualFold(a.Component, component) &&
			strings.EqualFold(a.OS, goos) &&
			strings.EqualFold(a.Arch, goarch) {
			return a, true
		}
	}
	return nil, false
}

// versionDiffers 报告 current 与 latest 规范化后是否不同（用于「是否同一版本」校验，
// 如 feed 版本与指定 wantVersion 是否一致）。不表示「可升级」——可升级请用 versionIsUpgrade。
func versionDiffers(current, latest string) bool {
	c := normalizeVersionCore(current)
	l := normalizeVersionCore(latest)
	return l != "" && c != l
}

// normalizeVersionCore 去掉首尾空白、可选 v 前缀，并剥离首个「-」后的预发布/构建后缀。
// 例：v0.18.0-dev → 0.18.0；0.17.0-dev+abc → 0.17.0。空串返回空。
func normalizeVersionCore(v string) string {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if i := strings.IndexByte(s, '-'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	return s
}

// versionIsUpgrade 报告 latest 是否严格高于 current（仅在「可升级」提示与升级门闸使用）。
// 比较语义：
//  1. 先对双方做 normalizeVersionCore（去 v 前缀与 -dev 等后缀），再按「点分数字」逐段比较；
//  2. 段数不足右侧补 0（1.2 与 1.2.0 等价）；
//  3. 任一方无法解析为数字段时回退到「规范化后字符串不等」——避免把 0.18.0 提示成可升到 v0.16.0；
//  4. current 是构建占位值（版本号未注入）时一律不报可升级——占位值在版本序上低于任何
//     已发布版本，照常比较会让一个本地随手构建的二进制被告知「可升级到任意旧发布版」。
//
// 真机 F1：缓存里 current=0.17.0-dev、latest=v0.16.0 曾被 versionDiffers 误标「可升级」（实际是降级）。
func versionIsUpgrade(current, latest string) bool {
	// 未注入版本的构建不知道自己是谁，不能参与升降级比较（理由见规则 4）。
	if strings.TrimSpace(current) == version.Placeholder {
		return false
	}
	c := normalizeVersionCore(current)
	l := normalizeVersionCore(latest)
	if l == "" || c == l {
		return false
	}
	cp, cok := parseVersionParts(c)
	lp, lok := parseVersionParts(l)
	if !cok || !lok {
		// 解析失败时保守：仅当字符串不同且 latest 非空时视为「可能有更新」（与旧 versionDiffers 对齐），
		// 但两侧都能解析时绝不会走这里，故降级误报已被挡住。
		return c != l
	}
	n := len(cp)
	if len(lp) > n {
		n = len(lp)
	}
	for i := 0; i < n; i++ {
		var a, b int
		if i < len(cp) {
			a = cp[i]
		}
		if i < len(lp) {
			b = lp[i]
		}
		if b > a {
			return true
		}
		if b < a {
			return false
		}
	}
	return false
}

// parseVersionParts 把 "1.2.3" 拆成 [1,2,3]；任一段非数字返回 ok=false。
func parseVersionParts(v string) ([]int, bool) {
	if v == "" {
		return nil, false
	}
	segs := strings.Split(v, ".")
	out := make([]int, 0, len(segs))
	for _, s := range segs {
		if s == "" {
			return nil, false
		}
		n := 0
		for _, ch := range s {
			if ch < '0' || ch > '9' {
				return nil, false
			}
			n = n*10 + int(ch-'0')
		}
		out = append(out, n)
	}
	return out, true
}

// ComponentStatus 是检查更新里单个组件（CP 或某节点）的版本对比结果。
type ComponentStatus struct {
	NodeID            uint   `json:"nodeId,omitempty"`
	NodeUUID          string `json:"nodeUuid,omitempty"`
	Name              string `json:"name,omitempty"`
	Online            bool   `json:"online"`
	CurrentVersion    string `json:"currentVersion"`
	OS                string `json:"os"`
	Arch              string `json:"arch"`
	UpdateAvailable   bool   `json:"updateAvailable"`
	ArtifactAvailable bool   `json:"artifactAvailable"`
	// BackupVersion 升级前备份的版本：CP 取自本地备份、节点取自 GetVersion 回报。
	// 非空时前端可一键「回滚 v{BackupVersion}」；空表示无备份（回滚按钮禁用）。
	BackupVersion string `json:"backupVersion,omitempty"`
}

// CheckResult 是 GET /self-update/check 的返回。
type CheckResult struct {
	Configured    bool   `json:"configured"`
	LatestVersion string `json:"latestVersion"`
	Notes         string `json:"notes"`
	// Source 更新源标识：github:owner/repo@channel | feed | 空（未配置）。
	Source       string            `json:"source"`
	ControlPlane ComponentStatus   `json:"controlPlane"`
	Nodes        []ComponentStatus `json:"nodes"`
	// Cached 报告本结果是否来自服务端缓存：GET /check 命中缓存为 true、空缓存为 false；
	// refresh（live 检查）成功后亦标 true（结果已落缓存）。加性字段，旧客户端忽略不受影响。
	Cached bool `json:"cached"`
	// CheckedAt 该结果对应的「上次成功检查」时刻；无缓存/未检查为 nil。
	// 前端据此展示「上次检查：<相对时间>」。
	CheckedAt *time.Time `json:"checkedAt,omitempty"`
}

// CheckUpdate 组装 CP 自身 + 各节点的版本对比。未配源时返回 configured=false 的结果（不报错）。
func (s *SelfUpdateService) CheckUpdate(ctx context.Context) (*CheckResult, error) {
	res := &CheckResult{
		Configured: s.Configured(),
		Source:     s.sourceLabel(),
		ControlPlane: ComponentStatus{
			CurrentVersion: version.Version,
			OS:             runtime.GOOS,
			Arch:           runtime.GOARCH,
			Online:         true,
		},
	}
	// CP 自身备份版本（供前端回滚按钮）。
	if meta, ok := selfupdate.BackupInfo(selfupdate.ComponentControlPlane, s.root); ok {
		res.ControlPlane.BackupVersion = meta.Version
	}

	var feed *Feed
	if s.Configured() {
		f, err := s.resolveRelease(ctx)
		if err != nil {
			return nil, err
		}
		feed = f
		res.LatestVersion = feed.Version
		res.Notes = feed.Notes
		// CP 自身对比。
		if art, ok := SelectArtifact(feed, ComponentControlPlane, runtime.GOOS, runtime.GOARCH); ok {
			res.ControlPlane.ArtifactAvailable = true
			_ = art
		}
		// 仅「feed 严格高于当前」才标可升级，避免 0.18.0 被 v0.16.0 误标为可升（F1 降级误报）。
		res.ControlPlane.UpdateAvailable = res.ControlPlane.ArtifactAvailable &&
			versionIsUpgrade(version.Version, feed.Version)
	}

	// 各节点对比。
	var nodes []model.Node
	if err := s.db.Order("id ASC").Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("查询节点失败: %w", err)
	}
	for _, n := range nodes {
		st := ComponentStatus{
			NodeID:   n.ID,
			NodeUUID: n.UUID,
			Name:     n.Name,
			OS:       n.OS,
			Arch:     n.Arch,
		}
		// 在线节点实时拉取版本。
		if client, ok := s.pool.Get(n.UUID); ok {
			st.Online = true
			vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if vr, err := client.Worker.GetVersion(vctx, &workerpb.GetVersionRequest{}); err == nil {
				st.CurrentVersion = vr.Version
				if vr.Os != "" {
					st.OS = vr.Os
				}
				if vr.Arch != "" {
					st.Arch = vr.Arch
				}
				st.BackupVersion = vr.BackupVersion // 节点本地备份版本
			}
			cancel()
		}
		if feed != nil {
			if _, ok := SelectArtifact(feed, ComponentWorker, st.OS, st.Arch); ok {
				st.ArtifactAvailable = true
			}
			st.UpdateAvailable = st.Online && st.ArtifactAvailable &&
				st.CurrentVersion != "" && versionIsUpgrade(st.CurrentVersion, feed.Version)
		}
		res.Nodes = append(res.Nodes, st)
	}
	return res, nil
}

// CachedCheck 返回服务端缓存的「上次成功检查结果」，不触发任何 live 网络调用，毫秒级返回。
// 进系统更新页直接读此即时回显；缓存空时返回 Cached=false 的结果（带当前 configured/CP 当前版本），
// 让前端据此后台触发一次 RefreshCheck。反序列化兼容旧 blob：缺字段自然降级（见 spec §6）。
//
// 读缓存时始终用本进程 version.Version 覆盖 controlPlane.currentVersion，并按 versionIsUpgrade
// 重算 UpdateAvailable——避免「二进制已升到 0.18.0，但 7 天前的缓存仍写 0.17.0-dev / 可升到 v0.16.0」
// 这种 F1 展示漂移（缓存只担保 latestVersion/notes/source 与节点列表快照）。
func (s *SelfUpdateService) CachedCheck(ctx context.Context) (*CheckResult, error) {
	var row model.SelfUpdateCheckCache
	err := s.db.First(&row, model.SelfUpdateCheckCacheID).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 无缓存：给一个最小可渲染的「未检查」结果（当前 configured + CP 本机版本），Cached=false。
			return s.emptyCachedResult(), nil
		}
		return nil, fmt.Errorf("读取检查结果缓存失败: %w", err)
	}
	var res CheckResult
	if e := json.Unmarshal([]byte(row.ResultJSON), &res); e != nil {
		// 缓存损坏：降级为未缓存（不报错阻断页面），让前端走刷新。
		slog.Warn("检查结果缓存反序列化失败，降级为未缓存", "error", e)
		return s.emptyCachedResult(), nil
	}
	res.Cached = true
	checkedAt := row.CheckedAt
	res.CheckedAt = &checkedAt
	s.refreshLocalVersionsInCheckResult(&res)
	return &res, nil
}

// refreshLocalVersionsInCheckResult 用本进程真值覆盖缓存里会过期的本机字段：
// CP currentVersion / OS / Arch / BackupVersion / UpdateAvailable。
// latestVersion、notes、source、节点列表仍来自缓存（需用户点「检查更新」才 live 刷新）。
func (s *SelfUpdateService) refreshLocalVersionsInCheckResult(res *CheckResult) {
	if res == nil {
		return
	}
	res.ControlPlane.CurrentVersion = version.Version
	res.ControlPlane.OS = runtime.GOOS
	res.ControlPlane.Arch = runtime.GOARCH
	res.ControlPlane.Online = true
	if meta, ok := selfupdate.BackupInfo(selfupdate.ComponentControlPlane, s.root); ok {
		res.ControlPlane.BackupVersion = meta.Version
	} else {
		res.ControlPlane.BackupVersion = ""
	}
	// 有制品且 feed 严格更高才标可升级；latest 为空（未检查/未配源）则不可升。
	res.ControlPlane.UpdateAvailable = res.ControlPlane.ArtifactAvailable &&
		versionIsUpgrade(version.Version, res.LatestVersion)
	// 节点侧无 live 版本真源时，至少按缓存里的 currentVersion 与 latest 重算 UpdateAvailable，
	// 避免旧缓存把「current 已高于 latest」仍标成可升级。
	for i := range res.Nodes {
		n := &res.Nodes[i]
		if n.CurrentVersion == "" || res.LatestVersion == "" {
			n.UpdateAvailable = false
			continue
		}
		n.UpdateAvailable = n.Online && n.ArtifactAvailable &&
			versionIsUpgrade(n.CurrentVersion, res.LatestVersion)
	}
}

// emptyCachedResult 构造无缓存时的最小结果：仅当前是否配置 + 更新源标识 + CP 本机当前版本，Cached=false。
func (s *SelfUpdateService) emptyCachedResult() *CheckResult {
	return &CheckResult{
		Configured: s.Configured(),
		Source:     s.sourceLabel(),
		ControlPlane: ComponentStatus{
			CurrentVersion: version.Version,
			OS:             runtime.GOOS,
			Arch:           runtime.GOARCH,
			Online:         true,
		},
		Cached: false,
	}
}

// RefreshCheck 执行一次 live 检查（经185 出站代理）并在成功后 upsert 覆盖缓存。
// 成功返回带 Cached=true + CheckedAt 的最新结果；失败透出 error 且**不清缓存**（断网/限流仍保留上次结果）。
// 「检查更新」按钮与进页后台静默刷新均调此。
func (s *SelfUpdateService) RefreshCheck(ctx context.Context) (*CheckResult, error) {
	res, err := s.CheckUpdate(ctx)
	if err != nil {
		return nil, err // 失败不触碰缓存，保留上次成功结果。
	}
	now := time.Now().UTC()
	if e := s.persistCheckCache(res, now); e != nil {
		// 缓存写入失败不阻断本次检查结果返回（仅记日志）：本次结果仍可用，下次刷新再补。
		slog.Warn("写入检查结果缓存失败", "error", e)
	}
	res.Cached = true
	res.CheckedAt = &now
	return res, nil
}

// persistCheckCache 把一次成功的 CheckResult 序列化为 JSON blob，单行 upsert 覆盖缓存。
func (s *SelfUpdateService) persistCheckCache(res *CheckResult, checkedAt time.Time) error {
	// 序列化前剥离 Cached/CheckedAt（这两项是「读出来时」的元信息，不应进 blob 造成自指）。
	snapshot := *res
	snapshot.Cached = false
	snapshot.CheckedAt = nil
	blob, err := json.Marshal(&snapshot)
	if err != nil {
		return fmt.Errorf("序列化检查结果失败: %w", err)
	}
	row := model.SelfUpdateCheckCache{
		ID:         model.SelfUpdateCheckCacheID,
		ResultJSON: string(blob),
		Source:     res.Source,
		CheckedAt:  checkedAt,
	}
	// 单行覆盖：主键冲突时全量更新（Save 在主键存在时 UPDATE、不存在时 INSERT）。
	return s.db.Save(&row).Error
}

// resolveArtifact 取 feed（按目标版本或最新）中目标 component+平台的制品。
// version 留空取 feed 最新；非空时校验 feed.Version 与之一致（feed 为 latest-only，
// 指定版本仅作确认，不做多版本检索）。
func (s *SelfUpdateService) resolveArtifact(ctx context.Context, component, goos, goarch, wantVersion string) (*Feed, *FeedArtifact, error) {
	feed, err := s.resolveRelease(ctx)
	if err != nil {
		return nil, nil, err
	}
	if wantVersion != "" && versionDiffers(wantVersion, feed.Version) {
		// 指定版本与 feed 当前版本不一致：不支持任意历史版本回拉。
		return nil, nil, fmt.Errorf("更新源当前版本为 %s，无法升级到指定的 %s", feed.Version, wantVersion)
	}
	art, ok := SelectArtifact(feed, component, goos, goarch)
	if !ok {
		return feed, nil, ErrUpdateNoArtifact
	}
	return feed, art, nil
}

// UpgradeControlPlane 升级 CP 自身：选平台制品 → 下载校验替换 → 计划重启。
// 返回 (fromVersion, toVersion, error)。替换成功后异步延迟重启，函数先返回让 HTTP 202 抵达前端。
func (s *SelfUpdateService) UpgradeControlPlane(ctx context.Context, wantVersion string) (string, string, error) {
	from := version.Version
	if err := s.guardManagedSelfUpdate(); err != nil {
		return from, "", err
	}
	feed, art, err := s.resolveArtifact(ctx, ComponentControlPlane, runtime.GOOS, runtime.GOARCH, wantVersion)
	if err != nil {
		return from, "", err
	}
	// 已是同一核心版本：拒绝（含 0.18.0 vs v0.18.0、0.18.0-dev vs 0.18.0 等同核）。
	if !versionDiffers(from, feed.Version) {
		return from, feed.Version, ErrUpdateAlreadyLatest
	}
	// feed 不严格高于当前：拒绝降级/旁路（真机 F1：stable latest=v0.16.0 时不应把 0.18.0「升级」下去）。
	if !versionIsUpgrade(from, feed.Version) {
		return from, feed.Version, fmt.Errorf("更新源版本 %s 不高于当前 %s，拒绝降级", feed.Version, from)
	}

	if s.cpUpgradeFn != nil {
		if err := s.cpUpgradeFn(art); err != nil {
			return from, feed.Version, err
		}
		return from, feed.Version, nil
	}

	cacheDir := os.TempDir()
	if s.root != nil {
		cacheDir = s.root.CacheDir()
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			return from, feed.Version, fmt.Errorf("创建升级缓存目录失败: %w", err)
		}
	}
	dest := filepath.Join(cacheDir, fmt.Sprintf("control-plane-upgrade-%d", time.Now().UnixNano()))
	downloadClient, closeDownloadClient := s.updateClient(art.URL)
	defer closeDownloadClient()
	if err := selfupdate.DownloadWith(ctx, downloadClient, art.URL, art.SHA256, dest, s.cfg.AllowInsecure); err != nil {
		return from, feed.Version, err
	}
	target, err := os.Executable()
	if err != nil {
		_ = os.Remove(dest)
		return from, feed.Version, fmt.Errorf("定位自身可执行文件失败: %w", err)
	}
	// 替换前备份当前 CP 二进制供回滚；备份失败不阻断升级（仅记日志，本次升级无退路）。
	if err := selfupdate.BackupCurrentFrom(selfupdate.ComponentControlPlane, from, target, s.root); err != nil {
		slog.Warn("CP 升级前备份失败，本次升级无回滚退路", "error", err)
	}
	if err := selfupdate.ReplaceExecutable(target, dest); err != nil {
		_ = os.Remove(dest)
		return from, feed.Version, err
	}
	// 异步延迟重启，先让 HTTP 202 返回（与回滚共用 scheduleCPRestart）。
	s.scheduleCPRestart()
	return from, feed.Version, nil
}

// UpgradeNode 经 gRPC 令目标节点升级：选节点平台制品 → 下发 UpgradeWorker。
// 返回 (fromVersion, toVersion, error)。
func (s *SelfUpdateService) UpgradeNode(ctx context.Context, nodeID uint, wantVersion string) (string, string, error) {
	return s.UpgradeNodeWithBaseURL(ctx, nodeID, wantVersion, "")
}

// UpgradeNodeWithBaseURL 经 gRPC 令目标节点升级，并把 CP-local Worker 资产下载 URL 下发给 Worker。
// baseURL 必须是 Worker 可访问的 CP HTTP 基址（通常由发起升级请求的 Host 推断）。
func (s *SelfUpdateService) UpgradeNodeWithBaseURL(ctx context.Context, nodeID uint, wantVersion, baseURL string) (string, string, error) {
	var node model.Node
	if err := s.db.First(&node, nodeID).Error; err != nil {
		return "", "", fmt.Errorf("节点不存在: %w", err)
	}
	// 先校验更新源已配置——未配源对任何节点都无法升级，应先于节点在线状态报错。
	feed, err := s.resolveRelease(ctx)
	if err != nil {
		return "", "", err
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return "", "", ErrNodeOffline
	}

	goos, goarch := node.OS, node.Arch
	// 节点平台未知（极少数）时实时问一次。
	if goos == "" || goarch == "" {
		vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if vr, err := client.Worker.GetVersion(vctx, &workerpb.GetVersionRequest{}); err == nil {
			goos, goarch = vr.Os, vr.Arch
		}
		cancel()
	}

	if wantVersion != "" && versionDiffers(wantVersion, feed.Version) {
		return "", "", fmt.Errorf("更新源当前版本为 %s，无法升级到指定的 %s", feed.Version, wantVersion)
	}
	if versionDiffers(version.Version, feed.Version) {
		return "", "", fmt.Errorf("Worker 资产版本必须与 CP 当前版本一致: cp=%s feed=%s", version.Version, feed.Version)
	}
	art, ok := SelectArtifact(feed, ComponentWorker, goos, goarch)
	if !ok {
		return "", "", ErrUpdateNoArtifact
	}
	entry, err := s.ensureWorkerAssetFromArtifact(ctx, feed.Version, goos, goarch, art)
	if err != nil {
		return "", "", err
	}
	token, err := s.IssueWorkerAssetToken(WorkerAssetTokenScope{
		Version:  entry.Version,
		OS:       entry.OS,
		Arch:     entry.Arch,
		Purpose:  WorkerAssetPurposeUpgrade,
		NodeUUID: node.UUID,
	})
	if err != nil {
		return "", "", err
	}
	downloadURL, err := s.BuildWorkerAssetDownloadURL(baseURL, entry.Version, entry.OS, entry.Arch, token)
	if err != nil {
		return "", "", err
	}

	upctx, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	resp, err := client.Worker.UpgradeWorker(upctx, &workerpb.UpgradeWorkerRequest{
		DownloadUrl:   downloadURL,
		Sha256:        entry.SHA256,
		TargetVersion: feed.Version,
		AllowInsecure: s.cfg.AllowInsecure,
	})
	if err != nil {
		return "", feed.Version, fmt.Errorf("Worker UpgradeWorker RPC 失败: %w", err)
	}
	if !resp.Success {
		return resp.FromVersion, feed.Version, fmt.Errorf("节点升级失败: %s", resp.Error)
	}
	return resp.FromVersion, feed.Version, nil
}

// === 全网逐节点升级编排 ===

// RolloutNodeState 是 rollout 中单个节点的升级状态。
type RolloutNodeState struct {
	NodeID      uint   `json:"nodeId"`
	Name        string `json:"name"`
	State       string `json:"state"` // pending | upgrading | succeeded | failed | skipped
	FromVersion string `json:"fromVersion"`
	ToVersion   string `json:"toVersion"`
	Error       string `json:"error"`
	Attempts    int    `json:"attempts"`
}

// Rollout 是一次全网逐节点升级编排的进度快照。
type Rollout struct {
	RolloutID     string             `json:"rolloutId"`
	TargetVersion string             `json:"targetVersion"`
	State         string             `json:"state"` // idle | running | completed
	StartedAt     time.Time          `json:"startedAt"`
	FinishedAt    *time.Time         `json:"finishedAt"`
	Total         int                `json:"total"`
	Succeeded     int                `json:"succeeded"`
	Failed        int                `json:"failed"`
	Pending       int                `json:"pending"`
	Nodes         []RolloutNodeState `json:"nodes"`
	// 金丝雀分批：Phase 标记编排阶段，CanarySize/BatchSize 回显本次配置，
	// CurrentBatch 为 1-based 当前批（金丝雀=第 1 批）。省略金丝雀/分批时退化为原「串行全部」行为。
	Phase        string `json:"phase"` // canary | rolling | completed | aborted
	CanarySize   int    `json:"canarySize"`
	BatchSize    int    `json:"batchSize"`
	CurrentBatch int    `json:"currentBatch"`
}

// RolloutOptions 是全网升级的金丝雀 + 分批编排参数（全部可选、零值=原串行全部行为）。
type RolloutOptions struct {
	// CanarySize 先行升级的金丝雀节点数（0=无金丝雀，直接进滚动阶段）。
	CanarySize int
	// BatchSize 金丝雀之后剩余节点的分批大小（<=0=剩余全部作为一批，等价原行为）。
	BatchSize int
	// AbortOnCanaryFailure 金丝雀阶段有任一节点失败时是否中止：中止则剩余节点保持 skipped、不再升级。
	AbortOnCanaryFailure bool
}

// StartRollout 对给定节点（nodeIDs 空=全部在线节点）发起逐节点串行升级，异步执行。
// 同一时刻只允许一个 rollout 运行中（再次发起返回错误）。返回当前 rollout 快照。
func (s *SelfUpdateService) StartRollout(ctx context.Context, nodeIDs []uint, wantVersion string) (*Rollout, error) {
	return s.StartRolloutWithBaseURL(ctx, nodeIDs, wantVersion, "")
}

// StartRolloutWithBaseURL 对给定节点发起逐节点升级，并把同一个 CP HTTP 基址用于资产下发。
// 无金丝雀/分批参数（零值 RolloutOptions），等价原「串行全部」行为——保持向后兼容。
func (s *SelfUpdateService) StartRolloutWithBaseURL(ctx context.Context, nodeIDs []uint, wantVersion, baseURL string) (*Rollout, error) {
	return s.StartRolloutWithOptions(ctx, nodeIDs, wantVersion, baseURL, RolloutOptions{})
}

// StartRolloutWithOptions 在 StartRolloutWithBaseURL 基础上支持金丝雀 + 分批编排。
// opts 全部字段可选：CanarySize 先行升级的金丝雀数、BatchSize 剩余分批大小、AbortOnCanaryFailure 金丝雀失败即中止。
func (s *SelfUpdateService) StartRolloutWithOptions(_ context.Context, nodeIDs []uint, wantVersion, baseURL string, opts RolloutOptions) (*Rollout, error) {
	if !s.Configured() {
		return nil, ErrUpdateNotConfigured
	}

	s.rolloutMu.Lock()
	if s.rollout != nil && s.rollout.State == "running" {
		s.rolloutMu.Unlock()
		return nil, errors.New("已有全网升级正在进行")
	}

	// 选目标节点：指定则按 id，否则所有在线节点。
	targets, err := s.selectRolloutTargets(nodeIDs)
	if err != nil {
		s.rolloutMu.Unlock()
		return nil, err
	}

	// 金丝雀数不得超过总目标；BatchSize<=0 时后续按「剩余全部一批」处理。
	canary := opts.CanarySize
	if canary > len(targets) {
		canary = len(targets)
	}
	// 初始 Phase：有金丝雀先进 canary，否则直接 rolling（初始批次=1）；
	// 与 runRollout 里 setRolloutPhase 的首个赋值一致，避免返回快照时短暂空 Phase。
	initialPhase := "canary"
	if canary == 0 {
		initialPhase = "rolling"
	}
	ro := &Rollout{
		RolloutID:     uuid.New().String(),
		TargetVersion: wantVersion,
		State:         "running",
		StartedAt:     time.Now(),
		Total:         len(targets),
		Pending:       len(targets),
		Phase:         initialPhase,
		CanarySize:    canary,
		BatchSize:     opts.BatchSize,
		CurrentBatch:  1,
	}
	for _, n := range targets {
		ro.Nodes = append(ro.Nodes, RolloutNodeState{NodeID: n.ID, Name: n.Name, State: "pending"})
	}
	s.rollout = ro
	s.rolloutMu.Unlock()

	go s.runRollout(targets, wantVersion, baseURL, opts)
	return s.RolloutSnapshot(), nil
}

// selectRolloutTargets 解析 rollout 目标节点列表（须持 rolloutMu 调用）。
func (s *SelfUpdateService) selectRolloutTargets(nodeIDs []uint) ([]model.Node, error) {
	var nodes []model.Node
	q := s.db.Order("id ASC")
	if len(nodeIDs) > 0 {
		q = q.Where("id IN ?", nodeIDs)
	}
	if err := q.Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("查询节点失败: %w", err)
	}
	// 仅保留当前在线（有反向连接）的节点。
	online := make([]model.Node, 0, len(nodes))
	for _, n := range nodes {
		if _, ok := s.pool.Get(n.UUID); ok {
			online = append(online, n)
		}
	}
	return online, nil
}

// runRollout 编排全网升级（金丝雀分批）：
// 先升级金丝雀批（Phase=canary）；若配了 AbortOnCanaryFailure 且金丝雀有失败，则中止——
// 剩余节点标 skipped、Phase=aborted，rollout 收尾为 completed。否则进入滚动阶段（Phase=rolling），
// 把剩余节点按 batchSize 分批（<=0=剩余全部一批，等价原行为）逐节点串行升级；单节点失败不阻断本批后续。
// 每批内部仍逐节点串行（与原行为一致），仅新增阶段/批次的语义与状态标记。
func (s *SelfUpdateService) runRollout(targets []model.Node, wantVersion, baseURL string, opts RolloutOptions) {
	// 金丝雀数收敛到 [0, len(targets)]（与 StartRolloutWithOptions 中一致）。
	canary := opts.CanarySize
	if canary > len(targets) {
		canary = len(targets)
	}

	// 阶段 1：金丝雀批（batch 1）。canary=0 时该批为空、直接进滚动阶段。
	s.setRolloutPhase("canary", 1)
	canaryTargets := targets[:canary]
	remaining := targets[canary:]
	canaryFailed := s.upgradeRolloutBatch(canaryTargets, wantVersion, baseURL)

	// 金丝雀失败即中止：剩余节点标 skipped，Phase=aborted，收尾（不再升级剩余）。
	if canary > 0 && opts.AbortOnCanaryFailure && canaryFailed {
		for _, n := range remaining {
			s.updateRolloutNode(n.ID, func(ns *RolloutNodeState) { ns.State = "skipped" })
		}
		s.finishRollout("aborted")
		return
	}

	// 阶段 2：滚动。剩余节点按 batchSize 分批（<=0=剩余全部一批）；金丝雀占 batch 1，故从 batch 2 起编号。
	s.setRolloutPhase("rolling", 2)
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = len(remaining)
	}
	batchNo := 2
	for start := 0; start < len(remaining); start += batchSize {
		end := start + batchSize
		if end > len(remaining) {
			end = len(remaining)
		}
		s.setRolloutBatch(batchNo)
		s.upgradeRolloutBatch(remaining[start:end], wantVersion, baseURL)
		batchNo++
	}

	s.finishRollout("completed")
}

// upgradeRolloutBatch 逐节点串行升级一批；单节点失败不阻断本批后续，记 failed + error。
// 返回本批是否有节点失败（金丝雀阶段据此决定是否中止）。
func (s *SelfUpdateService) upgradeRolloutBatch(batch []model.Node, wantVersion, baseURL string) bool {
	var anyFailed bool
	for _, n := range batch {
		s.updateRolloutNode(n.ID, func(ns *RolloutNodeState) {
			ns.State = "upgrading"
			ns.Attempts++
		})
		from, to, err := s.upgradeNodeForRollout(n.ID, wantVersion, baseURL)
		s.updateRolloutNode(n.ID, func(ns *RolloutNodeState) {
			ns.FromVersion = from
			ns.ToVersion = to
			if err != nil {
				ns.State = "failed"
				ns.Error = err.Error()
			} else {
				ns.State = "succeeded"
				ns.Error = ""
			}
		})
		if err != nil {
			anyFailed = true
		}
	}
	return anyFailed
}

// setRolloutPhase 在锁内设置编排阶段与当前批次（须不持 rolloutMu 调用）。
func (s *SelfUpdateService) setRolloutPhase(phase string, batch int) {
	s.rolloutMu.Lock()
	defer s.rolloutMu.Unlock()
	if s.rollout != nil {
		s.rollout.Phase = phase
		s.rollout.CurrentBatch = batch
	}
}

// setRolloutBatch 在锁内更新当前批次编号（须不持 rolloutMu 调用）。
func (s *SelfUpdateService) setRolloutBatch(batch int) {
	s.rolloutMu.Lock()
	defer s.rolloutMu.Unlock()
	if s.rollout != nil {
		s.rollout.CurrentBatch = batch
	}
}

// finishRollout 在锁内收尾 rollout：置 State=completed、Phase=finalPhase、FinishedAt（须不持 rolloutMu 调用）。
// 中止（aborted）与正常完成（completed）均把 State 收敛为 completed（对外「不再运行」），Phase 区分二者。
func (s *SelfUpdateService) finishRollout(finalPhase string) {
	s.rolloutMu.Lock()
	defer s.rolloutMu.Unlock()
	if s.rollout != nil {
		now := time.Now()
		s.rollout.State = "completed"
		s.rollout.Phase = finalPhase
		s.rollout.FinishedAt = &now
	}
}

// upgradeNodeForRollout 是 rollout 内对单节点的升级调用；测试可经 nodeUpgradeFn 覆盖。
func (s *SelfUpdateService) upgradeNodeForRollout(nodeID uint, wantVersion, baseURL string) (string, string, error) {
	if s.nodeUpgradeFn != nil {
		return s.nodeUpgradeFn(nodeID, wantVersion)
	}
	return s.UpgradeNodeWithBaseURL(context.Background(), nodeID, wantVersion, baseURL)
}

// updateRolloutNode 在锁内更新指定节点的 rollout 状态并重算聚合计数。
func (s *SelfUpdateService) updateRolloutNode(nodeID uint, fn func(*RolloutNodeState)) {
	s.rolloutMu.Lock()
	defer s.rolloutMu.Unlock()
	if s.rollout == nil {
		return
	}
	for i := range s.rollout.Nodes {
		if s.rollout.Nodes[i].NodeID == nodeID {
			fn(&s.rollout.Nodes[i])
			break
		}
	}
	s.recountRolloutLocked()
}

// recountRolloutLocked 重算 succeeded/failed/pending（须持 rolloutMu）。
// 中止后剩余节点标 skipped，既非成功也非失败，且不计入 pending（编排已结束、无待处理项）。
func (s *SelfUpdateService) recountRolloutLocked() {
	var ok, fail, pend int
	for _, n := range s.rollout.Nodes {
		switch n.State {
		case "succeeded":
			ok++
		case "failed":
			fail++
		case "skipped":
			// 已跳过（金丝雀失败中止）：不计入任何进行中/待处理计数。
		default:
			pend++
		}
	}
	s.rollout.Succeeded, s.rollout.Failed, s.rollout.Pending = ok, fail, pend
}

// RolloutSnapshot 返回当前/最近一次 rollout 的深拷贝快照；从未发起过返回 idle 空快照。
func (s *SelfUpdateService) RolloutSnapshot() *Rollout {
	s.rolloutMu.Lock()
	defer s.rolloutMu.Unlock()
	if s.rollout == nil {
		return &Rollout{State: "idle"}
	}
	cp := *s.rollout
	cp.Nodes = append([]RolloutNodeState{}, s.rollout.Nodes...)
	if s.rollout.FinishedAt != nil {
		f := *s.rollout.FinishedAt
		cp.FinishedAt = &f
	}
	return &cp
}

// updateClient 只为部署配置中显式允许的同源更新站点保留内网兼容。
// 更新清单内的外站链接仍须逐个通过公网准入，不能继承清单的内网权限。
func (s *SelfUpdateService) updateClient(raw string) (*http.Client, func()) {
	base := s.outboundClient()
	if s.cfg.AllowInsecure {
		u, err := url.Parse(raw)
		if err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" && (u.Scheme == "http" || u.Scheme == "https") {
			for _, configured := range []string{s.cfg.FeedURL, s.cfg.BinaryBaseURL, s.cfg.GitHubAPIBase} {
				origin, e := url.Parse(configured)
				if e == nil && origin.User == nil && origin.Scheme == u.Scheme && strings.EqualFold(origin.Host, u.Host) {
					return httpclient.WithoutRedirects(base), func() {}
				}
			}
		}
	}
	client := s.artifactPolicy.Client(base, "update")
	return client, client.CloseIdleConnections
}
