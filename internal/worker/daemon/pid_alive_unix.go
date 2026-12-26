//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

// IsPIDAlive 在 Linux/macOS 上用 signal 0 探测进程是否存在（不实际发送信号）。
func IsPIDAlive(pid int) bool {
	alive, err := ProbePID(pid)
	return err == nil && alive
}

// ProbePID 区分确定不存在与无权限等探测失败。只允许前者作为退出证据。
func ProbePID(pid int) (bool, error) {
	if pid <= 0 {
		return false, syscall.EINVAL
	}
	proc, err := os.FindProcess(pid)
	if err == nil {
		defer proc.Release()
		err = proc.Signal(syscall.Signal(0))
	}
	if err == os.ErrProcessDone || err == syscall.ESRCH {
		return false, nil
	}
	return err == nil, err
}
