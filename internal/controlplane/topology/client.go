package topology

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	ErrDrift       = errors.New("Beacon 拓扑或发布基线已变化，请重新核对")
	ErrUnavailable = errors.New("Beacon 暂时不可用，请核对当前版本后重试")
	ErrRejected    = errors.New("Beacon 拒绝拓扑请求")
	commitPattern  = regexp.MustCompile("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")
)

type Client struct {
	endpoint, token string
	provider        func() *http.Client
}

func NewClient(endpoint, token string, provider func() *http.Client) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) ||
		!strings.HasPrefix(token, "bk_") || len(token) <= 3 || strings.ContainsAny(token, " \r\n\t") {
		return nil, errors.New("拓扑发布需要 HTTPS 或本机回环 Beacon 地址及独立管理密钥")
	}
	return &Client{endpoint: strings.TrimSuffix(endpoint, "/"), token: token, provider: provider}, nil
}

func (c *Client) EndpointDigest() string { return fmt.Sprintf("%x", sha256.Sum256([]byte(c.endpoint))) }

type Current struct {
	NamespaceID    uint      `json:"namespaceId"`
	Namespace      string    `json:"namespace"`
	Revision       uint64    `json:"revision"`
	ManifestDigest string    `json:"manifestDigest"`
	SourcePath     string    `json:"sourcePath"`
	SourceCommit   string    `json:"sourceCommit"`
	Consistent     bool      `json:"consistent"`
	Manifest       *Manifest `json:"manifest"`
}

type ApplyRequest struct {
	NamespaceID      uint     `json:"namespaceId"`
	ExpectedRevision uint64   `json:"expectedRevision"`
	ExpectedDigest   string   `json:"expectedDigest"`
	Revision         uint64   `json:"revision"`
	SourcePath       string   `json:"sourcePath"`
	SourceCommit     string   `json:"sourceCommit"`
	ManifestDigest   string   `json:"manifestDigest"`
	Manifest         Manifest `json:"manifest"`
}

func canonicalSourcePath(namespace string) string {
	return "environments/" + namespace + "/topology.yaml"
}

// 管理密钥只发往已配置地址，任何响应错误均不回显响应体。
func (c *Client) request(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrRejected
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if c.provider != nil {
		client.Transport = c.provider().Transport
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == 409:
		return nil, ErrDrift
	case res.StatusCode == 408 || res.StatusCode == 429 || res.StatusCode >= 500:
		return nil, ErrUnavailable
	case res.StatusCode != 200:
		return nil, fmt.Errorf("%w (HTTP %d)", ErrRejected, res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if len(data) > 1<<20 {
		return nil, ErrRejected
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	return data, nil
}

func (c *Client) Current(ctx context.Context, namespace string) (Current, error) {
	raw, err := c.request(ctx, http.MethodGet, "/admin/v2/topology/current?namespace="+url.QueryEscape(namespace), nil)
	if err != nil {
		return Current{}, err
	}
	var out Current
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &out) != nil || json.Unmarshal(raw, &keys) != nil || out.NamespaceID == 0 || out.Namespace != namespace || !out.Consistent {
		return Current{}, ErrDrift
	}
	if out.SourcePath == "" {
		out.SourcePath = canonicalSourcePath(namespace)
	}
	for _, k := range []string{"revision", "sourceCommit", "manifestDigest", "manifest"} {
		if keys[k] == nil || (k != "manifest" && string(keys[k]) == "null") {
			return Current{}, ErrDrift
		}
	}
	if out.Revision == 0 {
		if out.Manifest != nil || out.ManifestDigest != "" || out.SourceCommit != "" {
			return Current{}, ErrDrift
		}
	} else {
		if out.Manifest == nil || out.Manifest.Metadata.Namespace != namespace || out.SourcePath != canonicalSourcePath(namespace) || !commitPattern.MatchString(out.SourceCommit) {
			return Current{}, ErrDrift
		}
		digest, err := out.Manifest.CanonicalDigest()
		if err != nil || digest != out.ManifestDigest {
			return Current{}, ErrDrift
		}
	}
	return out, nil
}

// 遇到超时先读回。确认已生效时不重复写入，只有仍处于批准的基线才允许重发。
func (c *Client) Publish(ctx context.Context, in ApplyRequest) (Current, error) {
	if in.SourcePath == "" {
		in.SourcePath = canonicalSourcePath(in.Manifest.Metadata.Namespace)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return Current{}, ErrRejected
	}
	for i := 0; i < 3; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return Current{}, ctx.Err()
			case <-time.After(time.Duration(i) * 200 * time.Millisecond):
			}
		}
		curr, err := c.Current(ctx, in.Manifest.Metadata.Namespace)
		if errors.Is(err, ErrUnavailable) {
			continue
		}
		if err != nil {
			return Current{}, err
		}
		if curr.NamespaceID != in.NamespaceID {
			return Current{}, ErrDrift
		}
		if matches(curr, in) {
			return curr, nil
		}
		if curr.Revision != in.ExpectedRevision || curr.ManifestDigest != in.ExpectedDigest {
			return Current{}, ErrDrift
		}
		_, err = c.request(ctx, http.MethodPost, "/admin/v2/topology/apply", raw)
		if err != nil && !errors.Is(err, ErrUnavailable) {
			return Current{}, err
		}
		after, readErr := c.Current(ctx, curr.Namespace)
		if errors.Is(readErr, ErrUnavailable) {
			continue
		}
		if readErr != nil {
			return Current{}, readErr
		}
		if matches(after, in) {
			return after, nil
		}
		if err == nil || after.NamespaceID != in.NamespaceID || after.Revision != in.ExpectedRevision || after.ManifestDigest != in.ExpectedDigest {
			return Current{}, ErrDrift
		}
	}
	return Current{}, ErrUnavailable
}

func matches(c Current, req ApplyRequest) bool {
	path := req.SourcePath
	if path == "" {
		path = canonicalSourcePath(req.Manifest.Metadata.Namespace)
	}
	return c.NamespaceID == req.NamespaceID && c.Revision == req.Revision && c.ManifestDigest == req.ManifestDigest && c.SourcePath == path && c.SourceCommit == req.SourceCommit
}
