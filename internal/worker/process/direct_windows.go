//go:build windows

package process

import (
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type directProcessGroup windows.Handle

func closeDirectHandle(h windows.Handle) {
	if err := windows.CloseHandle(h); err != nil {
		slog.Warn("释放 direct 进程跟踪句柄失败", "err", err)
	}
}

func (g directProcessGroup) close() { closeDirectHandle(windows.Handle(g)) }

// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION 的 ActiveProcesses 包含所有未退出的后代。
func (g directProcessGroup) empty() bool {
	var info struct {
		times               [4]int64
		pageFaults          uint32
		totalProcesses      uint32
		activeProcesses     uint32
		terminatedProcesses uint32
	}
	err := windows.QueryInformationJobObject(windows.Handle(g), windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	return err == nil && info.activeProcesses == 0
}

// 在 cmd.exe 执行第一条指令前加入单独的 Job，避免漏掉先于登记启动的游戏进程。
// 不设置关闭时终止进程的策略，释放句柄和优雅停机超时都不会强杀实例。
func startDirectProcess(cmd *exec.Cmd, track bool) (directProcessGroup, error) {
	if !track {
		return 0, cmd.Start()
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("创建实例进程组失败: %w", err)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if err := cmd.Start(); err != nil {
		closeDirectHandle(job)
		return 0, err
	}
	if err := attachDirectJob(job, uint32(cmd.Process.Pid)); err != nil {
		// 此时仅启动了挂起的命令解释器，尚未执行任何用户命令。
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		closeDirectHandle(job)
		return 0, fmt.Errorf("登记实例进程组失败: %w", err)
	}
	return directProcessGroup(job), nil
}

func attachDirectJob(job windows.Handle, pid uint32) error {
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return err
	}
	defer closeDirectHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		return err
	}
	// os/exec 不保留主线程句柄。挂起创建的命令解释器此时应只有一个主线程。
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer closeDirectHandle(snapshot)
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var tid uint32
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID == pid {
			if tid != 0 {
				return errors.New("无法唯一核对实例主线程")
			}
			tid = entry.ThreadID
		}
	}
	if err != windows.ERROR_NO_MORE_FILES || tid == 0 {
		return fmt.Errorf("未找到挂起的实例主线程: %w", err)
	}
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, tid)
	if err != nil {
		return err
	}
	defer closeDirectHandle(thread)
	if status, err := windows.WaitForSingleObject(proc, 0); err != nil || status != uint32(windows.WAIT_TIMEOUT) {
		return errors.New("实例命令解释器已退出或状态未知")
	}
	_, err = windows.ResumeThread(thread)
	return err
}

// Windows 控制台无法可靠投递 os.Interrupt，沿用 taskkill /T 终止进程树。
func signalDirectProcess(cmd *exec.Cmd, _ bool) error { return killProcessTree(cmd) }
