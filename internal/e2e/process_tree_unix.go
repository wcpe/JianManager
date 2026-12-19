//go:build !windows

package e2e

import (
	"os/exec"
	"syscall"
)

// prepareProcessTree 让 go run 及其子进程进入独立进程组，便于测试收尾时统一清理。
func prepareProcessTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessTree 先杀整棵进程组，避免 go run 的真实子进程继续持有测试输出句柄。
func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}
