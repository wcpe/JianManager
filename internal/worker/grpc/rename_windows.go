package grpc

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func renameNoReplace(from, to string) error {
	src, err := moveFilePath(from)
	if err != nil {
		return err
	}
	dst, err := moveFilePath(to)
	if err != nil {
		return err
	}
	// 不传 MOVEFILE_REPLACE_EXISTING，交给文件系统原子判断目标是否存在。
	return windows.MoveFileEx(src, dst, 0)
}

// Windows 的常规路径上限比有效文件名加工作目录还短，长路径使用扩展前缀。
func moveFilePath(name string) (*uint16, error) {
	path, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(path, `\\?\`) && !strings.HasPrefix(path, `\\.\`) { // privacy-guard:allow smb-share-path，Windows 扩展路径前缀，不是共享路径
		if strings.HasPrefix(path, `\\`) {
			path = `\\?\UNC\` + path[2:] // privacy-guard:allow smb-share-path，Windows 扩展路径前缀，不是共享路径
		} else {
			path = `\\?\` + path // privacy-guard:allow smb-share-path，Windows 扩展路径前缀，不是共享路径
		}
	}
	return windows.UTF16PtrFromString(path)
}
