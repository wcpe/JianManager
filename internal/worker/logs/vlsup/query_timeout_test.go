package vlsup

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// 只替换请求传输，保留 NewClient 装配的两个客户端与真实超时逻辑。
// 在 synctest 的虚拟时钟中，响应耗时固定慢于查询预算、快于写入预算。
type delayedResponse struct{}

func (delayedResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	select {
	case <-req.Context().Done():
		return nil, req.Context().Err()
	case <-time.After(300 * time.Millisecond):
		return &http.Response{
			StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{"values":[]}`)), Request: req,
		}, nil
	}
}

func newDeadlineClient(t *testing.T, timeout time.Duration) *Client {
	t.Helper()
	c, err := NewClient(ClientOptions{BaseURL: "http://127.0.0.1", QueryTimeout: timeout})
	require.NoError(t, err)
	require.NotSame(t, c.hc, c.hq)
	c.hc.Transport = delayedResponse{}
	c.hq.Transport = delayedResponse{}
	return c
}

// 查询与日志写入的预算独立。必须按配置超时，其他错误不能冒充超时。
func TestQueryTimeoutIsSeparateFromWriteTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const timeout = 150 * time.Millisecond
		c := newDeadlineClient(t, timeout)
		started := time.Now()
		_, err := c.Get(t.Context(), "/health", nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, timeout, time.Since(started))

		status, err := c.InsertJSONLines(t.Context(), []byte("{}\n"))
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, status)
	})
}
