package grpc

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/testutil/artifacttest"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type testHTTPTransport func(*http.Request) (*http.Response, error)

func (rt testHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

func TestWorkerCatalogCancellation(t *testing.T) {
	srv := new(Server)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	t.Setenv("JIANMANAGER_JDK_FOOJAY_BASE", artifacttest.URL)
	source := artifacttest.New(t, srv, http.NotFoundHandler())
	var outbound *http.Request
	// 取件策略校验代理时同步触发取消，避免依赖网络响应和定时器的先后。
	source.Client().Transport.(*http.Transport).Proxy = func(req *http.Request) (*url.URL, error) {
		outbound = req
		cancel()
		return nil, nil
	}
	_, err := srv.JDKCatalog(ctx, &workerpb.JDKCatalogRequest{Vendor: "temurin", MajorVersion: 21, Arch: "x64"})
	require.NotNil(t, outbound)
	require.ErrorIs(t, outbound.Context().Err(), context.Canceled)
	require.Equal(t, codes.Canceled, status.Code(err))
}
func TestWorkerCatalogPackages(t *testing.T) {
	srv := new(Server)
	t.Setenv("JIANMANAGER_JDK_FOOJAY_BASE", artifacttest.URL)
	artifacttest.New(t, srv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"result":[{"distribution":"temurin","major_version":21,"java_version":"21.0.4","archive_type":"zip","latest_build_available":true}]}`)
	}))
	res, err := srv.JDKCatalog(t.Context(), &workerpb.JDKCatalogRequest{Vendor: "temurin", MajorVersion: 21, Arch: "x64"})
	require.NoError(t, err)
	require.Empty(t, res.Error)
	require.Len(t, res.Packages, 1)
	pkg := res.Packages[0]
	require.EqualValues(t, 21, pkg.MajorVersion)
	require.Equal(t, "21.0.4", pkg.JavaVersion)
	require.Equal(t, "temurin", pkg.Distribution)
	require.Equal(t, "zip", pkg.ArchiveType)
	require.True(t, pkg.Latest)
}

func TestWorkerOptionalServicesUnavailable(t *testing.T) {
	// 无效的本地配置在构造客户端时即失败，测试不会连接实际 Docker。
	t.Setenv("DOCKER_HOST", "invalid-test-endpoint")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	srv := new(Server)
	docker, err := srv.CheckDocker(t.Context(), &workerpb.CheckDockerRequest{})
	require.NoError(t, err)
	require.False(t, docker.Available)
	require.NotEmpty(t, docker.Error)
	images, err := srv.ListImages(t.Context(), &workerpb.ListImagesRequest{})
	require.NoError(t, err)
	require.False(t, images.DockerAvailable)
	require.NotEmpty(t, images.Error)
	logs, err := srv.PullSelfLog(t.Context(), &workerpb.PullSelfLogRequest{})
	require.NoError(t, err)
	require.Empty(t, logs.Content)
	require.NotEmpty(t, logs.ErrorMsg)
	behavior, err := srv.SetBotBehavior(t.Context(), &workerpb.SetBotBehaviorRequest{BotUuid: "fixture"})
	require.NoError(t, err)
	require.False(t, behavior.Success)
	require.NotEmpty(t, behavior.Error)
}

func TestCoreDownloadReconnect(t *testing.T) {
	// 前两次来自同一个下载操作。HTTP 响应体一旦开始传输，截断不得重试或替换完整文件。
	var calls int
	client := &http.Client{Transport: testHTTPTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return nil, io.EOF
		case 2:
			return &http.Response{StatusCode: http.StatusOK, ContentLength: 3, Body: io.NopCloser(strings.NewReader("jar"))}, nil
		default:
			return &http.Response{StatusCode: http.StatusOK, ContentLength: 8, Body: io.NopCloser(strings.NewReader("part"))}, nil
		}
	})}
	target := filepath.Join(t.TempDir(), "paper.jar")
	n, _, err := downloadFile(t.Context(), client, "https://download.example.test/paper.jar", target, "")
	require.NoError(t, err)
	require.Equal(t, int64(3), n)
	require.Equal(t, 2, calls)
	_, _, err = downloadFile(t.Context(), client, "https://download.example.test/paper.jar", target, "")
	require.Error(t, err)
	require.Equal(t, 3, calls)
	body, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, []byte("jar"), body)
	require.NoFileExists(t, target+".part")
}
