package main

import (
	"fmt"
	"strings"
)

// 脚本允许覆盖服务名，需同时检查已加载的单元和已启用但尚未运行的单元。
// 不请求 Environment，ExecStart 也只用于内存中的目标匹配。
func checkLegacySystemd(root string, user bool) error {
	scope, label := "system", "系统"
	if user {
		scope, label = "user", "用户"
	}
	// systemd 257 会把 --state 无匹配也报告为失败。读取完整列表后按实际状态列筛选，
	// 避免误用最后一列的预设策略，同时保留对命令失败的阻断。
	out, err := discoveryCommand("systemctl", systemctlArgs(scope, "list-unit-files", "--type=service", "--no-pager", "--no-legend", "--plain")...)
	if err != nil {
		return fmt.Errorf("无法核对%s级 systemd 自启动服务: %w", label, err)
	}
	units := []string{"*.service"}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || (fields[1] != "enabled" && fields[1] != "enabled-runtime") {
			continue
		}
		if strings.HasSuffix(fields[0], ".service") && !strings.HasSuffix(fields[0], "@.service") {
			units = append(units, fields[0])
		}
	}
	args := systemctlArgs(scope, "show", "--property=Id,ActiveState,MainPID,UnitFileState,ExecStart,WorkingDirectory,NeedDaemonReload", "--all", "--no-pager", "--")
	out, err = discoveryCommand("systemctl", append(args, units...)...)
	if err != nil {
		return fmt.Errorf("无法核对%s级 systemd 服务状态: %w", label, err)
	}
	for _, block := range strings.Split(string(out), "\n\n") {
		props := parseServiceProperties(strings.ReplaceAll(block, `\x20`, " "))
		if !legacyRootReferenced(root, props["ExecStart"]) && !legacyRootReferenced(root, props["WorkingDirectory"]) {
			continue
		}
		if (props["ActiveState"] != "inactive" && props["ActiveState"] != "failed") || props["MainPID"] != "0" ||
			props["NeedDaemonReload"] != "no" || (props["UnitFileState"] != "disabled" && props["UnitFileState"] != "masked") {
			return fmt.Errorf("请先安全停止并禁用%s级 systemd 服务 %s，重载变更后重试", label, props["Id"])
		}
	}
	return nil
}
