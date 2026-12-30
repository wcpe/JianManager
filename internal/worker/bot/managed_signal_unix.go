//go:build !windows

package bot

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// HandleManagedSignalHelper 仅 Windows 服务需要跨控制台投递中断。
func HandleManagedSignalHelper() {}

func prepareManagedChild(*exec.Cmd) {}

func interruptManagedChild(ctx context.Context, child *os.Process) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return child.Signal(os.Interrupt)
}

func managedDefaultInterrupt(state *os.ProcessState) bool {
	status, ok := state.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGINT
}
