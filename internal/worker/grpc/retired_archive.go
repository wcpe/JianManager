package grpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/google/uuid"
	"github.com/wcpe/JianManager/proto/workerpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const archiveBlock = 256 << 10
const archiveLimit = 256 << 30

func archiveFailure() error {
	return status.Error(codes.FailedPrecondition, "archive operation not verified")
}

func (s *Server) retiredPath(r *workerpb.VerifyArchiveRequest, write bool) (string, error) {
	if s.root == nil || r == nil || len(r.Checksum) != 64 {
		return "", archiveFailure()
	}
	if _, e := hex.DecodeString(r.Checksum); e != nil {
		return "", archiveFailure()
	}
	for _, id := range []string{r.InstanceUuid, r.BackupUuid} {
		v, e := uuid.Parse(id)
		if e != nil || v == uuid.Nil || v.String() != id {
			return "", archiveFailure()
		}
	}
	name := s.root.Abs(backupRelPath(r.InstanceUuid, r.BackupUuid))
	parent := filepath.Dir(name)
	if write {
		root, e := os.OpenRoot(s.root.Base())
		if e != nil {
			return "", archiveFailure()
		}
		defer root.Close()
		if e = root.MkdirAll(filepath.Dir(backupRelPath(r.InstanceUuid, r.BackupUuid)), 0700); e != nil {
			return "", archiveFailure()
		}
	}
	clean, e := filepath.EvalSymlinks(parent)
	if e != nil || clean != parent {
		return "", archiveFailure()
	}
	if write {
		return name, nil
	}
	st, e := os.Lstat(name)
	if e != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > archiveLimit || verifyBackupChecksum(name, r.Checksum) != nil {
		return "", archiveFailure()
	}
	return name, nil
}

func (s *Server) ReadRetiredArchive(r *workerpb.VerifyArchiveRequest, stream grpc.ServerStreamingServer[workerpb.RetiredChunk]) error {
	name, e := s.retiredPath(r, false)
	if e != nil {
		return e
	}
	f, e := os.Open(name)
	if e != nil {
		return archiveFailure()
	}
	defer f.Close()
	var pos uint64
	for {
		if stream.Context().Err() != nil {
			return stream.Context().Err()
		}
		buf := make([]byte, archiveBlock)
		n, err := f.Read(buf)
		if n > 0 {
			if pos+uint64(n) > archiveLimit {
				return archiveFailure()
			}
			if e = stream.Send(&workerpb.RetiredChunk{Archive: r, Offset: pos, Data: buf[:n]}); e != nil {
				return e
			}
			pos += uint64(n)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return archiveFailure()
		}
	}
}

func (s *Server) StoreRetiredArchive(stream grpc.ClientStreamingServer[workerpb.RetiredChunk, workerpb.VerifyArchiveResponse]) error {
	part, e := stream.Recv()
	if e != nil || part == nil {
		return archiveFailure()
	}
	ref := part.Archive
	name, e := s.retiredPath(ref, true)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(name), ".replica-")
	if e != nil {
		return archiveFailure()
	}
	defer os.Remove(f.Name())
	defer f.Close()
	hash := sha256.New()
	out := io.MultiWriter(f, hash)
	var pos uint64
	for {
		if part == nil || part.Archive == nil || part.Archive.InstanceUuid != ref.InstanceUuid || part.Archive.BackupUuid != ref.BackupUuid || part.Archive.Checksum != ref.Checksum || part.Offset != pos || len(part.Data) == 0 || len(part.Data) > archiveBlock || pos+uint64(len(part.Data)) > archiveLimit {
			return archiveFailure()
		}
		if _, e = out.Write(part.Data); e != nil {
			return archiveFailure()
		}
		pos += uint64(len(part.Data))
		part, e = stream.Recv()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
	}
	if stream.Context().Err() != nil || hex.EncodeToString(hash.Sum(nil)) != ref.Checksum || f.Sync() != nil || f.Close() != nil {
		return archiveFailure()
	}
	// A late retry may refer to an existing copy. Never replace it.
	if e = os.Link(f.Name(), name); e != nil && !errors.Is(e, os.ErrExist) {
		return archiveFailure()
	}
	if _, e = s.retiredPath(ref, false); e != nil {
		return e
	}
	result, e := s.VerifyArchive(stream.Context(), ref)
	if e != nil || !result.GetVerified() {
		return archiveFailure()
	}
	return stream.SendAndClose(result)
}

func (s *Server) RebuildRetiredArchive(ctx context.Context, r *workerpb.RebuildRetiredRequest) (*workerpb.VerifyArchiveResponse, error) {
	if r == nil || !validImportSlug(r.Slug) {
		return nil, archiveFailure()
	}
	name, e := s.retiredPath(r.Archive, false)
	if e != nil {
		return nil, e
	}
	base := s.root.ServersDir()
	if os.MkdirAll(base, 0750) != nil {
		return nil, archiveFailure()
	}
	clean, e := filepath.EvalSymlinks(base)
	if e != nil || clean != base {
		return nil, archiveFailure()
	}
	dst := filepath.Join(base, r.Slug)
	if ctx.Err() != nil || os.Mkdir(dst, 0700) != nil {
		return nil, archiveFailure()
	}
	// The control plane has reserved a pending instance. A failed restore
	// stays quarantined for inspection, never overlaid or auto-started.
	n, e := restoreBackupChain([]string{name}, dst, runtime.GOOS == "windows")
	if e != nil || n < 1 || ctx.Err() != nil || verifyBackupChecksum(name, r.Archive.Checksum) != nil {
		return nil, archiveFailure()
	}
	return &workerpb.VerifyArchiveResponse{Verified: true, RestoredFiles: n}, nil
}

func (s *Server) PurgeRetiredArchive(ctx context.Context, r *workerpb.VerifyArchiveRequest) (*workerpb.VerifyArchiveResponse, error) {
	name, e := s.retiredPath(r, false)
	if e != nil || ctx.Err() != nil {
		return nil, archiveFailure()
	}
	if e = os.Remove(name); e != nil {
		return nil, archiveFailure()
	}
	if _, e = os.Lstat(name); !errors.Is(e, os.ErrNotExist) {
		return nil, archiveFailure()
	}
	return &workerpb.VerifyArchiveResponse{Verified: true}, nil
}
