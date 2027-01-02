package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/wcpe/JianManager/internal/version"
)

func isInteractiveTerminal(file *os.File) bool {
	return file != nil && term.IsTerminal(int(file.Fd()))
}

func runJmctlInteractive() error {
	if !isInteractiveTerminal(os.Stdin) || !isInteractiveTerminal(os.Stdout) {
		usage()
		return nil
	}
	ui := interactiveUI()
	return ui.start()
}

func interactiveUI() jmctlTUI {
	return jmctlTUI{
		in: os.Stdin, out: os.Stdout, embedded: hasEmbeddedSource(),
		discover:       discoverJmctlDeployments,
		previewUpgrade: executeUpgrade,
		previewImport:  previewTUIImport,
		previewFleet:   fleetCommand,
		run: func(sub string, args []string) error {
			switch sub {
			case "list":
				return runList(args)
			case "emergency":
				return runEmergency(args)
			default:
				return runManagedCommand(sub, args)
			}
		},
	}
}

// Enter a new installation without scanning unrelated services on this host.
func runInstallWizard() error {
	if !isInteractiveTerminal(os.Stdin) || !isInteractiveTerminal(os.Stdout) {
		return fmt.Errorf("%w: 交互安装需要终端，无人值守请使用 install --guided --apply", errUsage)
	}
	ui := interactiveUI()
	ui.fresh = true
	ui.install(nil, nil)
	return ui.inputError()
}

type jmctlTUI struct {
	packRoot       string
	fresh          bool
	in             io.Reader
	out            io.Writer
	embedded       bool
	discover       func([]string) jmctlDiscoveryResult
	run            func(string, []string) error
	previewUpgrade func(string, string, []string) (upgradeResult, error)
	previewImport  func(string, string, string, bool) (func() error, error)
	previewFleet   func(string, []string, *string) error
	err            error
}

type tuiItem struct{ action, label string }

func (ui *jmctlTUI) selectAction(title, back string, items []tuiItem) int {
	labels := make([]string, len(items))
	for i, item := range items {
		labels[i] = item.label
	}
	return ui.choose(title, back, labels...)
}

func (ui *jmctlTUI) read(label, fallback string) string {
	value := strings.TrimSpace(ui.readLine(label, fallback))
	if value == "" && ui.err == nil {
		return fallback
	}
	return value
}

// 只读取当前行，避免预读下一行并吞掉隐藏输入。用户名需要保留换行以外的原文。
func (ui *jmctlTUI) readLine(label, fallback string) string {
	if ui.err != nil {
		return ""
	}
	fmt.Fprint(ui.out, label)
	if fallback != "" {
		fmt.Fprintf(ui.out, " [%s]", fallback)
	}
	fmt.Fprint(ui.out, " > ")
	var line strings.Builder
	var ch [1]byte
	for {
		if _, err := io.ReadFull(ui.in, ch[:]); err != nil {
			ui.err = err
			return ""
		}
		if ch[0] == '\n' {
			return strings.TrimSuffix(line.String(), "\r")
		}
		line.WriteByte(ch[0])
	}
}

func (ui *jmctlTUI) confirm(label string) bool {
	return strings.EqualFold(ui.read(label+" [y/N]", ""), "y")
}

func (ui *jmctlTUI) choose(title, back string, options ...string) int {
	fmt.Fprintln(ui.out, "\n"+title)
	for i, text := range options {
		fmt.Fprintf(ui.out, "  %2d. %s\n", i+1, text)
	}
	fmt.Fprintln(ui.out, "   0. "+back)
	for ui.err == nil {
		switch value := strings.ToLower(ui.read("请选择", "")); value {
		case "0", "q", "exit", "quit":
			return -1
		default:
			if n, err := strconv.Atoi(value); err == nil && n > 0 && n <= len(options) {
				return n - 1
			}
			if ui.err == nil {
				fmt.Fprintf(ui.out, "请输入 0 至 %d 的数字。\n", len(options))
			}
		}
	}
	return -1
}

func (ui *jmctlTUI) execute(sub string, args ...string) bool {
	if ui.err != nil {
		return false
	}
	return ui.report(ui.run(sub, args))
}

func (ui *jmctlTUI) report(err error) bool {
	if err != nil {
		if ui.fresh {
			ui.err = errReported
		}
		if !errors.Is(err, errReported) {
			fmt.Fprintf(ui.out, "\n%v\n", err)
		}
		return false
	}
	return true
}

func (ui *jmctlTUI) start() error {
	fmt.Fprintf(ui.out, "JianManager %s   本机管理\n退出菜单不会停止后台服务。\n", version.Version)
	result := ui.discover(nil)
	for _, warning := range result.Warnings {
		fmt.Fprintln(ui.out, warning)
	}
	var root string
	switch len(result.Candidates) {
	case 0:
		root = ui.install(nil, nil)
		if root == "" {
			return ui.inputError()
		}
		result = ui.discover([]string{root})
	case 1:
		root = result.Candidates[0].Root
	}
	for ui.err == nil {
		if root == "" {
			var options []string
			for _, c := range result.Candidates {
				options = append(options, tuiDeploymentLabel(c))
			}
			options = append(options, "打开或诊断其他目录", "在空目录新装")
			n := ui.choose("选择本机部署", "退出", options...)
			switch n {
			case -1:
				return ui.inputError()
			case len(result.Candidates):
				root = ui.read("部署目录", "")
			case len(result.Candidates) + 1:
				root = ui.install(nil, nil)
			default:
				root = result.Candidates[n].Root
			}
		} else {
			c, err := selectJmctlCandidate(result, root)
			if err != nil {
				fmt.Fprintln(ui.out, err)
				root = ""
			} else {
				root = ui.manage(c)
			}
		}
		if ui.err == nil {
			var explicit []string
			if root != "" {
				explicit = []string{root}
				// 仅重查单个根会丢失其他目录对同一部署标识的声明。
				for _, candidate := range result.Candidates {
					if candidate.Kind == "conflict" && !sameJmctlPath(candidate.Root, root) {
						explicit = append(explicit, candidate.Root)
					}
				}
			}
			result = ui.discover(explicit)
		}
	}
	return ui.inputError()
}

func (ui *jmctlTUI) inputError() error {
	if errors.Is(ui.err, io.EOF) {
		return nil
	}
	return ui.err
}

func tuiDeploymentLabel(c jmctlDeploymentCandidate) string {
	label := "未受管 · 只读"
	if c.CanManage() {
		label = "受管"
		if c.Manifest != nil && c.Manifest.PendingInstall != nil {
			label = "受管 · 安装待续办"
		}
	} else if c.Kind == "conflict" {
		label = "归属冲突 · 只读"
	}
	return strings.TrimSpace(strings.Join([]string{label, c.Deployment, c.Alias, c.Root}, "  "))
}

// 每次变更后重新发现部署，避免继续对已解除托管或已变化的目标操作。
func (ui *jmctlTUI) manage(c jmctlDeploymentCandidate) string {
	fmt.Fprintln(ui.out, "\n"+tuiDeploymentLabel(c))
	// 与命令行共用状态输出，包括旧部署的识别依据和冲突。
	overview := []string{"--dir", c.Root}
	if c.Kind == "conflict" && c.Deployment != "" {
		overview = []string{"--deployment", c.Deployment}
	}
	ui.execute("status", overview...)
	var targets []jmctlDiscoveredComponent
	var items []tuiItem
	pending := c.CanManage() && c.Manifest != nil && c.Manifest.PendingInstall != nil
	if pending {
		items = append(items, tuiItem{"resume-install", "续办上次安装"})
	} else if c.CanManage() {
		for _, component := range c.Components {
			var label string
			switch component.Role {
			case "control-plane":
				label = "管理面板 · 打开本机面板"
			case "worker":
				label = "管理节点 / " + component.NodeName
				if component.InstallPhase == "pending-enrollment" {
					label += " · 接入待注册节点"
				}
			default:
				continue
			}
			if component.InstallPhase == "detached" {
				label = "已解除托管 · 同版恢复 " + component.Role + " " + component.NodeName
			} else if !component.Managed {
				continue
			}
			targets = append(targets, component)
			items = append(items, tuiItem{"component", label})
		}
		items = append(items, tuiItem{"install", "添加组件"})
	}
	items = append(items, tuiItem{"status", "刷新状态"}, tuiItem{"doctor", "诊断"}, tuiItem{"select", "选择其他部署或新装"})
	if c.CanManage() && !pending {
		items = append(items, tuiItem{"check-update", "检查更新"}, tuiItem{"upgrade", "整套升级"},
			tuiItem{"rollback", "整套回滚"}, tuiItem{"backup", "备份与恢复"}, tuiItem{"services", "批量启停与自启"})
	} else if c.Kind == "legacy" {
		items = append(items, tuiItem{"import", "预览导入旧部署 · 保留原目录"})
	}
	n := ui.selectAction("本机管理  "+c.Root, "退出", items)
	if n < 0 {
		if ui.err == nil {
			ui.err = io.EOF
		}
		return ""
	}
	switch action := items[n].action; action {
	case "component":
		target := targets[n]
		if target.InstallPhase == "detached" {
			ui.install(&c, &target)
		} else {
			ui.component(c, target)
		}
	case "select":
		return ""
	case "doctor":
		ui.execute("doctor", overview...)
	case "install":
		ui.install(&c, nil)
	case "resume-install":
		ui.resumeInstall(c)
	case "import":
		return ui.importLegacy(c.Root)
	case "backup":
		ui.backup(c.Root)
	case "services":
		ui.services(c.Root)
	case "check-update", "upgrade", "rollback":
		ui.changeVersion(action, "", "整套部署", []string{"--dir", c.Root})
	}
	return c.Root
}

func (ui *jmctlTUI) component(c jmctlDeploymentCandidate, component jmctlDiscoveredComponent) {
	role, name := "cp", "面板"
	target := []string{"--dir", c.Root}
	items := []tuiItem{
		{"status", "查看状态"}, {"logs", "查看日志"}, {"start", "启动"}, {"stop", "停止"}, {"restart", "重启"},
		{"apply", "注册服务"}, {"enable", "开启自动启动"}, {"disable", "关闭自动启动"},
		{"repair", "同版修复"}, {"uninstall", "卸载服务并保留数据"},
	}
	if component.Role == "worker" {
		role, name = "worker", "节点 / "+component.NodeName
		target = append(target, "--name", component.NodeName)
		items = append([]tuiItem{{"enroll", "接入节点或继续注册"}, {"list", "列出游戏实例"}, {"emergency", "进入应急终端"}}, items...)
	} else {
		items = append([]tuiItem{{"open", "打开本机面板 · 在浏览器中创建管理员或登录"}}, items...)
	}
	items = append(items, tuiItem{"config", "管理配置 · 端口与日志"}, tuiItem{"upgrade", "升级此组件"}, tuiItem{"rollback", "回滚此组件"})
	if role == "cp" {
		items = append(items, tuiItem{"info", "查看面板信息"}, tuiItem{"users", "列出面板用户"}, tuiItem{"reset-password", "重置用户密码并解锁"})
	}
	n := ui.selectAction(tuiDeploymentLabel(c)+"\n"+name, "返回", items)
	if n < 0 {
		return
	}
	action := items[n].action
	switch action {
	case "config":
		ui.configure(role, name, target)
		return
	case "upgrade", "rollback":
		ui.changeVersion(action, role, name, target)
		return
	case "reset-password":
		user := ui.readLine("面板用户名（回车取消）", "")
		if strings.TrimSpace(user) == "" || !ui.confirm(fmt.Sprintf("确认重置用户 %q 的密码并解锁？", user)) {
			return
		}
		target = append(target, "--user", user)
	case "enroll":
		if c.Manifest != nil {
			if cp, ok := findManifestServiceComponent(c.Manifest, "control-plane", ""); ok {
				var cfg installCPConfig
				if readInstallConfig(c.Root, cp, &cfg) == nil && cfg.FirstRun != nil && cfg.FirstRun.Worker == component.NodeName {
					fmt.Fprintln(ui.out, "请先在网页的首次配置中授权本机节点。接入时将自动读取该部署的一次性授权。")
					if !ui.confirm("确认接入本机节点？") {
						return
					}
					target = append(target, "--local")
					break
				}
			}
		}
		fmt.Fprintln(ui.out, "在面板「节点 → 添加节点」签发一次性凭据。仅在隐藏输入提示出现后粘贴凭据，勿粘贴整条命令。")
	case "list", "emergency":
		if ui.execute(action, "--dir", c.Root, "--worker", component.NodeName) && action == "emergency" {
			// 应急终端有独立的输入循环，断开后退出，避免与菜单争抢标准输入。
			ui.err = io.EOF
		}
		return
	case "repair":
		if !ui.embedded {
			if source := ui.read("同版制品目录（留空使用默认来源）", ""); source != "" {
				target = append(target, "--source", source)
			}
		}
	case "apply":
		if !ui.execute(role, append([]string{"apply", "--dry-run"}, target...)...) || !ui.confirm("确认注册服务 · "+name+"？") {
			return
		}
	case "stop", "restart", "uninstall":
		if !ui.confirm("确认" + items[n].label + " · " + name + " ？") {
			return
		}
		if action == "uninstall" {
			target = append(target, "--yes")
		}
	}
	ui.execute(role, append([]string{action}, target...)...)
}
