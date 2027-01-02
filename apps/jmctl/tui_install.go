package main

import (
	"fmt"
	"net"
	"runtime"
	"strconv"
	"strings"

	"github.com/wcpe/JianManager/internal/version"
)

// install 用和命令行相同的安装入口。即使服务注册失败也重新发现目标目录，
// 让用户能看到已经登记的步骤并继续办理，不自动重试注册。
func (ui *jmctlTUI) install(existing *jmctlDeploymentCandidate, restore *jmctlDiscoveredComponent) string {
	if existing != nil && existing.CanManage() && existing.Manifest != nil && existing.Manifest.PendingInstall != nil {
		ui.resumeInstall(*existing)
		return existing.Root
	}
	source := "在线下载 · 官方 HTTPS 发行源 · " + version.Version
	if ui.embedded {
		source = "随附 full 离线包 · " + version.Version
	} else if existing != nil {
		source = "在线下载 · 按原部署版本取件"
	}
	var args []string
	options := []string{source}
	if !ui.embedded {
		options = append(options, "指定本地制品目录")
	}
	if existing == nil && !ui.fresh {
		options = append(options, "打开或诊断已有部署")
	}
	n := 0
	if ui.fresh && ui.embedded {
		fmt.Fprintln(ui.out, "安装向导  1 / 4   "+source)
	} else {
		n = ui.choose("安装向导  1 / 4   选择来源", "取消", options...)
	}
	switch {
	case n < 0:
		return ""
	case !ui.fresh && existing == nil && n == len(options)-1:
		return ui.read("部署目录", "")
	case n == 1:
		source = ui.read("包含 manifest.json 的目录", "")
		if source == "" {
			return ""
		}
		args = append(args, "--source", source)
	}
	var root, mode, name string
	guided := false
	if existing == nil {
		modes := []string{"all", "cp", "worker"}
		items := []string{"完整安装 · 面板与本机节点", "仅安装面板", "仅安装节点"}
		if supportsGuided() {
			items = append(items, "Web 引导安装 · 同机正式面板与节点，自动 TLS")
		}
		n := len(modes)
		if ui.fresh && len(items) > len(modes) {
			fmt.Fprintln(ui.out, "安装向导  2 / 4   "+items[n])
		} else {
			n = ui.choose("安装向导  2 / 4   选择组件", "取消", items...)
		}
		if n < 0 {
			return ""
		}
		if n == len(modes) {
			guided = true
			mode = "all"
		} else {
			mode = modes[n]
		}
		fallback, err := defaultInstallRoot()
		if err != nil {
			fmt.Fprintln(ui.out, "无法确定默认安装目录，请指定路径。", err)
			fallback = ""
		}
		dir := ui.packRoot
		if dir == "" {
			dir = ui.read("安装目录（回车使用默认目录，输入其他路径可更改，0 取消）", fallback)
		}
		if dir == "" || dir == "0" {
			return ""
		}
		abs, err := expandInstallRoot(dir)
		if err != nil {
			fmt.Fprintln(ui.out, err)
			return ""
		}
		root = abs
		if result := ui.discover([]string{root}); len(result.Candidates) > 0 {
			if c, err := selectJmctlCandidate(result, root); err == nil && c.CanManage() && c.Manifest != nil && c.Manifest.PendingInstall != nil {
				ui.resumeInstall(c)
				return root
			}
			fmt.Fprintln(ui.out, "目录中已有部署，请先核对状态。新装需选择空目录。")
			return root
		}
	} else {
		root, mode = existing.Root, "worker"
		if restore != nil {
			name = restore.NodeName
			if restore.Role == "control-plane" {
				mode = "cp"
			}
			fmt.Fprintln(ui.out, "同版恢复，保留原配置、开机策略和数据 ·", restore.Version, mode, name)
		} else {
			options := []string{"添加节点"}
			hasCP := false
			for _, c := range existing.Components {
				hasCP = hasCP || c.Role == "control-plane"
			}
			if !hasCP {
				options = append(options, "添加面板")
			}
			switch ui.choose("添加组件 · "+root, "取消", options...) {
			case -1:
				return ""
			case 1:
				mode = "cp"
			}
		}
	}
	args = append([]string{mode, "--dir", root}, args...)
	if restore == nil {
		if mode != "cp" {
			name = ui.read("本机节点标识（小写字母、数字或短横线）", "default")
			if !validWorkerName(name) {
				fmt.Fprintln(ui.out, "本机节点标识无效。")
				return ""
			}
			if existing != nil {
				for _, c := range existing.Components {
					if c.Role == "worker" && strings.EqualFold(name, c.NodeName) {
						fmt.Fprintln(ui.out, "本机标识已有登记。请在管理菜单选择对应节点，或使用新的标识。")
						return ""
					}
				}
			}
		}
		var flags []string
		if guided {
			flags = ui.guidedNetwork()
		} else {
			flags = ui.network(mode, existing)
		}
		if flags == nil {
			return ""
		}
		args = append(args, flags...)
		if mode != "cp" && !guided {
			if bot := ui.read("本地 mcbot 程序路径（留空跳过）", ""); bot != "" {
				args = append(args, "--mcbot", bot)
			}
		}
	}
	if name != "" {
		args = append(args, "--name", name)
	}
	if ui.err != nil {
		return ""
	}
	opts, err := parseInstallCLIArgs(args)
	if err != nil {
		fmt.Fprintln(ui.out, "请核对安装参数 ·", err)
		return root
	}
	scope := defaultServiceScope()
	if existing != nil && existing.Manifest != nil {
		if existing.Manifest.ServiceScope != "" {
			scope = existing.Manifest.ServiceScope
		}
		if ref, ok := installReference(existing.Manifest, opts); ok && !ui.embedded && opts.online && ref.Version != "" {
			source = "在线下载 · 官方 HTTPS 发行源 · " + ref.Version
			if ref.SourceType != "online" {
				args = append(args, "--online")
			}
		}
	}
	fmt.Fprintf(ui.out, "\n安装向导  3 / 4   核对安装\n  来源  %s\n  安装根  %s\n  服务  %s\n", source, root, tuiServiceAccount(scope))
	if guided {
		g := opts.options.Guided
		fmt.Fprintf(ui.out, "  同机引导  HTTP %s:%d，允许来源 %s\n", g.Bind, opts.options.HTTPPort, effectiveSources(g))
		if g.Alias != "" {
			fmt.Fprintln(ui.out, "  额外入口", g.Alias, "沿用相同来源限制")
		}
		fmt.Fprintln(ui.out, "  节点", name, "· 自动配置本机 TLS，注册服务后启动面板，节点等待网页授权")
		if g.MirrorRepo != "" {
			fmt.Fprintln(ui.out, "  本地镜像", g.MirrorRepo, "· main，绑定仍需在网页确认")
		}
	} else if restore == nil {
		if mode != "worker" {
			bind := opts.options.GRPCBind
			if bind == "" {
				bind = "所有网卡"
			}
			fmt.Fprintf(ui.out, "  面板  HTTP 127.0.0.1:%d，gRPC 端口 %d 监听 %s，注册服务后启动\n", opts.options.HTTPPort, opts.options.GRPCPort, bind)
		}
		if mode != "cp" {
			ws := "自动选择"
			if opts.options.WSPort != 0 {
				ws = strconv.Itoa(opts.options.WSPort)
			}
			fmt.Fprintf(ui.out, "  节点  %s → %s · 本机 WS 端口 %s · 注册后启动\n", name, opts.tls.ControlPlane, ws)
			if opts.options.MCBot != "" {
				fmt.Fprintln(ui.out, "  机器人程序 ", opts.options.MCBot)
			}
		}
		if opts.tls.Enabled {
			fmt.Fprintln(ui.out, "  gRPC TLS  启用", opts.tls.ServerName)
		} else {
			fmt.Fprintln(ui.out, "  gRPC TLS  未启用")
		}
	}
	apply := true
	if restore != nil {
		if !ui.confirm("确认同版恢复并注册服务？") {
			return ""
		}
	} else {
		const confirmInstall = "确认安装（y 注册并启用自启，m 注册并关闭自启，f 仅安装文件，回车取消）"
		prompt := confirmInstall
		if runtime.GOOS == "linux" && existing == nil {
			prompt += "，输入 s 切换服务范围"
		}
		choice := strings.ToLower(ui.read(prompt, ""))
		if choice == "s" && runtime.GOOS == "linux" && existing == nil {
			if scope == "user" {
				scope = "system"
			} else {
				scope = "user"
			}
			args = append(args, "--scope", scope)
			fmt.Fprintln(ui.out, "  服务 ", tuiServiceAccount(scope))
			choice = strings.ToLower(ui.read(confirmInstall, ""))
		}
		switch choice {
		case "y":
		case "m":
			args = append(args, "--no-autostart")
		case "f":
			apply = false
		default:
			return ""
		}
	}
	fmt.Fprintln(ui.out, "\n安装向导  4 / 4   安装与接入")
	if apply {
		args = append(args, "--apply")
	}
	if ui.execute("install", args...) {
		if !apply {
			fmt.Fprintln(ui.out, "仅安装了文件。请在组件菜单注册服务，再启动面板或接入节点。")
			return root
		}
		if guided {
			return root
		}
		if mode != "worker" {
			fmt.Fprintln(ui.out, "请从「管理面板」打开本机面板，在浏览器中创建管理员或登录。")
		}
		if mode != "cp" && restore == nil {
			fmt.Fprintln(ui.out, "请从「管理节点」接入本机节点。也可稍后从安装目录重新打开 jmctl 继续。")
		}
	}
	return root
}

// 只从登记的类型化字段生成参数。绝不把清单中的任意字符串解释为命令或自动授权注册服务。
func (ui *jmctlTUI) resumeInstall(c jmctlDeploymentCandidate) {
	m := c.Manifest
	check := *m
	if !ui.report(resetPendingPlan(&check)) {
		return
	}
	op, in := m.LastOperation, m.PendingInstall.Input
	fmt.Fprintf(ui.out, "\n续办安装 · %s · %s · %s\n安装根  %s\n", op.Version, op.SourceType, op.Phase, c.Root)
	if in == nil {
		fmt.Fprintln(ui.out, "此待办没有记录向导选项，请使用上次的 install 参数、目录和同版制品续办。")
		return
	}
	o := in.Options
	fmt.Fprintf(ui.out, "组件  %s  节点  %s  服务  %s\n", in.Mode, in.Worker, tuiServiceAccount(m.ServiceScope))
	if op.SourceType == "offline" && !ui.embedded {
		fmt.Fprintln(ui.out, "请用原版本的 full 离线安装器重新打开此部署。")
		return
	}
	if op.SourceType != "offline" && ui.embedded {
		fmt.Fprintln(ui.out, "请用轻量安装器按原来源续办。")
		return
	}
	args := []string{string(in.Mode), "--dir", c.Root, "--resume-id", op.ID, "--scope", m.ServiceScope}
	add := func(flag, value string) {
		if value != "" {
			args = append(args, flag, value)
		}
	}
	switch op.SourceType {
	case "local":
		src := ui.read("原本地制品目录（0 取消）", in.LocalSource)
		if src == "" || src == "0" {
			return
		}
		add("--source", src)
	case "online":
		add("--version", op.Version)
	case "offline":
	default:
		fmt.Fprintln(ui.out, "安装来源无效，请先诊断。")
		return
	}
	if in.Mode != InstallCP {
		add("--name", in.Worker)
	}
	if g := o.Guided; g != nil {
		args = append(args, "--guided")
		add("--web-bind", g.Bind)
		add("--web-allow", g.Allow)
		add("--web-alias", g.Alias)
		add("--mirror-dir", g.MirrorDir)
		add("--mirror-repo", g.MirrorRepo)
		add("--test-key-file", g.PublicKeyFile)
		add("--log-package", g.LogPackage)
		add("--log-port", strconv.Itoa(g.LogPort))
	}
	add("--grpc-bind", o.GRPCBind)
	add("--cp", o.TLS.ControlPlane)
	add("--grpc-tls-cert-file", o.TLS.CertFile)
	add("--grpc-tls-key-file", o.TLS.KeyFile)
	add("--grpc-tls-ca-file", o.TLS.CAFile)
	add("--grpc-tls-server-name", o.TLS.ServerName)
	add("--mcbot", o.MCBot)
	if o.TLS.Enabled {
		args = append(args, "--grpc-tls")
	}
	if o.NoAutostart {
		args = append(args, "--no-autostart")
	}
	if o.HTTPPort != 0 {
		add("--http-port", strconv.Itoa(o.HTTPPort))
	}
	if o.GRPCPort != 0 {
		add("--grpc-port", strconv.Itoa(o.GRPCPort))
	}
	if o.WSPort != 0 {
		add("--ws-port", strconv.Itoa(o.WSPort))
	}
	if _, err := parseInstallCLIArgs(args); !ui.report(err) {
		return
	}
	fmt.Fprintf(ui.out, "原参数  %s\n", strings.Join(args, " "))
	switch strings.ToLower(ui.read("确认续办（f 仅完成文件安装，y 继续注册服务，回车取消）", "")) {
	case "y":
		args = append(args, "--apply")
	case "f":
	default:
		return
	}
	ui.execute("install", args...)
}

func tuiServiceAccount(scope string) string {
	if runtime.GOOS == "windows" {
		return "Windows SCM · LocalSystem（注册需要管理员权限，无权限时可选 f 仅安装文件）"
	}
	if scope == "user" {
		return "systemd --user · 当前用户"
	}
	return "systemd · root（注册需要管理员权限）"
}

func tuiPanelEndpoint(bind, port string) string {
	switch bind {
	case "", "0.0.0.0":
		bind = "127.0.0.1"
	case "::":
		bind = "::1"
	}
	return net.JoinHostPort(bind, port)
}

func (ui *jmctlTUI) network(mode string, existing *jmctlDeploymentCandidate) []string {
	var args []string
	endpoint := "127.0.0.1:9100"
	localTLS := false
	if mode != "worker" {
		http := ui.read("面板 HTTP 端口（仅 127.0.0.1）", "8080")
		grpc := ui.read("面板 gRPC 端口或 IP:端口（默认所有网卡，不修改防火墙）", "9100")
		var bind string
		if ip, port, err := net.SplitHostPort(grpc); err == nil {
			bind, grpc = ip, port
			args = append(args, "--grpc-bind", bind)
		}
		args = append(args, "--http-port", http, "--grpc-port", grpc)
		endpoint = tuiPanelEndpoint(bind, grpc)
	} else {
		if existing != nil {
			if cp, ok := findManifestServiceComponent(existing.Manifest, "control-plane", ""); ok && cp.Managed {
				var cfg installCPConfig
				if err := readInstallConfig(existing.Root, cp, &cfg); err != nil {
					fmt.Fprintln(ui.out, err)
					return nil
				}
				endpoint = tuiPanelEndpoint(cp.GRPCBind, strconv.Itoa(cfg.GRPC.Port))
				localTLS = cfg.GRPC.TLS.Enabled
			}
		}
		value := ui.read("面板 gRPC 地址（主机:端口）", endpoint)
		localTLS = localTLS && value == endpoint
		endpoint = value
	}
	if ui.err != nil {
		return nil
	}
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil || host == "" || strings.ContainsAny(host, "@/\\") {
		fmt.Fprintln(ui.out, "请使用主机名或 IP 加端口填写面板 gRPC 地址。")
		return nil
	}
	if mode != "cp" {
		args = append(args, "--cp", endpoint)
		if port := ui.read("本机 WS 端口（留空自动选择，从 9102 开始）", ""); port != "" {
			args = append(args, "--ws-port", port)
		}
	}
	remote := mode != "cp" && !net.ParseIP(host).IsLoopback() && !strings.EqualFold(host, "localhost")
	if remote {
		fmt.Fprintln(ui.out, "远端面板必须使用 gRPC TLS。")
	} else if localTLS {
		fmt.Fprintln(ui.out, "本机面板已启用 gRPC TLS。")
	} else if !ui.confirm("启用 gRPC TLS？") {
		return args
	}
	args = append(args, "--grpc-tls")
	if mode != "worker" {
		cert := ui.read("面板 TLS 证书文件路径", "")
		key := ui.read("面板 TLS 私钥文件路径", "")
		if cert == "" || key == "" {
			fmt.Fprintln(ui.out, "面板 TLS 需要证书和私钥文件。")
			return nil
		}
		args = append(args, "--grpc-tls-cert-file", cert, "--grpc-tls-key-file", key)
	}
	if mode != "cp" {
		if ca := ui.read("受信 CA 文件路径（留空使用系统信任）", ""); ca != "" {
			args = append(args, "--grpc-tls-ca-file", ca)
		}
		server := ui.read("证书中的服务器名称", host)
		args = append(args, "--grpc-tls-server-name", server)
	}
	return args
}

func (ui *jmctlTUI) guidedNetwork() []string {
	list := discoverLocalAddresses()
	bind := ui.chooseAddress(list, "")
	if bind == "0" {
		return nil
	}
	args := []string{"--guided", "--web-bind", bind, "--http-port", ui.read("面板 HTTP 端口", "8080")}
	if bind != "127.0.0.1" {
		allow := ui.chooseSources(list, bind)
		if allow == "" {
			return nil
		}
		args = append(args, "--web-allow", allow)
		alias := ui.chooseAddress(list, bind)
		if alias == "0" {
			return nil
		}
		if alias != "" {
			args = append(args, "--web-alias", alias)
		}
	}
	if len(embeddedLogs) == 0 {
		args = append(args, "--log-package", ui.read("本机批准的 VictoriaLogs 归档路径", ""))
	}
	if v := ui.read("已有 Git 裸镜像目录（可选，无镜像直接回车）", ""); v != "" {
		args = append(args, "--mirror-dir", v, "--mirror-repo", ui.read("镜像来源 组织/仓库", ""))
	}
	if v := ui.read("晋级验收公钥文件（可选，不提供时关闭生产晋级）", ""); v != "" {
		args = append(args, "--test-key-file", v)
	}
	return args
}

func effectiveSources(g *guidedOptions) string {
	if g.Bind == "127.0.0.1" {
		return g.Allow
	}
	effective, _ := validatedSources(g.Bind, g.Allow)
	return effective
}
