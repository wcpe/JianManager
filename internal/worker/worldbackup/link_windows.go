package worldbackup

import (
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

// 以已打开的源文件句柄查询链接数，避免再次按名称定位文件。
func singleLink(file *os.File, _ fs.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info) == nil && info.NumberOfLinks == 1
}
