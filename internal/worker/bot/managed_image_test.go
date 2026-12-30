package bot

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
)

// 模拟服务启动后、首次使用机器人前磁盘文件已变化。必须在创建进程之前拒绝。
func TestManagedLaunchRechecksMcbot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workers", "lobby")
	t.Setenv("JIANMANAGER_JMCTL_MANAGED", "1")
	t.Setenv(managedsvc.WorkDirEnv, root)
	t.Setenv("JIANMANAGER_DATA_DIR", filepath.Join(root, "data"))
	name := "mcbot"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(root, "bin", name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	m := NewManager(ManagerConfig{BinaryPath: path})
	defer m.Stop()
	require.NoError(t, os.WriteFile(path, []byte("not mcbot"), 0600))
	require.ErrorContains(t, m.Start(t.Context()), "受管 mcbot")
	require.False(t, m.IsRunning())
	require.Nil(t, m.cmd)
}
