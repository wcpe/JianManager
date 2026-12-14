// Package worldbackup 在节点本地核对指定数据并向预先初始化的实例仓库提交加密快照。
package worldbackup

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"

	shared "github.com/wcpe/JianManager/internal/platform/worldbackup"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// Create 只接收进程管理器登记的工作目录。调用方在整个调用期间保留实例停写状态。
func Create(ctx context.Context, req *workerpb.CreateWorldBackupRequest, workDir, scratch string, stopped func() error) *workerpb.CreateWorldBackupResponse {
	return create(ctx, req, workDir, scratch, stopped, execute)
}

func create(ctx context.Context, req *workerpb.CreateWorldBackupRequest, workDir, scratch string, stopped func() error, run runner) *workerpb.CreateWorldBackupResponse {
	fail := func(err error, fallback string) *workerpb.CreateWorldBackupResponse {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return &workerpb.CreateWorldBackupResponse{ErrorCode: failureCode(err, fallback), Retention: "skipped"}
	}
	if req == nil || shared.ValidateDirs(req.WorldDirs, req.PluginDirs) != nil || req.KeepLast < 0 || req.KeepLast > 1000 {
		return fail(errPath, "INVALID_PATH")
	}
	env, err := repositoryEnv(req)
	if err != nil {
		return fail(err, "REPOSITORY_UNAVAILABLE")
	}
	if err := ctx.Err(); err != nil {
		return fail(err, "INTERRUPTED")
	}
	job, err := stageOutside(workDir, scratch)
	if err != nil {
		return fail(err, "INTERNAL_ERROR")
	}
	defer func() {
		if err := os.RemoveAll(job); err != nil {
			slog.Warn("世界备份暂存目录清理失败", "runId", req.RunId)
		}
	}()
	r := newRepository(ctx, req, job, env, run)
	if err := os.Mkdir(r.dir, 0700); err != nil {
		return fail(err, "INTERNAL_ERROR")
	}
	stage, err := os.OpenRoot(r.dir)
	if err != nil {
		return fail(err, "INTERNAL_ERROR")
	}
	before, err := collect(ctx, req, workDir, stage)
	err = errors.Join(err, stage.Close())
	if err != nil {
		return fail(err, "INTERNAL_ERROR")
	}
	staged, err := collect(ctx, req, r.dir, nil)
	if err != nil || staged.content != before.content {
		return fail(err, "SOURCE_CHANGED")
	}

	id, err := r.identity()
	if err != nil {
		return fail(err, "REPOSITORY_UNAVAILABLE")
	}
	if req.ExpectedRepositoryId != "" && req.ExpectedRepositoryId != id {
		return fail(nil, "REPOSITORY_MISMATCH")
	}
	// 上传前后都核对原始清单。发生写入时不宣布快照成功，更不能启动旧引用清理。
	verify := func() *workerpb.CreateWorldBackupResponse {
		current, err := collect(ctx, req, workDir, nil)
		if err != nil || current != before {
			return fail(errChanged, "SOURCE_CHANGED")
		}
		if err := stopped(); err != nil {
			return fail(err, "INSTANCE_NOT_STOPPED")
		}
		return nil
	}
	if failed := verify(); failed != nil {
		return failed
	}
	result, err := r.backup(before)
	if err != nil {
		return fail(err, "UPLOAD_FAILED")
	}
	owned, err := r.snapshots()
	if err != nil || !slices.Contains(owned[result.ID].Tags, r.runTag) {
		return fail(err, "UPLOAD_FAILED")
	}
	if failed := verify(); failed != nil {
		return failed
	}
	res := &workerpb.CreateWorldBackupResponse{
		Success: true, RepositoryId: id, SnapshotId: result.ID, FileCount: before.files, TotalBytes: before.bytes, AddedBytes: *result.AddedPacked, Retention: "skipped",
	}
	if req.KeepLast != 0 {
		if err := r.retain(req, res, owned); err != nil {
			res.Retention, res.ErrorCode = "failed", "RETENTION_FAILED"
		} else {
			res.Retention = "succeeded"
		}
	}
	return res
}
