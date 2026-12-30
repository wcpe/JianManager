package main

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows 不支持对目录句柄执行文件同步。先同步文件本身，发布启动保护时再请求写穿。
func writeRestoreMarker(path string, raw []byte) error {
	tmp := filepath.Join(filepath.Dir(path), ".restore-"+rand.Text())
	if err := atomicWrite(tmp, raw, 0600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}

func syncRestoreDir(string) error { return nil }

func checkBackupVolume(path string) error {
	vol := filepath.VolumeName(path)
	if len(vol) != 2 || strings.Contains(path[len(vol):], ":") {
		return errors.New("拒绝网络路径、设备或数据流")
	}
	name, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return err
	}
	switch windows.GetDriveType(name) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
		return nil
	default:
		return errors.New("快照必须存放在本机磁盘")
	}
}

func checkBackupPrivate(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return errors.New("快照目录缺少私有访问控制")
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("快照目录权限无法核验")
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		if sid != "S-1-5-18" && sid != "S-1-5-32-544" && sid != user.User.Sid.String() {
			return errors.New("快照目录存在其他账户授权")
		}
	}
	return nil
}

func checkBackupHandle(f *os.File, _ os.FileInfo) error {
	h := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 {
		return errors.New("拒绝硬链接或无法核验的文件")
	}
	// 锁定整个文件，包括 SQLite 保留在文件末尾之外的锁区。
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, ^uint32(0), 0, &windows.Overlapped{}); err != nil {
		return errors.New("文件正被占用，无法取得独占锁")
	}
	return nil
}
