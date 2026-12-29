//go:build !linux

package daemon

import (
	"os"
	"os/exec"
)

func BindLaunchCgroup(*exec.Cmd, string, float64, int64) (*os.File, error) { return nil, nil }
