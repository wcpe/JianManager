//go:build windows

package daemon

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// Windows 允许已退出的进程因其他观察者仍持有句柄而保留内核对象。
func TestIsPIDAliveWithRetainedProcessHandle(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/D", "/Q")
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	pid := cmd.Process.Pid
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	require.NoError(t, err)
	defer windows.CloseHandle(handle)
	require.True(t, IsPIDAlive(pid))
	require.NoError(t, in.Close())
	require.NoError(t, cmd.Wait())
	state, err := windows.WaitForSingleObject(handle, 0)
	require.NoError(t, err)
	require.EqualValues(t, windows.WAIT_OBJECT_0, state)
	require.False(t, IsPIDAlive(pid), "残留句柄不表示进程仍在运行")
}
