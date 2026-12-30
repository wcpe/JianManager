package managedsvc

import (
	"os"
	"syscall"
)

// TrustedRootPath 只对安装根以上的父目录容许 /tmp 一类有 sticky 位的共享目录。
func TrustedRootPath(info os.FileInfo, ancestor bool) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	sticky := ancestor && info.Mode()&os.ModeSticky != 0
	return ok && st.Uid == 0 && (info.Mode().Perm()&0o022 == 0 || sticky)
}

func botPathChecker() func(string, os.FileInfo, bool) bool {
	root := os.Geteuid() == 0
	return func(_ string, info os.FileInfo, ancestor bool) bool {
		if info.Mode().IsRegular() && info.Mode().Perm()&0111 == 0 {
			return false
		}
		return !root || TrustedRootPath(info, ancestor)
	}
}
