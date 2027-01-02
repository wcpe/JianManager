package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"runtime"
	"strings"
)

type installCLIArgs struct {
	mode           InstallMode
	source         string
	destination    string
	worker         string
	apply          bool
	options        InstallOptions
	json           bool
	tls            TLSInstallOptions
	baseURL        string
	version        string
	online         bool
	explicitOnline bool
	resumeID       string
}

func parseInstallCLIArgs(args []string) (installCLIArgs, error) {
	out := installCLIArgs{mode: InstallAll}

	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		out.mode = InstallMode(args[0])
		args = args[1:]
	}
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindTargetValue(fs, "dir", "dir", &out.destination)
	bindTargetValue(fs, "destination", "destination", &out.destination)
	bindTargetValue(fs, "source", "source", &out.source)
	bindTargetValue(fs, "worker", "worker", &out.worker)
	bindTargetValue(fs, "name", "name", &out.worker)
	bindTargetValue(fs, "cp", "cp", &out.tls.ControlPlane)
	bindTargetValue(fs, "version", "version", &out.version)
	bindTargetValue(fs, "base-url", "base-url", &out.baseURL)
	bindTargetValue(fs, "resume-id", "续办操作标识", &out.resumeID)
	bindTargetValue(fs, "grpc-tls-cert-file", "grpc-tls-cert-file", &out.tls.CertFile)
	bindTargetValue(fs, "grpc-tls-key-file", "grpc-tls-key-file", &out.tls.KeyFile)
	bindTargetValue(fs, "grpc-tls-ca-file", "grpc-tls-ca-file", &out.tls.CAFile)
	bindTargetValue(fs, "grpc-tls-server-name", "grpc-tls-server-name", &out.tls.ServerName)
	bindTargetValue(fs, "mcbot", "mcbot", &out.options.MCBot)
	fs.BoolVar(&out.online, "online", false, "online")
	fs.BoolVar(&out.apply, "apply", false, "apply")
	fs.BoolVar(&out.json, "json", false, "json")
	fs.BoolVar(&out.options.NoAutostart, "no-autostart", false, "no-autostart")
	fs.BoolVar(&out.tls.Enabled, "grpc-tls", false, "grpc-tls")
	fs.IntVar(&out.options.WSPort, "ws-port", 0, "ws-port")
	fs.IntVar(&out.options.HTTPPort, "http-port", 0, "http-port")
	bindTargetValue(fs, "grpc-bind", "gRPC 监听 IP", &out.options.GRPCBind)
	fs.IntVar(&out.options.GRPCPort, "grpc-port", 0, "grpc-port")
	guided := bindGuidedFlags(fs)
	scope := fs.String("scope", "", "服务范围")
	if err := fs.Parse(args); err != nil {
		return out, err
	}
	if fs.NArg() != 0 || (out.mode != InstallAll && out.mode != InstallWorker && out.mode != InstallCP) {
		return out, errors.New("请指定一种安装模式 all、cp 或 worker")
	}
	if *scope != "" && *scope != "system" && (*scope != "user" || runtime.GOOS != "linux") {
		return out, errors.New("服务范围应为 system 或 Linux 下的 user")
	}
	out.options.Scope = *scope
	if out.options.GRPCBind != "" && (net.ParseIP(out.options.GRPCBind) == nil || out.mode == InstallWorker) {
		return out, errors.New("--grpc-bind 仅可指定面板监听 IP")
	}
	if out.destination == "" {
		root, err := defaultInstallRoot()
		if err != nil {
			return out, err
		}
		out.destination = root
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "online" {
			out.explicitOnline = true
		}
	})
	if out.explicitOnline && !out.online && !hasEmbeddedSource() && out.source == "" {
		return out, errors.New("已禁用在线取件，请用 --source 指定本地制品或使用 full 安装器")
	}
	remote := out.online || out.version != "" || out.baseURL != ""
	if out.source != "" && remote {
		return out, errors.New("--source 与在线取件参数互斥")
	}
	if hasEmbeddedSource() && (out.source != "" || remote) {
		return out, errors.New("full 安装器仅使用内置制品")
	}
	out.online = !hasEmbeddedSource() && out.source == ""
	if out.mode == InstallCP && (out.worker != "" || out.tls.ControlPlane != "" || out.options.MCBot != "" || out.options.WSPort != 0) {
		return out, errors.New("仅安装面板时不能指定节点选项")
	}
	if out.mode == InstallWorker && (out.options.HTTPPort != 0 || out.options.GRPCPort != 0 || out.tls.CertFile != "" || out.tls.KeyFile != "") {
		return out, errors.New("仅安装节点时不能指定面板监听配置或服务端密钥")
	}
	if out.worker == "" {
		out.worker = "default"
	}
	if !validWorkerName(out.worker) {
		return out, errors.New("Worker 名称无效")
	}
	for _, port := range []int{out.options.HTTPPort, out.options.GRPCPort, out.options.WSPort} {
		if port < 0 || port > 65535 {
			return out, errors.New("端口超出范围")
		}
	}
	t := &out.tls
	t.Enabled = t.Enabled || t.CAFile != "" || t.CertFile != "" || t.KeyFile != "" || t.ServerName != ""
	if t.ControlPlane != "" {
		host, _, err := net.SplitHostPort(t.ControlPlane)
		if err != nil || host == "" {
			return out, errors.New("--cp 需要 host:port")
		}
		if !t.Enabled && !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
			return out, errors.New("非回环面板连接需要 --grpc-tls")
		}
	}
	out.options.TLS = out.tls
	if err := guided.apply(&out); err != nil {
		return out, err
	}
	return out, nil
}

func runJmctlInstall(args []string) error {
	o, err := parseInstallCLIArgs(args)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if _, err = ValidateTLSInstall(o.tls, o.mode != InstallWorker); err != nil {
		return fmt.Errorf("TLS 安装预检失败: %w", err)
	}
	root, err := expandInstallRoot(o.destination)
	if err != nil {
		return err
	}
	if o.mode != InstallWorker {
		if err := validatePanelRoot(root); err != nil {
			return err
		}
	}
	lease, err := acquireDeploymentLease(root, "install")
	if err != nil {
		return err
	}
	defer lease.release()
	m, err := loadJmctlManifest(root)
	if err != nil && !errors.Is(err, errJmctlManifestNotFound) {
		return fmt.Errorf("%w: %v", errRefused, err)
	}
	if m == nil && o.options.Scope == "" {
		o.options.Scope = defaultServiceScope()
	}
	if o.options.Guided != nil && m == nil {
		if err = checkGuidedPorts(o.options); err != nil {
			return err
		}
	}
	if m != nil && m.PendingUpgrade != nil {
		return fmt.Errorf("%w: 升级未完成，请先核对版本和服务", errRefused)
	}
	if o.resumeID != "" && (m == nil || m.PendingInstall == nil || m.LastOperation == nil || m.LastOperation.ID != o.resumeID) {
		return fmt.Errorf("%w: 待办安装已变化，请刷新菜单", errRefused)
	}
	kind := "local"
	if o.online {
		kind = "online"
	} else if hasEmbeddedSource() {
		kind = "offline"
	}
	if _, err := pendingInstallVersion(m, kind, o.mode, o.worker, o.version); err != nil {
		return err
	}
	if ref, ok := installReference(m, o); ok && o.online {
		if ref.SourceType != "online" && !o.explicitOnline {
			return fmt.Errorf("%w: 原安装为离线来源，请提供原离线包或 --source", errContinue)
		}
		if o.version == "" {
			o.version = ref.Version
		}
	}
	var result InstallResult
	if o.online {
		result, err = InstallFromRelease(context.Background(), OnlineInstallRequest{
			lease:   lease,
			BaseURL: o.baseURL, Version: o.version, Destination: root, Mode: o.mode, WorkerName: o.worker, Options: o.options,
		})
	} else {
		if hasEmbeddedSource() {
			dir, cleanup, extractErr := prepareEmbeddedSource(o.mode)
			if extractErr != nil {
				return extractErr
			}
			defer cleanup()
			o.source = dir
		}
		result, err = InstallFromSource(InstallRequest{lease: lease, Source: o.source, Destination: root, Mode: o.mode, WorkerName: o.worker, Options: o.options, SourceType: kind})
	}
	if err != nil {
		return err
	}

	rememberDeployment(result.Root)
	pathErr := configureInstalledPath(result.Root)
	if pathErr == nil {
		result.PathConfigured = true
	}
	next := "程序与配置已就位，可使用 cp apply 或 worker apply 注册服务，指定 --dir " + quoteInstallRoot(root)
	var nextArgs []string
	if o.apply {
		if err = lease.materialized(root); err != nil {
			return fmt.Errorf("%w: 服务登记前无法复核安装根: %w", errPartial, err)
		}
		next, nextArgs, err = applyInstalledInstallation(root, o.mode, o.worker)
		if err != nil {
			if pathErr != nil {
				return fmt.Errorf("%w: 文件已安装，但 PATH 未更新且服务阶段未完成。PATH: %v。服务: %w", errPartial, pathErr, err)
			}
			return fmt.Errorf("%w: 文件已安装，服务阶段未完成，可原位续办。%w", errPartial, err)
		}
	}
	if pathErr != nil {
		serviceStatus := "未请求服务登记"
		if o.apply {
			serviceStatus = "服务已完成"
		}
		return fmt.Errorf("%w: 文件已安装，%s，但当前用户 PATH 未更新: %v。请在其他安装操作结束后重试，或手动将安装目录加入 PATH", errPartial, serviceStatus, pathErr)
	}
	if o.json {
		return printJSONValue(struct {
			InstallResult
			Schema    int      `json:"schemaVersion"`
			Operation string   `json:"operation"`
			Next      string   `json:"nextAction"`
			NextArgs  []string `json:"nextArgs,omitempty"`
		}{result, 1, "install", next, nextArgs})
	}
	fmt.Printf("安装目录 %s\n版本 %s\n%s\n", result.Root, result.Version, next)
	return nil
}

func quoteInstallRoot(root string) string {
	escape := "'\\''"
	if runtime.GOOS == "windows" {
		escape = "''" // PowerShell 单引号字符串
	}
	return "'" + strings.ReplaceAll(root, "'", escape) + "'"
}

func enrollmentInstruction(root, name string) (string, []string) {
	return "节点待注册，请在面板签发一次性凭据后运行 jmctl worker enroll --dir " + quoteInstallRoot(root) + " --name " + name,
		[]string{"worker", "enroll", "--dir", root, "--name", name}
}

func applyInstallation(root string, mode InstallMode, worker string) (string, []string, error) {
	var nextArgs []string
	ctx := context.Background()
	var next []string
	var guided *localFirstRun
	for _, role := range []string{"control-plane", "worker"} {
		if role == "control-plane" && mode == InstallWorker || role == "worker" && mode == InstallCP {
			continue
		}
		name := ""
		if role == "worker" {
			name = worker
		}
		t, err := (targetSelection{root: root, worker: name}).resolve(role)
		if err != nil {
			return "", nil, err
		}
		if _, err = ApplyManagedService(ctx, ServiceApplyRequest{Root: root, Role: role, Worker: name, Action: ServiceApplyActionApply}); err != nil {
			return "", nil, err
		}
		if role == "control-plane" {
			if _, err = executeLifecycle(ctx, t, serviceStart, controlFlags{}); err != nil {
				return "", nil, err
			}
			addr, err := panelAddress(t)
			if err != nil {
				return "", nil, err
			}
			var cp installCPConfig
			if err := readInstallConfig(root, t.Component, &cp); err != nil {
				return "", nil, err
			}
			guided = cp.FirstRun
			if guided != nil {
				addr += "/setup"
			}
			next = append(next, "面板 "+addr+"，请在浏览器完成管理员初始化或登录")
		} else if t.Component.InstallPhase == "pending-enrollment" {
			msg, args := enrollmentInstruction(root, name)
			if guided != nil && guided.Worker == name {
				msg = "在网页授权本机节点后，进入安装目录运行 " + localCLI() + " worker enroll --local --name " + name
				args = append(args, "--local")
			}
			next, nextArgs = append(next, msg), args
		} else {
			next = append(next, "已保留原有节点身份，可用 worker status 核对连接状态")
		}
	}
	return strings.Join(next, "\n"), nextArgs, nil
}

var applyInstalledInstallation = applyInstallation
