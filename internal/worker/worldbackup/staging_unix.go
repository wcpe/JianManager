//go:build !windows

package worldbackup

import (
	"errors"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

func tryStageLock(root *os.Root, create bool) (*os.File, error) {
	flags := os.O_RDWR | unix.O_NOFOLLOW | unix.O_NONBLOCK
	if create {
		flags |= os.O_CREATE | os.O_EXCL
	}
	file, err := root.OpenFile(stageMarker, flags, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errStageBusy
		}
		return nil, err
	}
	return file, nil
}

// 让工具继承同一打开文件，避免父进程崩溃后仍在采集的工具失去目录占用。
func (job *stagingDir) holdForCommand(cmd *exec.Cmd) (func(), error) {
	cmd.ExtraFiles = append(cmd.ExtraFiles, job.lock)
	return func() {}, nil
}
