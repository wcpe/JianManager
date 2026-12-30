//go:build linux

package localipc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// 使用已打开的目录句柄固定核对过的目录，避免长安装根挤占 sockaddr_un。
type socketDir struct {
	*os.File
	path  string
	owner *syscall.Stat_t
	mode  os.FileMode
}

func openSocketDir(address string) (*socketDir, error) {
	dir, err := os.OpenFile(filepath.Dir(address), os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := dir.Stat()
	if err != nil {
		_ = dir.Close()
		return nil, err
	}
	mode := os.FileMode(0o600)
	switch info.Mode().Perm() {
	case 0o700:
	case 0o750:
		// 管理员可显式允许目录所属组查询，组成员无权替换端点。
		mode = 0o660
	default:
		_ = dir.Close()
		return nil, permissionDenied()
	}
	path := fmt.Sprintf("/proc/self/fd/%d/%s", dir.Fd(), filepath.Base(address))
	return &socketDir{File: dir, path: path, owner: info.Sys().(*syscall.Stat_t), mode: mode}, nil
}

func (d *socketDir) checkSocket() (os.FileInfo, error) {
	info, err := os.Lstat(d.path)
	if err != nil {
		return nil, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != d.mode || stat.Uid != d.owner.Uid ||
		(d.mode == 0o660 && stat.Gid != d.owner.Gid) {
		return nil, permissionDenied()
	}
	return info, nil
}

func (d *socketDir) removeIfSame(original os.FileInfo) error {
	current, err := os.Lstat(d.path)
	if err != nil {
		return err
	}
	if current.Mode()&os.ModeSocket == 0 || !os.SameFile(current, original) {
		return permissionDenied()
	}
	return os.Remove(d.path)
}

func (d *socketDir) clearStale() error {
	info, err := d.checkSocket()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	probe, err := net.DialTimeout("unix", d.path, 50*time.Millisecond)
	if err == nil {
		_ = probe.Close()
		return fmt.Errorf("本机管理端点已在使用")
	}
	if !errors.Is(err, unix.ECONNREFUSED) {
		return fmt.Errorf("无法确认本机管理端点已停用: %w", err)
	}
	return d.removeIfSame(info)
}

type socketListener struct {
	*net.UnixListener
	dir    *socketDir
	socket os.FileInfo
	once   sync.Once
}

func (l *socketListener) Close() error {
	var err error
	l.once.Do(func() {
		err = l.UnixListener.Close()
		_ = l.dir.removeIfSame(l.socket)
		_ = l.dir.Close()
	})
	return err
}

func platformListen(address string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(address), 0o700); err != nil {
		return nil, fmt.Errorf("创建本机管理 socket 目录: %w", err)
	}
	dir, err := openSocketDir(address)
	if err != nil {
		return nil, fmt.Errorf("检查本机管理 socket 目录: %w", err)
	}
	listener, err := dir.listen()
	if err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("监听本机管理 socket: %w", err)
	}
	return listener, nil
}

func (d *socketDir) listen() (net.Listener, error) {
	if d.owner.Uid != uint32(os.Geteuid()) {
		return nil, permissionDenied()
	}
	// 单个目录锁，非阻塞，仅覆盖最多 50ms 的探活和本地端点创建，避免双开互删。
	if err := unix.Flock(int(d.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, err
	}
	defer unix.Flock(int(d.Fd()), unix.LOCK_UN)
	if err := d.clearStale(); err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: d.path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	info, err := os.Lstat(d.path)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		_ = listener.Close()
		return nil, permissionDenied()
	}
	if d.mode == 0o660 && info.Sys().(*syscall.Stat_t).Gid != d.owner.Gid {
		err = os.Lchown(d.path, -1, int(d.owner.Gid))
	}
	if err == nil {
		err = os.Chmod(d.path, d.mode)
	}
	if err != nil {
		_ = listener.Close()
		_ = d.removeIfSame(info)
		return nil, err
	}
	return &socketListener{UnixListener: listener, dir: d, socket: info}, nil
}

func peerCredentials(conn net.Conn) (*unix.Ucred, error) {
	socket, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, permissionDenied()
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *unix.Ucred
	var peerErr error
	if err := raw.Control(func(fd uintptr) {
		cred, peerErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	if peerErr != nil || cred.Pid <= 0 {
		return nil, permissionDenied()
	}
	return cred, nil
}

func clientPermission(conn net.Conn) (Permission, error) {
	cred, err := peerCredentials(conn)
	if err != nil {
		return "", permissionDenied()
	}
	if cred.Uid == 0 || cred.Uid == uint32(os.Geteuid()) {
		return PermissionControl, nil
	}
	// 其余用户必须已通过文件系统的目录遍历、socket 写权限检查（含附加组）。
	return PermissionRead, nil
}

func platformDial(ctx context.Context, address string) (net.Conn, int, error) {
	dir, err := openSocketDir(address)
	if err != nil {
		return nil, 0, err
	}
	defer dir.Close()
	if dir.owner.Uid != 0 && dir.owner.Uid != uint32(os.Geteuid()) {
		return nil, 0, permissionDenied()
	}
	if _, err := dir.checkSocket(); err != nil {
		return nil, 0, err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", dir.path)
	if err != nil {
		return nil, 0, err
	}
	cred, err := peerCredentials(conn)
	if err != nil || cred.Uid != dir.owner.Uid {
		_ = conn.Close()
		return nil, 0, permissionDenied()
	}
	return conn, int(cred.Pid), nil
}

// /proc/PID/stat 第 22 列为启动时钟数，进程名可含空格与右括号。
func processStart(pid int) (uint64, error) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	s := string(raw)
	end := strings.LastIndexByte(s, ')')
	fields := strings.Fields(s[end+1:])
	if end == -1 || len(fields) <= 19 {
		return 0, targetMismatch()
	}
	return strconv.ParseUint(fields[19], 10, 64)
}
