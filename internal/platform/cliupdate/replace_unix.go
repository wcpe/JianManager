//go:build !windows

package cliupdate

import "os"

func isLink(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

// 同一文件系统中先留旧版本的硬链接，原子替换前始终有可运行的入口。
func swapProgram(exe, staged, backup string) error {
	if err := os.Link(exe, backup); err != nil {
		return err
	}
	if err := os.Rename(staged, exe); err != nil {
		_ = os.Remove(backup)
		return err
	}
	return nil
}
