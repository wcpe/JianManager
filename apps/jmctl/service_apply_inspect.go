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
var checkServicePaths = validateServicePaths
var checkServicePolicy = validateServicePathPolicy

func validateServicePaths(plan ServiceRegistrationPlan) error {
	return checkServicePolicy(plan, servicePathPolicy{})
}

// 同版修复只放宽待替换的单个程序，不能用它重建失去归属证据的版本目录。
func checkRepairServicePaths(plan ServiceRegistrationPlan) error {
	return ignoreBrokenBot(checkExceptionalPaths(plan, servicePathPolicy{repair: true}))
}

// 仅用于丢弃失败版本的反向切换。切回目标始终通过完整校验。
func checkDiscardServicePaths(plan ServiceRegistrationPlan) error {
	return checkExceptionalPaths(plan, servicePathPolicy{discard: true})
}

func checkExceptionalPaths(plan ServiceRegistrationPlan, policy servicePathPolicy) error {
	err := checkServicePaths(plan)
	if !errors.Is(err, os.ErrNotExist) && !(len(policy.restore) > 0 && errors.Is(err, errServiceWorkerConfig)) {
		return err
	}
	return checkServicePolicy(plan, policy)
}

// 仅非启动操作可忽略可选程序的内容错误。文件、权限和路径归属异常仍应返回给调用者。
func ignoreBrokenBot(err error) error {
	if errors.Is(err, errServiceBotImage) {
		return nil
	}
	return err
}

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

func verifyActivationTarget(ctx context.Context, root string, c jmctlManifestComponent) error {
	_, err := inspectRegistration(ctx, root, c, queryActivationRegistration)
	return err
}

func verifyServiceAction(ctx context.Context, root string, c jmctlManifestComponent, action serviceAction) error {
	if action == serviceStart || action == serviceRestart || action == "enable" {
		return verifyActivationTarget(ctx, root, c)
	}
	return verifyRegisteredTarget(ctx, root, c)
}

func registeredServiceState(ctx context.Context, root string, c jmctlManifestComponent) (registrationState, error) {
	return inspectRegistration(ctx, root, c, queryRegistration)
}

func inspectRegistration(ctx context.Context, root string, c jmctlManifestComponent, query func(context.Context, ServiceRegistrationPlan) (registrationState, error)) (registrationState, error) {
	plan, err := managedRegistrationPlan(root, c)
	if err != nil {
		return registrationState{}, err
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return query(probe, plan)
}

// 只在系统明确返回不存在时使用 ErrServiceTargetUnknown。权限、超时和路径冲突均不可当作空闲目标。
func queryRegistration(ctx context.Context, plan ServiceRegistrationPlan) (registrationState, error) {
	// 本机状态查询、受控停机和注销不能被已损坏的可选程序阻断。权限和归属仍严格核对。
	return queryRegistrationWithPaths(ctx, plan, func(p ServiceRegistrationPlan) error {
		return ignoreBrokenBot(checkServicePaths(p))
	})
}

func queryActivationRegistration(ctx context.Context, plan ServiceRegistrationPlan) (registrationState, error) {
	return queryRegistrationWithPaths(ctx, plan, checkServicePaths)
}

func queryRepairRegistration(ctx context.Context, plan ServiceRegistrationPlan) (registrationState, error) {
	return queryRegistrationWithPaths(ctx, plan, checkRepairServicePaths)
}

var inspectRestoreService = inspectRestoreRegistration

// 调用方已核对快照登记与摘要。仅在此只读复查中允许快照明确包含的受管文件缺失。
func inspectRestoreRegistration(ctx context.Context, root string, c jmctlManifestComponent, allowed map[string]string, source string) (registrationState, error) {
	return inspectRegistration(ctx, root, c, func(ctx context.Context, plan ServiceRegistrationPlan) (registrationState, error) {
		return queryRegistrationWithPaths(ctx, plan, func(p ServiceRegistrationPlan) error {
			return ignoreBrokenBot(checkExceptionalPaths(p, servicePathPolicy{restore: allowed, source: source}))
		})
	})
}

func queryRegistrationWithPaths(ctx context.Context, plan ServiceRegistrationPlan, check func(ServiceRegistrationPlan) error) (registrationState, error) {
	if err := ctx.Err(); err != nil {
		return registrationState{}, err
	}
	if !validPlatformServiceScope(plan.Platform, plan.ServiceScope) {
		return registrationState{}, ErrServiceUnsupported
	}
	if plan.Platform == "windows" {
		info, err := readSCMRegistration(plan.ServiceName)
		if err != nil {
			return registrationState{}, err
		}
		if info.ImagePath != plan.scmImagePath() || !slices.Equal(info.Environment, plan.Environment) {
			return registrationState{}, fmt.Errorf("%w: SCM 路径或受管环境不符 %s", ErrServiceNotManaged, plan.ServiceName)
		}
		if err := check(plan); err != nil {
			return registrationState{}, err
		}
		return info.registrationState, nil
	}
	state, _, err := querySystemdWithPaths(ctx, plan, false, check)
	return state, err
}

// 仅在续办版本切换时允许已核对内容的单元等待重载。正常启停不能使用未生效的定义。
func querySystemdRegistration(ctx context.Context, plan ServiceRegistrationPlan, allowPending bool) (registrationState, bool, error) {
	return querySystemdWithPaths(ctx, plan, allowPending, checkServicePaths)
}

func querySystemdDiscardRegistration(ctx context.Context, plan ServiceRegistrationPlan, allowPending bool) (registrationState, bool, error) {
	return querySystemdWithPaths(ctx, plan, allowPending, checkDiscardServicePaths)
}

func querySystemdWithPaths(ctx context.Context, plan ServiceRegistrationPlan, allowPending bool, check func(ServiceRegistrationPlan) error) (registrationState, bool, error) {
	if plan.Platform != "linux" || !validPlatformServiceScope(plan.Platform, plan.ServiceScope) {
		return registrationState{}, false, ErrServiceUnsupported
	}
	unit := plan.ServiceName + ".service"
	args := systemctlArgs(plan.ServiceScope, "show", unit, "--property=Id,LoadState,ActiveState,MainPID,FragmentPath,DropInPaths,NeedDaemonReload,UnitFileState", "--all", "--no-pager")
	out, err := serviceApplyCommand(ctx, "systemctl", args...)
	if err := ctx.Err(); err != nil {
		return registrationState{}, false, err
	}
	props := parseServiceProperties(string(out))
	if props["LoadState"] == "not-found" && props["FragmentPath"] == "" && props["ActiveState"] == "inactive" {
		return registrationState{}, false, fmt.Errorf("%w: %s", ErrServiceTargetUnknown, unit)
	}
	if err != nil {
		if plan.ServiceScope == "user" {
			return registrationState{}, false, fmt.Errorf("读取 systemctl --user 注册信息失败，请检查当前账号的登录会话和用户服务管理器: %w", err)
		}
		return registrationState{}, false, fmt.Errorf("读取 systemd 注册信息失败: %w", err)
	}
	pending := props["NeedDaemonReload"] == "yes"
	if props["Id"] != unit || props["LoadState"] != "loaded" || !matchesSystemdFragment(plan, props["FragmentPath"]) ||
		props["DropInPaths"] != "" || (props["NeedDaemonReload"] != "no" && !(allowPending && pending)) || props["UnitFileState"] == "" {
		return registrationState{}, false, fmt.Errorf("%w: systemd 单元来源或加载状态不符 %s", ErrServiceNotManaged, unit)
	}
	if err := check(plan); err != nil {
		return registrationState{}, false, err
	}
	if err := checkUnitFile(plan, false); err != nil {
		return registrationState{}, false, err
	}
	return registrationState{
		Stopped:   (props["ActiveState"] == "inactive" || props["ActiveState"] == "failed") && props["MainPID"] == "0",
		AutoStart: props["UnitFileState"] == "enabled",
	}, pending, nil
}

// systemctl link 后，FragmentPath 可能是原文件，也可能是服务搜索目录中的链接。
// 只接受当前范围的同名单层链接，原文件仍须通过路径和逐字节内容检查。
func matchesSystemdFragment(plan ServiceRegistrationPlan, fragment string) bool {
	want := plan.unitPath()
	if fragment == want {
		return true
	}
	dir := "/etc/systemd/system"
	if plan.ServiceScope == "user" {
		config, err := os.UserConfigDir()
		if err != nil || !filepath.IsAbs(config) {
			return false
		}
		dir = filepath.Join(config, "systemd", "user")
	}
	if fragment != filepath.Join(dir, filepath.Base(want)) {
		return false
	}
	target, err := os.Readlink(fragment)
	return err == nil && target == want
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
