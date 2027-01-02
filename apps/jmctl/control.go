package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"
)

type controlFlags struct {
	targetSelection
	json, dryRun, preview, yes, stdin, local bool
	accept                                   string
	expected                                 *fleetObservation
}

func runJmctlComponent(role string, args []string) error {
	if role == "cp" {
		role = "control-plane"
	}
	if len(args) == 0 {
		return fmt.Errorf("%w: 缺少组件动作", errUsage)
	}
	action, args := args[0], args[1:]
	switch action {
	case "upgrade", "update", "rollback":
		return runUpgrade(role, action, args)
	case "config":
		return runConfigAdmin(role, args)
	case "fix-tls":
		if role != "worker" {
			return errUsage
		}
		return runFixWorkerTLS(args)
	case "info", "users", "reset-password":
		if role != "control-plane" {
			return errUsage
		}
		return runPanelAdmin(action, args)
	case "install":
		mode := "worker"
		if role == "control-plane" {
			mode = "cp"
		}
		return runJmctlInstall(append([]string{mode}, args...))
	case "list", "status":
		if role != "worker" && action == "list" {
			return errUsage
		}
		return runOverview(role, args, false)
	case "logs":
		return runJmctlLogs(role, args)
	case "repair":
		return runRepair(role, args)
	case "apply", "enable", "disable", "start", "restart", "stop", "uninstall":
	case "enroll":
		if role != "worker" {
			return errUsage
		}
	case "open":
		if role != "control-plane" {
			return errUsage
		}
	default:
		return fmt.Errorf("%w: 不支持的组件操作，请查看 --help", errUsage)
	}
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var o controlFlags
	o.bind(fs)
	fs.BoolVar(&o.json, "json", false, "输出 JSON")
	if action == "apply" || action == "enable" || action == "disable" {
		fs.BoolVar(&o.dryRun, "dry-run", false, "预览")
	}
	if action == "uninstall" {
		fs.BoolVar(&o.yes, "yes", false, "确认保留数据卸载")
	}
	if action == "enroll" {
		fs.BoolVar(&o.local, "local", false, "读取本机面板的一次性授权")
		fs.BoolVar(&o.stdin, "token-stdin", false, "从标准输入读取一次性凭据")
	}
	if role == "worker" && (action == "stop" || action == "restart" || action == "uninstall") {
		fs.BoolVar(&o.preview, "preview", false, "只读检查")
		bindTargetValue(fs, "accept-impact", "确认影响", &o.accept)
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || o.preview && o.accept != "" || o.local && o.stdin {
		return fmt.Errorf("%w: 请核对 %s 选项", errUsage, action)
	}
	t, err := o.resolve(role)
	if err != nil {
		return err
	}
	if action == "open" {
		return openPanel(t, o.json)
	}
	if !o.preview && !o.dryRun {
		unlock, err := lockDeployment(t.Root)
		if err != nil {
			return err
		}
		defer unlock()
		current, err := (targetSelection{root: t.Root, worker: t.Worker, deployment: t.Manifest.DeploymentID}).resolve(t.Role)
		if err != nil {
			return err
		}
		if current.Manifest.Revision != t.Manifest.Revision {
			return fmt.Errorf("%w: 清单已改变，请重新核对", errRefused)
		}
		if !canRunComponentAction(current, action) {
			return fmt.Errorf("%w: 请先处理未完成的版本切换或恢复操作", errRefused)
		}
		t = current
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	var result any
	switch action {
	case "apply", "enable", "disable":
		if action == "enable" && role == "worker" && t.Component.InstallPhase == "pending-enrollment" {
			return fmt.Errorf("%w: 请先完成节点注册", errRefused)
		}
		result, err = ApplyManagedService(ctx, ServiceApplyRequest{Root: t.Root, Role: t.Role, Worker: t.Worker, Action: ServiceApplyAction(action), DryRun: o.dryRun})
	case "enroll":
		result, err = enrollWorker(ctx, t, o)
	case "uninstall":
		result, err = uninstallComponent(ctx, t, o)
	default:
		result, err = executeLifecycle(ctx, t, serviceAction(action), o)
	}
	if err != nil {
		return err
	}
	if o.json {
		return printJSONValue(map[string]any{"schemaVersion": 1, "target": t.Component.ServiceName, "operation": action, "result": result})
	}
	if o.preview || o.dryRun {
		return printJSONValue(result)
	}
	fmt.Printf("%s %s 已完成\n", t.Component.ServiceName, action)
	if progress, ok := result.(string); ok {
		fmt.Println(progress)
	}
	return nil
}

func canRunComponentAction(t componentTarget, action string) bool {
	m := t.Manifest
	if !m.hasPendingOperation() {
		return true
	}
	// 主机在切换节点期间重启时，原本手动启动的同机面板需要显式启动，
	// 否则节点无法重新建立隧道。恢复锁与安装待办仍优先，不能启动其他目标。
	return action == "start" && t.Role == "control-plane" && m.PendingInstall == nil &&
		m.PendingUpgrade != nil && m.PendingUpgrade.Role == "worker"
}

func panelAddress(t componentTarget) (string, error) {
	var cfg installCPConfig
	if err := readInstallConfig(t.Root, t.Component, &cfg); err != nil {
		return "", err
	}
	return panelURL(cfg)
}

func panelURL(cfg installCPConfig) (string, error) {
	host := cfg.Server.Host
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	if cfg.FirstRun != nil && cfg.Server.Deployment == "production" && cfg.Server.Port > 0 && cfg.Server.Port <= 65535 {
		ip := net.ParseIP(host)
		if ip != nil && ip.To4() != nil && ip.IsPrivate() {
			if a := net.ParseIP(cfg.FirstRun.Alias); a != nil && a.To4() != nil && a.IsGlobalUnicast() {
				host = a.String()
			}
			return "http://" + net.JoinHostPort(host, fmt.Sprint(cfg.Server.Port)), nil
		}
	}
	if (!net.ParseIP(host).IsLoopback() && host != "localhost") || cfg.Server.Port < 1 || cfg.Server.Port > 65535 {
		return "", errors.New("无法确定本机面板地址，请核对服务监听配置")
	}
	return "http://" + net.JoinHostPort(host, fmt.Sprint(cfg.Server.Port)), nil
}
func openPanel(t componentTarget, jsonOut bool) error {
	addr, err := panelAddress(t)
	if err != nil {
		return err
	}
	if jsonOut {
		return printJSONValue(map[string]string{"url": addr})
	}
	fmt.Println(addr)
	if !isInteractiveTerminal(os.Stdout) {
		return nil
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", addr)
	} else if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		cmd = exec.Command("xdg-open", addr)
	} else {
		return nil
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

type impactPreview struct {
	Fingerprint   string           `json:"fingerprint"`
	Interruptions []string         `json:"interruptions"`
	Blocked       []string         `json:"blocked"`
	Daemons       []daemonIdentity `json:"daemons"`
	nodeUUID      string
	generation    uint64
}

type componentRPC func(context.Context, componentTarget, int, uint64, string, any, any) (uint64, error)

// 预览必须取自当前服务。离线 impact 文件只能用于诊断。
func submitWorkerStop(ctx context.Context, t componentTarget, pid int, action serviceAction, o controlFlags, rpc componentRPC) (impactPreview, error) {
	var preview impactPreview
	if pid <= 0 {
		return preview, fmt.Errorf("%w: 无法核对 Worker 主进程", errRefused)
	}
	var status struct{ NodeUUID string }
	gen, err := rpc(ctx, t, pid, 0, "status", nil, &status)
	if err != nil || gen == 0 {
		return preview, fmt.Errorf("%w: 无法核实 Worker 运行代次: %v", errRefused, err)
	}
	if _, err = rpc(ctx, t, pid, gen, "preview_stop", nil, &preview); err != nil {
		return preview, fmt.Errorf("%w: 负载预览失败: %v", errRefused, err)
	}
	raw := preview.Fingerprint
	preview.Fingerprint = string(action) + "-" + raw
	preview.nodeUUID, preview.generation = status.NodeUUID, gen
	if action == serviceRestart && len(preview.Blocked) == 0 {
		if status.NodeUUID == "" || validateDaemonIdentities(preview.Daemons) != nil {
			return preview, fmt.Errorf("%w: 缺少原节点身份或应保活的守护实例清单，请核对节点版本", errRefused)
		}
	}
	if o.preview {
		return preview, nil
	}
	if len(preview.Blocked) > 0 {
		return preview, fmt.Errorf("%w: %s", errRefused, strings.Join(preview.Blocked, "，"))
	}
	if raw == "" {
		return preview, fmt.Errorf("%w: 负载信息不完整", errRefused)
	}
	if o.accept != "" && o.accept != preview.Fingerprint {
		return preview, fmt.Errorf("%w: 影响或目标已变化，请重新预览", errRefused)
	}

	if len(preview.Interruptions) > 0 && o.accept == "" {
		if o.json || !isInteractiveTerminal(os.Stdin) || !isInteractiveTerminal(os.Stdout) {
			return preview, fmt.Errorf("%w: 先用 --preview --json 核对影响，再通过 --accept-impact 确认", errRefused)
		}
		fmt.Printf("%s 将中断 %s\n输入 yes 确认，其他输入取消: ", t.Component.ServiceName, strings.Join(preview.Interruptions, "、"))
		var answer string
		if _, err = fmt.Fscanln(os.Stdin, &answer); err != nil || answer != "yes" {
			return preview, errContinue
		}
	}
	id := uuid.NewString()
	var ready struct {
		Prepared bool
		Ticket   string
	}
	_, err = rpc(ctx, t, pid, gen, "prepare_stop", map[string]any{"operationId": id, "fingerprint": raw, "acceptImpact": len(preview.Interruptions) > 0}, &ready)
	if err != nil || !ready.Prepared || ready.Ticket == "" {
		return preview, fmt.Errorf("%w: 停机准备未完成: %v", errRefused, err)
	}
	proof := map[string]string{"operationId": id, "ticket": ready.Ticket}
	if ctx.Err() != nil {
		cancelCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = rpc(cancelCtx, t, pid, gen, "cancel_stop", proof, nil)
		return preview, ctx.Err()
	}
	var outcome struct{ Submitted bool }
	_, err = rpc(ctx, t, pid, gen, "commit_stop", proof, &outcome)
	if err != nil || !outcome.Submitted {
		return preview, fmt.Errorf("%w: 停机未核实，请检查节点后再操作，禁止重复提交: %v", errPartial, err)
	}
	return preview, nil
}

func executeLifecycle(ctx context.Context, t componentTarget, action serviceAction, o controlFlags) (any, error) {
	if (action == serviceStart || action == serviceRestart) && !o.preview {
		if err := checkImportedOrigin(t.Root, t.Manifest); err != nil {
			return nil, err
		}
	}
	if err := verifyServiceAction(ctx, t.Root, t.Component, action); err != nil {
		return nil, err
	}
	unit := serviceTarget{Name: t.Role, Unit: t.Component.ServiceName, Scope: t.Component.ServiceScope, Managed: t.Component.Managed}
	st, err := queryManagedService(ctx, unit)
	if err != nil {
		return nil, err
	}
	// 不按服务名向已提交停机请求的 Worker 再次发出停止指令。
	if o.expected != nil {
		if err := o.expected.check(ctx, t, st); err != nil {
			return nil, err
		}
	}
	requireStopped := false
	var restarting *impactPreview
	if t.Role == "worker" {
		if action != serviceStart && st.Running {
			impact, err := submitWorkerStop(ctx, t, st.PID, action, o, callComponentIPC)
			if err != nil || o.preview {
				return impact, err
			}
			wait, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if err = waitServiceState(wait, unit, false); err != nil {
				return nil, fmt.Errorf("%w: 未确认旧 Worker 退出: %w", errPartial, err)
			}
			if action != serviceRestart {
				return impact, nil
			}
			restarting = &impact
			if err = verifyActivationTarget(ctx, t.Root, t.Component); err != nil {
				return nil, err
			}
			action, requireStopped = serviceStart, true
		} else if o.preview || action == serviceStop || action == "uninstall" {
			return st, nil
		} else if action == serviceRestart {
			if o.accept != "" {
				return nil, fmt.Errorf("%w: 节点已停止，原停机确认已失效", errRefused)
			}
			// 首次查询已停，只允许启动。禁止通用 restart 对刚自启的新代执行原生 stop。
			action, requireStopped = serviceStart, true
		}
		if t.Component.InstallPhase == "pending-enrollment" && !st.Running {
			return nil, fmt.Errorf("%w: 请先运行 worker enroll", errContinue)
		}
	}
	if action == "uninstall" {
		action = serviceStop
	}
	before := o.expected
	if requireStopped {
		before = &fleetObservation{}
	}
	result, err := manageObservedService(ctx, unit, action, 45*time.Second, before)
	if errors.Is(err, ErrServiceAlreadyRunning) || errors.Is(err, ErrServiceAlreadyStopped) {
		err = nil
	}
	if err == nil && action != serviceStop {
		state, e := waitReady(ctx, t, unit)
		if restarting != nil {
			if e != nil {
				return result, fmt.Errorf("%w: 重启后未核实节点及守护实例接管: %w", errPartial, e)
			}
			if e := restarting.verifyRestart(state); e != nil {
				return result, e
			}
		}
		if e != nil {
			return result, e
		}
		if t.Role == "worker" && !state.TunnelOnline {
			return result, fmt.Errorf("%w: 服务已启动，节点仍在等待隧道连接", errContinue)
		}
	}
	return result, err
}
