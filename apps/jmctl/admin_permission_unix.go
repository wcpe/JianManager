//go:build !windows

package main

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func checkPanelOperator(scope string) error {
	if scope == "system" && os.Geteuid() == 0 || scope == "user" {
		return nil
	}
	return fmt.Errorf("%w: 系统级面板账户操作需要 root 权限", ErrServicePermission)
}

func panelPathAllowed(path string, info os.FileInfo, data bool) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o022 != 0 {
		return false
	}
	return !data || info.Mode().Perm()&0o700 == 0o700 && unix.Access(path, unix.R_OK|unix.W_OK|unix.X_OK) == nil
}
