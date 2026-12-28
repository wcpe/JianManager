package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/testutil/artifacttest"
)

type fakeArtifactVersionProvider struct {
	releases []ArtifactRelease
	err      error
}

func (p fakeArtifactVersionProvider) ListVersions(_ context.Context, _ model.ArtifactSource) ([]ArtifactRelease, error) {
	return p.releases, p.err
}

func newArtifactVersionService(t *testing.T) (*ArtifactVersionService, *AssetService) {
	t.Helper()
	assets, _ := newAssetSvc(t)
	require.NoError(t, assets.db.AutoMigrate(
		&model.ArtifactPackage{},
		&model.ArtifactSource{},
		&model.ArtifactVersion{},
		&model.Node{},
		&model.Instance{},
	))
	return NewArtifactVersionService(assets.db, assets), assets
}

func TestArtifactVersionService_SyncOnlyRegistersVersions(t *testing.T) {
	svc, _ := newArtifactVersionService(t)
	pkg, source, err := svc.EnsureDefaultServerProbe()
	require.NoError(t, err)
	require.Equal(t, model.ServerProbePackageKey, pkg.Key)
	require.Equal(t, model.ArtifactProviderGitHubRelease, source.Provider)

	svc.SetProvider(model.ArtifactProviderGitHubRelease, fakeArtifactVersionProvider{releases: []ArtifactRelease{{
		Version:    "0.2.0",
		ReleaseRef: "v0.2.0",
		AssetName:  "ServerProbe-0.2.0.jar",
		URL:        "https://example.test/ServerProbe-0.2.0.jar",
		SHA256:     sha256Text("serverprobe-v0.2.0"),
	}}})

	created, err := svc.SyncSource(context.Background(), source.ID)
	require.NoError(t, err)
	require.Equal(t, 1, created)

	versions, err := svc.ListVersions(pkg.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	require.Zero(t, versions[0].AssetID, "同步元数据不应预先下载 jar")
	require.Empty(t, versions[0].CachedAt)

	created, err = svc.SyncSource(context.Background(), source.ID)
	require.NoError(t, err)
	require.Zero(t, created, "同一 release 重复同步不得重复登记")
}

func TestArtifactVersionService_UploadLocalServerProbeReusesCAS(t *testing.T) {
	svc, assets := newArtifactVersionService(t)
	pkg, githubSource, err := svc.EnsureDefaultServerProbe()
	require.NoError(t, err)

	jar := []byte("serverprobe-v0.2.0")
	githubAsset, err := assets.Ingest(bytes.NewReader(jar), IngestParams{
		Type: model.AssetTypeServerProbe, Name: "ServerProbe", Version: "0.2.0", Filename: "ServerProbe-0.2.0.jar",
	})
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, svc.db.Create(&model.ArtifactVersion{
		PackageID: pkg.ID, SourceID: githubSource.ID, Version: "0.2.0", ReleaseRef: "v0.2.0",
		AssetName: "ServerProbe-0.2.0.jar", ExpectedSHA256: githubAsset.SHA256,
		SourceURL: "https://github.example/ServerProbe-0.2.0.jar", AssetID: githubAsset.ID, CachedAt: &now,
	}).Error)

	uploaded, err := svc.UploadLocalServerProbe("0.1.0", "ServerProbe-0.1.0.jar", bytes.NewReader(jar))
	require.NoError(t, err)
	require.Equal(t, githubAsset.ID, uploaded.AssetID, "同一字节必须复用 CAS 制品")
	require.NotNil(t, uploaded.CachedAt)
	require.Equal(t, githubAsset.SHA256, uploaded.ExpectedSHA256)
	require.Equal(t, "local://upload/"+strconv.FormatUint(uint64(uploaded.AssetID), 10), uploaded.SourceURL)
	require.Zero(t, pkg.DefaultVersionID, "上传不得改变全局默认版本")

	var source model.ArtifactSource
	require.NoError(t, svc.db.First(&source, uploaded.SourceID).Error)
	require.Equal(t, model.ArtifactProviderLocalUpload, source.Provider)
	require.Equal(t, "本地上传", source.Name)

	_, err = svc.UploadLocalServerProbe("0.1.0", "ServerProbe-0.1.0.jar", bytes.NewReader(jar))
	require.ErrorIs(t, err, ErrArtifactVersionAlreadyExists)
}

func TestArtifactVersionService_UploadLocalServerProbeAllowsMultipleVersions(t *testing.T) {
	svc, _ := newArtifactVersionService(t)

	first, err := svc.UploadLocalServerProbe("0.1.0", "ServerProbe-0.1.0.jar", strings.NewReader("serverprobe-v0.1.0"))
	require.NoError(t, err)
	second, err := svc.UploadLocalServerProbe("0.1.1", "ServerProbe-0.1.1.jar", strings.NewReader("serverprobe-v0.1.1"))
	require.NoError(t, err)
	require.Equal(t, first.SourceID, second.SourceID)
	require.NotEqual(t, first.ID, second.ID)
}

func TestArtifactVersionService_SyncRejectsLocalUploadSource(t *testing.T) {
	svc, _ := newArtifactVersionService(t)
	pkg, _, err := svc.EnsureDefaultServerProbe()
	require.NoError(t, err)
	source, err := svc.ensureLocalServerProbeSource(pkg.ID)
	require.NoError(t, err)

	_, err = svc.SyncSource(context.Background(), source.ID)
	require.ErrorIs(t, err, ErrArtifactSourceNotSyncable)
}

func TestArtifactVersionService_CacheVerifiesDigestAndResolvesInheritance(t *testing.T) {
	svc, assets := newArtifactVersionService(t)
	pkg, source, err := svc.EnsureDefaultServerProbe()
	require.NoError(t, err)
	jar := []byte("serverprobe-v0.2.0")
	server := artifacttest.New(t, assets, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(jar)
	}))
	defer server.Close()
	svc.SetProvider(model.ArtifactProviderGitHubRelease, fakeArtifactVersionProvider{releases: []ArtifactRelease{{
		Version:    "0.2.0",
		ReleaseRef: "v0.2.0",
		AssetName:  "ServerProbe-0.2.0.jar",
		URL:        artifacttest.URL + "/ServerProbe-0.2.0.jar",
		SHA256:     sha256Text(string(jar)),
	}}})
	_, err = svc.SyncSource(context.Background(), source.ID)
	require.NoError(t, err)
	versions, err := svc.ListVersions(pkg.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)

	cached, err := svc.CacheVersion(context.Background(), versions[0].ID)
	require.NoError(t, err)
	require.NotZero(t, cached.AssetID)
	require.NotNil(t, cached.CachedAt)
	require.NotNil(t, cached.Asset)
	require.Equal(t, model.AssetTypeServerProbe, cached.Asset.Type)
	require.Equal(t, sha256Text(string(jar)), cached.Asset.SHA256)

	require.NoError(t, svc.SetPackageDefaultVersion(pkg.ID, cached.ID))
	node := &model.Node{Name: "node-a", Host: "127.0.0.1", Secret: "secret"}
	require.NoError(t, svc.db.Create(node).Error)
	inst := &model.Instance{Name: "paper", NodeID: node.ID, Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect, StartCommand: "java"}
	require.NoError(t, svc.db.Create(inst).Error)

	resolved, origin, err := svc.ResolveInstanceProbeVersion(inst.ID)
	require.NoError(t, err)
	require.Equal(t, cached.ID, resolved.ID)
	require.Equal(t, ProbeVersionOriginGlobal, origin)

	require.NoError(t, svc.SetNodeProbeVersion(node.ID, cached.ID))
	resolved, origin, err = svc.ResolveInstanceProbeVersion(inst.ID)
	require.NoError(t, err)
	require.Equal(t, cached.ID, resolved.ID)
	require.Equal(t, ProbeVersionOriginNode, origin)

	require.NoError(t, svc.SetInstanceProbeVersion(inst.ID, cached.ID))
	resolved, origin, err = svc.ResolveInstanceProbeVersion(inst.ID)
	require.NoError(t, err)
	require.Equal(t, cached.ID, resolved.ID)
	require.Equal(t, ProbeVersionOriginInstance, origin)
}

func TestArtifactVersionService_RejectsUncachedDefaultAndReferencedDelete(t *testing.T) {
	svc, assets := newArtifactVersionService(t)
	pkg, source, err := svc.EnsureDefaultServerProbe()
	require.NoError(t, err)
	uncached := &model.ArtifactVersion{
		PackageID:      pkg.ID,
		SourceID:       source.ID,
		Version:        "0.1.0",
		ReleaseRef:     "v0.1.0",
		AssetName:      "ServerProbe-0.1.0.jar",
		ExpectedSHA256: sha256Text("serverprobe-v0.1.0"),
		SourceURL:      "https://example.test/ServerProbe-0.1.0.jar",
	}
	require.NoError(t, svc.db.Create(uncached).Error)
	require.ErrorIs(t, svc.SetPackageDefaultVersion(pkg.ID, uncached.ID), ErrArtifactVersionNotCached)

	asset, err := assets.Ingest(strings.NewReader("serverprobe-v0.1.0"), IngestParams{
		Type:     model.AssetTypeServerProbe,
		Filename: uncached.AssetName,
	})
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, svc.db.Model(uncached).Updates(map[string]any{"asset_id": asset.ID, "cached_at": now}).Error)
	require.NoError(t, svc.SetPackageDefaultVersion(pkg.ID, uncached.ID))
	require.ErrorIs(t, svc.DeleteVersion(uncached.ID), ErrArtifactVersionInUse)
}

func TestArtifactVersionService_ProbeDownloadTokenIsBoundToVersionAndWorker(t *testing.T) {
	svc, _ := newArtifactVersionService(t)

	token, err := svc.IssueProbeDownloadToken(ProbeDownloadTokenScope{
		VersionID: 7,
		NodeUUID:  "worker-a",
	})
	require.NoError(t, err)

	_, err = svc.ValidateProbeDownloadToken(token, ProbeDownloadTokenScope{VersionID: 7, NodeUUID: "worker-a"})
	require.NoError(t, err)
	_, err = svc.ValidateProbeDownloadToken(token, ProbeDownloadTokenScope{VersionID: 8, NodeUUID: "worker-a"})
	require.ErrorIs(t, err, ErrProbeDownloadTokenInvalid)
	_, err = svc.ValidateProbeDownloadToken(token, ProbeDownloadTokenScope{VersionID: 7, NodeUUID: "worker-b"})
	require.ErrorIs(t, err, ErrProbeDownloadTokenInvalid)

	downloadURL, err := svc.BuildProbeDownloadURL("https://cp.example.test/base", 7, token)
	require.NoError(t, err)
	parsed, err := url.Parse(downloadURL)
	require.NoError(t, err)
	require.Equal(t, "/base/probe-artifacts/7/download", parsed.Path)
	require.Equal(t, token, parsed.Query().Get("token"))
}

// TestArtifactVersionService_CacheVersionOutlivesCallerContextCancel 复现缓存大 jar 时被
// 调用方 ctx 取消掐断的缺陷：ServerProbe 0.3.0 约 40MB，下载耗时远超浏览器侧默认超时，
// 客户端断连会取消 HTTP 请求的 ctx。若缓存下载沿用该 ctx，下载会被中途掐断成
// 「写入临时文件失败: context canceled」，版本永远停在「尚未缓存」。
func TestArtifactVersionService_CacheVersionOutlivesCallerContextCancel(t *testing.T) {
	svc, assets := newArtifactVersionService(t)
	pkg, source, err := svc.EnsureDefaultServerProbe()
	require.NoError(t, err)

	jar := []byte("serverprobe-v0.3.0-large-jar-payload")
	half := len(jar) / 2
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// 在服务端发出第一段后、写完响应前取消调用方，下载上下文仍须有效。
	artifacttest.New(t, assets, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(jar[:half])
		w.(http.Flusher).Flush()
		cancel()
		_, _ = w.Write(jar[half:])
	}))

	svc.SetProvider(model.ArtifactProviderGitHubRelease, fakeArtifactVersionProvider{releases: []ArtifactRelease{{
		Version:    "0.3.0",
		ReleaseRef: "v0.3.0",
		AssetName:  "ServerProbe-0.3.0.jar",
		URL:        artifacttest.URL + "/ServerProbe-0.3.0.jar",
		SHA256:     sha256Text(string(jar)),
	}}})
	_, err = svc.SyncSource(context.Background(), source.ID)
	require.NoError(t, err)
	versions, err := svc.ListVersions(pkg.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)

	cached, err := svc.CacheVersion(ctx, versions[0].ID)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.NoError(t, err, "调用方断连不应掐断已开始的缓存下载")
	require.NotZero(t, cached.AssetID)
	require.Equal(t, sha256Text(string(jar)), cached.Asset.SHA256)
}

func sha256Text(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// newBootstrapService 准备一个可从假源下载的 ServerProbe 版本库：
// 版本 0.8.0（正式）与 0.9.0-rc1（预发布），用来验证「只挑正式版」。
func newBootstrapService(t *testing.T) (*ArtifactVersionService, *httptest.Server) {
	t.Helper()
	svc, assets := newArtifactVersionService(t)
	jar := []byte("serverprobe-bootstrap")
	server := artifacttest.New(t, assets, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(jar)
	}))
	t.Cleanup(server.Close)
	svc.SetProvider(model.ArtifactProviderGitHubRelease, fakeArtifactVersionProvider{releases: []ArtifactRelease{
		{
			Version: "0.8.0", ReleaseRef: "v0.8.0", AssetName: "ServerProbe-0.8.0.jar",
			URL: artifacttest.URL + "/ServerProbe-0.8.0.jar", SHA256: "sha256:" + sha256Text(string(jar)),
		},
		{
			Version: "0.9.0-rc1", ReleaseRef: "v0.9.0-rc1", AssetName: "ServerProbe-0.9.0-rc1.jar",
			URL: artifacttest.URL + "/ServerProbe-0.9.0-rc1.jar", SHA256: sha256Text(string(jar)),
		},
	}})
	return svc, server
}

// TestArtifactVersionService_BootstrapPrefersStableAndKeepsAdminDefault 覆盖一键准备的三个承诺：
// 首次调用自动同步/缓存并补默认；第二次幂等且不重下载；管理员已有默认绝不改写。
func TestArtifactVersionService_BootstrapPrefersStableAndKeepsAdminDefault(t *testing.T) {
	svc, _ := newBootstrapService(t)

	first, err := svc.EnsureServerProbeReady(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, "0.8.0", first.Version, "必须跳过预发布版 0.9.0-rc1")
	require.True(t, first.DefaultVersionSet, "首次没有默认时应补上")
	require.Equal(t, first.VersionID, first.DefaultVersionID)
	require.False(t, first.Reused, "首次必然要下载")
	require.Equal(t, sha256Text("serverprobe-bootstrap"), first.SHA256)

	second, err := svc.EnsureServerProbeReady(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, first.VersionID, second.VersionID)
	require.True(t, second.Reused, "已缓存版本不应重下载")
	require.False(t, second.DefaultVersionSet, "已有默认时不得再设")

	// 管理员把默认改成预发布版（显式决定）：准备接口不得静默改回。
	rc, err := svc.selectServerProbeVersion(first.PackageID, "0.9.0-rc1")
	require.NoError(t, err)
	cachedRC, err := svc.CacheVersion(context.Background(), rc.ID)
	require.NoError(t, err)
	require.NoError(t, svc.SetPackageDefaultVersion(first.PackageID, cachedRC.ID))

	third, err := svc.EnsureServerProbeReady(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, first.VersionID, third.VersionID)
	require.Equal(t, cachedRC.ID, third.DefaultVersionID, "管理员已有默认不得被改写")
	require.False(t, third.DefaultVersionSet)
}

// TestArtifactVersionService_BootstrapExplicitVersionAndDigestGuard 覆盖按版本号精确指定
// （含 v 前缀）与缺摘要时拒绝。
func TestArtifactVersionService_BootstrapExplicitVersionAndDigestGuard(t *testing.T) {
	svc, _ := newBootstrapService(t)

	ready, err := svc.EnsureServerProbeReady(context.Background(), "v0.9.0-rc1")
	require.NoError(t, err)
	require.Equal(t, "0.9.0-rc1", ready.Version, "显式指定时允许预发布")

	_, err = svc.EnsureServerProbeReady(context.Background(), "9.9.9")
	require.ErrorIs(t, err, ErrArtifactVersionNotFound)

	// 缺摘要：来源给了版本但没有 SHA-256，必须在登记阶段就拒绝，而不是「先下了再说」。
	// （校验发生在 SyncSource，错误归一到 ErrArtifactReleaseInvalid。）
	svc.SetProvider(model.ArtifactProviderGitHubRelease, fakeArtifactVersionProvider{releases: []ArtifactRelease{{
		Version: "0.7.0", ReleaseRef: "v0.7.0", AssetName: "ServerProbe-0.7.0.jar",
		URL: "https://example.test/ServerProbe-0.7.0.jar",
	}}})
	_, err = svc.EnsureServerProbeReady(context.Background(), "0.7.0")
	require.ErrorIs(t, err, ErrArtifactReleaseInvalid)
}

// TestArtifactVersionService_BootstrapRejectsPrereleaseOnlySource 覆盖「只有预发布版」：
// 不带版本时必须明确报「没有可用正式版本」，而不是随便挑一个。
func TestArtifactVersionService_BootstrapRejectsPrereleaseOnlySource(t *testing.T) {
	svc, _ := newArtifactVersionService(t)
	pkg, source, err := svc.EnsureDefaultServerProbe()
	require.NoError(t, err)
	require.NoError(t, svc.db.Create(&model.ArtifactVersion{
		PackageID: pkg.ID, SourceID: source.ID, Version: "0.9.0-rc1", ReleaseRef: "v0.9.0-rc1",
		AssetName: "ServerProbe-0.9.0-rc1.jar", ExpectedSHA256: sha256Text("rc"),
		SourceURL: "https://example.test/ServerProbe-0.9.0-rc1.jar",
	}).Error)
	// 同步用空来源以免覆盖上面的记录。
	svc.SetProvider(model.ArtifactProviderGitHubRelease, fakeArtifactVersionProvider{})
	_, err = svc.EnsureServerProbeReady(context.Background(), "")
	require.ErrorIs(t, err, ErrArtifactBootstrapNoVersion)
}

// TestIsPrereleaseVersion 穷举版本号分类：只有纯数字点段算正式版。
func TestIsPrereleaseVersion(t *testing.T) {
	cases := map[string]bool{
		"0.9.0":          false,
		"v1.2.3":         false,
		"0.9.0-rc1":      true,
		"0.0.0-dev.abc":  true,
		"":               true,
		"v":              true,
		"1.2.3-SNAPSHOT": true,
		"1.2.x":          true,
		"1..2":           true,
	}
	for version, want := range cases {
		require.Equal(t, want, isPrereleaseVersion(version), "isPrereleaseVersion(%q)", version)
	}
}

// GitHub 返回带算法名的摘要，数据库只保存规范化的十六进制值。
func TestArtifactVersionService_BootstrapComparesDigestValue(t *testing.T) {
	svc, _ := newBootstrapService(t)
	ctx := t.Context()
	first, err := svc.EnsureServerProbeReady(ctx, "")
	require.NoError(t, err)
	setDigest := func(value string) {
		svc.SetProvider(model.ArtifactProviderGitHubRelease, fakeArtifactVersionProvider{releases: []ArtifactRelease{{
			Version: "0.8.0", ReleaseRef: "v0.8.0", AssetName: "ServerProbe-0.8.0.jar",
			URL: artifacttest.URL + "/ServerProbe-0.8.0.jar", SHA256: value,
		}}})
	}
	for _, digest := range []string{first.SHA256, "sha256:" + first.SHA256, " SHA256:" + strings.ToUpper(first.SHA256) + " "} {
		setDigest(digest)
		next, err := svc.EnsureServerProbeReady(ctx, "")
		require.NoError(t, err)
		require.True(t, next.Reused)
		require.Equal(t, first.VersionID, next.VersionID)
		require.Equal(t, first.SHA256, next.SHA256)
		require.False(t, next.DefaultVersionSet)
	}

	setDigest("sha256:" + sha256Text("different release content"))
	_, err = svc.EnsureServerProbeReady(ctx, "")
	require.ErrorIs(t, err, ErrArtifactReleaseInvalid)
	cached, err := svc.cachedVersion(first.VersionID)
	require.NoError(t, err)
	require.Equal(t, first.SHA256, cached.ExpectedSHA256)
	require.Equal(t, first.SHA256, cached.Asset.SHA256)
}

func TestArtifactVersionService_ReconnectBeforeResponse(t *testing.T) {
	const release = "/repos/wcpe/ServerProbe/releases"
	const artifact = "/ServerProbe-0.2.0.jar"
	for _, stage := range []struct{ name, path string }{
		{"版本清单", release}, {"探针制品", artifact},
	} {
		t.Run(stage.name, func(t *testing.T) {
			svc, assets := newArtifactVersionService(t)
			pkg, source, err := svc.EnsureDefaultServerProbe()
			require.NoError(t, err)
			jar := []byte("probe test data")
			sum := sha256Text(string(jar))
			var releaseCalls, artifactCalls atomic.Int32
			artifacttest.New(t, assets, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != artifact {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write(jar)
			}))
			tr := assets.httpClient.Transport.(*http.Transport)
			dial := tr.DialContext
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if artifactCalls.Add(1) == 1 && stage.path == artifact {
					return nil, io.EOF
				}
				return dial(ctx, network, addr)
			}
			client := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != release {
					return nil, io.ErrClosedPipe
				}
				if releaseCalls.Add(1) == 1 && stage.path == release {
					return nil, io.EOF
				}
				data := []byte(fmt.Sprintf(`[{"tag_name":"v0.2.0","assets":[{"name":"ServerProbe-0.2.0.jar","browser_download_url":"%s","digest":"sha256:%s"}]}]`, artifacttest.URL+artifact, sum))
				return &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}, nil
			})}
			provider := NewGitHubReleaseArtifactProvider(func() *http.Client { return client }, "")
			provider.apiBase = "https://releases.example.test"
			svc.SetProvider(model.ArtifactProviderGitHubRelease, provider)
			_, err = svc.SyncSource(t.Context(), source.ID)
			require.NoError(t, err)
			versions, err := svc.ListVersions(pkg.ID)
			require.NoError(t, err)
			require.Len(t, versions, 1)
			first, err := svc.CacheVersion(t.Context(), versions[0].ID)
			require.NoError(t, err)
			require.NotNil(t, first.Asset)
			require.Equal(t, sum, first.Asset.SHA256)
			second, err := svc.CacheVersion(t.Context(), versions[0].ID)
			require.NoError(t, err)
			require.NotZero(t, first.AssetID)
			require.Equal(t, first.AssetID, second.AssetID)
			want := map[string]int{release: 1, artifact: 1}
			want[stage.path]++
			require.Equal(t, want, map[string]int{release: int(releaseCalls.Load()), artifact: int(artifactCalls.Load())})
			var count int64
			require.NoError(t, svc.db.Model(&model.Asset{}).Where("sha256 = ?", sum).Count(&count).Error)
			require.Equal(t, int64(1), count)
		})
	}
}
