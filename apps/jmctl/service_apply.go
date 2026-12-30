package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"time"
)

// ServiceApplyAction 限制注册接口的作用范围，启停必须通过生命周期检查。
type ServiceApplyAction string

const (
	ServiceApplyActionApply   ServiceApplyAction = "apply"
	ServiceApplyActionEnable  ServiceApplyAction = "enable"
	ServiceApplyActionDisable ServiceApplyAction = "disable"
	ServiceApplyActionStart   ServiceApplyAction = "start"
	ServiceApplyActionStop    ServiceApplyAction = "stop"
	ServiceApplyActionRestart ServiceApplyAction = "restart"
	ServiceApplyActionRemove  ServiceApplyAction = "remove"
)

// ServiceApplyRequest 只接受受管清单中的单个组件。
type ServiceApplyRequest struct {
	Root    string
	Role    string
	Worker  string
	Action  ServiceApplyAction
	DryRun  bool
	Timeout time.Duration
}

// ServiceApplyResult 区分计划、实际变更与重复应用。
type ServiceApplyResult struct {
	Plan     ServiceRegistrationPlan
	Action   ServiceApplyAction
	DryRun   bool
	Commands [][]string
	Output   string
	Changed  bool
}

var serviceApplyCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// ApplyManagedService 按受管清单应用系统服务注册和开机策略，不启动或停止进程。
func ApplyManagedService(ctx context.Context, req ServiceApplyRequest) (ServiceApplyResult, error) {
	return applyManagedService(ctx, req, nil)
}

// ApplyServiceRegistrationPlan 支持脱机预览，实际执行时重新从清单生成计划并拒绝过期或修改过的命令。
func ApplyServiceRegistrationPlan(ctx context.Context, plan ServiceRegistrationPlan, action ServiceApplyAction, dryRun bool, timeout time.Duration) (ServiceApplyResult, error) {
	if dryRun {
		return registrationPreview(plan, action, true)
	}
	return applyManagedService(ctx, ServiceApplyRequest{Root: plan.InstallRoot, Role: plan.Role, Worker: plan.NodeName, Action: action, Timeout: timeout}, &plan)
}

func applyManagedService(ctx context.Context, req ServiceApplyRequest, expected *ServiceRegistrationPlan) (ServiceApplyResult, error) {
	var result ServiceApplyResult
	if ctx == nil {
		ctx = context.Background()
	}
	root := strings.TrimSpace(req.Root)
	if root == "" {
		return result, errors.New("缺少服务安装根")
	}
	manifest, err := loadJmctlManifest(root)
	if err != nil {
		return result, err
	}
	if manifest.hasPendingOperation() {
		return result, fmt.Errorf("%w: 请先完成上次版本切换或回滚", errRefused)
	}
	if req.Action == ServiceApplyActionEnable && !req.DryRun {
		if err := checkImportedOrigin(root, manifest); err != nil {
			return result, err
		}
	}
	if manifest.ServiceScope == "" {
		return result, fmt.Errorf("%w: 清单缺少服务范围", ErrServiceUnsupported)
	}
	role := req.Role
	if role == "cp" {
		role = "control-plane"
	}
	c, ok := findManifestServiceComponent(manifest, role, req.Worker)
	if !ok {
		return result, fmt.Errorf("安装清单中未找到 %s/%s", role, req.Worker)
	}
	if c.Role == "worker" && c.InstallPhase == "pending-enrollment" && (req.Action == ServiceApplyActionEnable || (req.Action == ServiceApplyActionApply && c.AutoStart)) {
		return result, errors.New("节点身份尚未保存，请完成注册后再启用开机启动")
	}
	plan, err := managedRegistrationPlan(root, c)
	if err != nil {
		return result, err
	}
	if expected != nil && !reflect.DeepEqual(plan, *expected) {
		return result, fmt.Errorf("%w: 注册计划与当前清单不一致", ErrServiceNotManaged)
	}
	result, err = registrationPreview(plan, req.Action, req.DryRun)
	if err != nil || req.DryRun {
		return result, err
	}
	if req.Timeout <= 0 {
		req.Timeout = 30 * time.Second
	}
	op, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	if err := executeRegistration(op, &result, c.SHA256); err != nil {
		return result, err
	}
	if req.Action == ServiceApplyActionEnable || req.Action == ServiceApplyActionDisable {
		auto := req.Action == ServiceApplyActionEnable
		if c.AutoStart == auto && c.DisableAutostart == !auto {
			return result, nil
		}
		// 操作期间另一个节点可能完成注册；只更新目标项，避免覆盖其他组件的最新状态。
		current, err := loadJmctlManifest(root)
		if err != nil {
			return result, fmt.Errorf("系统策略已修改，重新读取清单失败: %w", err)
		}
		for i := range current.Components {
			if current.DeploymentID == manifest.DeploymentID && current.ServiceScope == manifest.ServiceScope && reflect.DeepEqual(current.Components[i], c) {
				current.Components[i].AutoStart = auto
				current.Components[i].DisableAutostart = !auto
				current.Revision++
				if err := writeJmctlManifest(root, current); err != nil {
					return result, fmt.Errorf("系统策略已修改，更新安装清单失败: %w", err)
				}
				result.Changed = true
				return result, nil
			}
		}
		return result, errors.New("系统策略已修改，组件记录发生变化，请复核安装清单")
	}
	return result, nil
}

func registrationPreview(plan ServiceRegistrationPlan, action ServiceApplyAction, dryRun bool) (ServiceApplyResult, error) {
	result := ServiceApplyResult{Plan: plan, Action: action, DryRun: dryRun}
	if !registrationName.MatchString(plan.ServiceName) || strings.TrimSpace(plan.ProgramPath) == "" {
		return result, errors.New("服务注册计划缺少有效服务名或程序路径")
	}
	commands, err := serviceApplyCommands(plan, action)
	result.Commands = commands
	return result, err
}

func executeRegistration(ctx context.Context, result *ServiceApplyResult, sha string) (opErr error) {
	plan, action := result.Plan, result.Action
	query := queryRegistration
	if action == ServiceApplyActionApply || action == ServiceApplyActionEnable {
		query = queryActivationRegistration
	}
	current, err := query(ctx, plan)
	if action == ServiceApplyActionApply {
		if err == nil {
			result.Commands = nil
			return nil
		}
		if !errors.Is(err, ErrServiceTargetUnknown) {
			return err
		}
		if err := preflightRegistration(plan, sha); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if action == ServiceApplyActionRemove && !current.Stopped {
		return errors.New("服务未确认停止，请先通过受管停机流程停止服务")
	}
	if (action == ServiceApplyActionEnable && current.AutoStart) || (action == ServiceApplyActionDisable && !current.AutoStart) {
		result.Commands = nil
		return nil
	}
	created := false
	defer func() {
		if opErr != nil && created {
			// 仅撤销本次成功创建且仍可核实归属、已停止的服务，不触及同名既有注册。
			if err := rollbackRegistration(plan); err != nil {
				opErr = errors.Join(opErr, fmt.Errorf("注册中断，请复核 %s: %w", plan.ServiceName, err))
			}
		}
	}()
	var output strings.Builder
	for i, cmd := range result.Commands {
		if err := ctx.Err(); err != nil {
			return err
		}
		if created && cmd[0] == "reg.exe" {
			if err := verifyNewSCMRegistration(plan); err != nil {
				return err
			}
		}
		operation := cmd[1]
		if operation == "--user" {
			operation = cmd[2]
		}
		if created && (operation == "enable" || operation == "config") {
			// 确认手动注册阶段已经完成且目标没有变化，才能允许下次开机启动。
			if _, err := query(ctx, plan); err != nil {
				return err
			}
		}
		out, err := serviceApplyCommand(ctx, cmd[0], cmd[1:]...)
		if err != nil {
			return fmt.Errorf("服务操作 %s %s 失败: %w %s", cmd[0], operation, err, strings.TrimSpace(string(out)))
		}
		if i == 0 && action == ServiceApplyActionApply {
			created = true
		}
		if output.Len()+len(out) > 1<<20 {
			return errors.New("服务注册输出过大")
		}
		output.Write(out)
		if created && plan.Platform == "windows" && cmd[0] == "reg.exe" {
			if err := configureSCMRecovery(plan); err != nil {
				return fmt.Errorf("配置 Windows 服务恢复策略失败: %w", err)
			}
		}
	}
	result.Output = strings.TrimSpace(output.String())
	after, err := query(ctx, plan)
	if action == ServiceApplyActionRemove {
		if !errors.Is(err, ErrServiceTargetUnknown) {
			return errors.Join(errors.New("未确认服务已注销"), err)
		}
	} else {
		if err != nil {
			return fmt.Errorf("复核服务注册失败: %w", err)
		}
		want := action == ServiceApplyActionEnable || (created && plan.AutoStart)
		if after.AutoStart != want {
			return fmt.Errorf("服务开机策略未生效: %s", plan.ServiceName)
		}
	}
	result.Changed = true
	return nil
}

func preflightRegistration(plan ServiceRegistrationPlan, sha string) error {
	if err := checkServicePaths(plan); err != nil {
		return err
	}
	for _, path := range []string{plan.ProgramPath, plan.Arguments[0]} {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("服务程序或配置不是普通文件: %s", path)
		}
	}
	if sha != "" {
		digest, _, err := sha256File(plan.ProgramPath)
		if err != nil {
			return err
		}
		if sha != digest {
			return fmt.Errorf("服务程序校验失败: %s", plan.ProgramPath)
		}
	}
	if plan.Platform == "linux" {
		return checkUnitFile(plan, true)
	}
	return nil
}

func rollbackRegistration(plan ServiceRegistrationPlan) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if plan.Platform == "windows" {
		// 注册表写入可能中断，此时需按已创建的完整程序命令行核对。
		if err := verifyNewSCMRegistration(plan); err != nil {
			return err
		}
	} else {
		state, err := queryRegistration(ctx, plan)
		if err != nil {
			return err
		}
		if !state.Stopped {
			return ErrServiceNotManaged
		}
	}
	commands, err := serviceApplyCommands(plan, ServiceApplyActionRemove)
	if err != nil {
		return err
	}
	for _, cmd := range commands {
		if _, err := serviceApplyCommand(ctx, cmd[0], cmd[1:]...); err != nil {
			return err
		}
	}
	return nil
}

func serviceApplyCommands(plan ServiceRegistrationPlan, action ServiceApplyAction) ([][]string, error) {
	if !validPlatformServiceScope(plan.Platform, plan.ServiceScope) {
		return nil, ErrServiceUnsupported
	}
	switch action {
	case ServiceApplyActionApply, ServiceApplyActionEnable, ServiceApplyActionDisable, ServiceApplyActionRemove:
	case ServiceApplyActionStart, ServiceApplyActionStop, ServiceApplyActionRestart:
		return nil, fmt.Errorf("%s 必须通过受管生命周期操作", action)
	default:
		return nil, fmt.Errorf("不支持的服务操作 %q", action)
	}
	switch plan.Platform {
	case "windows":
		return windowsServiceApplyCommands(plan, action), nil
	case "linux":
		return linuxServiceApplyCommands(plan, action), nil
	default:
		return nil, ErrServiceUnsupported
	}
}

func windowsServiceApplyCommands(plan ServiceRegistrationPlan, action ServiceApplyAction) [][]string {
	name := plan.ServiceName
	enable := []string{"sc.exe", "config", name, "start=", "auto"}
	switch action {
	case ServiceApplyActionApply:
		// REG_MULTI_SZ 的分隔符不能是嵌入 argv 的 NUL，使用 Windows 文件名不允许的字符。
		envKey := "HKLM\\SYSTEM\\CurrentControlSet\\Services\\" + name
		commands := [][]string{plan.SCMCommand, {"reg.exe", "ADD", envKey, "/v", "Environment", "/t", "REG_MULTI_SZ", "/s", "|", "/d", strings.Join(plan.Environment, "|"), "/f"}}
		if plan.AutoStart {
			commands = append(commands, enable)
		}
		return commands
	case ServiceApplyActionEnable:
		return [][]string{enable}
	case ServiceApplyActionDisable:
		return [][]string{{"sc.exe", "config", name, "start=", "demand"}}
	case ServiceApplyActionRemove:
		return [][]string{{"sc.exe", "delete", name}}
	}
	return nil
}

func linuxServiceApplyCommands(plan ServiceRegistrationPlan, action ServiceApplyAction) [][]string {
	name := plan.ServiceName + ".service"
	command := func(args ...string) []string {
		return append([]string{"systemctl"}, systemctlArgs(plan.ServiceScope, args...)...)
	}
	link := command("link", plan.unitPath())
	reload := command("daemon-reload")
	enable := command("enable", plan.unitPath())
	disable := command("disable", name)
	switch action {
	case ServiceApplyActionApply:
		commands := [][]string{link, reload}
		if plan.AutoStart {
			commands = append(commands, enable)
		}
		return commands
	case ServiceApplyActionEnable:
		return [][]string{enable}
	case ServiceApplyActionDisable:
		// disable 也会移除 link 建立的搜索路径链接，需恢复手动启动能力。
		return [][]string{disable, link, reload}
	case ServiceApplyActionRemove:
		return [][]string{disable, reload}
	}
	return nil
}
