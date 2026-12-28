//go:build windows

package grpc

import (
	"os/exec"
	"testing"
)

// cmd 内建命令只等待管道输入，不依赖 ping 计数或网络。
func newReapWaiter() *exec.Cmd {
	return exec.Command("cmd.exe", "/d", "/c", "set /p stop=")
}

// writeSocketPlaceholder 在 Windows 上为空操作：daemon 通信走命名管道，无对应文件。
func writeSocketPlaceholder(t *testing.T, addr string) { t.Helper() }

// assertSocketGone 在 Windows 上为空操作：命名管道随进程退出由 OS 回收，无文件可断言。
func assertSocketGone(t *testing.T, addr string) { t.Helper() }
