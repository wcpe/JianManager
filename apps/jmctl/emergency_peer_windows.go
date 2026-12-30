package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Windows 管道名只含 UUID。连接后先核对服务端 PID，再排除写入 PID 记录后复用该 PID 的进程。
func verifyInstancePeer(conn net.Conn, wrapperPID int, record os.FileInfo, pidDir string) error {
	pipe, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return fmt.Errorf("无法核对命名管道句柄")
	}
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(pipe.Fd()), &pid); err != nil {
		return fmt.Errorf("读取命名管道服务端失败: %w", err)
	}
	if int(pid) != wrapperPID {
		return fmt.Errorf("命名管道服务端 PID 与实例记录不符")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("无法核对 wrapper 进程: %w", err)
	}
	defer windows.CloseHandle(h)
	var start, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &start, &exit, &kernel, &user); err != nil {
		return err
	}
	if start.Nanoseconds() > record.ModTime().UnixNano() {
		return fmt.Errorf("wrapper 启动时间晚于 PID 记录，拒绝连接")
	}
	// 受管 wrapper 复用本节点的 Worker 程序。不同节点复制来的 PID 记录即使
	// UUID、PID 和写入时间都匹配，管道对端的程序路径仍须属于指定节点。
	abs, err := filepath.Abs(pidDir)
	if err != nil {
		return err
	}
	root, err := manifestRootFromEntry(filepath.Join(abs, record.Name()))
	if err != nil || root == "" {
		return err
	}
	m, err := loadJmctlManifest(root)
	if err != nil {
		return err
	}
	for _, c := range m.Components {
		if c.Role != "worker" {
			continue
		}
		t := componentTarget{Root: root, Role: c.Role, Worker: c.NodeName, Component: c}
		if !sameJmctlPath(filepath.Join(componentDataRoot(t), "var", "servers"), abs) {
			continue
		}
		image := make([]uint16, 32768)
		size := uint32(len(image))
		if err := windows.QueryFullProcessImageName(h, 0, &image[0], &size); err != nil {
			return fmt.Errorf("无法核对 wrapper 程序路径: %w", err)
		}
		if !sameJmctlPath(windows.UTF16ToString(image[:size]), filepath.Join(root, c.ProgramPath)) {
			return fmt.Errorf("管道服务端程序不属于 Worker %s", c.NodeName)
		}
	}
	return nil
}
