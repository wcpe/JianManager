//go:build !windows

package database

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func migrationFileID(_ string, info os.FileInfo) (string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Ino == 0 {
		return "", errors.New("无法识别数据库文件")
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino), nil
}
