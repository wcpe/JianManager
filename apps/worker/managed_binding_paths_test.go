package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	workercfg "github.com/wcpe/JianManager/internal/worker"
)

func TestManagedWorkerEffectivePaths(t *testing.T) {
	for _, key := range []string{"JIANMANAGER_WORK_DIR", "JIANMANAGER_SERVERS_DIR", "JIANMANAGER_BOT_WORKER_BINARY"} {
		t.Setenv(key, "")
	}
	_, _, cfg := managedBindingFixture(t, t.TempDir(), "127.0.0.1:9100", false)
	path := cfg.ConfigPath()
	original, err := os.ReadFile(path)
	require.NoError(t, err)
	dir := filepath.Dir(path)
	servers := filepath.Join(dir, "data", "var", "servers")
	binary := filepath.Join(dir, "bin", "mcbot")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	require.NoError(t, validateManagedWorkerPaths(path, cfg))
	require.Empty(t, cfg.BotWorker.Normalize().Binary)
	t.Run("other-server-data", func(t *testing.T) {
		bad := t.TempDir()
		t.Setenv("JIANMANAGER_WORK_DIR", bad)
		loaded, err := workercfg.Load(path)
		require.NoError(t, err)
		require.Equal(t, bad, loaded.ServersDir)
		require.ErrorContains(t, validateManagedWorkerPaths(path, loaded), "实例")
	})
	t.Run("other-binary", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), filepath.Base(binary))
		require.NoError(t, os.WriteFile(bad, []byte("fixture"), 0700))
		t.Setenv("JIANMANAGER_BOT_WORKER_BINARY", bad)
		loaded, err := workercfg.Load(path)
		require.NoError(t, err)
		require.Equal(t, bad, loaded.BotWorker.Normalize().Binary)
		require.ErrorContains(t, validateManagedWorkerPaths(path, loaded), "mcbot")
	})
	t.Run("explicit-local-paths", func(t *testing.T) {
		body := fmt.Sprintf("%sservers_dir: %q\nbot_worker:\n  binary: %q\n", original, servers, binary)
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
		loaded, err := workercfg.Load(path)
		require.NoError(t, err)
		require.ErrorContains(t, validateManagedWorkerPaths(path, loaded), "mcbot")
		require.NoError(t, os.MkdirAll(filepath.Dir(binary), 0700))
		require.NoError(t, os.WriteFile(binary, []byte("fixture"), 0700))
		require.ErrorContains(t, validateManagedWorkerPaths(path, loaded), "mcbot")
		if src := os.Getenv("JM_TEST_MCBOT_BINARY"); src != "" {
			payload, err := os.ReadFile(src)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(binary, payload, 0700))
			require.NoError(t, validateManagedWorkerPaths(path, loaded))
		}
		require.Equal(t, binary, loaded.BotWorker.Normalize().Binary)
	})
}

func TestManagedWorkerRejectsRedirectedServers(t *testing.T) {
	_, _, cfg := managedBindingFixture(t, t.TempDir(), "127.0.0.1:9100", false)
	servers := filepath.Join(cfg.DataDir, "var", "servers")
	require.NoError(t, os.MkdirAll(filepath.Dir(servers), 0700))
	if err := os.Symlink(t.TempDir(), servers); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		// 普通 Windows 账户可能没有创建符号链接的权限，仍核对异常目录类型。
		require.NoError(t, os.WriteFile(servers, []byte("not a directory"), 0600))
	}
	require.ErrorContains(t, validateManagedWorkerPaths(cfg.ConfigPath(), cfg), "实例")
}
