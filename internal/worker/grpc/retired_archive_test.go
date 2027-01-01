package grpc

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc"
)

type replicaInput struct {
	grpc.ServerStream
	chunks   []*workerpb.RetiredChunk
	verified bool
}

func (s *replicaInput) Context() context.Context { return context.Background() }
func (s *replicaInput) Recv() (*workerpb.RetiredChunk, error) {
	if len(s.chunks) == 0 {
		return nil, io.EOF
	}
	h := s.chunks[0]
	s.chunks = s.chunks[1:]
	return h, nil
}
func (s *replicaInput) SendAndClose(r *workerpb.VerifyArchiveResponse) error {
	s.verified = r.Verified && r.RestoredFiles == 1
	return nil
}
func TestRetiredArchiveRebuildNeverOverwrites(t *testing.T) {
	root, e := dataroot.Init(t.TempDir())
	require.NoError(t, e)
	dst := &Server{root: root}
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "sample.yml"), []byte("count: 5\n"), 0600))
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	_, _, _, sum, e := writeBackupArchive(archive, src, nil, false)
	require.NoError(t, e)
	ref := &workerpb.VerifyArchiveRequest{InstanceUuid: uuid.NewString(), BackupUuid: uuid.NewString(), Checksum: sum}
	data, e := os.ReadFile(archive)
	require.NoError(t, e)
	send := func(offset uint64, data []byte) error {
		input := &replicaInput{chunks: []*workerpb.RetiredChunk{{Archive: ref, Offset: offset, Data: data}}}
		e := dst.StoreRetiredArchive(input)
		if e == nil {
			require.True(t, input.verified)
		}
		return e
	}
	require.Error(t, send(1, data))
	require.Error(t, send(0, data[:len(data)-1]))
	require.NoError(t, send(0, data))
	require.NoError(t, send(0, data))
	b := &workerpb.RebuildRetiredRequest{Archive: ref, Slug: "../escape"}
	_, e = dst.RebuildRetiredArchive(t.Context(), b)
	require.Error(t, e)
	b.Slug = "test-copy"
	proof, e := dst.RebuildRetiredArchive(t.Context(), b)
	require.NoError(t, e)
	require.True(t, proof.GetVerified())
	file := filepath.Join(root.ServersDir(), b.Slug, "sample.yml")
	require.FileExists(t, file)
	_, e = dst.RebuildRetiredArchive(t.Context(), b)
	require.Error(t, e)
	ref.Checksum = strings.Repeat("0", 64)
	_, e = dst.PurgeRetiredArchive(t.Context(), ref)
	require.Error(t, e)
	ref.Checksum = sum
	_, e = dst.PurgeRetiredArchive(t.Context(), ref)
	require.NoError(t, e)
	p, e := dst.VerifyArchive(t.Context(), ref)
	require.NoError(t, e)
	require.False(t, p.Verified)
	require.FileExists(t, file)
	require.FileExists(t, archive)
}
