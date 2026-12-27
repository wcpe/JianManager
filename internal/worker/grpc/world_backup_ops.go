package grpc

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/internal/worker/worldbackup"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// CreateWorldBackup 在整个采集、上传和保留期间阻止实例启动，响应不含请求正文与工具输出。
func (s *Server) CreateWorldBackup(ctx context.Context, req *workerpb.CreateWorldBackupRequest) (*workerpb.CreateWorldBackupResponse, error) {
	failure := &workerpb.CreateWorldBackupResponse{Retention: "skipped"}
	id := req.GetInstanceUuid()
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		failure.ErrorCode = "INVALID_PATH"
		return failure, nil
	}
	if s.root == nil || s.manager == nil {
		failure.ErrorCode = "INTERNAL_ERROR"
		return failure, nil
	}
	var dir string
	var release func()
	var err error
	if strings.HasPrefix(req.GetRunId(), "restore-") {
		dir, release, err = s.manager.BeginBackupRestore(ctx, id)
	} else {
		dir, release, err = s.manager.BeginWorldBackup(ctx, id)
	}
	if err != nil {
		switch {
		case ctx.Err() != nil:
			failure.ErrorCode = "INTERRUPTED"
		case errors.Is(err, process.ErrWorldBackupInProgress):
			failure.ErrorCode = "BACKUP_IN_PROGRESS"
		default:
			failure.ErrorCode = "INSTANCE_NOT_STOPPED"
		}
		return failure, nil
	}
	defer release()
	if strings.HasPrefix(req.GetRunId(), "restore-") {
		return worldbackup.Restore(ctx, req, dir, s.root.Abs("var")), nil
	}
	return worldbackup.Create(ctx, req, dir, s.root.Abs("var"), func() error {
		return s.manager.CheckWorldBackupStopped(ctx, id)
	}), nil
}
