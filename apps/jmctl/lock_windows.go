package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// 只竞争首次创建，不取得线程所有权。打开已有对象（包括同进程重复获取）也必须拒绝。
func lockDeploymentName(name string) (func(), error) {
	p, err := windows.UTF16PtrFromString("Global\\" + name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateMutex(nil, false, p)
	if err != nil {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return nil, err
	}
	return func() { _ = windows.CloseHandle(h) }, nil
}

func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

// 全局命名对象已覆盖同机各登录会话。
func lockDeploymentDirectory(string, os.FileInfo) (func(), error) { return nil, nil }
