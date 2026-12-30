package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/platform/httpclient"
	"github.com/wcpe/JianManager/internal/version"
)

const (
	DefaultReleaseBaseURL  = "https://github.com/wcpe/JianManager/releases"
	maxReleaseManifestSize = 4 << 20
	maxReleaseArtifactSize = 1 << 30
)

var releaseVersionPattern = regexp.MustCompile("^[0-9]+[.][0-9]+[.][0-9]+$")

type OnlineInstallRequest struct {
	lease       *deploymentLease
	BaseURL     string
	Version     string
	Destination string
	Mode        InstallMode
	WorkerName  string
	Options     InstallOptions
	Client      *http.Client
}

// InstallFromRelease 暂存锁定版本的清单和所选制品，再由本地安装流程校验摘要并发布。
func InstallFromRelease(ctx context.Context, req OnlineInstallRequest) (InstallResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if hasEmbeddedSource() {
		return InstallResult{}, errors.New("full 离线包不支持在线安装")
	}
	if strings.TrimSpace(req.Destination) == "" {
		return InstallResult{}, errors.New("在线安装需要 destination")
	}
	if req.lease == nil {
		lease, err := acquireDeploymentLease(req.Destination, "install")
		if err != nil {
			return InstallResult{}, err
		}
		defer lease.release()
		req.lease = lease
	}
	m, err := loadJmctlManifest(req.Destination)
	if err != nil && !errors.Is(err, errJmctlManifestNotFound) {
		return InstallResult{}, err
	}
	req.Version, err = pendingInstallVersion(m, "online", req.Mode, req.WorkerName, req.Version)
	if err != nil {
		return InstallResult{}, err
	}
	base, pinned, err := resolveReleaseSource(req.BaseURL, req.Version, version.Version)
	if err != nil {
		return InstallResult{}, err
	}
	if req.Mode == "" {
		req.Mode = InstallAll
	}
	if req.Mode == InstallWorker && !validWorkerName(req.WorkerName) {
		return InstallResult{}, errors.New("Worker 名称无效")
	}
	client, err := releaseClient(base, req.Client)
	if err != nil {
		return InstallResult{}, err
	}
	defer client.CloseIdleConnections()
	source, err := os.MkdirTemp("", ".jmctl-online-")
	if err != nil {
		return InstallResult{}, fmt.Errorf("创建在线安装暂存目录失败: %w", err)
	}
	defer os.RemoveAll(source)
	if _, err := fetchRelease(ctx, client, base, pinned, source, req.Mode, false); err != nil {
		return InstallResult{}, err
	}
	return InstallFromSource(InstallRequest{
		lease:  req.lease,
		Source: source, SourceType: "online", Destination: req.Destination,
		Mode: req.Mode, WorkerName: req.WorkerName, Options: req.Options,
	})
}

// 安装、升级与版本检查使用同一套发行清单约束。先校验全部选中条目，再下载大文件。
func fetchRelease(ctx context.Context, client *http.Client, base *url.URL, pinned, source string, mode InstallMode, manifestOnly bool) (ArtifactManifest, error) {
	roles, err := releaseRoles(mode)
	if err != nil {
		return ArtifactManifest{}, err
	}
	if err := downloadReleaseFile(ctx, client, base, "manifest.json", filepath.Join(source, "manifest.json"), maxReleaseManifestSize); err != nil {
		return ArtifactManifest{}, err
	}
	manifest, err := LoadArtifactManifest(source)
	if err != nil {
		return ArtifactManifest{}, err
	}
	if manifest.FormatVersion != 1 || (pinned != "" && strings.TrimPrefix(manifest.Version, "v") != pinned) {
		return ArtifactManifest{}, fmt.Errorf("发行清单格式或版本不匹配: 需要 %s，实际 %s", pinned, manifest.Version)
	}
	goos, goarch := targetOSArch()
	entries := make([]ArtifactEntry, 0, len(roles))
	for _, role := range roles {
		entry, err := releaseArtifact(manifest, role, installBinaryName(role+"-"+goos+"-"+goarch))
		if err != nil {
			return ArtifactManifest{}, err
		}
		entries = append(entries, entry)
	}
	if manifestOnly {
		return manifest, nil
	}
	for _, entry := range entries {
		if err := downloadReleaseFile(ctx, client, base, entry.File, filepath.Join(source, entry.File), entry.Size); err != nil {
			return ArtifactManifest{}, err
		}
	}
	return manifest, nil
}

func releaseRoles(mode InstallMode) ([]string, error) {
	switch mode {
	case InstallAll:
		return []string{"jmctl", "control-plane", "worker"}, nil
	case InstallCP:
		return []string{"jmctl", "control-plane"}, nil
	case InstallWorker:
		return []string{"jmctl", "worker"}, nil
	default:
		return nil, fmt.Errorf("不支持的安装模式: %s", mode)
	}
}

// 发行清单必须明确指定平台、版本、大小和固定文件名。沿用本地清单的 SHA-256 校验。
func releaseArtifact(m ArtifactManifest, role, name string) (ArtifactEntry, error) {
	goos, arch := targetOSArch()
	entry, err := m.SelectArtifact(role, goos, arch)
	if err != nil {
		return ArtifactEntry{}, err
	}
	if entry.OS != goos || entry.Arch != arch || entry.Version != m.Version || entry.File != name || entry.Size <= 0 || entry.Size > maxReleaseArtifactSize {
		return ArtifactEntry{}, fmt.Errorf("发行制品与平台、版本、文件名或大小约定不符: %s", role)
	}
	return entry, nil
}

// 正式包总是从同一个 tag 读取清单和制品。开发态可使用显式回环测试源。
func resolveReleaseSource(raw, requested, built string) (*url.URL, string, error) {
	base, err := validateReleaseBaseURL(raw)
	if err != nil {
		return nil, "", err
	}
	requested = strings.TrimSpace(requested)
	pinned := strings.TrimPrefix(requested, "v")
	if requested == "" {
		if own := strings.TrimPrefix(built, "v"); releaseVersionPattern.MatchString(own) {
			pinned = own
		}
	}
	if base.Host != "github.com" {
		if requested != "" && !validInstallVersion(pinned) {
			return nil, "", errors.New("无效的发行版本")
		}
		return base, pinned, nil
	}
	if !releaseVersionPattern.MatchString(pinned) {
		return nil, "", errors.New("在线安装需要正式发行版本 X.Y.Z，开发构建请使用 --source 指定本地制品目录")
	}
	base.Path += "/download/v" + pinned
	return base, pinned, nil
}

func validateReleaseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == DefaultReleaseBaseURL || raw == DefaultReleaseBaseURL+"/" {
		return url.Parse(DefaultReleaseBaseURL)
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") || strings.ContainsAny(raw, "?#") ||
		(u.Scheme != "http" && u.Scheme != "https") || (u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" && u.Hostname() != "localhost") {
		return nil, errors.New("仅允许官方 HTTPS 发行源或本机回环测试根地址，不允许凭据、路径或查询参数")
	}
	if u.Hostname() == "localhost" {
		// 回环例外不依赖本机 DNS 或 hosts 的解析结果。
		u.Host = strings.Replace(u.Host, "localhost", "127.0.0.1", 1)
	}
	u.Path = ""
	return u, nil
}

func releaseClient(base *url.URL, client *http.Client) (*http.Client, error) {
	if client == nil {
		client = &http.Client{Timeout: 6 * time.Minute}
	}
	if base.Host != "github.com" {
		return httpclient.WithoutRedirects(client), nil
	}
	policy, err := httpclient.NewArtifactPolicy([]string{"github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"})
	if err != nil {
		return nil, err
	}
	c := policy.Client(client, "jmctl-release")
	check := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// tag 已锁定，禁止跳转到其他仓库或其他版本。
		if strings.EqualFold(req.URL.Hostname(), "github.com") {
			return httpclient.ErrBlockedTarget
		}
		return check(req, via)
	}
	return c, nil
}

func downloadReleaseFile(ctx context.Context, client *http.Client, base *url.URL, name, target string, limit int64) error {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "/\\:?#") || strings.Contains(name, "..") {
		return fmt.Errorf("发行文件名不安全: %s", name)
	}
	u := *base
	u.Path = path.Join(base.Path, filepath.ToSlash(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("构造发行文件请求失败: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载发行文件失败 %s: %w", name, httpclient.ArtifactError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载发行文件失败 %s: HTTP %d", name, resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return fmt.Errorf("发行文件过大 %s: %d", name, resp.ContentLength)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("创建发行暂存目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".download-*")
	if err != nil {
		return fmt.Errorf("创建发行临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	written, copyErr := io.Copy(tmp, io.LimitReader(resp.Body, limit+1))
	closeErr := tmp.Close()
	if copyErr != nil {
		return fmt.Errorf("写入发行文件失败 %s: %w", name, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭发行文件失败 %s: %w", name, closeErr)
	}
	if written > limit {
		return fmt.Errorf("发行文件过大 %s", name)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("发布发行临时文件失败 %s: %w", name, err)
	}
	return nil
}
