package process

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// 子进程在预览之前已自建进程组，仍可由父子关系取得 PID。外层命令退出后不能丢掉该证据。
func TestManagedDirectOtherGroupHelper(t *testing.T) {
	if os.Getenv("JM_TEST_MANAGED_STOP") != "abnormal" {
		return
	}
	child := exec.Command(os.Args[0], "-test.run=^TestManagedStopHelper$")
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	child.Env = append(os.Environ(), "JM_TEST_MANAGED_STOP=late-child")
	require.NoError(t, child.Start())
	require.NoError(t, os.WriteFile("ready", []byte(strconv.Itoa(child.Process.Pid)), 0600))
	require.NoError(t, child.Process.Release())
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "end\n", line)
}

func TestManagedDirectChildInOtherGroupRemainsBlocked(t *testing.T) {
	checkUnverifiedDirectStop(t, "TestManagedDirectOtherGroupHelper", true)
}
