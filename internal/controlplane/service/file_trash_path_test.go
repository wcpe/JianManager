package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
)

func TestFileService_RejectsTrashPathBeforeWorker(t *testing.T) {
	db := newConfigTestDB(t)
	svc := NewFileService(db, cpgrpc.NewClientPool())
	path := fileTrashRoot + "/deleted.txt"

	cases := []struct {
		name string
		call func() error
	}{
		{"列表", func() error { _, err := svc.ListFiles(1, path); return err }},
		{"权限探测", func() error { _, err := svc.CheckPathAccess(1, path); return err }},
		{"修改权限", func() error { _, err := svc.ChmodPath(1, path, "600"); return err }},
		{"计算摘要", func() error { _, err := svc.HashFile(1, path); return err }},
		{"读取", func() error { _, err := svc.ReadFileWindow(1, path, 0); return err }},
		{"写入", func() error { return svc.WriteFile(1, path, []byte("blocked")) }},
		{"上传", func() error { return svc.UploadFile(context.Background(), 1, path, strings.NewReader("blocked")) }},
		{"删除", func() error { return svc.DeleteFile(1, path) }},
		{"重命名", func() error { return svc.RenameFile(1, path, "restored.txt") }},
		{"批量下载", func() error { _, err := svc.DownloadArchive(context.Background(), 1, []string{path}); return err }},
		{"单文件下载", func() error { _, err := svc.DownloadFile(context.Background(), 1, path); return err }},
		{"归档条目", func() error { _, err := svc.ListArchiveEntries(1, path); return err }},
		{"归档读取", func() error { _, err := svc.ReadArchiveEntry(1, path, "entry.txt"); return err }},
		{"反编译", func() error { _, err := svc.DecompileClass(1, path, ""); return err }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			require.Error(t, err)
			require.Contains(t, err.Error(), "回收站")
		})
	}
}

func TestIsTrashPathRejectsCaseVariants(t *testing.T) {
	for _, path := range []string{
		".JIANMANAGER-TRASH",
		".JianManager-Trash/deleted.txt",
		".JIANMANAGER-TRASH\\nested\\deleted.txt",
	} {
		t.Run(path, func(t *testing.T) {
			require.True(t, isTrashPath(path))
		})
	}
	require.False(t, isTrashPath(".jianmanager-trash-backup/deleted.txt"))
}

func TestFileVersionService_RejectsTrashPath(t *testing.T) {
	svc := &FileVersionService{}
	path := fileTrashRoot + "/deleted.txt"
	require.ErrorContains(t, ValidateInstancePath(path), "回收站目录不可直接")
	require.ErrorContains(t, ValidateNonRootInstancePath(path), "回收站目录不可直接")

	err := svc.SnapshotBeforeWrite(1, path, 1)
	require.ErrorContains(t, err, "回收站目录不可直接")

	_, err = svc.Rollback(1, path, 1, 1)
	require.ErrorContains(t, err, "回收站目录不可直接")

	_, err = svc.Versions(1, path)
	require.ErrorContains(t, err, "回收站目录不可直接")

	_, err = svc.Diff(1, path, 1, 0)
	require.ErrorContains(t, err, "回收站目录不可直接")
}
