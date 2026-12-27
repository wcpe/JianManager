package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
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
