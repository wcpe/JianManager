package main

import (
	"errors"
	"fmt"
	"strings"
)

func (ui *jmctlTUI) configure(role, name string, target []string) {
	items := []tuiItem{{"show", "查看配置"}, {"check", "检查配置"}, {"set", "修改配置"}, {"restore", "撤销上次配置变更"}}
	n := ui.selectAction("配置 · "+name, "返回", items)
	if n < 0 {
		return
	}
	action := items[n].action
	args := append([]string{"config", action}, target...)
	if action == "set" {
		fmt.Fprintln(ui.out, "回车保留原值，全部留空取消。")
		fields := []tuiItem{{"--ws-port", "本机 WS 端口"}}
		if role == "cp" {
			fields = []tuiItem{{"--http-port", "面板 HTTP 端口"}, {"--grpc-port", "面板 gRPC 端口"}}
		}
		fields = append(fields, tuiItem{"--log-level", "日志级别 debug / info / warn / error"}, tuiItem{"--log-format", "日志格式 json / text"})
		for _, field := range fields {
			if value := ui.read(field.label, ""); value != "" {
				args = append(args, field.action, value)
			}
		}
		if len(args) == 2+len(target) {
			return
		}
	}
	if action == "set" || action == "restore" {
		if !ui.execute(role, append(args, "--dry-run")...) || !ui.confirm("确认"+items[n].label+" · "+name+"？不会自动重启服务。") {
			return
		}
	}
	ui.execute(role, args...)
}

func (ui *jmctlTUI) backup(root string) {
	fmt.Fprintln(ui.out, backupWarning)
	args := []string{"--dir", root}
	switch ui.choose("备份与恢复 · "+root, "返回", "创建备份", "列出备份", "从备份恢复") {
	case 0:
		if path := ui.read("新备份目录（回车使用默认位置）", ""); path != "" {
			args = append(args, "--output", path)
		}
		if ui.confirm("确认创建备份？") {
			ui.execute("backup", args...)
		}
	case 1:
		ui.execute("backup", "list", "--dir", root)
	case 2:
		ui.execute("backup", "list", "--dir", root)
		from := ui.read("要恢复的备份目录（回车取消）", "")
		if from == "" {
			return
		}
		args = append(args, "--from", from)
		if ui.execute("restore", args...) && ui.confirm("确认按预览覆盖当前数据？") {
			ui.execute("restore", append(args, "--yes")...)
		}
	}
}

func (ui *jmctlTUI) services(root string) {
	items := []tuiItem{{"start", "启动服务"}, {"stop", "停止服务"}, {"restart", "重启运行中的服务"}, {"enable", "开启自动启动"}, {"disable", "关闭自动启动"}}
	n := ui.selectAction("批量操作 · "+root, "返回", items)
	if n < 0 {
		return
	}
	action := items[n].action
	args := []string{"--dir", root}
	var plan string
	if !ui.report(ui.previewFleet(action, append(args, "--preview"), &plan)) || plan == "" {
		return
	}
	if action == "stop" {
		args = append([]string{"--all"}, args...)
	}
	args = append(args, "--expected-plan", plan)
	if action == "stop" || action == "restart" {
		for _, value := range strings.Fields(ui.read("需中断时输入预览中的影响指纹（多个用空格分隔，无中断请回车）", "")) {
			args = append(args, "--accept-impact", value)
		}
	}
	if ui.confirm("确认按预览批量" + items[n].label + "？") {
		ui.execute(action, append(args, "--yes")...)
	}
}

// 保留预览时的计划，确认后由同一计划在部署锁内复核原目录和制品。
func previewTUIImport(root, destination, source string, apply bool) (func() error, error) {
	plan, err := planLegacyImport(root, destination, source, apply)
	if err != nil {
		return nil, err
	}
	if err := plan.print(false); err != nil {
		return nil, err
	}
	return func() error {
		if err := plan.execute(); err != nil {
			return err
		}
		return plan.print(false)
	}, nil
}

func (ui *jmctlTUI) importLegacy(root string) string {
	fmt.Fprintln(ui.out, "旧部署只读，将预览导入到另一目录的计划。")
	dir := ui.read("新部署目录（0 取消）", defaultImportDestination(root))
	if dir == "" || dir == "0" {
		return root
	}
	destination, err := expandInstallRoot(dir)
	if err != nil {
		fmt.Fprintln(ui.out, err)
		return root
	}
	var source string
	if !ui.embedded {
		source = ui.read("制品目录（回车在线下载）", "")
	}
	apply := ui.confirm("需要注册手动启动的服务？导入后不启动。")
	if ui.err != nil {
		return root
	}
	commit, err := ui.previewImport(root, destination, source, apply)
	if !ui.report(err) || !ui.confirm("确认已停用旧服务、计划任务和启动脚本，且不再启动原程序，按预览导入？") {
		return root
	}
	err = commit()
	if ui.report(err) || errors.Is(err, errPartial) {
		return destination
	}
	return root
}

func (ui *jmctlTUI) changeVersion(action, role, name string, target []string) {
	latest := false
	if action != "rollback" && !ui.embedded {
		switch ui.choose("选择制品来源 · "+name, "返回", "官方最新版本", "指定官方版本", "本地制品目录") {
		case -1:
			return
		case 0:
			latest = true
		case 1:
			version := ui.read("目标版本（回车取消）", "")
			if version == "" {
				return
			}
			target = append(target, "--version", version)
		case 2:
			source := ui.read("包含 manifest.json 的目录（回车取消）", "")
			if source == "" {
				return
			}
			target = append(target, "--source", source)
		}
	}
	if action == "check-update" {
		ui.execute(action, target...)
		return
	}
	label := "升级"
	if action == "rollback" {
		label = "回滚"
	}
	fmt.Fprintln(ui.out, label+"预览 · "+name)
	plan, err := ui.previewUpgrade(role, action, append(target, "--dry-run"))
	if !ui.report(err) {
		return
	}
	if plan.Fingerprint == "" {
		fmt.Fprintln(ui.out, "未取得计划指纹，请重新预览。")
		return
	}
	fmt.Fprintln(ui.out, plan.Warning)
	// 仅确认预览中已列出的中断，提交时由升级命令重新核对整份计划。
	args := append(target, "--expected-plan", plan.Fingerprint)
	if latest && plan.Version != "" && plan.BackupID == "" {
		args = append(args, "--version", plan.Version)
	}
	changed := false
	for _, component := range plan.Components {
		if !component.Changed {
			continue
		}
		changed = true
		fmt.Fprintf(ui.out, "  %s %s  %s → %s", component.Role, component.NodeName, component.Previous, component.Version)
		if component.ResumeStep != "" {
			fmt.Fprint(ui.out, " · ", component.ResumeStep)
		} else if component.Running {
			fmt.Fprint(ui.out, " · 将重启服务")
		}
		fmt.Fprintln(ui.out)
		impact := component.Impact
		if impact == nil {
			continue
		}
		if len(impact.Blocked) > 0 {
			fmt.Fprintln(ui.out, "无法继续 ·", strings.Join(impact.Blocked, "、"))
			return
		}
		if impact.Fingerprint == "" {
			fmt.Fprintln(ui.out, "无法核实中断影响。")
			return
		}
		if len(impact.Interruptions) > 0 {
			fmt.Fprintln(ui.out, "将中断 ·", strings.Join(impact.Interruptions, "、"))
			args = append(args, "--accept-impact", impact.Fingerprint)
		}
	}
	if !changed {
		fmt.Fprintln(ui.out, "无需切换版本。")
		return
	}
	if ui.confirm("确认接受以上影响并" + label + " · " + name + "？") {
		if role != "" {
			args = append([]string{role}, args...)
		}
		ui.execute(action, args...)
	}
}
