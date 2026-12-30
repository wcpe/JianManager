//go:build !windows

package process

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// 只对 direct 新建的进程组发送信号，不能连带 Worker 或同机的其他实例。
type directProcessGroup int

func startDirectProcess(cmd *exec.Cmd, track bool) (directProcessGroup, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil || !track {
		return 0, err
	}
	return directProcessGroup(cmd.Process.Pid), nil
}

// 信号 0 只探测整个组。无权限等错误不代表组已消失。
func (g directProcessGroup) empty() bool {
	return g > 1 && errors.Is(syscall.Kill(-int(g), 0), syscall.ESRCH)
}

func (directProcessGroup) close() {}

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
