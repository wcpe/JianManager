//go:build windows

package process

import "os/exec"

func prepareDirectProcess(_ *exec.Cmd) {}

// Windows 控制台无法可靠投递 os.Interrupt，沿用 taskkill /T 终止进程树。
func signalDirectProcess(cmd *exec.Cmd, _ bool) error { return killProcessTree(cmd) }
