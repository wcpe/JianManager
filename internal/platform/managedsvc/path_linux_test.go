package managedsvc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManagedBotLinuxNativeStartup(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "workers", "lobby")
	t.Setenv(WorkDirEnv, work)
	path := filepath.Join(work, "bin", "mcbot")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte("invalid"), 0700))
	require.Error(t, ValidateBotBinary(path))
	require.ErrorContains(t, ValidateBotBinary(filepath.Join(root, "mcbot")), "路径不符")
	if os.Geteuid() == 0 {
		for _, unsafe := range []string{root, work, filepath.Dir(path), path} {
			require.NoError(t, os.Chmod(unsafe, 0777))
			require.ErrorContains(t, ValidateBotBinary(path), "不可信")
			require.NoError(t, os.Chmod(unsafe, 0700))
		}
	}
	if src := os.Getenv("JM_TEST_MCBOT_BINARY"); src != "" {
		raw, err := os.ReadFile(src)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0700))
		require.NoError(t, ValidateBotBinary(path))
		require.NoError(t, os.Chmod(path, 0600))
		require.ErrorContains(t, ValidateBotBinary(path), "不可信")
	}
}
