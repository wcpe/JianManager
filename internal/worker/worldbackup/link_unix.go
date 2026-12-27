//go:build !windows

package worldbackup

import (
	"io/fs"
	"os"
	"syscall"
)

// 拒绝与其他位置共享内容的硬链接，避免将目录外文件纳入备份。
func singleLink(_ *os.File, info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1
}
