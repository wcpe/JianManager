package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// 生命周期错误用于让上层把目标不明、未托管、权限不足与普通执行失败区分开。
var (
	ErrServiceTargetUnknown  = errors.New("服务目标未知")
	ErrServiceNotManaged     = errors.New("服务未由 jmctl 托管")
	ErrServiceUnsupported    = errors.New("当前平台不支持服务管理")
	ErrServicePermission     = errors.New("没有服务管理权限")
	ErrServiceTimeout        = errors.New("服务操作超时")
	ErrServiceAlreadyStopped = errors.New("服务已经停止")
	ErrServiceAlreadyRunning = errors.New("服务已经运行")
)

type serviceAction string

const (
	serviceStart   serviceAction = "start"
	serviceStop    serviceAction = "stop"
	serviceRestart serviceAction = "restart"
)

// serviceTarget 是已通过部署清单和系统服务注册信息核对的目标。
// Unit 可以是 systemd unit 名，也可以是 Windows SCM service name。
type serviceTarget struct {
	Name    string
	Unit    string
	Scope   string
	Managed bool
}

// 旧系统服务的组件没有单独记录范围。未知范围不能回退到系统管理器。
func validPlatformServiceScope(platform, scope string) bool {
	return scope == "" || scope == "system" || (platform == "linux" && scope == "user")
}

func systemctlArgs(scope string, args ...string) []string {
	if scope == "user" {
		return append([]string{"--user"}, args...)
	}
	return args
}

type serviceOperationResult struct {
	Action  serviceAction `json:"action"`
	Target  string        `json:"target"`
	Before  serviceStatus `json:"before"`
	After   serviceStatus `json:"after"`
	Changed bool          `json:"changed"`
}

// lifecycleCommand 由测试替换，生产实现只执行本机系统服务命令。
var lifecycleCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// manageService 对已登记且归属已核验的目标执行一次服务操作。
// 不接受未托管目标，也不按进程名补发服务变更。
func manageService(ctx context.Context, target serviceTarget, action serviceAction, timeout time.Duration) (serviceOperationResult, error) {
	return manageObservedService(ctx, target, action, timeout, nil)
}

func manageObservedService(ctx context.Context, target serviceTarget, action serviceAction, timeout time.Duration, expected *fleetObservation) (serviceOperationResult, error) {
	if strings.TrimSpace(target.Name) == "" || strings.TrimSpace(target.Unit) == "" {
		return serviceOperationResult{}, fmt.Errorf("%w: 缺少名称或服务标识", ErrServiceTargetUnknown)
	}
	if !target.Managed {
		return serviceOperationResult{}, fmt.Errorf("%w: %s", ErrServiceNotManaged, target.Name)
	}
	if action != serviceStart && action != serviceStop && action != serviceRestart {
		return serviceOperationResult{}, fmt.Errorf("不支持的服务操作 %q", action)
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	before, err := queryManagedService(ctx, target)
	if err != nil {
		return serviceOperationResult{}, err
	}
	result := serviceOperationResult{Action: action, Target: target.Name, Before: before}
	if expected != nil && !expected.matches(before) {
		return result, fmt.Errorf("%w: 服务进程已变化，请重新预览", errRefused)
	}
	if action == serviceStart && before.Running {
		result.After = before
		return result, ErrServiceAlreadyRunning
	}
	if action == serviceStop && !before.Running {
		result.After = before
		return result, ErrServiceAlreadyStopped
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stopping := action == serviceStop || action == serviceRestart && before.Running
	if stopping {
		if err := issueServiceCommand(ctx, target, serviceStop); err != nil {
			// 调用方退出或总线断连不代表服务管理器未收到停机指令。只有明确拒绝或命令未启动才可取消。
			var startErr *exec.Error
			if errors.Is(err, ErrServicePermission) || errors.Is(err, ErrServiceUnsupported) || errors.As(err, &startErr) {
				return result, err
			}
			return result, errors.Join(errPartial, ctx.Err(), err)
		}
		if err := waitServiceState(ctx, target, false); err != nil {
			return result, errors.Join(errPartial, err)
		}
	}
	if action != serviceStop {
		if err := issueServiceCommand(ctx, target, serviceStart); err != nil {
			return result, err
		}
		if err := waitServiceState(ctx, target, true); err != nil {
			return result, err
		}
	}
	after, err := queryManagedService(ctx, target)
	if err != nil {
		if stopping {
			return result, errors.Join(errPartial, err)
		}
		return result, err
	}
	if after.Running != (action != serviceStop) {
		return result, fmt.Errorf("%w: 服务状态在操作后再次变化", errPartial)
	}
	result.After = after
	result.Changed = action == serviceRestart || before.Running != after.Running
	return result, nil
}

func issueServiceCommand(ctx context.Context, target serviceTarget, action serviceAction) error {
	if !validPlatformServiceScope(runtime.GOOS, target.Scope) {
		return ErrServiceUnsupported
	}
	var name string
	var args []string
	switch runtime.GOOS {
	case "linux":
		name, args = "systemctl", systemctlArgs(target.Scope, string(action), target.Unit)
	case "windows":
		name, args = "sc.exe", []string{string(action), target.Unit}
	default:
		return ErrServiceUnsupported
	}
	out, err := lifecycleCommand(ctx, name, args...)
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "access is denied") || strings.Contains(lower, "permission denied") || strings.Contains(lower, "拒绝访问") {
		return fmt.Errorf("%w: %s", ErrServicePermission, msg)
	}
	if msg == "" {
		return fmt.Errorf("服务操作 %s %s 失败: %w", action, target.Unit, err)
	}
	return fmt.Errorf("服务操作 %s %s 失败: %s: %w", action, target.Unit, msg, err)
}

func queryManagedService(ctx context.Context, target serviceTarget) (serviceStatus, error) {
	if !validPlatformServiceScope(runtime.GOOS, target.Scope) {
		return serviceStatus{}, ErrServiceUnsupported
	}
	if strings.TrimSpace(target.Name) == "" || strings.TrimSpace(target.Unit) == "" {
		return serviceStatus{}, fmt.Errorf("%w: 缺少名称或服务标识", ErrServiceTargetUnknown)
	}
	switch runtime.GOOS {
	case "linux":
		out, err := lifecycleCommand(ctx, "systemctl", systemctlArgs(target.Scope, "show", target.Unit, "--property=ActiveState,MainPID,ActiveEnterTimestamp,LoadState", "--no-pager")...)
		if err != nil {
			return serviceStatus{}, fmt.Errorf("查询 systemd 服务 %s 失败: %w", target.Unit, err)
		}
		props := parseServiceProperties(string(out))
		if props["LoadState"] != "loaded" {
			return serviceStatus{}, fmt.Errorf("%w: systemd unit %s 未加载", ErrServiceTargetUnknown, target.Unit)
		}
		switch props["ActiveState"] {
		case "active", "inactive", "failed":
		default:
			return serviceStatus{}, errors.New("systemd 服务状态过渡中或未知")
		}
		st := serviceStatus{Name: target.Name, Unit: target.Unit, Source: "systemd", Running: props["ActiveState"] == "active"}
		if pid, e := strconv.Atoi(props["MainPID"]); e == nil && pid > 0 {
			st.PID = pid
		}
		if !st.Running {
			st.Note = "unit 已安装，当前状态 " + props["ActiveState"]
		} else if props["ActiveEnterTimestamp"] != "" {
			st.Uptime = humanizeSince(props["ActiveEnterTimestamp"])
		}
		return st, nil
	case "windows":
		out, err := lifecycleCommand(ctx, "sc.exe", "queryex", target.Unit)
		if err != nil {
			msg := strings.ToLower(string(out))
			if strings.Contains(msg, "1060") || strings.Contains(msg, "does not exist") || strings.Contains(msg, "不存在") {
				return serviceStatus{}, fmt.Errorf("%w: SCM 服务 %s 不存在", ErrServiceTargetUnknown, target.Unit)
			}
			return serviceStatus{}, fmt.Errorf("查询 Windows 服务 %s 失败: %w", target.Unit, err)
		}
		return parseSCMStatus(target, string(out))
	default:
		return serviceStatus{}, ErrServiceUnsupported
	}
}

func waitServiceState(ctx context.Context, target serviceTarget, running bool) error {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		st, err := queryManagedService(ctx, target)
		if err == nil && st.Running == running {
			return nil
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("%w: %s 期望 running=%t", ErrServiceTimeout, target.Name, running)
			}
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func parseServiceProperties(out string) map[string]string {
	props := make(map[string]string)
	for _, line := range strings.Split(out, string(rune(10))) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			props[key] = strings.TrimSpace(value)
		}
	}
	return props
}

func findManifestServiceComponent(manifest *jmctlManifest, role, worker string) (jmctlManifestComponent, bool) {
	if manifest == nil {
		return jmctlManifestComponent{}, false
	}
	for _, component := range manifest.Components {
		if component.Role != role {
			continue
		}
		if role == "worker" && component.NodeName != worker {
			continue
		}
		return component, true
	}
	return jmctlManifestComponent{}, false
}

func defaultManagedServiceName(manifest jmctlManifest, component jmctlManifestComponent) string {
	if component.Role == "control-plane" {
		return "jianmanager-cp"
	}
	if component.Role == "worker" {
		if component.NodeName == "" {
			return "jianmanager-worker"
		}
		return "jianmanager-worker-" + component.NodeName
	}
	return ""
}

func parseSCMStatus(target serviceTarget, raw string) (serviceStatus, error) {
	st := serviceStatus{Name: target.Name, Unit: target.Unit, Source: "scm"}
	known := false
	for _, line := range strings.Split(raw, "\n") {
		key, v, ok := strings.Cut(line, ":")
		fields := strings.Fields(v)
		if !ok || len(fields) == 0 {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(key)) {
		case "PID":
			st.PID, _ = strconv.Atoi(fields[0])
		case "STATE", "状态":
			switch fields[0] {
			case "1":
				known = true
			case "4":
				known = true
				st.Running = true
			}
		}
	}
	if !known {
		return serviceStatus{}, errors.New("SCM 服务状态过渡中或未知")
	}
	return st, nil
}
