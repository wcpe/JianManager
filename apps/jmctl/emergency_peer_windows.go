package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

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
		return verifyEmergencyWorkerImage(m, c, windows.UTF16ToString(image[:size]))
	}
	return fmt.Errorf("实例 PID 目录不属于当前部署的 Worker")
}

func verifyEmergencyWorkerImage(m *jmctlManifest, c jmctlManifestComponent, image string) error {
	// 从实际映像目录提取版本，重新构造所选节点唯一合法路径。
	// 即使历史清单中误写了其他目录或节点的同名程序，也不能据此放行。
	version := filepath.Base(filepath.Dir(image))
	key := workerImageKey(c.NodeName, version)
	foreign := fmt.Errorf("管道服务端程序不属于 Worker %s", c.NodeName)
	if key == "" || !sameJmctlPath(image, filepath.Join(m.InstallRoot, key)) {
		return foreign
	}
	digest := m.RetainedWorkerImages[key]
	switch {
	case strings.EqualFold(version, c.Version):
		if !sameJmctlPath(image, filepath.Join(m.InstallRoot, c.ProgramPath)) {
			return foreign
		}
		digest = c.SHA256
	case c.PreviousVersion != nil && strings.EqualFold(version, c.PreviousVersion.Version):
		// 旧清单只记录了上一个可回退版本。
		digest = c.PreviousVersion.SHA256
	}
	if digest == "" {
		return foreign
	}
	return verifyExistingBinary(image, digest)
}
