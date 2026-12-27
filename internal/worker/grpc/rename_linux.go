package grpc

import "golang.org/x/sys/unix"

// 旧内核或文件系统不支持此操作时直接返回错误，不能退回可覆盖的重命名。
func renameNoReplace(from, to string) error {
	return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
}
