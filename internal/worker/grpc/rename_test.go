//go:build linux || windows || darwin

package grpc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRenameNoReplacePreservesExistingDirectory(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "archived"), filepath.Join(root, "current")
	require.NoError(t, os.Mkdir(from, 0755))
	require.NoError(t, os.Mkdir(to, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(from, "notes"), []byte("archive"), 0644))
	// 即便是普通 rename 可以替换的空目录也必须保留。
	require.Error(t, renameNoReplace(from, to))
	require.FileExists(t, filepath.Join(from, "notes"))
	require.DirExists(t, to)
	require.NoFileExists(t, filepath.Join(to, "notes"))
	require.NoError(t, os.Remove(to))
	require.NoError(t, renameNoReplace(from, to))
	require.FileExists(t, filepath.Join(to, "notes"))
}
