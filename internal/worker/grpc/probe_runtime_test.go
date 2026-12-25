package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/runtimescan"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestServer_ProbeRuntime_ValidationAndSecurity(t *testing.T) {
	s := &Server{}
	s.SetRuntimeScanner(runtimescan.New(nil))

	// 缺少参数 → Valid=false，不返回 RPC error
	resp, err := s.ProbeRuntime(context.Background(), &workerpb.ProbeRuntimeRequest{Type: "nodejs", Path: "   "})
	require.NoError(t, err)
	require.False(t, resp.Valid)

	// 相对路径 → Valid=false
	resp, err = s.ProbeRuntime(context.Background(), &workerpb.ProbeRuntimeRequest{Type: "nodejs", Path: "node"})
	require.NoError(t, err)
	require.False(t, resp.Valid)

	resp, err = s.ProbeRuntime(context.Background(), &workerpb.ProbeRuntimeRequest{Type: "jdk", Path: "java"})
	require.NoError(t, err)
	require.False(t, resp.Valid)

	// 不支持的类型 → Valid=false
	resp, err = s.ProbeRuntime(context.Background(), &workerpb.ProbeRuntimeRequest{Type: "python", Path: t.TempDir()})
	require.NoError(t, err)
	require.False(t, resp.Valid)

	resp, err = s.ProbeRuntime(context.Background(), &workerpb.ProbeRuntimeRequest{Type: "nodejs", Path: t.TempDir()})
	require.NoError(t, err)
	require.False(t, resp.Valid)
	require.Contains(t, resp.Error, "不支持")
	require.Empty(t, s.runtimeScanner.Scan([]string{"nodejs"}))
}
