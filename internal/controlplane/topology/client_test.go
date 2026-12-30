package topology

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func publishFixture(t *testing.T) (ApplyRequest, Current, Current) {
	t.Helper()
	m, err := Parse([]byte(validManifestYAML))
	require.NoError(t, err)
	digest, err := m.CanonicalDigest()
	require.NoError(t, err)
	path := "environments/prod/topology.yaml"
	before := Current{NamespaceID: 7, Namespace: "prod", Consistent: true, SourcePath: path}
	in := ApplyRequest{NamespaceID: 7, Revision: 1, SourcePath: path, ManifestDigest: digest, SourceCommit: strings.Repeat("a", 40), Manifest: m}
	after := Current{NamespaceID: 7, Namespace: "prod", Consistent: true, Revision: in.Revision, SourcePath: path, ManifestDigest: digest, SourceCommit: in.SourceCommit, Manifest: &m}
	return in, before, after
}

type clientTransport func(*http.Request) (*http.Response, error)

func (f clientTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type clientStep struct {
	method string
	code   int
	body   any
}

func scriptedClient(t *testing.T, in ApplyRequest, steps ...clientStep) *Client {
	t.Helper()
	var called int
	transport := clientTransport(func(req *http.Request) (*http.Response, error) {
		require.Less(t, called, len(steps), "出现未预期的 Beacon 重试")
		step := steps[called]
		called++
		require.Equal(t, step.method, req.Method)
		require.Equal(t, "127.0.0.1:8999", req.URL.Host)
		require.Equal(t, "Bearer bk_test", req.Header.Get("Authorization"))
		require.Equal(t, "application/json", req.Header.Get("Content-Type"))
		if req.Method == http.MethodPost {
			require.Equal(t, "/admin/v2/topology/apply", req.URL.RequestURI())
			var actual ApplyRequest
			require.NoError(t, json.NewDecoder(req.Body).Decode(&actual))
			require.Equal(t, in, actual)
		} else {
			require.Equal(t, "/admin/v2/topology/current?namespace=prod", req.URL.RequestURI())
		}
		if step.code == 0 {
			return nil, errors.New("response lost")
		}
		data, err := json.Marshal(step.body)
		require.NoError(t, err)
		return &http.Response{
			Request: req, StatusCode: step.code, Body: io.NopCloser(strings.NewReader(string(data))),
			Header: http.Header{"Location": []string{"https://other.example/redirect"}},
		}, nil
	})
	t.Cleanup(func() { require.Equal(t, len(steps), called) })
	client, err := NewClient("http://127.0.0.1:8999/", "bk_test", func() *http.Client {
		return &http.Client{Transport: transport}
	})
	require.NoError(t, err)
	return client
}

func TestPublishReadsBackBeforeRetry(t *testing.T) {
	in, before, after := publishFixture(t)
	base := clientStep{"GET", 200, before}
	applied := clientStep{"GET", 200, after}
	for _, tc := range []struct {
		name  string
		steps []clientStep
	}{
		{"已生效时无需写入", []clientStep{applied}},
		{"应用响应丢失", []clientStep{base, {"POST", 0, nil}, applied}},
		{"应用和首次回读响应都丢失", []clientStep{base, {"POST", 0, nil}, {"GET", 0, nil}, applied}},
		{"限流后仍未生效", []clientStep{base, {"POST", 429, nil}, base, base, {"POST", 200, nil}, applied}},
		{"服务短暂不可用", []clientStep{{"GET", 503, nil}, base, {"POST", 502, nil}, base, base, {"POST", 200, nil}, applied}},
		{"远端超时后确认已生效", []clientStep{base, {"POST", 408, nil}, applied}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := scriptedClient(t, in, tc.steps...)
			got, err := client.Publish(t.Context(), in)
			require.NoError(t, err)
			require.Equal(t, after, got)
		})
	}
}

func TestPublishStopsOnRejectionDriftAndRetryLimit(t *testing.T) {
	in, before, after := publishFixture(t)
	base := clientStep{"GET", 200, before}
	post := clientStep{"POST", 200, nil}
	changedCommit := after
	changedCommit.SourceCommit = strings.Repeat("b", 40)
	changedNamespace := before
	changedNamespace.NamespaceID++
	unavailable := clientStep{"GET", 503, nil}
	for _, tc := range []struct {
		name  string
		want  error
		steps []clientStep
	}{
		{"未授权", ErrRejected, []clientStep{{"GET", 401, "private-response"}}},
		{"权限不足", ErrRejected, []clientStep{base, {"POST", 403, "private-response"}}},
		{"拒绝重定向", ErrRejected, []clientStep{base, {"POST", 307, nil}}},
		{"版本冲突", ErrDrift, []clientStep{base, {"POST", 409, nil}}},
		{"命名空间身份漂移", ErrDrift, []clientStep{{"GET", 200, changedNamespace}}},
		{"写入成功但回读没有生效", ErrDrift, []clientStep{base, post, base}},
		{"相同摘要来自不同提交", ErrDrift, []clientStep{{"GET", 200, changedCommit}}},
		{"超时后基线被其他提交改写", ErrDrift, []clientStep{base, {"POST", 504, nil}, {"GET", 200, changedCommit}}},
		{"只允许三轮", ErrUnavailable, []clientStep{unavailable, unavailable, unavailable}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := scriptedClient(t, in, tc.steps...)
			_, err := client.Publish(t.Context(), in)
			require.ErrorIs(t, err, tc.want)
			require.NotContains(t, err.Error(), "private-response")
			require.NotContains(t, err.Error(), "bk_test")
		})
	}
}

func TestCurrentRejectsInvalidReadback(t *testing.T) {
	in, _, after := publishFixture(t)
	for _, tc := range []struct {
		name   string
		mutate func(*Current)
	}{
		{"缺失清单", func(c *Current) { c.Manifest = nil }},
		{"摘要不符", func(c *Current) { c.ManifestDigest = strings.Repeat("0", 64) }},
		{"未提供提交", func(c *Current) { c.SourceCommit = "" }},
		{"命名空间不符", func(c *Current) { c.Namespace = "dev" }},
		{"数据库漂移", func(c *Current) { c.Consistent = false }},
		{"空基线夹带清单", func(c *Current) { c.Revision = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := after
			tc.mutate(&changed)
			client := scriptedClient(t, in, clientStep{"GET", 200, changed})
			_, err := client.Current(t.Context(), "prod")
			require.ErrorIs(t, err, ErrDrift)
		})
	}
	incomplete := map[string]any{"namespaceId": 7, "namespace": "prod", "consistent": true}
	_, err := scriptedClient(t, in, clientStep{"GET", 200, incomplete}).Current(t.Context(), "prod")
	require.ErrorIs(t, err, ErrDrift)
}

func TestBeaconClientDeadlineAndCancellation(t *testing.T) {
	in, _, _ := publishFixture(t)
	var calls int
	transport := clientTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		deadline, ok := req.Context().Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), 5*time.Second)
		if calls == 1 {
			return nil, errors.New("transient")
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	client, err := NewClient("https://beacon.example", "bk_test", func() *http.Client { return &http.Client{Transport: transport} })
	require.NoError(t, err)
	_, err = client.Current(t.Context(), "prod")
	require.ErrorIs(t, err, ErrUnavailable)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = client.Publish(ctx, in)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, 2, calls)
}

func TestCurrentRejectsOversizeEvenWithValidPrefix(t *testing.T) {
	_, before, _ := publishFixture(t)
	data, err := json.Marshal(before)
	require.NoError(t, err)
	// 前 1 MiB 恰好是合法 JSON 和空白，截断后再解析会误接受超长响应。
	payload := string(data) + strings.Repeat(" ", (1<<20)-len(data)) + "x"
	transport := clientTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	client, err := NewClient("https://beacon.example", "bk_test", func() *http.Client { return &http.Client{Transport: transport} })
	require.NoError(t, err)
	_, err = client.Current(t.Context(), "prod")
	require.ErrorIs(t, err, ErrRejected)
}
