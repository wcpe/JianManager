//go:build !linux

package daemon

import (
	"context"
	"os"
	"os/exec"
)

// BindLaunchCgroup 在非 Linux 平台不执行 cgroup 操作。
func BindLaunchCgroup(*exec.Cmd, string, float64, int64) (*os.File, error) { return nil, nil }

// ProbeLaunchCgroup 非 Linux 平台沿用既有启动方式。
func ProbeLaunchCgroup(context.Context, string, float64, int64) error { return nil }
func verifyWrapperLimit(string, float64, int64) error                 { return nil }
