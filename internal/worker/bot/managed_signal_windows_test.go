package bot

import (
	"context"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// 测试二进制也可作为本机无控制台 Worker 的信号助手。
func init() { HandleManagedSignalHelper() }

func TestManagedChildBreak(t *testing.T) {
	const helper = "JM_TEST_BOT_SIGNAL"
	switch mode := os.Getenv(helper); mode {
	case "shard":
		interrupt := make(chan os.Signal, 1)
		signal.Notify(interrupt, os.Interrupt)
		defer signal.Stop(interrupt)
		require.NoError(t, os.WriteFile("ready", nil, 0600))
		select {
		case <-interrupt:
			require.NoError(t, os.WriteFile("interrupted", nil, 0600))
			os.Exit(130)
		case <-time.After(10 * time.Second):
			t.Fatal("未收到定向中断")
		}
	case "console", "service":
		_, err := windows.GetConsoleCP()
		require.Equal(t, mode == "console", err == nil)
		start := func() *exec.Cmd {
			exe, err := os.Executable()
			require.NoError(t, err)
			cmd := exec.Command(exe, "-test.run=^TestManagedChildBreak$")
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), helper+"=shard")
			prepareManagedChild(cmd)
			require.NoError(t, cmd.Start())
			t.Cleanup(func() {
				if cmd.ProcessState == nil {
					_ = cmd.Wait()
				}
			})
			require.Eventually(t, func() bool {
				_, err := os.Stat(filepath.Join(cmd.Dir, "ready"))
				return err == nil
			}, 5*time.Second, 10*time.Millisecond)
			return cmd
		}
		first, second := start(), start()
		stop := func(cmd *exec.Cmd) {
			cancelled, cancel := context.WithCancel(t.Context())
			cancel()
			require.ErrorIs(t, interruptManagedChild(cancelled, cmd.Process), context.Canceled)
			require.NoError(t, interruptManagedChild(t.Context(), cmd.Process))
			require.Error(t, cmd.Wait())
			require.Equal(t, 130, cmd.ProcessState.ExitCode())
			require.FileExists(t, filepath.Join(cmd.Dir, "interrupted"))
			require.Error(t, interruptManagedChild(t.Context(), cmd.Process))
		}
		stop(first)
		require.NoFileExists(t, filepath.Join(second.Dir, "interrupted"))
		stop(second)
	default:
		for mode, flags := range map[string]uint32{
			"console": windows.CREATE_NEW_CONSOLE,
			"service": windows.DETACHED_PROCESS,
		} {
			t.Run(mode, func(t *testing.T) {
				exe, err := os.Executable()
				require.NoError(t, err)
				cmd := exec.Command(exe, "-test.run=^TestManagedChildBreak$")
				cmd.Env = append(os.Environ(), helper+"="+mode)
				cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", out)
			})
		}
	}
}
