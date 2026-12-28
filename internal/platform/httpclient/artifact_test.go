package httpclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

type artifactTransport func(*http.Request) (*http.Response, error)

func (fn artifactTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

// 使用内存传输模拟服务端在响应头之前断开，校验请求次数和错误语义。
func TestDoArtifactGET(t *testing.T) {
	unavailable := errors.New("不可用")
	readFailure := &net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed}
	readTimeout := &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}
	dialFailure := &net.OpError{Op: "dial", Net: "tcp", Err: unavailable}
	for _, tc := range []struct {
		name   string
		first  error
		cancel bool
		next   error
		status int
		count  int
		want   error
	}{
		{name: "首次成功", status: 200, count: 1},
		{name: "响应前断开", first: io.EOF, status: 200, count: 2},
		{name: "响应头前 TCP 读取中断", first: readFailure, status: 200, count: 2},
		{name: "读取中断只重试一次", first: readFailure, next: readFailure, count: 2, want: readFailure},
		{name: "读取超时不重试", first: readTimeout, count: 1, want: readTimeout},
		{name: "拨号失败不重试", first: dialFailure, count: 1, want: dialFailure},
		{name: "读取期间取消", first: readFailure, cancel: true, count: 1, want: context.Canceled},
		{name: "响应头不完整", first: io.ErrUnexpectedEOF, status: 200, count: 2},
		{name: "第二次仍断开", first: io.EOF, next: io.ErrUnexpectedEOF, count: 2, want: io.ErrUnexpectedEOF},
		{name: "用户取消", first: io.EOF, cancel: true, count: 1, want: context.Canceled},
		{name: "其他传输错误", first: unavailable, count: 1, want: unavailable},
		{name: "上游限流", status: 429, count: 1},
		{name: "上游返回错误", status: 503, count: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://download.example.test/paper.jar", nil)
			require.NoError(t, err)
			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			calls := 0
			client := &http.Client{Transport: artifactTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, req.URL.String(), r.URL.String())
				got, ok := r.Context().Deadline()
				require.True(t, ok)
				require.Equal(t, deadline, got)
				if calls == 1 {
					if tc.cancel {
						cancel()
					}
					if tc.first != nil {
						return nil, tc.first
					}
				} else if tc.next != nil {
					return nil, tc.next
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader("fixture"))}, nil
			})}
			resp, err := DoArtifactGET(client, req)
			require.Equal(t, tc.count, calls)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
				require.Nil(t, resp)
				return
			}
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, tc.status, resp.StatusCode)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, []byte("fixture"), body)
		})
	}
}

func TestDoArtifactGETNeverReplaysBodyOrWrite(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		t.Run(method, func(t *testing.T) {
			var body io.Reader
			if method == http.MethodGet {
				body = strings.NewReader("payload")
			}
			req, err := http.NewRequestWithContext(t.Context(), method, "https://download.example.test", body)
			require.NoError(t, err)
			calls := 0
			client := &http.Client{Transport: artifactTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Body != nil {
					_ = r.Body.Close()
				}
				return nil, io.EOF
			})}
			resp, err := DoArtifactGET(client, req)
			require.Nil(t, resp)
			require.ErrorIs(t, err, io.EOF)
			require.Equal(t, 1, calls)
		})
	}
}

func TestDoArtifactGETSharesTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		var calls int
		client := &http.Client{
			Timeout: 10 * time.Second,
			Transport: artifactTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					time.Sleep(7 * time.Second)
					return nil, io.EOF
				}
				<-r.Context().Done()
				return nil, r.Context().Err()
			}),
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://download.example.test/test.jar", nil)
		require.NoError(t, err)
		_, err = DoArtifactGET(client, req)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, 2, calls)
		require.Equal(t, 10*time.Second, time.Since(started))
		require.Equal(t, 10*time.Second, client.Timeout)
	})
}

func TestDoArtifactGETRejectsRedirectWithoutRetry(t *testing.T) {
	calls := 0
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return io.EOF },
		Transport: artifactTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"/other"}}, Body: http.NoBody}, nil
		}),
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://download.example.test", nil)
	require.NoError(t, err)
	resp, err := DoArtifactGET(client, req)
	require.ErrorIs(t, err, io.EOF)
	require.Equal(t, 1, calls)
	require.Equal(t, http.StatusFound, resp.StatusCode)
}
