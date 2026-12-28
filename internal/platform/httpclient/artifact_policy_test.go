package httpclient

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/testutil/artifacttest"
	"github.com/wcpe/JianManager/internal/testutil/logcapture"
)

func TestArtifactPolicyValidation(t *testing.T) {
	for _, raw := range []string{"http://files.example/item", "https://user@files.example/item", "https://files.example:9443", "https://localhost/", "https://svc.localhost/", "https://127.0.0.1/", "https://[::1]/", "https://[::ffff:127.0.0.1]/", "https://[fe80::1%25zone]/", "https://[fc00::1]/", "https://10.0.0.1/", "https://100.64.0.1/", "https://0.0.0.0/", "https://[ff02::1]/", "https://files.example/x#f", "https://bad%gh/"} {
		require.ErrorIs(t, ValidateArtifactURL(raw), ErrBlockedTarget, raw)
	}
	for _, entry := range []string{"", "*", "*.example", "https://files.example", "host:443", "127.0.0.1", "foo..example"} {
		_, err := NewArtifactPolicy([]string{entry})
		require.Error(t, err, entry)
	}
	p, err := NewArtifactPolicy([]string{" FILES.Example "})
	require.NoError(t, err)
	u, err := url.Parse("https://files.example:443/install?sig=temporary")
	require.NoError(t, err)
	require.NoError(t, p.validate(u))
	require.Equal(t, "files.example", ArtifactHost(u.String()))
	u.Host = "sub.files.example"
	require.ErrorIs(t, p.validate(u), ErrBlockedTarget)
}

// 下载目标为测试文档地址，实际拨号只到 TLS 测试服务。独立记录器检查结构化字段。
type artifactEndpoint struct{ base *http.Client }

func (e *artifactEndpoint) SetHTTPClient(c *http.Client) { e.base = c }

func TestArtifactPolicyPinnedTLSAndAudit(t *testing.T) {
	endpoint := &artifactEndpoint{}
	var requests atomic.Int32
	artifacttest.New(t, endpoint, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "files.example" || r.Referer() != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests.Add(1)
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/file", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	capture := logcapture.New(slog.LevelInfo)
	p := ArtifactPolicy{guard: NewGuard(GuardOptions{}), logger: slog.New(capture)}
	var resolutions atomic.Int32
	p.guard.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		resolutions.Add(1)
		if host != "files.example" {
			return nil, errors.New("非预期主机")
		}
		return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
	}
	client := p.Client(endpoint.base, "jdk")
	defer client.CloseIdleConnections()
	resp, err := client.Get("https://files.example/start?sig=temporary")
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int32(2), requests.Load())
	require.Positive(t, resolutions.Load())
	records := capture.Records()
	require.Len(t, records, 2)
	for i, status := range []int{http.StatusFound, http.StatusOK} {
		attrs := logcapture.Attrs(records[i])
		require.IsType(t, time.Duration(0), attrs["elapsed"])
		delete(attrs, "elapsed")
		require.Equal(t, map[string]any{"kind": "jdk", "host": "files.example", "result": "response", "status": int64(status)}, attrs)
	}
}

func TestArtifactPolicyRejectsBeforeDial(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ips   []string
		proxy string
		want  error
	}{
		{"无解析结果", nil, "", ErrBlockedTarget},
		{"混合解析", []string{"192.0.2.1", "127.0.0.1"}, "", ErrBlockedTarget},
		{"私网", []string{"10.0.0.1"}, "", ErrBlockedTarget},
		{"共享地址", []string{"100.64.0.1"}, "", ErrBlockedTarget},
		{"不支持的代理", []string{"192.0.2.1"}, "https", ErrProxyUnsupported},
		{"代理前检查整组解析", []string{"192.0.2.1", "10.0.0.1"}, "http", ErrBlockedTarget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capture := logcapture.New(slog.LevelInfo)
			p := ArtifactPolicy{guard: NewGuard(GuardOptions{}), logger: slog.New(capture)}
			var dials atomic.Int32
			tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
				dials.Add(1)
				return nil, errors.New("不得建立连接")
			}}
			if tc.proxy != "" {
				tr.Proxy = http.ProxyURL(&url.URL{Scheme: tc.proxy, Host: "proxy.example"})
			}
			p.guard.lookup = func(context.Context, string) ([]netip.Addr, error) {
				result := make([]netip.Addr, 0, len(tc.ips))
				for _, ip := range tc.ips {
					result = append(result, netip.MustParseAddr(ip))
				}
				return result, nil
			}
			client := p.Client(&http.Client{Transport: tr}, "binary")
			defer client.CloseIdleConnections()
			_, err := client.Get("https://files.example/install?sig=temporary")
			require.ErrorIs(t, err, tc.want)
			require.EqualError(t, ArtifactError(err), tc.want.Error())
			require.Zero(t, dials.Load())
			records := capture.Records()
			require.Len(t, records, 1)
			require.Equal(t, "denied", logcapture.Attrs(records[0])["result"])
		})
	}
}

func TestArtifactPolicyRedirects(t *testing.T) {
	for _, tc := range []struct {
		name     string
		hosts    []string
		location string
		wantHits int32
	}{
		{"未授权跳转", nil, "https://different.example/object", 1},
		{"降级", nil, "http://192.0.2.1/file", 1},
		{"限制跳数", nil, "/again", 4},
		{"白名单也约束默认发行站点", []string{"192.0.2.1"}, "https://github.com/release", 1},
		{"白名单限制首跳", []string{"files.example"}, "/again", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			endpoint := &artifactEndpoint{}
			artifacttest.New(t, endpoint, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				http.Redirect(w, r, tc.location, http.StatusTemporaryRedirect)
			}))
			p, err := NewArtifactPolicy(tc.hosts)
			require.NoError(t, err)
			client := p.Client(endpoint.base, "core")
			defer client.CloseIdleConnections()
			_, err = client.Get(artifacttest.URL + "/start")
			require.ErrorIs(t, err, ErrBlockedTarget)
			require.Equal(t, tc.wantHits, hits.Load())
		})
	}
}

func TestArtifactPolicyRedirectScopeAndErrors(t *testing.T) {
	p, err := NewArtifactPolicy([]string{"files.example", "objects.example"})
	require.NoError(t, err)
	client := p.Client(nil, "update")
	defer client.CloseIdleConnections()
	source, err := http.NewRequest(http.MethodGet, "https://files.example/file?sig=temporary", nil)
	require.NoError(t, err)
	dest, err := http.NewRequest(http.MethodGet, "https://objects.example/new", nil)
	require.NoError(t, err)
	for _, header := range []string{"Referer", "Authorization", "Cookie"} {
		dest.Header.Set(header, "fixture")
	}
	require.NoError(t, client.CheckRedirect(dest, []*http.Request{source}))
	require.Empty(t, dest.Header)

	cause := &url.Error{Op: "Get", URL: source.URL.String(), Err: context.Canceled}
	sanitized := ArtifactError(cause)
	require.ErrorIs(t, sanitized, context.Canceled)
	var requestErr *url.Error
	require.ErrorAs(t, sanitized, &requestErr)
	require.Equal(t, "files.example", requestErr.URL)
	require.Equal(t, "https://files.example/file?sig=temporary", cause.URL)
}

func TestArtifactPolicyKeepsDialTimeoutAfterRedaction(t *testing.T) {
	capture := logcapture.New(slog.LevelInfo)
	p := ArtifactPolicy{logger: slog.New(capture)}
	base := &http.Client{Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
		},
	}}
	client := p.Client(base, "asset")
	defer client.CloseIdleConnections()
	_, err := client.Get(artifacttest.URL + "/download?sig=temporary")
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	safe := ArtifactError(err)
	require.ErrorIs(t, safe, os.ErrDeadlineExceeded)
	var requestErr *url.Error
	require.ErrorAs(t, safe, &requestErr)
	require.True(t, requestErr.Timeout())
	require.Equal(t, ArtifactHost(artifacttest.URL), requestErr.URL)

	records := capture.Records()
	require.Len(t, records, 1)
	fields := logcapture.Attrs(records[0])
	delete(fields, "elapsed")
	require.Equal(t, map[string]any{
		"host": requestErr.URL, "kind": "asset", "status": int64(0), "result": "dial_timeout",
	}, fields)
}

func TestArtifactFailureResults(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.Canceled, "canceled"},
		{context.DeadlineExceeded, "timeout"},
		{&net.DNSError{Err: "未解析"}, "dns_failed"},
		{&net.OpError{Op: "dial", Err: net.ErrClosed}, "dial_failed"},
		{&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, "read_timeout"},
		{&net.OpError{Op: "read", Err: net.ErrClosed}, "read_failed"},
		{errors.New("其他错误"), "failed"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			require.Equal(t, tc.want, artifactFailureResult(tc.err))
		})
	}
}

// 测试端点自己完成 TLS 握手并返回固定响应，不转发连接，也不访问外网。
func TestArtifactPolicyHTTPProxy(t *testing.T) {
	cert := httptest.NewTLSServer(http.NotFoundHandler())
	defer cert.Close()
	type observed struct{ target, serverName, host, path string }
	seen := make(chan observed, 4)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "192.0.2.1:443" {
			http.Error(w, "目标错误", http.StatusForbidden)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
			t.Error(err)
			return
		}
		server := tls.Server(conn, cert.TLS.Clone())
		req, err := http.ReadRequest(bufio.NewReader(server))
		if err != nil {
			t.Error(err)
			return
		}
		defer req.Body.Close()
		seen <- observed{r.Host, server.ConnectionState().ServerName, req.Host, req.URL.Path}
		status := "200 OK"
		if req.URL.Path == "/start" {
			status = "302 Found\r\nLocation: /next"
		}
		if _, err := io.WriteString(server, "HTTP/1.1 "+status+"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"); err != nil {
			t.Error(err)
		}
	}))
	defer proxy.Close()
	base, err := New(Config{URL: proxy.URL})
	require.NoError(t, err)
	tr := transportOf(t, base)
	tr.TLSClientConfig = transportOf(t, cert.Client()).TLSClientConfig.Clone()
	var lookups atomic.Int32
	p := ArtifactPolicy{guard: NewGuard(GuardOptions{})}
	p.guard.lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		if host != "files.example.com" {
			return nil, errors.New("非预期解析目标")
		}
		lookups.Add(1)
		return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
	}
	base.Timeout = 10 * time.Second
	client := p.Client(base, "asset")
	defer client.CloseIdleConnections()
	resp, err := client.Get("https://files.example.com/start")
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "https://files.example.com/next", resp.Request.URL.String())
	require.Equal(t, int32(2), lookups.Load())
	require.Len(t, seen, 2)
	for _, path := range []string{"/start", "/next"} {
		require.Equal(t, observed{"192.0.2.1:443", "files.example.com", "files.example.com", path}, <-seen)
	}
	require.Empty(t, tr.TLSClientConfig.ServerName)
}

func TestArtifactPolicyProxySelection(t *testing.T) {
	for _, tc := range []struct {
		name, noProxy, want string
	}{
		{"代理不可用时不直连", "", "proxy.example:8080"},
		{"免代理规则按域名生效", "files.example", "192.0.2.1:443"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ArtifactPolicy{guard: NewGuard(GuardOptions{})}
			p.guard.lookup = func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
			}
			base, err := New(Config{URL: "http://proxy.example:8080", NoProxy: tc.noProxy})
			require.NoError(t, err)
			offline := errors.New("连接不可用")
			var dials atomic.Int32
			transportOf(t, base).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				dials.Add(1)
				if addr != tc.want {
					return nil, errors.New("拨号目标错误")
				}
				return nil, offline
			}
			client := p.Client(base, "asset")
			defer client.CloseIdleConnections()
			_, err = client.Get("https://files.example/item")
			require.ErrorIs(t, err, offline)
			require.Equal(t, int32(1), dials.Load())
		})
	}
}
