package bot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

const signalHelperArg = "--internal-mcbot-break"

// 旧版 mcbot 由系统默认处理控制台中断。按 Windows 原始 32 位状态匹配，保留高位。
func managedDefaultInterrupt(state *os.ProcessState) bool {
	return state != nil && uint32(state.ExitCode()) == uint32(windows.STATUS_CONTROL_C_EXIT)
}

func prepareManagedChild(cmd *exec.Cmd) {
	// CTRL_BREAK 必须按分片定向，不能把同一控制台的 Worker 和其他分片一起停掉。
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}

func interruptManagedChild(ctx context.Context, child *os.Process) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if child == nil || child.Pid <= 0 {
		return os.ErrInvalid
	}
	var result error
	// 持有本代进程句柄，避免 Wait 并发归位后误用已被回收的 PID。
	if err := child.WithHandle(func(raw uintptr) {
		h := windows.Handle(raw)
		if _, err := windows.GetConsoleCP(); err == nil {
			result = sendManagedBreak(h, false)
		} else {
			result = runManagedSignalHelper(ctx, h)
		}
	}); err != nil {
		return err
	}
	return result
}

// 服务进程没有控制台时，让独立辅助进程附加分片的隐藏控制台。
// Worker 本身不切换控制台。仅传递可查询、可等待的进程句柄，不接受外部 PID。
func runManagedSignalHelper(ctx context.Context, h windows.Handle) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var inherited windows.Handle
	self := windows.CurrentProcess()
	if err := windows.DuplicateHandle(self, h, self, &inherited, windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, true, 0); err != nil {
		return err
	}
	defer windows.CloseHandle(inherited)
	// 取消操作只影响本次临时助手，mcbot 的生命周期与请求上下文独立。
	cmd := exec.CommandContext(ctx, exe, signalHelperArg, strconv.FormatUint(uint64(inherited), 10))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS, HideWindow: true,
		AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(inherited)},
	}
	return cmd.Run()
}

// HandleManagedSignalHelper 在 Worker 读取配置或启动服务前处理内部辅助请求。
func HandleManagedSignalHelper() {
	if len(os.Args) < 2 || os.Args[1] != signalHelperArg {
		return
	}
	if len(os.Args) != 3 {
		os.Exit(1)
	}
	raw, err := strconv.ParseUint(os.Args[2], 10, strconv.IntSize)
	if err != nil || raw == 0 || sendManagedBreak(windows.Handle(raw), true) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func sendManagedBreak(h windows.Handle, attach bool) error {
	pid, err := windows.GetProcessId(h)
	if err != nil {
		return fmt.Errorf("获取 Bot 分片 PID: %w", err)
	}
	if pid == 0 || int(pid) == os.Getpid() {
		return errors.New("无效的 Bot 分片进程组")
	}
	if attach {
		attachConsole := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
		if ok, _, err := attachConsole.Call(uintptr(pid)); ok == 0 {
			return fmt.Errorf("附加 Bot 分片控制台: %w", err)
		}
	}
	status, err := windows.WaitForSingleObject(h, 0)
	if err != nil {
		return err
	}
	if status != uint32(windows.WAIT_TIMEOUT) {
		return os.ErrProcessDone
	}
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, pid)
}
