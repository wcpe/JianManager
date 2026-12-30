package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

type registrationState struct {
	Stopped   bool
	AutoStart bool
}

type scmRegistration struct {
	registrationState
	ImagePath   string
	Environment []string
}

var readSCMRegistration = inspectSCMRegistration
var configureSCMRecovery = setSCMRecovery

func verifyNewSCMRegistration(plan ServiceRegistrationPlan) error {
	info, err := readSCMRegistration(plan.ServiceName)
	if err != nil {
		return err
	}
	if !info.Stopped || info.ImagePath != plan.scmImagePath() || (len(info.Environment) != 0 && !slices.Equal(info.Environment, plan.Environment)) {
		return ErrServiceNotManaged
	}
	return nil
}

// 只有新装计划可为预览补全名称。涉及已有注册时，目标必须由受管清单明确给出。
func managedRegistrationPlan(root string, c jmctlManifestComponent) (ServiceRegistrationPlan, error) {
	if !c.Managed || c.InstallPhase == "detached" || c.ServiceName == "" || c.DataPath == "" || c.ConfigPath == "" {
		return ServiceRegistrationPlan{}, fmt.Errorf("%w: %s 缺少受管服务记录、配置或数据路径", ErrServiceNotManaged, c.Role)
	}
	return BuildServiceRegistrationPlan(root, c)
}

func verifyRegisteredTarget(ctx context.Context, root string, c jmctlManifestComponent) error {
	_, err := registeredServiceState(ctx, root, c)
	return err
}

func registeredServiceState(ctx context.Context, root string, c jmctlManifestComponent) (registrationState, error) {
	plan, err := managedRegistrationPlan(root, c)
	if err != nil {
		return registrationState{}, err
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return queryRegistration(probe, plan)
}

// 只在系统明确返回不存在时使用 ErrServiceTargetUnknown。权限、超时和路径冲突均不可当作空闲目标。
func queryRegistration(ctx context.Context, plan ServiceRegistrationPlan) (registrationState, error) {
	if err := ctx.Err(); err != nil {
		return registrationState{}, err
	}
	if plan.Platform == "windows" {
		info, err := readSCMRegistration(plan.ServiceName)
		if err != nil {
			return registrationState{}, err
		}
		if info.ImagePath != plan.scmImagePath() || !slices.Equal(info.Environment, plan.Environment) {
			return registrationState{}, fmt.Errorf("%w: SCM 路径或受管环境不符 %s", ErrServiceNotManaged, plan.ServiceName)
		}
		return info.registrationState, nil
	}
	unit := plan.ServiceName + ".service"
	out, err := serviceApplyCommand(ctx, "systemctl", "show", unit, "--property=Id,LoadState,ActiveState,MainPID,FragmentPath,DropInPaths,NeedDaemonReload,UnitFileState", "--all", "--no-pager")
	if err := ctx.Err(); err != nil {
		return registrationState{}, err
	}
	props := parseServiceProperties(string(out))
	if props["LoadState"] == "not-found" && props["FragmentPath"] == "" && props["ActiveState"] == "inactive" {
		return registrationState{}, fmt.Errorf("%w: %s", ErrServiceTargetUnknown, unit)
	}
	if err != nil {
		return registrationState{}, fmt.Errorf("读取 systemd 注册信息失败: %w", err)
	}
	if props["Id"] != unit || props["LoadState"] != "loaded" || props["FragmentPath"] != plan.unitPath() ||
		props["DropInPaths"] != "" || props["NeedDaemonReload"] != "no" || props["UnitFileState"] == "" {
		return registrationState{}, fmt.Errorf("%w: systemd 单元来源或加载状态不符 %s", ErrServiceNotManaged, unit)
	}
	if err := checkUnitFile(plan, false); err != nil {
		return registrationState{}, err
	}
	return registrationState{
		Stopped:   (props["ActiveState"] == "inactive" || props["ActiveState"] == "failed") && props["MainPID"] == "0",
		AutoStart: props["UnitFileState"] == "enabled",
	}, nil
}

// 校验落盘内容和加载来源，避免同名服务、外部覆盖或待重载文件改变实际启动对象。
func checkUnitFile(plan ServiceRegistrationPlan, create bool) error {
	path := plan.unitPath()
	if err := rejectInstallLinks(path); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if create && errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return writeNewServiceFile(path, []byte(plan.SystemdUnit), 0o644)
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len(plan.SystemdUnit)) {
		return fmt.Errorf("%w: systemd 单元文件不符 %s", ErrServiceNotManaged, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if string(data) != plan.SystemdUnit {
		return fmt.Errorf("%w: systemd 单元内容不符 %s", ErrServiceNotManaged, path)
	}
	return nil
}
