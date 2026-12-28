// Package artifacttest 提供 TLS 制品源，路由到本机并保留请求、握手与证书校验。
// 测试只使用文档网段，不对公网做 DNS 查询或连接。
package artifacttest

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// URL 使用文档专用地址，交由测试拨号器映射至本地监听端口。
const URL = "https://192.0.2.1"

// New 将独立测试客户端接入下载组件。允许显式 Close 模拟上游停服。
func New(t testing.TB, dst interface{ SetHTTPClient(*http.Client) }, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	client := server.Client()
	tr := client.Transport.(*http.Transport)
	tr.TLSClientConfig.ServerName = "127.0.0.1"
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "192.0.2.1:443" {
			return nil, fmt.Errorf("测试下载目标不匹配 %q", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	dst.SetHTTPClient(client)
	return server
}
