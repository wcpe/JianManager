package grpc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestWriteConfigMatchesReadBase(t *testing.T) {
	s, ctx, id := newSearchServer(t)
	inst, ok := s.manager.GetInstance(id)
	require.True(t, ok)
	path := filepath.Join(inst.WorkDir, "velocity.toml")
	write := func(base *string, content string) *workerpb.WriteConfigResponse {
		t.Helper()
		r, err := s.WriteConfig(ctx, &workerpb.WriteConfigRequest{InstanceUuid: id, Path: "velocity.toml", Content: content, ExpectedBaseSha256: base})
		require.NoError(t, err)
		return r
	}
	const old = `bind = "0.0.0.0:25565"`
	const local = `bind = "127.0.0.1:25565"`
	absent := ""
	first := write(&absent, old)
	require.True(t, first.Success, first.Error)
	require.Equal(t, "CAS_CONFLICT", write(&absent, old).ErrorCode)
	require.True(t, write(&first.ActualHash, local).Success)
	require.Equal(t, "CAS_CONFLICT", write(&first.ActualHash, old).ErrorCode)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, local, string(got))
	require.NoError(t, os.Remove(path))
	require.Equal(t, "CAS_CONFLICT", write(&first.ActualHash, old).ErrorCode)
	require.NoFileExists(t, path)
	require.True(t, write(nil, local).Success)
}
