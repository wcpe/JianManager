package managedsvc

import (
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreBlocksManagedStartup(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(root, ".jmctl", "restore.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0700))
	t.Chdir(root)
	for _, role := range []string{"cp", "workers/lobby", "workers/cp"} {
		work := filepath.Join(root, role)
		require.NoError(t, os.MkdirAll(work, 0700))
		t.Setenv(WorkDirEnv, work)
		t.Setenv("JIANMANAGER_DATA_DIR", filepath.Join(work, "data"))
		require.NoError(t, os.WriteFile(marker, []byte("interrupted"), 0600))
		require.ErrorContains(t, prepareDirectory(), "恢复")
		require.NoError(t, os.Remove(marker))
		require.NoError(t, prepareDirectory())
	}
}
