package httpclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

// DoArtifactGET 获取制品或其元数据。只在无请求体的 GET 尚未收到响应头就遇到
// 连接中断时重试一次。收到 HTTP 状态码、访问被取消或响应体截断时不重发。
func DoArtifactGET(client *http.Client, req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.Body != nil {
		return client.Do(req)
	}
	started := time.Now()
	// Client.Do 可能根据 CookieJar 改写请求头，重试时应从原始请求重新发起。
	resp, err := client.Do(req.Clone(req.Context()))
	if resp != nil || !interruptedArtifactRead(err) {
		return resp, err
	}
	if ctxErr := req.Context().Err(); ctxErr != nil {
		return nil, ctxErr
	}

	// Client.Timeout 覆盖响应体读取。只给第二次请求剩余预算，不修改共享客户端。
	retry := *client
	if retry.Timeout > 0 {
		retry.Timeout -= time.Since(started)
		if retry.Timeout <= 0 {
			return nil, context.DeadlineExceeded
		}
	}
	return retry.Do(req)
}

// 只重试响应头前的断流。拨号失败、超时及取消都由调用方处理。
func interruptedArtifactRead(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return op.Op == "read" && (op.Net == "tcp" || op.Net == "tcp4" || op.Net == "tcp6") && !op.Timeout()
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}
