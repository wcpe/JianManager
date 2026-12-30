package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// runStop 实现 `jmctl stop <uuid 前缀>`：单发优雅停服命令后退出（非交互，镜像 Worker stop_command）。
func runStop(args []string) error {
	return runSingleControl("stop", daemon.ControlStop, args)
}

// runKill 实现 `jmctl kill <uuid 前缀>`：单发强制终止命令后退出（应急强杀，运营者显式选择）。
func runKill(args []string) error {
	return runSingleControl("kill", daemon.ControlKill, args)
}

// 前缀可以放在参数之前或之后。先按 FlagSet 规则分离选项值，避免把名称或路径当作 UUID。
func parseTargetArgs(name string, args []string) (prefix, dataDir, pidDir string, err error) {
	fs := newFlagSet(name)
	var s emergencySelection
	s.bind(fs)
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}
		flags = append(flags, a)
		if !strings.Contains(a, "=") && fs.Lookup(strings.TrimLeft(a, "-")) != nil && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	if err := fs.Parse(flags); err != nil {
		return "", "", "", err
	}
	if len(positional) != 1 || fs.NArg() != 0 {
		return "", "", "", fmt.Errorf("用法: jmctl %s <uuid 前缀> [--dir DIR --worker NAME | --data-dir DIR]", name)
	}
	if s.targetSelection != (targetSelection{}) {
		dir, err := s.serversDir()
		return positional[0], filepath.Dir(filepath.Dir(dir)), "", err
	}
	return positional[0], s.dataDir, s.pidDir, nil
}

// runSingleControl 是 stop/kill 的公共实现：解析 --pid-dir 与目标前缀，Dial socket，
// 单发一个控制命令帧后退出。不等待关服日志（非交互场景，要看输出用 emergency）。
func runSingleControl(name, control string, args []string) error {
	prefix, dataDirFlag, pidDirFlag, err := parseTargetArgs(name, args)
	if err != nil {
		return err
	}

	pidDir, err := (emergencySelection{dataDir: dataDirFlag, pidDir: pidDirFlag}).serversDir()
	if err != nil {
		return err
	}
	insts, err := scanInstances(pidDir)
	if err != nil {
		return err
	}
	target, err := resolvePrefix(insts, prefix)
	if err != nil {
		return err
	}
	if !target.Alive {
		return fmt.Errorf("实例 %s 的 wrapper 进程（PID %d）已不存活，无法发送命令", target.UUID, target.WrapperPID)
	}

	conn, err := dialInstance(pidDir, target)
	if err != nil {
		return fmt.Errorf("连接实例 %s 的 socket 失败: %w", target.UUID, err)
	}
	defer conn.Close()

	if err := sendControl(conn, control); err != nil {
		return fmt.Errorf("发送 %s 命令失败: %w", name, err)
	}
	fmt.Printf("[jmctl] 已向实例 %s 发送 %s 命令\n", target.UUID, name)
	return nil
}
