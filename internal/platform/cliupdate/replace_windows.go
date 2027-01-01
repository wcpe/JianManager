package cliupdate

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func isLink(info os.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return info.Mode()&os.ModeSymlink != 0 || !ok || data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// Windows 无法直接覆盖运行中的映像。两次移动均禁止覆盖其他文件。
func move(from, to string) error {
	a, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH)
}

func swapProgram(exe, staged, backup string) error {
	if err := move(exe, backup); err != nil {
		return err
	}
	if err := move(staged, exe); err != nil {
		if restoreErr := move(backup, exe); restoreErr != nil {
			return errors.Join(errRecovery, err, restoreErr)
		}
		return err
	}
	return nil
}
