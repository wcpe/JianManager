//go:build !linux && !windows

package process

import "context"

// 未支持可靠子进程枚举的平台不能证明整个实例已退出。
func managedChildPIDs(context.Context, int) ([]int, bool) { return nil, false }
