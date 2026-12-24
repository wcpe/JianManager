package worldbackup

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func tryStageLock(root *os.Root, create bool) (*os.File, error) {
	path := filepath.Join(root.Name(), stageMarker)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	disposition := uint32(windows.OPEN_EXISTING)
	if create {
		disposition = windows.CREATE_NEW
	}
	// 拒绝共享写入和删除，重解析点只打开自身。后续还需与目录内标记的文件身份比对。
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, disposition, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, errStageBusy
	}
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// 子进程只继承标记文件的副本。工具仍在运行时，即使父进程退出也不能取得独占写句柄。
func (job *stagingDir) holdForCommand(cmd *exec.Cmd) (func(), error) {
	var h windows.Handle
	proc := windows.CurrentProcess()
	if err := windows.DuplicateHandle(proc, windows.Handle(job.lock.Fd()), proc, &h, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(h)}}
	return func() { _ = windows.CloseHandle(h) }, nil
}
