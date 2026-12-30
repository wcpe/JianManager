package mcbotimage

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func isLink(info os.FileInfo) bool {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return !ok || info.Mode()&os.ModeSymlink != 0 || attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
