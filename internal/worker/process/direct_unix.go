//go:build !windows

package process

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// 只对 direct 新建的进程组发送信号，不能连带 Worker 或同机的其他实例。
func prepareDirectProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalDirectProcess(cmd *exec.Cmd, force bool) error {
	signal := syscall.SIGINT
	if force {
		signal = syscall.SIGKILL
	}
	// 组长 sh 可能先退出。使用启动时分配的组 ID，仍能回收持有输出管道的子进程。
	err := syscall.Kill(-cmd.Process.Pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}
