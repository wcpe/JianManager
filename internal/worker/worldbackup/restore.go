package worldbackup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	shared "github.com/wcpe/JianManager/internal/platform/worldbackup"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// Restore 从指定快照恢复到实例工作目录旁的隔离目录。请求沿用备份 RPC 的受控凭据载体，
// KnownSnapshotIds 的第一个元素是快照 ID，RunId 以 restore- 开头并携带本次目标 ID。
func Restore(ctx context.Context, req *workerpb.CreateWorldBackupRequest, workDir, scratch string) *workerpb.CreateWorldBackupResponse {
	fail := func(err error, fallback string) *workerpb.CreateWorldBackupResponse {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		code := failureCode(err, fallback)
		if fallback == "TARGET_EXISTS" && errors.Is(err, errPath) {
			code = fallback
		}
		return &workerpb.CreateWorldBackupResponse{ErrorCode: code, Retention: "skipped"}
	}
	if req == nil || !strings.HasPrefix(req.RunId, "restore-") || !validRestoreID(strings.TrimPrefix(req.RunId, "restore-")) ||
		len(req.KnownSnapshotIds) != 1 || !fullID.MatchString(req.KnownSnapshotIds[0]) || shared.ValidateDirs(req.WorldDirs, req.PluginDirs) != nil {
		return fail(errPath, "INVALID_PATH")
	}
	if _, err := os.Stat(workDir); err != nil {
		return fail(err, "INVALID_PATH")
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
	defer job.parent.Close()
	defer job.close()
	defer func() {
		if err := job.remove(); err != nil {
			// 暂存清理失败不改变已完成的隔离恢复结果。
			_ = err
		}
	}()
	for _, name := range []string{"data", "tmp"} {
		if err := job.root.Mkdir(name, 0700); err != nil {
			return fail(err, "INTERNAL_ERROR")
		}
	}
	r := newRepository(ctx, req, job.root.Name(), env, job.execute)
	if id, err := r.identity(); err != nil {
		return fail(err, "REPOSITORY_UNAVAILABLE")
	} else if req.ExpectedRepositoryId != "" && req.ExpectedRepositoryId != id {
		return fail(nil, "REPOSITORY_MISMATCH")
	} else {
		req.ExpectedRepositoryId = id
	}
	id := req.KnownSnapshotIds[0]
	if err := r.verifySnapshot(id); err != nil {
		return fail(err, "REPOSITORY_UNAVAILABLE")
	}
	target, err := isolatedTarget(workDir, req.InstanceUuid, strings.TrimPrefix(req.RunId, "restore-"))
	if err != nil {
		return fail(err, "INVALID_PATH")
	}
	if _, err := os.Lstat(target); err == nil {
		return fail(errPath, "TARGET_EXISTS")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(err, "INVALID_PATH")
	}
	if err := ensureIsolatedParent(filepath.Dir(filepath.Dir(target)), filepath.Dir(target)); err != nil {
		return fail(err, "INVALID_PATH")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return fail(err, "INSUFFICIENT_SPACE")
	}
	completed := false
	defer func() {
		if !completed {
			_ = removeIsolatedTarget(target)
		}
	}()
	if err := os.Mkdir(target, 0700); err != nil {
		return fail(err, "TARGET_EXISTS")
	}
	args := []string{"restore", id, "--target", target}
	for _, dir := range append(append([]string{}, req.WorldDirs...), req.PluginDirs...) {
		args = append(args, "--include", "/"+filepath.ToSlash(dir)+"/**")
	}
	if _, err := r.command(args[0], args[1:]...); err != nil {
		return fail(err, "REPOSITORY_UNAVAILABLE")
	}
	manifest, err := collect(ctx, req, target, nil)
	if err != nil {
		return fail(err, "INTEGRITY_FAILED")
	}
	completed = true
	return &workerpb.CreateWorldBackupResponse{Success: true, RepositoryId: req.ExpectedRepositoryId, SnapshotId: id, FileCount: manifest.files, TotalBytes: manifest.bytes, Retention: "skipped"}
}

func validRestoreID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed.String() == value
}

func isolatedTarget(workDir, instanceUUID, targetID string) (string, error) {
	if !validRestoreID(targetID) || !validRestoreID(instanceUUID) {
		return "", errPath
	}
	resolved, err := filepath.EvalSymlinks(workDir)
	if err != nil || !filepath.IsAbs(resolved) {
		return "", errPath
	}
	parent := filepath.Dir(resolved)
	base := filepath.Join(parent, ".world-restore", instanceUUID)
	if clean := filepath.Clean(base); filepath.Dir(clean) != parent && !strings.HasPrefix(clean, parent+string(os.PathSeparator)) {
		return "", errPath
	}
	return filepath.Join(base, targetID), nil
}

func ensureIsolatedParent(root, targetParent string) error {
	for _, name := range []string{root, targetParent} {
		info, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errPath
		}
	}
	return nil
}

func removeIsolatedTarget(target string) error {
	info, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errPath
	}
	return os.RemoveAll(target)
}

func (r *repository) verifySnapshot(id string) error {
	data, err := r.command("snapshots", id)
	if err != nil {
		return err
	}
	var list []snapshot
	if json.Unmarshal(data, &list) != nil || len(list) != 1 || list[0].ID != id || list[0].Host != r.host || !containsTag(list[0].Tags, r.tag) {
		return errRepo
	}
	return nil
}

func containsTag(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}
