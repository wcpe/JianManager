package main

import (
	"fmt"
	"strings"

	"github.com/shirou/gopsutil/v4/process"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

func platformDeploymentEvidence() []jmctlExternalEvidence {
	result := jmctlWindowsServiceEvidence()
	processes, err := process.Processes()
	if err != nil {
		return result
	}
	for _, p := range processes {
		name, err := p.Name()
		if err != nil || (!strings.EqualFold(name, "worker.exe") && !strings.EqualFold(name, "control-plane.exe")) {
			continue
		}
		exe, err := p.Exe()
		if err != nil {
			continue
		}
		if root, ok := jmctlRootFromProgram(exe); ok {
			result = append(result, jmctlExternalEvidence{Root: root, Evidence: fmt.Sprintf("process:%d:%s", p.Pid, name)})
		}
	}
	return result
}

// SCM 一次枚举，保留 Unicode 安装路径，避免逐服务启动 sc.exe 和解析本地化输出。
func jmctlWindowsServiceEvidence() []jmctlExternalEvidence {
	handle, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_ENUMERATE_SERVICE)
	if err != nil {
		return nil
	}
	manager := mgr.Mgr{Handle: handle}
	defer manager.Disconnect()
	names, err := manager.ListServices()
	if err != nil {
		return nil
	}
	return windowsServiceRoots(names, func(name string) (string, error) {
		s, err := openRegistration(name, windows.SERVICE_QUERY_CONFIG)
		if err != nil {
			return "", err
		}
		defer s.Close()
		cfg, err := s.Config()
		return cfg.BinaryPathName, err
	})
}

func deploymentIndexOwner() string {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return user.User.Sid.String()
}
