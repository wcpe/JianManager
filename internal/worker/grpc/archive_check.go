package grpc

import (
	"context"
	"github.com/wcpe/JianManager/internal/platform/localpath"
	"os"

	"runtime"

	"github.com/google/uuid"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// No request field can choose the destination. Probe only locally stored
// full archives. Older Workers return Unimplemented and retirement stops.
func (s *Server) VerifyArchive(ctx context.Context, r *workerpb.VerifyArchiveRequest) (*workerpb.VerifyArchiveResponse, error) {
	fail := &workerpb.VerifyArchiveResponse{}
	if r == nil || s.root == nil || len(r.Checksum) != 64 {
		return fail, nil
	}
	for _, id := range []string{r.InstanceUuid, r.BackupUuid} {
		v, e := uuid.Parse(id)
		if e != nil || v.String() != id {
			return fail, nil
		}
	}
	archive := s.root.Abs(backupRelPath(r.InstanceUuid, r.BackupUuid))
	if _, err := os.Lstat(archive); os.IsNotExist(err) {
		fail.Absent = true
		return fail, nil
	}
	if !localpath.Direct(archive) || verifyBackupChecksum(archive, r.Checksum) != nil || ctx.Err() != nil {
		return fail, nil
	}
	dir, e := os.MkdirTemp(s.root.Base(), ".restore-check-")
	if e != nil {
		return fail, nil
	}
	defer os.RemoveAll(dir)
	restored, e := restoreBackupChain([]string{archive}, dir, runtime.GOOS == "windows")
	if e != nil || restored < 1 || ctx.Err() != nil || verifyBackupChecksum(archive, r.Checksum) != nil {
		return fail, nil
	}
	return &workerpb.VerifyArchiveResponse{Verified: true, RestoredFiles: restored}, nil
}
