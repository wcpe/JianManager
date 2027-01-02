package database

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func migrationFileID(path string, info os.FileInfo) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", errors.New("数据库文件已更换")
	}
	var id windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &id); err != nil {
		return "", err
	}
	if id.FileIndexHigh == 0 && id.FileIndexLow == 0 {
		return "", errors.New("无法识别数据库文件")
	}
	return fmt.Sprintf("%d:%d:%d", id.VolumeSerialNumber, id.FileIndexHigh, id.FileIndexLow), nil
}
