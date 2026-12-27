//go:build windows

package daemon

import "golang.org/x/sys/windows"

// IsPIDAlive 非阻塞探测进程是否仍在运行。
// 进程退出后，其他持有者可能使其内核对象继续存在，仅能打开句柄不足以证明存活。
func IsPIDAlive(pid int) bool {
	alive, err := ProbePID(pid)
	return err == nil && alive
}

// ProbePID 区分确定不存在、已终止与访问被拒等未知情况。
func ProbePID(pid int) (bool, error) {
	if pid <= 0 {
		return false, windows.ERROR_INVALID_PARAMETER
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err == windows.ERROR_INVALID_PARAMETER {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(handle)
	state, err := windows.WaitForSingleObject(handle, 0)
	if err != nil {
		return false, err
	}
	switch state {
	case uint32(windows.WAIT_TIMEOUT):
		return true, nil
	case windows.WAIT_OBJECT_0:
		return false, nil
	default:
		return false, windows.ERROR_INVALID_DATA
	}
}
