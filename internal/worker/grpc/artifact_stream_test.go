package grpc

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/worker/artifactcache"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type cacheUpload struct {
	grpc.ServerStream
	ctx     context.Context
	chunks  []*workerpb.ArtifactCacheChunk
	receipt *workerpb.ArtifactCacheReceipt
}

func (s *cacheUpload) Context() context.Context { return s.ctx }
func (s *cacheUpload) Recv() (*workerpb.ArtifactCacheChunk, error) {
	if len(s.chunks) == 0 {
		return nil, io.EOF
	}
	c := s.chunks[0]
	s.chunks = s.chunks[1:]
	return c, nil
}
func (s *cacheUpload) SendAndClose(r *workerpb.ArtifactCacheReceipt) error { s.receipt = r; return nil }

func TestArtifactCacheStoreContract(t *testing.T) {
	cache := artifactcache.New(t.TempDir())
	srv := NewArtifactCacheReceiver(cache)
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("abcd")))
	header := &workerpb.ArtifactCacheChunk{Part: &workerpb.ArtifactCacheChunk_Header{Header: &workerpb.ArtifactCacheHeader{
		PackageKey: "test", Version: "1.0", Type: "core", Sha256: sum, Size: 4,
	}}}
	data := func(v string) *workerpb.ArtifactCacheChunk {
		return &workerpb.ArtifactCacheChunk{Part: &workerpb.ArtifactCacheChunk_Data{Data: []byte(v)}}
	}
	for _, tc := range []struct {
		name   string
		chunks []*workerpb.ArtifactCacheChunk
		code   codes.Code
	}{
		{"无首帧", nil, codes.InvalidArgument},
		{"无元数据", []*workerpb.ArtifactCacheChunk{data("abcd")}, codes.InvalidArgument},
		{"截断", []*workerpb.ArtifactCacheChunk{header, data("ab")}, codes.DataLoss},
		{"重复版本头", []*workerpb.ArtifactCacheChunk{header, header}, codes.DataLoss},
		{"校验失败", []*workerpb.ArtifactCacheChunk{header, data("1234")}, codes.DataLoss},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := &cacheUpload{ctx: t.Context(), chunks: tc.chunks}
			require.Equal(t, tc.code, status.Code(srv.Store(stream)))
			require.Nil(t, stream.receipt)
			require.False(t, cache.Has(sum))
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stopped := &cacheUpload{ctx: ctx, chunks: []*workerpb.ArtifactCacheChunk{header, data("abcd")}}
	require.Equal(t, codes.Canceled, status.Code(srv.Store(stopped)))
	require.Nil(t, stopped.receipt)
	require.False(t, cache.Has(sum))

	stream := &cacheUpload{ctx: t.Context(), chunks: []*workerpb.ArtifactCacheChunk{header, data("ab"), data("cd")}}
	require.NoError(t, srv.Store(stream))
	require.True(t, cache.Has(sum))
	require.Equal(t, sum, stream.receipt.GetSha256())
	require.EqualValues(t, 4, stream.receipt.GetSize())
}
