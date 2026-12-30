//go:build windows

package localipc

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	winio "github.com/Microsoft/go-winio"
	"github.com/stretchr/testify/require"
)

func TestNamedPipeRequiresIdentifiedClient(t *testing.T) {
	var called atomic.Bool
	root := t.TempDir()
	server, address, err := Start(t.Context(), root, root, RoleWorker, "worker", 7, func(context.Context, Request) (any, error) {
		called.Store(true)
		return nil, nil
	})
	require.NoError(t, err)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	// 默认匿名级别下系统不会提供可核验的调用方令牌。
	conn, err := winio.DialPipeContext(ctx, address)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(3*time.Second)))
	req, err := NewRequest(server.Identity, PermissionControl, "commit_stop", nil)
	require.NoError(t, err)
	require.NoError(t, EncodeFrame(conn, req))
	var resp Response
	require.NoError(t, DecodeFrame(conn, &resp))
	require.NotNil(t, resp.Error)
	require.Equal(t, ErrorPermissionDenied, resp.Error.Code)
	require.False(t, called.Load())
}
