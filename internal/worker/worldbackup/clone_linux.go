package worldbackup

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// cloneStageFile 只克隆初始长度，避免拼接正在增长的源。写时复制保留独立文件身份和后续写隔离。
func cloneStageFile(dst, src *os.File, size int64) (bool, error) {
	err := unix.IoctlFileCloneRange(int(dst.Fd()), &unix.FileCloneRange{Src_fd: int64(src.Fd()), Src_length: uint64(size)})
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, unix.EOPNOTSUPP), errors.Is(err, unix.EXDEV), errors.Is(err, unix.ENOTTY), errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EPERM):
		// 不支持写时复制或数据根与实例目录分属不同文件系统时仍可逐字节复制。
		return false, nil
	default:
		return false, err
	}
}
