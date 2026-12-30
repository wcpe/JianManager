package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// 锁由内核随文件句柄释放。进程崩溃后不需要清理标记文件。
func lockDeployment(root string) (func(), error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = rejectInstallLinks(abs); err != nil {
		return nil, err
	}
	dir := filepath.Join(os.TempDir(), "jianmanager-locks")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	file := filepath.Join(dir, deploymentID(abs)+".lock")
	if err = rejectInstallLinks(file); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockFile(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%w: 无法获得部署锁，其他操作可能正在进行: %v", errRefused, err)
	}
	return func() { _ = f.Close() }, nil
}
