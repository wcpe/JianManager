//go:build !windows

package main

import (
	"errors"
	"os"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

func writeRestoreMarker(path string, raw []byte) error {
	return atomicWrite(path, raw, 0600)
}

func syncRestoreDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func checkBackupVolume(path string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	var fs unix.Statfs_t
	err := unix.Statfs(path, &fs)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	switch uint32(fs.Type) {
	case 0x6969, 0xff534d42, 0xfe534d42, 0x517b: // NFS、CIFS、SMB2、SMB
		return errors.New("快照必须存放在本机磁盘")
	}
	return nil
}

func checkBackupPrivate(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("快照目录必须为当前用户私有")
	}
	return nil
}

func checkBackupHandle(f *os.File, info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return errors.New("拒绝硬链接或无法核验的文件")
	}
	// SQLite 使用 POSIX 字节区间锁，不能只检查 flock。
	probe := unix.Flock_t{Type: unix.F_WRLCK, Whence: 0, Start: 0, Len: 0}
	if lockFile(f) != nil || unix.FcntlFlock(f.Fd(), unix.F_GETLK, &probe) != nil || probe.Type != unix.F_UNLCK {
		return errors.New("文件正被占用，无法取得独占锁")
	}
	return nil
}
