package main

import "golang.org/x/sys/windows"

// 发布时请求写穿；只有更新已存在的安装清单才能替换目标。
func publishInstallPath(src, dst string, replace bool) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	return windows.MoveFileEx(from, to, flags)
}

func syncInstallTree(string) error { return nil }
