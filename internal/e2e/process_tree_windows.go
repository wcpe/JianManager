//go:build windows

package e2e

import (
	"os/exec"
	"strconv"
)

// prepareProcessTree 保持 Windows 下的默认进程树行为，由 taskkill /T 递归清理。
func prepareProcessTree(cmd *exec.Cmd) {}

// killProcessTree 使用 taskkill 递归终止 go run 及其子进程。
func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
}
