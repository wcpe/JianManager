package main

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// 读取 SCM 的 Unicode 结构，不依赖 sc.exe 的本地化输出或当前代码页。
func openRegistration(name string, access uint32) (*mgr.Service, error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(manager)
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.OpenService(manager, ptr, access)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil, fmt.Errorf("%w: %s", ErrServiceTargetUnknown, name)
	}
	if err != nil {
		return nil, err
	}
	return &mgr.Service{Name: name, Handle: h}, nil
}

func inspectSCMRegistration(name string) (scmRegistration, error) {
	var info scmRegistration
	s, err := openRegistration(name, windows.SERVICE_QUERY_CONFIG|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return info, err
	}
	defer s.Close()
	cfg, err := s.Config()
	if err != nil {
		return info, err
	}
	if cfg.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS {
		return info, ErrServiceNotManaged
	}
	status, err := s.Query()
	if err != nil {
		return info, err
	}
	info.ImagePath = cfg.BinaryPathName
	info.AutoStart = cfg.StartType == mgr.StartAutomatic
	info.Stopped = status.State == svc.Stopped
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, "SYSTEM\\CurrentControlSet\\Services\\"+name, registry.QUERY_VALUE)
	if err != nil {
		return info, err
	}
	defer key.Close()
	info.Environment, _, err = key.GetStringsValue("Environment")
	if errors.Is(err, registry.ErrNotExist) {
		return info, nil
	}
	return info, err
}

// SCM 会永久重复最后一个动作。以 NoAction 收尾，仅恢复未正常报告停止的崩溃。
func setSCMRecovery(plan ServiceRegistrationPlan) error {
	s, err := openRegistration(plan.ServiceName, windows.SERVICE_CHANGE_CONFIG|windows.SERVICE_QUERY_CONFIG|windows.SERVICE_START)
	if err != nil {
		return err
	}
	defer s.Close()
	cfg, err := s.Config()
	if err != nil {
		return err
	}
	if cfg.BinaryPathName != plan.scmImagePath() {
		return ErrServiceNotManaged
	}
	var actions []mgr.RecoveryAction
	for _, delay := range plan.SCMRestartDelays {
		actions = append(actions, mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: time.Duration(delay) * time.Second})
	}
	actions = append(actions, mgr.RecoveryAction{Type: mgr.NoAction})
	if err := s.SetRecoveryActions(actions, 300); err != nil {
		return err
	}
	return s.SetRecoveryActionsOnNonCrashFailures(false)
}
