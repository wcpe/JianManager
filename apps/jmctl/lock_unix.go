//go:build !windows

package main

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// Linux 抽象名称随描述符释放。只占用名字，不监听、不收发消息，亦不在文件系统创建套接字。
func lockDeploymentName(name string) (func(), error) {
	if runtime.GOOS != "linux" {
		return nil, ErrServiceUnsupported
	}
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(fd)
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: "@" + name}); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return func() { _ = unix.Close(fd) }, nil
}

func lockFile(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }
