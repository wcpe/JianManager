//go:build !windows

package main

import "os"

// 非 Windows 系统的符号链接已通过 Lstat 返回的文件类型拒绝。
func managedReparsePoint(os.FileInfo) bool { return false }
