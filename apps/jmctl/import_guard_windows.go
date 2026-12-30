package main

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// 兼容旧脚本的 JianManagerWorker 和手工命名的服务。仅获取查询权限，不更改 SCM。
func checkLegacyServices(root string) error {
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_ENUMERATE_SERVICE)
	if err != nil {
		return fmt.Errorf("无法查询 SCM: %w", err)
	}
	manager := mgr.Mgr{Handle: h}
	defer manager.Disconnect()
	names, err := manager.ListServices()
	if err != nil {
		return fmt.Errorf("无法列出 SCM 服务: %w", err)
	}
	for _, name := range names {
		if err := checkLegacySCMService(root, name); err != nil {
			return err
		}
	}
	return nil
}

func checkLegacySCMService(root, name string) error {
	// 部分系统服务不允许管理员读取配置。注册表同时提供脚本写入的服务级数据根。
	candidate := strings.HasPrefix(strings.ToLower(name), "jianmanager")
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\`+name, registry.QUERY_VALUE)
	if err != nil {
		if candidate {
			return fmt.Errorf("无法核对旧 SCM 服务 %s: %w", name, err)
		}
		return nil
	}
	defer key.Close()
	image, typ, err := key.GetStringValue("ImagePath")
	if typ == registry.EXPAND_SZ && err == nil {
		image, err = registry.ExpandString(image)
	}
	if err != nil && candidate {
		return fmt.Errorf("无法核对旧 SCM 服务 %s 的程序路径: %w", name, err)
	}
	env, _, err := key.GetStringsValue("Environment")
	if err != nil && !errors.Is(err, registry.ErrNotExist) && candidate {
		return fmt.Errorf("无法核对旧 SCM 服务 %s 的数据根: %w", name, err)
	}
	if !legacyRootReferenced(root, image) && !legacyRootReferenced(root, strings.Join(env, "\n")) {
		return nil
	}
	s, err := openRegistration(name, windows.SERVICE_QUERY_CONFIG|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return fmt.Errorf("无法核对旧 SCM 服务 %s 的状态: %w", name, err)
	}
	defer s.Close()
	cfg, cfgErr := s.Config()
	status, statusErr := s.Query()
	if cfgErr != nil || statusErr != nil || cfg.StartType != mgr.StartDisabled || status.State != svc.Stopped {
		return fmt.Errorf("旧 SCM 服务 %s 尚未确认停止并禁用，请先在服务管理器中安全停止并将启动类型设为禁用", name)
	}
	return nil
}
