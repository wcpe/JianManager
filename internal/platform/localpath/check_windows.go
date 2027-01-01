package localpath

import (
	"golang.org/x/sys/windows"
	"os"
	"syscall"
)

func indirect(info os.FileInfo) bool {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return !ok || info.Mode()&os.ModeSymlink != 0 || attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
