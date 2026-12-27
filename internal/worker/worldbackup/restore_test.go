package worldbackup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestIsolatedTargetStaysBesideInstanceAndRejectsTraversal(t *testing.T) {
	work := filepath.Join(t.TempDir(), "servers", "instance")
	require.NoError(t, os.MkdirAll(work, 0700))
	instanceID, targetID := uuid.NewString(), uuid.NewString()
	got, err := isolatedTarget(work, instanceID, targetID)
	require.NoError(t, err)
	resolved, err := filepath.EvalSymlinks(work)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(filepath.Dir(resolved), ".world-restore", instanceID, targetID), got)
	for _, bad := range []string{"../escape", "", "not-a-uuid"} {
		_, err = isolatedTarget(work, instanceID, bad)
		require.ErrorIs(t, err, errPath)
	}
}

func TestEnsureIsolatedParentRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	require.NoError(t, os.Mkdir(outside, 0700))
	link := filepath.Join(root, ".world-restore")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("当前环境不支持符号链接")
	}
	require.ErrorIs(t, ensureIsolatedParent(link, filepath.Join(link, "instance")), errPath)
}

func TestRemoveIsolatedTargetDoesNotFollowSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	outside := filepath.Join(root, "outside")
	require.NoError(t, os.Mkdir(outside, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "keep"), []byte("keep"), 0600))
	if err := os.Symlink(outside, target); err != nil {
		t.Skip("当前环境不支持符号链接")
	}
	require.ErrorIs(t, removeIsolatedTarget(target), errPath)
	require.FileExists(t, filepath.Join(outside, "keep"))
}
