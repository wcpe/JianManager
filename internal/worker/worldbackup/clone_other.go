//go:build !linux

package worldbackup

import "os"

// 其他平台沿用带中断检查的流式复制。
func cloneStageFile(_, _ *os.File, _ int64) (bool, error) { return false, nil }
