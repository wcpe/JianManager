//go:build windows

package daemon

import "golang.org/x/sys/windows"

// IsPIDAlive 非阻塞探测进程是否仍在运行。
// 进程退出后，其他持有者可能使其内核对象继续存在，仅能打开句柄不足以证明存活。
func IsPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	state, err := windows.WaitForSingleObject(handle, 0)
	return err == nil && state == uint32(windows.WAIT_TIMEOUT)
}
