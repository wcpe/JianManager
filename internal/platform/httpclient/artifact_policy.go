package httpclient

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// ArtifactPolicy 约束从外部取回的可执行制品及其下载元数据。
// 零值只允许公网 HTTPS。非空名单进一步限制首跳及每次跳转的主机。
type ArtifactPolicy struct {
	hosts  map[string]struct{}
	guard  *Guard
	logger *slog.Logger
}

// NewArtifactPolicy 只接受精确主机名。配置错误必须在启动时暴露，避免误放宽范围。
func NewArtifactPolicy(hosts []string) (ArtifactPolicy, error) {
	p := ArtifactPolicy{hosts: make(map[string]struct{}, len(hosts))}
	for i, raw := range hosts {
		host := strings.ToLower(strings.TrimSpace(raw))
		if !validArtifactHost(host) {
			return ArtifactPolicy{}, fmt.Errorf("制品下载白名单第 %d 项须为有效的公网主机名，不含协议、端口或通配符", i+1)
		}
		p.hosts[host] = struct{}{}
	}
	return p, nil
}

func validArtifactHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return publicArtifactAddr(ip)
	}
	if len(host) > 253 || !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// IsGlobalUnicast 也接受私网及运营商共享地址，另行排除。
var sharedArtifactNetwork = netip.MustParsePrefix("100.64.0.0/10")

func publicArtifactAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.Zone() == "" && ip.IsGlobalUnicast() && !ip.IsPrivate() && !sharedArtifactNetwork.Contains(ip) && (!ip.Is4() || ip.As4()[0] != 0 && ip.As4()[0] < 240)
}

// ValidateArtifactURL 供控制面尽早反馈格式和字面地址错误。域名在实际拨号时检查。
func ValidateArtifactURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: 制品 url 格式错误", ErrBlockedTarget)
	}
	return (ArtifactPolicy{}).validate(u)
}

func (p ArtifactPolicy) validate(u *url.URL) error {
	if u.Scheme != "https" || u.Opaque != "" {
		return fmt.Errorf("%w: url 必须为 https", ErrBlockedTarget)
	}
	host := strings.ToLower(u.Hostname())
	if u.User != nil || u.Fragment != "" || strings.HasSuffix(u.Host, ":") || effectivePort(u) != "443" || !validArtifactHost(host) {
		return fmt.Errorf("%w: 只允许不含用户信息和片段的公网 HTTPS 主机（端口 443）", ErrBlockedTarget)
	}
	if _, allowed := p.hosts[host]; len(p.hosts) > 0 && !allowed {
		return fmt.Errorf("%w: 目标主机未列入制品下载白名单", ErrBlockedTarget)
	}
	return nil
}

// ArtifactHost 用于任务标题与审计。绝不返回路径、查询、用户信息或解析错误中的原始地址。
func ArtifactHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// ArtifactError 将 net/http 附带的 URL、签名和重定向位置从对外错误中剥离。
// 保留错误链，以便取消、超时、重试仍能按类型判断。
func ArtifactError(err error) error {
	if err == nil {
		return nil
	}
	var u *url.Error
	if !errors.As(err, &u) {
		return err
	}
	for _, cause := range []error{ErrProxyUnsupported, ErrBlockedTarget} {
		if errors.Is(err, cause) {
			return cause
		}
	}
	// 保留请求错误的类型和取消语义，去掉路径与查询串，不串出重定向原文。
	safe := &url.Error{Op: u.Op, URL: ArtifactHost(u.URL), Err: artifactRequestError{u.Err}}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, cause) {
			safe.Err = cause
		}
	}
	return safe
}

type artifactRequestError struct{ cause error }

func (e artifactRequestError) Error() string {
	if e.Timeout() {
		return "制品下载请求超时，请检查出站网络和代理配置"
	}
	return "制品下载请求失败，请检查出站网络、DNS 和 TLS 配置"
}
func (e artifactRequestError) Unwrap() error { return e.cause }

// url.Error 仅检查下一层是否实现 Timeout，不能只保留 Unwrap。
func (e artifactRequestError) Timeout() bool {
	var timeout interface{ Timeout() bool }
	return errors.As(e.cause, &timeout) && timeout.Timeout()
}

// 审计只记录固定的分类，不输出原始网络错误里的地址、路径或签名。
func artifactFailureResult(err error) string {
	switch {
	case errors.Is(err, ErrBlockedTarget), errors.Is(err, ErrProxyUnsupported):
		return "denied"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	var op *net.OpError
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns):
		return "dns_failed"
	case errors.As(err, &op) && op.Op == "dial":
		if op.Timeout() {
			return "dial_timeout"
		}
		return "dial_failed"
	case errors.As(err, &op) && op.Op == "read":
		if op.Timeout() {
			return "read_timeout"
		}
		return "read_failed"
	case (artifactRequestError{err}).Timeout():
		return "timeout"
	}
	return "failed"
}

type originalArtifactHost struct{}

// Client 为一次下载创建独立连接池。复用已有根证书与出站策略，不修改共享客户端。
func (p ArtifactPolicy) Client(base *http.Client, kind string) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	if p.guard == nil {
		p.guard = NewGuard(GuardOptions{})
	}
	if p.logger == nil {
		p.logger = slog.Default()
	}
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	rt := &guardedArtifactTransport{policy: p, kind: kind}
	if tr, ok := transport.(*http.Transport); ok {
		t := tr.Clone()
		dial := t.DialContext
		if dial == nil {
			dial = p.guard.dialer.DialContext
		}
		t.DialTLS, t.DialTLSContext = nil, nil
		if t.Proxy != nil {
			// 代理地址来自进程配置，单独保存代理自身的拨号器。
			rt.proxyBase = t.Clone()
			t.Proxy = nil
		}
		t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, ErrBlockedTarget
			}
			ips, err := p.resolve(ctx, host)
			if err != nil {
				return nil, err
			}
			// 先验整组地址再拨号。将域名留给 TLS 证书校验和 SOCKS 的免代理匹配。
			ctx = context.WithValue(ctx, originalArtifactHost{}, host)
			for _, ip := range ips {
				var conn net.Conn
				conn, err = dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if err == nil {
					return conn, nil
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
			}
			return nil, err
		}
		rt.transport = t
	}
	return &http.Client{Transport: rt, Timeout: base.Timeout, CheckRedirect: rt.redirect}
}

type guardedArtifactTransport struct {
	policy    ArtifactPolicy
	kind      string
	transport *http.Transport
	proxyBase *http.Transport
}

func (t *guardedArtifactTransport) CloseIdleConnections() {
	if t.transport != nil {
		t.transport.CloseIdleConnections()
	}
}

func (t *guardedArtifactTransport) audit(req *http.Request, result string, status int, elapsed time.Duration) {
	t.policy.logger.InfoContext(req.Context(), "外部制品请求", "kind", t.kind, "host", strings.ToLower(req.URL.Hostname()), "result", result, "status", status, "elapsed", elapsed)
}

func (t *guardedArtifactTransport) RoundTrip(req *http.Request) (resp *http.Response, err error) {
	start := time.Now()
	defer func() {
		if resp != nil {
			t.audit(req, "response", resp.StatusCode, time.Since(start))
		} else {
			t.audit(req, artifactFailureResult(err), 0, time.Since(start))
		}
	}()
	if req.Method != http.MethodGet || t.transport == nil {
		return nil, ErrBlockedTarget
	}
	if err = t.policy.validate(req.URL); err != nil {
		return nil, err
	}
	if t.proxyBase != nil {
		proxy, e := t.proxyBase.Proxy(req)
		if e != nil {
			return nil, ErrProxyUnsupported
		}
		if proxy != nil {
			return t.viaProxy(req, proxy)
		}
	}
	return t.transport.RoundTrip(req)
}

// resolve 在发起任何连接之前检查整组地址，直连和代理使用同一套规则。
func (p ArtifactPolicy) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	ips, err := p.guard.resolveAllowed(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if !publicArtifactAddr(ip) {
			return nil, ErrBlockedTarget
		}
	}
	return ips, nil
}

// viaProxy 让标准库向已配置的 HTTP 代理发送数字地址 CONNECT。
// 每一跳使用独立连接，Host、证书校验和相对跳转仍以原始域名为准。
// HTTPS 代理的外层握手另有证书身份要求，不能复用目标域名。
func (t *guardedArtifactTransport) viaProxy(req *http.Request, proxy *url.URL) (*http.Response, error) {
	if proxy.Scheme != "http" || proxy.Hostname() == "" {
		return nil, ErrProxyUnsupported
	}
	host := req.URL.Hostname()
	ips, err := t.policy.resolve(req.Context(), host)
	if err != nil {
		return nil, err
	}
	tr := t.proxyBase.Clone()
	tr.Proxy = http.ProxyURL(proxy)
	tr.DisableKeepAlives = true
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{}
	}
	tr.TLSClientConfig.ServerName = host
	pinned := req.Clone(req.Context())
	pinned.Host = req.URL.Host
	pinned.URL.Host = net.JoinHostPort(ips[0].Unmap().String(), "443")
	resp, err := tr.RoundTrip(pinned)
	if resp != nil {
		resp.Request = req
	}
	return resp, err
}

func (t *guardedArtifactTransport) redirect(req *http.Request, via []*http.Request) error {
	// net/http 默认可能把带签名的来源 URL 作为 Referer 传给下一个主机。
	req.Header.Del("Referer")
	if !sameOrigin(via[len(via)-1].URL, req.URL) {
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
	}
	if len(via) <= 3 && t.policy.validate(req.URL) == nil {
		if len(t.policy.hosts) > 0 || sameOrigin(via[len(via)-1].URL, req.URL) {
			return nil
		}
		// 默认只支持官方发行站点常用的精确跳转目标。配置名单后完全以名单为准。
		switch strings.ToLower(req.URL.Hostname()) {
		case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com", "cdn.azul.com", "corretto.aws", "api.adoptium.net", "download.oracle.com", "download.java.net", "aka.ms", "aka.msedge.net", "download.visualstudio.microsoft.com", "fill-data.papermc.io":
			return nil
		}
	}
	t.audit(req, "redirect_denied", 0, 0)
	return ErrBlockedTarget
}

// WithoutRedirects 为控制面签发或管理员显式配置的同源请求保留独立的客户端设置。
// 复用当前出站连接，不将签名、认证或信任范围随重定向传递。
func WithoutRedirects(base *http.Client) *http.Client {
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return ErrBlockedTarget }
	return &client
}
