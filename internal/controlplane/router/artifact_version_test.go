package router

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/testutil/artifacttest"
)

func TestArtifactVersionUploadLocalServerProbe(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	assets := service.NewAssetService(db, root)
	versions := service.NewArtifactVersionService(db, assets)

	r := gin.New()
	NewArtifactVersionHandler(versions).RegisterRoutes(r.Group(""))

	jar := []byte("local-serverprobe")
	w := uploadLocalServerProbe(t, r, "0.1.0", "ServerProbe-0.1.0.jar", jar)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var uploaded model.ArtifactVersion
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &uploaded))
	require.Equal(t, "0.1.0", uploaded.Version)
	require.NotZero(t, uploaded.AssetID)
	require.NotNil(t, uploaded.CachedAt)

	duplicate := uploadLocalServerProbe(t, r, "0.1.0", "ServerProbe-0.1.0.jar", jar)
	require.Equal(t, http.StatusConflict, duplicate.Code, duplicate.Body.String())
	require.Equal(t, "VERSION_EXISTS", parseJSON(t, duplicate)["error"])

	invalid := uploadLocalServerProbe(t, r, "0.1.1", "ServerProbe.zip", jar)
	require.Equal(t, http.StatusBadRequest, invalid.Code, invalid.Body.String())

	tooLarge := uploadLocalServerProbeWithContentLength(t, r, "0.1.2", "ServerProbe-0.1.2.jar", jar, service.ServerProbeUploadMaxSize+(1<<20)+1)
	require.Equal(t, http.StatusRequestEntityTooLarge, tooLarge.Code, tooLarge.Body.String())
	require.Equal(t, "UPLOAD_TOO_LARGE", parseJSON(t, tooLarge)["error"])
}

func TestArtifactVersionUploadLocalServerProbe_DoesNotParseWholeMultipartForm(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	versions := service.NewArtifactVersionService(db, service.NewAssetService(db, root))

	r := gin.New()
	parsedWholeForm := false
	r.Use(func(c *gin.Context) {
		c.Next()
		form := c.Request.MultipartForm
		parsedWholeForm = form != nil && (len(form.Value) > 0 || len(form.File) > 0)
	})
	NewArtifactVersionHandler(versions).RegisterRoutes(r.Group(""))

	w := uploadLocalServerProbe(t, r, "0.1.0", "ServerProbe-0.1.0.jar", []byte("local-serverprobe"))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	require.False(t, parsedWholeForm, "上传不能调用 ParseMultipartForm；jar 必须直接流入 CAS")
}

func TestArtifactVersionUploadLocalServerProbe_RejectsTrailingFilePart(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	adminToken := getAdminToken(t, r)

	w := uploadLocalServerProbeWithTrailingFile(t, r, "/api/v1/artifact-packages/serverprobe/versions/upload", adminToken)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Equal(t, "INVALID_REQUEST", parseJSON(t, w)["error"])
	var count int64
	require.NoError(t, db.Model(&model.ArtifactVersion{}).Where("version = ?", "0.1.0").Count(&count).Error)
	require.Zero(t, count)
}

func TestArtifactVersionUploadLocalServerProbe_AdminRouteValidation(t *testing.T) {
	db := setupTestDB(t)
	r := setupTestRouter(db)
	adminToken := getAdminToken(t, r)
	memberToken := getMemberToken(t, r, "artifact-member", "password123")
	const path = "/api/v1/artifact-packages/serverprobe/versions/upload"

	created := uploadLocalServerProbeRequest(t, r, path, adminToken, "0.1.0", "ServerProbe-0.1.0.jar", []byte("local-serverprobe"), true, true, true, 0)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	secondVersion := uploadLocalServerProbeRequest(t, r, path, adminToken, "0.1.1", "ServerProbe-0.1.1.jar", []byte("local-serverprobe-0.1.1"), true, true, true, 0)
	require.Equal(t, http.StatusCreated, secondVersion.Code, secondVersion.Body.String())

	forbidden := uploadLocalServerProbeRequest(t, r, path, memberToken, "0.1.1", "ServerProbe-0.1.1.jar", []byte("local-serverprobe"), true, true, true, 0)
	require.Equal(t, http.StatusForbidden, forbidden.Code, forbidden.Body.String())

	missingVersion := uploadLocalServerProbeRequest(t, r, path, adminToken, "", "ServerProbe-0.1.2.jar", []byte("local-serverprobe"), false, true, true, 0)
	require.Equal(t, http.StatusBadRequest, missingVersion.Code, missingVersion.Body.String())
	require.Equal(t, "INVALID_REQUEST", parseJSON(t, missingVersion)["error"])

	missingFile := uploadLocalServerProbeRequest(t, r, path, adminToken, "0.1.3", "", nil, true, false, true, 0)
	require.Equal(t, http.StatusBadRequest, missingFile.Code, missingFile.Body.String())
	require.Equal(t, "INVALID_REQUEST", parseJSON(t, missingFile)["error"])

	versionAfterFile := uploadLocalServerProbeRequest(t, r, path, adminToken, "0.1.4", "ServerProbe-0.1.4.jar", []byte("local-serverprobe"), true, true, false, 0)
	require.Equal(t, http.StatusBadRequest, versionAfterFile.Code, versionAfterFile.Body.String())
	require.Equal(t, "INVALID_REQUEST", parseJSON(t, versionAfterFile)["error"])

	unsupportedField := uploadLocalServerProbeRequestWithField(t, r, path, adminToken, "0.1.5", "ServerProbe-0.1.5.jar", []byte("local-serverprobe"), "unexpected")
	require.Equal(t, http.StatusBadRequest, unsupportedField.Code, unsupportedField.Body.String())
	require.Equal(t, "INVALID_REQUEST", parseJSON(t, unsupportedField)["error"])

	tooLarge := uploadLocalServerProbeRequest(t, r, path, adminToken, "0.1.6", "ServerProbe-0.1.6.jar", make([]byte, service.ServerProbeUploadMaxSize+1), true, true, true, 0)
	require.Equal(t, http.StatusRequestEntityTooLarge, tooLarge.Code, tooLarge.Body.String())
	require.Equal(t, "UPLOAD_TOO_LARGE", parseJSON(t, tooLarge)["error"])
}

func uploadLocalServerProbe(t *testing.T, r http.Handler, version, filename string, content []byte) *httptest.ResponseRecorder {
	return uploadLocalServerProbeWithContentLength(t, r, version, filename, content, 0)
}

func uploadLocalServerProbeWithContentLength(t *testing.T, r http.Handler, version, filename string, content []byte, contentLength int64) *httptest.ResponseRecorder {
	t.Helper()
	return uploadLocalServerProbeRequest(t, r, "/artifact-packages/serverprobe/versions/upload", "", version, filename, content, true, true, true, contentLength)
}

func uploadLocalServerProbeRequest(t *testing.T, r http.Handler, path, token, version, filename string, content []byte, includeVersion, includeFile, versionBeforeFile bool, contentLength int64) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	writeVersion := func() {
		require.NoError(t, form.WriteField("version", version))
	}
	writeFile := func() {
		part, err := form.CreateFormFile("file", filename)
		require.NoError(t, err)
		_, err = part.Write(content)
		require.NoError(t, err)
	}
	if includeVersion && versionBeforeFile {
		writeVersion()
	}
	if includeFile {
		writeFile()
	}
	if includeVersion && !versionBeforeFile {
		writeVersion()
	}
	require.NoError(t, form.Close())

	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentLength > 0 {
		req.ContentLength = contentLength
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func uploadLocalServerProbeRequestWithField(t *testing.T, r http.Handler, path, token, version, filename string, content []byte, field string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	require.NoError(t, form.WriteField("version", version))
	require.NoError(t, form.WriteField(field, "value"))
	part, err := form.CreateFormFile("file", filename)
	require.NoError(t, err)
	_, err = part.Write(content)
	require.NoError(t, err)
	require.NoError(t, form.Close())

	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func uploadLocalServerProbeWithTrailingFile(t *testing.T, r http.Handler, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	require.NoError(t, form.WriteField("version", "0.1.0"))
	for _, filename := range []string{"ServerProbe-0.1.0.jar", "ServerProbe-duplicate.jar"} {
		part, err := form.CreateFormFile("file", filename)
		require.NoError(t, err)
		_, err = part.Write([]byte("local-serverprobe"))
		require.NoError(t, err)
	}
	require.NoError(t, form.Close())

	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestArtifactVersionDownload_RequiresShortToken(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	assets := service.NewAssetService(db, root)
	versions := service.NewArtifactVersionService(db, assets)
	pkg, source, err := versions.EnsureDefaultServerProbe()
	require.NoError(t, err)
	jar := []byte("probe-jar")
	asset, err := assets.Ingest(bytes.NewReader(jar), service.IngestParams{
		Type: model.AssetTypeServerProbe, Name: "ServerProbe", Version: "0.2.0", Filename: "ServerProbe-0.2.0.jar",
	})
	require.NoError(t, err)
	sum := sha256.Sum256(jar)
	version := &model.ArtifactVersion{
		PackageID: pkg.ID, SourceID: source.ID, Version: "0.2.0", ReleaseRef: "v0.2.0",
		AssetName: "ServerProbe-0.2.0.jar", ExpectedSHA256: hex.EncodeToString(sum[:]), SourceURL: "https://source.example/probe.jar", AssetID: asset.ID,
	}
	require.NoError(t, db.Create(version).Error)

	r := gin.New()
	h := NewArtifactVersionHandler(versions)
	h.RegisterDownloadRoutes(r)
	token, err := versions.IssueProbeDownloadToken(service.ProbeDownloadTokenScope{VersionID: version.ID, NodeUUID: "node-1"})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/probe-artifacts/"+itoa(version.ID)+"/download?token="+token, nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, jar, w.Body.Bytes())

	bad := httptest.NewRecorder()
	r.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "/probe-artifacts/"+itoa(version.ID)+"/download?token=bad", nil))
	require.Equal(t, http.StatusForbidden, bad.Code)

}

// TestBinaryAssetDownload_RequiresShortToken 二进制分发端点（kind=asset）：
// 同 probe 端点族（短 token 保护），无 token/错 token 一律 403；正确 token 逐字节返回资产内容。
func TestBinaryAssetDownload_RequiresShortToken(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	assets := service.NewAssetService(db, root)
	versions := service.NewArtifactVersionService(db, assets)

	payload := []byte("beacon-binary-bytes")
	asset, err := assets.Ingest(bytes.NewReader(payload), service.IngestParams{
		Type: model.AssetTypeBlob, Name: "beacon", Version: "1.1.0", Filename: "beacon-1.1.0-linux-amd64",
	})
	require.NoError(t, err)

	r := gin.New()
	h := NewArtifactVersionHandler(versions)
	h.RegisterDownloadRoutes(r)
	token, err := versions.IssueBinaryDownloadToken(service.BinaryDownloadTokenScope{AssetID: asset.ID})
	require.NoError(t, err)

	ok := httptest.NewRecorder()
	r.ServeHTTP(ok, httptest.NewRequest(http.MethodGet, "/binary-assets/"+itoa(asset.ID)+"/download?token="+url.QueryEscape(token), nil))
	require.Equal(t, http.StatusOK, ok.Code)
	require.Equal(t, payload, ok.Body.Bytes())
	require.Contains(t, ok.Header().Get("Content-Disposition"), "beacon-1.1.0-linux-amd64")

	for _, tc := range []struct{ name, target string }{
		{"无 token", "/binary-assets/" + itoa(asset.ID) + "/download"},
		{"错误 token", "/binary-assets/" + itoa(asset.ID) + "/download?token=bad"},
		{"token 绑定其它资产", "/binary-assets/" + itoa(asset.ID+999) + "/download?token=" + url.QueryEscape(token)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.target, nil))
			require.Equal(t, http.StatusForbidden, w.Code)
		})
	}
}

// TestBinaryAssetDownload_RejectsProbeTokenScope 跨用途 token 必须被拒：
// probe token 的 scope 是 versionId，二进制端点按 assetId 校验，两者不通用。
func TestBinaryAssetDownload_RejectsProbeTokenScope(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	assets := service.NewAssetService(db, root)
	versions := service.NewArtifactVersionService(db, assets)
	_, _, err = versions.EnsureDefaultServerProbe()
	require.NoError(t, err)

	probeToken, err := versions.IssueProbeDownloadToken(service.ProbeDownloadTokenScope{VersionID: 7, NodeUUID: "node-1"})
	require.NoError(t, err)

	r := gin.New()
	NewArtifactVersionHandler(versions).RegisterDownloadRoutes(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/binary-assets/7/download?token="+url.QueryEscape(probeToken), nil))
	require.Equal(t, http.StatusForbidden, w.Code, "probe scope 的 token 不可用于二进制分发")
}

// rateLimitedReleaseProvider 模拟 GitHub 匿名限额耗尽：ListVersions 直接返回归一后的限流错误。
type rateLimitedReleaseProvider struct{}

func (rateLimitedReleaseProvider) ListVersions(_ context.Context, _ model.ArtifactSource) ([]service.ArtifactRelease, error) {
	return nil, fmt.Errorf("请求 GitHub Releases 失败: %w", service.ErrUpdateRateLimited)
}

// TestArtifactVersionSyncRateLimited 复现线上故障：GitHub 匿名限额（60 次/时/IP）耗尽后同步报
// 「HTTP 403」。修复后错误归一为限流语义，端点须回 429 + GITHUB_RATE_LIMITED，并透出带配额
// 重置时间与 github_token 提示的完整 message，让管理员能对症处理。
func TestArtifactVersionSyncRateLimited(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	versions := service.NewArtifactVersionService(db, service.NewAssetService(db, root))
	versions.SetProvider(model.ArtifactProviderGitHubRelease, rateLimitedReleaseProvider{})
	_, source, err := versions.EnsureDefaultServerProbe()
	require.NoError(t, err)

	r := gin.New()
	NewArtifactVersionHandler(versions).RegisterRoutes(r.Group(""))

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/artifact-packages/serverprobe/sources/"+itoa(source.ID)+"/sync", nil))
	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	require.Equal(t, "GITHUB_RATE_LIMITED", parseJSON(t, w)["error"])
	require.Contains(t, w.Body.String(), "限流")
}

// TestArtifactVersionBootstrap 一键准备端点：
// ① 成功时给出 ready/version/sha256 与公共基址、插件桥的实况；
// ② 重复调用仍成功（幂等）；
// ③ 来源限流时回 429 而不是笼统的 502。
func TestArtifactVersionBootstrap(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	assets := service.NewAssetService(db, root)
	versions := service.NewArtifactVersionService(db, assets)

	jar := []byte("serverprobe-bootstrap")
	server := artifacttest.New(t, assets, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(jar)
	}))
	defer server.Close()
	sum := sha256.Sum256(jar)
	versions.SetProvider(model.ArtifactProviderGitHubRelease, staticReleaseProvider{releases: []service.ArtifactRelease{{
		Version: "0.9.0", ReleaseRef: "v0.9.0", AssetName: "ServerProbe-0.9.0.jar",
		URL: artifacttest.URL + "/ServerProbe-0.9.0.jar", SHA256: "sha256:" + hex.EncodeToString(sum[:]),
	}}})
	require.NoError(t, db.Create(&model.PlatformSetting{Key: service.SettingKeyPlatformPublicBaseURL, Value: "https://cp.example.test"}).Error)

	r := gin.New()
	h := NewArtifactVersionHandler(versions)
	h.SetBridgeReady(func() bool { return true })
	h.RegisterRoutes(r.Group(""))

	for attempt := 0; attempt < 2; attempt++ {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/artifact-packages/serverprobe/bootstrap", nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		body := parseJSON(t, w)
		require.Equal(t, true, body["ready"])
		require.Equal(t, "0.9.0", body["version"])
		require.Equal(t, hex.EncodeToString(sum[:]), body["sha256"])
		require.Equal(t, true, body["publicBaseReady"])
		require.Equal(t, "https://cp.example.test", body["publicBase"])
		require.Equal(t, true, body["bridgeReady"])
		require.Equal(t, attempt == 0, body["defaultSet"], "首次补默认，重复调用不再改（幂等）")
	}

	for _, tc := range []struct {
		name, payload string
		status        int
	}{
		{"分块空请求", "", http.StatusOK},
		{"请求不是对象", "null", http.StatusBadRequest},
		{"分块指定不存在的版本", `{"version":"0.0.1"}`, http.StatusNotFound},
		{"分块指定有效版本", `{"version":"0.9.0"}`, http.StatusOK},
		{"分块截断", `{"version":`, http.StatusBadRequest},
		{"多个请求对象", `{} {"version":"0.0.1"}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/artifact-packages/serverprobe/bootstrap", bytes.NewBufferString(tc.payload))
			req.ContentLength = -1
			req.TransferEncoding = []string{"chunked"}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code)
			if tc.status == http.StatusOK {
				var result service.ServerProbeBootstrapResult
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
				require.Equal(t, "0.9.0", result.Version)
				require.True(t, result.Reused)
				require.False(t, result.DefaultVersionSet)
			}
		})
	}
}

// staticReleaseProvider 返回固定发布列表（不依赖真实 GitHub）。
type staticReleaseProvider struct {
	releases []service.ArtifactRelease
}

func (p staticReleaseProvider) ListVersions(_ context.Context, _ model.ArtifactSource) ([]service.ArtifactRelease, error) {
	return p.releases, nil
}

// TestArtifactVersionBootstrapRateLimited 准备接口遇 GitHub 限额：429 + GITHUB_RATE_LIMITED。
func TestArtifactVersionBootstrapRateLimited(t *testing.T) {
	db := setupTestDB(t)
	root, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	versions := service.NewArtifactVersionService(db, service.NewAssetService(db, root))
	versions.SetProvider(model.ArtifactProviderGitHubRelease, rateLimitedReleaseProvider{})

	r := gin.New()
	NewArtifactVersionHandler(versions).RegisterRoutes(r.Group(""))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/artifact-packages/serverprobe/bootstrap", nil))
	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	require.Equal(t, "GITHUB_RATE_LIMITED", parseJSON(t, w)["error"])
}
