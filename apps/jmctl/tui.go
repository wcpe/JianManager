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
	ui := jmctlTUI{
		in: os.Stdin, out: os.Stdout, embedded: hasEmbeddedSource(),
		discover: discoverJmctlDeployments,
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
	return ui.start()
}

type jmctlTUI struct {
	in       io.Reader
	out      io.Writer
	embedded bool
	discover func([]string) jmctlDiscoveryResult
	run      func(string, []string) error
	err      error
}

// 只读取当前行，避免预读下一行并吞掉 enroll 的隐藏输入或应急终端的指令。
func (ui *jmctlTUI) read(label, fallback string) string {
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
			if value := strings.TrimSpace(line.String()); value != "" {
				return value
			}
			return fallback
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
	if err := ui.run(sub, args); err != nil {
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
	} else if c.Kind == "conflict" {
		label = "归属冲突 · 只读"
	}
	return strings.TrimSpace(strings.Join([]string{label, c.Deployment, c.Alias, c.Root}, "  "))
}

// 每次变更后重新发现部署，避免继续对已解除托管或已变化的目标操作。
func (ui *jmctlTUI) manage(c jmctlDeploymentCandidate) string {
	fmt.Fprintln(ui.out, "\n"+tuiDeploymentLabel(c))
	// 与命令行共用状态输出，包括旧部署的识别依据和冲突。
	ui.execute("status", "--dir", c.Root)
	var targets []jmctlDiscoveredComponent
	var options []string
	if c.CanManage() {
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
			options = append(options, label)
		}
		options = append(options, "添加组件")
	}
	options = append(options, "刷新状态", "诊断", "选择其他部署或新装")
	n := ui.choose("本机管理  "+c.Root, "退出", options...)
	switch {
	case n < 0:
		if ui.err == nil {
			ui.err = io.EOF
		}
	case n < len(targets):
		target := targets[n]
		if target.InstallPhase == "detached" {
			ui.install(&c, &target)
		} else {
			ui.component(c, target)
		}
	case n == len(options)-1:
		return ""
	case n == len(options)-2:
		ui.execute("doctor", "--dir", c.Root)
	case c.CanManage() && n == len(targets):
		ui.install(&c, nil)
	}
	return c.Root
}

func (ui *jmctlTUI) component(c jmctlDeploymentCandidate, component jmctlDiscoveredComponent) {
	role, name := "cp", "面板"
	target := []string{"--dir", c.Root}
	type item struct{ action, label string }
	items := []item{
		{"status", "查看状态"}, {"logs", "查看日志"}, {"start", "启动"}, {"stop", "停止"}, {"restart", "重启"},
		{"apply", "注册系统服务"}, {"enable", "开启自动启动"}, {"disable", "关闭自动启动"},
		{"repair", "同版修复"}, {"uninstall", "卸载服务并保留数据"},
	}
	if component.Role == "worker" {
		role, name = "worker", "节点 / "+component.NodeName
		target = append(target, "--name", component.NodeName)
		items = append([]item{{"enroll", "接入节点或继续注册"}, {"list", "列出游戏实例"}, {"emergency", "进入应急终端"}}, items...)
	} else {
		items = append([]item{{"open", "打开本机面板 · 在浏览器中创建管理员或登录"}}, items...)
	}
	var options []string
	for _, item := range items {
		options = append(options, item.label)
	}
	n := ui.choose(tuiDeploymentLabel(c)+"\n"+name, "返回", options...)
	if n < 0 {
		return
	}
	action := items[n].action
	switch action {
	case "enroll":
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
	case "stop", "restart", "uninstall":
		if !ui.confirm("确认" + options[n] + " · " + name + " ？") {
			return
		}
		if action == "uninstall" {
			target = append(target, "--yes")
		}
	}
	ui.execute(role, append([]string{action}, target...)...)
}
