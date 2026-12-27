package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func TestFileTrashFirstDeleteAndRestore(t *testing.T) {
	for _, isDir := range []bool{false, true} {
		name := "首次删除文件"
		if isDir {
			name = "首次删除目录"
		}
		t.Run(name, func(t *testing.T) {
			files, _, id, workDir := newFileCASFixture(t)
			target := filepath.Join(workDir, "sample")
			original := target
			if isDir {
				require.NoError(t, os.Mkdir(target, 0755))
				original = filepath.Join(target, "notes.txt")
			}
			want := []byte("sample content\n")
			require.NoError(t, os.WriteFile(original, want, 0644))
			require.NoDirExists(t, filepath.Join(workDir, fileTrashRoot))

			require.NoError(t, files.DeleteFile(id, "sample", 17))
			_, err := os.Stat(target)
			require.ErrorIs(t, err, os.ErrNotExist)
			rows, err := files.ListTrash(id)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, "sample", rows[0].OriginalPath)
			require.Equal(t, isDir, rows[0].IsDir)
			require.Equal(t, uint(17), rows[0].AuthorID)

			require.NoError(t, files.RestoreTrash(id, rows[0].ID))
			got, err := os.ReadFile(original)
			require.NoError(t, err)
			require.Equal(t, want, got)
			rows, err = files.ListTrash(id)
			require.NoError(t, err)
			require.Empty(t, rows)
		})
	}
}

func TestFileTrashUnavailableLeavesSource(t *testing.T) {
	files, _, id, workDir := newFileCASFixture(t)
	original := filepath.Join(workDir, "notes.txt")
	require.NoError(t, os.WriteFile(original, []byte("untouched"), 0644))
	// 用普通文件占据目录名，让回收站初始化失败。
	require.NoError(t, os.WriteFile(filepath.Join(workDir, fileTrashRoot), []byte("occupied"), 0644))
	require.Error(t, files.DeleteFile(id, "notes.txt"))
	got, err := os.ReadFile(original)
	require.NoError(t, err)
	require.Equal(t, "untouched", string(got))
	rows, err := files.ListTrash(id)
	require.NoError(t, err)
	require.Empty(t, rows)
}

// 在真实 Worker 的路径检查与文件移动之间模拟另一个写入者。
type trashCheckWorker struct {
	workerpb.WorkerServiceClient
	afterCheck func() error
	checkErr   error
}

func (w *trashCheckWorker) CheckPathAccess(ctx context.Context, req *workerpb.CheckPathAccessRequest, opt ...grpc.CallOption) (*workerpb.CheckPathAccessResponse, error) {
	if w.checkErr != nil {
		return nil, w.checkErr
	}
	resp, err := w.WorkerServiceClient.CheckPathAccess(ctx, req, opt...)
	if err == nil && !resp.Exists && w.afterCheck != nil {
		err = w.afterCheck()
	}
	return resp, err
}

func TestFileTrashRestorePreservesBothCopies(t *testing.T) {
	for _, mode := range []string{"exists", "check-failed", "late-write"} {
		t.Run(mode, func(t *testing.T) {
			files, _, id, dir := newFileCASFixture(t)
			path := filepath.Join(dir, "memo.txt")
			require.NoError(t, os.WriteFile(path, []byte("archived"), 0644))
			require.NoError(t, files.DeleteFile(id, "memo.txt"))
			rows, err := files.ListTrash(id)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			client, ok := files.pool.Get("node-file-cas")
			require.True(t, ok)
			worker := &trashCheckWorker{WorkerServiceClient: client.Worker}
			write := func() error { return os.WriteFile(path, []byte("current"), 0644) }
			if mode == "late-write" {
				worker.afterCheck = write
			} else {
				require.NoError(t, write())
			}
			if mode == "check-failed" {
				worker.checkErr = errors.New("临时探测失败")
			}
			files.pool.SetWorkerClientForTest("node-file-cas", worker)
			err = files.RestoreTrash(id, rows[0].ID)
			require.Error(t, err)
			if worker.checkErr != nil {
				require.ErrorContains(t, err, "临时探测失败")
			}
			current, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "current", string(current))
			left, err := files.ListTrash(id)
			require.NoError(t, err)
			require.Equal(t, rows, left)
			require.NoError(t, os.Remove(path))
			worker.checkErr, worker.afterCheck = nil, nil
			require.NoError(t, files.RestoreTrash(id, rows[0].ID))
			archived, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "archived", string(archived))
		})
	}
}

func TestFileTrashLongNameAndSize(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"empty.txt", ""},
		{"notes.txt", "archived"},
		{strings.Repeat("a", 235) + ".txt", "测试"},
	} {
		files, _, id, dir := newFileCASFixture(t)
		path := filepath.Join(dir, tc.name)
		require.NoError(t, os.WriteFile(path, []byte(tc.body), 0644))
		require.NoError(t, files.DeleteFile(id, tc.name))
		rows, err := files.ListTrash(id)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, tc.name, rows[0].Name)
		require.Equal(t, int64(len(tc.body)), rows[0].Size)
		require.NoError(t, files.RestoreTrash(id, rows[0].ID))
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, tc.body, string(got))
	}
}

// 模拟可以移入回收站、尚不支持无覆盖还原的节点。
type legacyTrashWorker struct{ workerpb.WorkerServiceClient }

func (w legacyTrashWorker) RenameFile(ctx context.Context, req *workerpb.RenameFileRequest, opts ...grpc.CallOption) (*workerpb.RenameFileResponse, error) {
	resp, err := w.WorkerServiceClient.RenameFile(ctx, req, opts...)
	if resp != nil {
		resp.FileSize = nil
	}
	return resp, err
}

func (legacyTrashWorker) RestoreFromTrash(context.Context, *workerpb.RenameFileRequest, ...grpc.CallOption) (*workerpb.RenameFileResponse, error) {
	return nil, status.Error(codes.Unimplemented, "未实现")
}

func TestFileTrashRestoreRequiresWorkerSupport(t *testing.T) {
	files, _, id, dir := newFileCASFixture(t)
	path := filepath.Join(dir, "memo.txt")
	require.NoError(t, os.WriteFile(path, []byte("archive"), 0644))
	client, ok := files.pool.Get("node-file-cas")
	require.True(t, ok)
	worker := client.Worker
	files.pool.SetWorkerClientForTest("node-file-cas", legacyTrashWorker{worker})
	require.NoError(t, files.DeleteFile(id, "memo.txt"))
	rows, err := files.ListTrash(id)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(-1), rows[0].Size)
	require.ErrorContains(t, files.RestoreTrash(id, rows[0].ID), "升级 Worker")
	require.NoFileExists(t, path)
	files.pool.SetWorkerClientForTest("node-file-cas", worker)
	require.NoError(t, files.RestoreTrash(id, rows[0].ID))
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "archive", string(got))
}

func TestFileTrashMetadataFailurePreservesNewFile(t *testing.T) {
	files, _, id, dir := newFileCASFixture(t)
	path := filepath.Join(dir, "memo.txt")
	require.NoError(t, os.WriteFile(path, []byte("archive"), 0644))
	var hidden string
	require.NoError(t, files.db.Callback().Create().Before("gorm:create").Register("fail_trash_record", func(tx *gorm.DB) {
		if row, ok := tx.Statement.Dest.(*model.FileTrashEntry); ok {
			hidden = filepath.Join(dir, row.TrashPath)
			if err := os.WriteFile(path, []byte("new"), 0644); err != nil {
				tx.AddError(err)
				return
			}
			tx.AddError(errors.New("无法保存元数据"))
		}
	}))
	require.ErrorContains(t, files.DeleteFile(id, "memo.txt"), "自动还原失败")
	for file, want := range map[string]string{path: "new", hidden: "archive"} {
		got, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
}

func TestFileTrashRejectsInvalidStoredTrashPath(t *testing.T) {
	files, _, id, dir := newFileCASFixture(t)
	path := filepath.Join(dir, "memo.txt")
	require.NoError(t, os.WriteFile(path, []byte("archive"), 0644))
	require.NoError(t, files.DeleteFile(id, "memo.txt"))
	var row model.FileTrashEntry
	require.NoError(t, files.db.Where("instance_id = ?", id).First(&row).Error)
	hiddenPath := filepath.Join(dir, row.TrashPath)
	require.NoError(t, files.db.Model(&row).Update("trash_path", "memo.txt").Error)

	require.ErrorContains(t, files.RestoreTrash(id, row.ID), "回收站记录路径无效")
	require.ErrorContains(t, files.PurgeTrash(id, row.ID), "回收站记录路径无效")
	require.FileExists(t, hiddenPath)
}

func TestFileTrashPurgeFailureLeavesPendingStateHidden(t *testing.T) {
	files, _, id, workDir := newFileCASFixture(t)
	original := filepath.Join(workDir, "notes.txt")
	require.NoError(t, os.WriteFile(original, []byte("purge me"), 0644))
	require.NoError(t, files.DeleteFile(id, "notes.txt"))
	rows, err := files.ListTrash(id)
	require.NoError(t, err)
	require.Len(t, rows, 1)

	files.db.Callback().Update().Before("gorm:update").Register("test_fail_file_trash_purge_update", func(tx *gorm.DB) {
		if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "FileTrashEntry" {
			return
		}
		values, ok := tx.Statement.Dest.(map[string]any)
		if ok && values["purged_at"] != nil {
			tx.AddError(errors.New("forced purge metadata failure"))
		}
	})

	err = files.PurgeTrash(id, rows[0].ID)
	require.ErrorContains(t, err, "远端文件已删除")
	list, listErr := files.ListTrash(id)
	require.NoError(t, listErr)
	require.Empty(t, list)
	var entry model.FileTrashEntry
	require.NoError(t, files.db.First(&entry, rows[0].ID).Error)
	require.NotNil(t, entry.PurgeStartedAt)
	require.Nil(t, entry.PurgedAt)
	require.NoFileExists(t, filepath.Join(workDir, entry.TrashPath))
}
