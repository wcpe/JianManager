package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// 替换单个客户端的传输层，直接检查最终的 HTTP 方法、路径、查询、凭据和请求体。
type commandTransport func(*http.Request) (*http.Response, error)

func (f commandTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSugarCommandsHitUserRoutes(t *testing.T) {
	cfg := Config{BaseURL: "https://cp.example.test", Token: "jmut_test", Output: "json", OutputWriter: io.Discard}
	for _, tc := range []struct {
		verb   string
		target string
		invoke func(*Client, Config, []string) error
		args   []string
		body   string
	}{
		{"GET", "/api/v1/auth/me", runWhoami, nil, ""},
		{"GET", "/api/v1/nodes", runList, []string{"nodes"}, ""},
		{"GET", "/api/v1/instances", runList, []string{"instances"}, ""},
		{"GET", "/api/v1/instances?nodeId=4", runList, []string{"instances", "--node=4"}, ""},
		{"GET", "/api/v1/instances/5", runInstance, []string{"status", "5"}, ""},
		{"GET", "/api/v1/instances/5/metrics", runInstance, []string{"metrics", "5"}, ""},
		{"POST", "/api/v1/instances/5/start", runInstance, []string{"start", "5"}, ""},
		{"POST", "/api/v1/instances/5/stop", runInstance, []string{"stop", "5"}, ""},
		{"POST", "/api/v1/instances/5/restart", runInstance, []string{"restart", "5"}, ""},
		{"POST", "/api/v1/nodes/4/maintenance", runNode, []string{"maintenance", "enter", "4"}, `{"enabled":true}`},
		{"POST", "/api/v1/nodes/4/maintenance", runNode, []string{"maintenance", "leave", "4"}, `{"enabled":false}`},
	} {
		t.Run(tc.verb+" "+tc.target, func(t *testing.T) {
			c := newClient(cfg)
			calls := 0
			c.httpClient.Transport = commandTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, tc.verb, r.Method)
				require.Equal(t, cfg.BaseURL+tc.target, r.URL.String())
				require.Equal(t, "Bearer "+cfg.Token, r.Header.Get("Authorization"))
				if r.Body != nil {
					defer r.Body.Close()
				}
				if tc.body != "" {
					require.NotNil(t, r.Body)
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					require.JSONEq(t, tc.body, string(body))
				}
				w := httptest.NewRecorder()
				w.WriteHeader(http.StatusOK)
				_, _ = w.WriteString("{}")
				return w.Result(), nil
			})
			require.NoError(t, tc.invoke(c, cfg, tc.args))
			require.Equal(t, 1, calls)
		})
	}
}

func TestListInvalidNodeFilterNeverSendsUnfilteredRequest(t *testing.T) {
	cfg := Config{BaseURL: "https://cp.example.test", Token: "jmut_test", Output: "json", OutputWriter: io.Discard}
	c := newClient(cfg)
	calls := 0
	c.httpClient.Transport = commandTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return httptest.NewRecorder().Result(), nil
	})
	for _, v := range []string{"", "0", "-1", "abc", "18446744073709551616"} {
		for _, args := range [][]string{{"instances", "--node", v}, {"instances", "--node=" + v}} {
			require.Error(t, runList(c, cfg, args), "%v", args)
		}
	}
	require.Zero(t, calls)
}
