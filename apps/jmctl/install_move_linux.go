package main

import (
	"io/fs"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

func publishInstallPath(src, dst string, replace bool) error {
	flags := uint(unix.RENAME_NOREPLACE)
	if replace {
		flags = 0
	}
	if err := unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, flags); err != nil {
		return err
	}
	if err := syncRestoreDir(filepath.Dir(dst)); err != nil {
		return err
	}
	if filepath.Dir(src) != filepath.Dir(dst) {
		return syncRestoreDir(filepath.Dir(src))
	}
	return nil
}

// 文件内容已逐件刷盘。先同步子目录，最后同步暂存根，再允许清单进入发布阶段。
func syncInstallTree(stage string) error {
	var dirs []string
	if err := filepath.WalkDir(stage, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, path)
		}
		return err
	}); err != nil {
		return err
	}
	for _, dir := range slices.Backward(dirs) {
		if err := syncRestoreDir(dir); err != nil {
			return err
		}
	}
	return nil
}
