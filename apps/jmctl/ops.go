package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type componentTarget struct {
	Root      string
	Role      string
	Worker    string
	Manifest  *jmctlManifest
	Component jmctlManifestComponent
}

// 受管命令和实例应急命令共用目标参数。拒绝冲突的别名，避免后一个值静默覆盖目标。
type targetSelection struct {
	root, deployment, worker string
}

func bindTargetValue(fs *flag.FlagSet, name, description string, dst *string) {
	fs.Func(name, description, func(s string) error {
		s = strings.TrimSpace(s)
		if s == "" || strings.HasPrefix(s, "--") {
			return fmt.Errorf("--%s 需要参数", name)
		}
		if *dst != "" && *dst != s {
			return fmt.Errorf("--%s 的目标冲突", name)
		}
		*dst = s
		return nil
	})
}

func (s *targetSelection) bind(fs *flag.FlagSet) {
	bindTargetValue(fs, "dir", "安装根", &s.root)
	bindTargetValue(fs, "deployment", "已登记的部署标识", &s.deployment)
	bindTargetValue(fs, "worker", "Worker 名称", &s.worker)
	bindTargetValue(fs, "name", "Worker 名称", &s.worker)
}

func parseComponentTargetArgs(command, role string, args []string) (componentTarget, error) {
	var s targetSelection
	fs := newFlagSet(command)
	s.bind(fs)
	if err := fs.Parse(args); err != nil {
		return componentTarget{}, fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 {
		return componentTarget{}, fmt.Errorf("%w: %s: 未知参数 %q", errUsage, command, fs.Arg(0))
	}
	return s.resolve(role)
}

// 根目录入口和 workers/<name>/versions/<version>/bin 中的应急入口都能独立定位清单。
// 损坏或不可读的清单必须报错，不能退回另一部署。
func manifestRootFromEntry(entry string) (string, error) {
	if entry == "" {
		return "", nil
	}
	dir := filepath.Dir(entry)
	for i := 0; i < 6; i++ {
		_, err := os.Lstat(jmctlManifestPath(dir))
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", nil
}

func (s targetSelection) manifest() (string, *jmctlManifest, error) {
	if s.root == "" && s.deployment == "" {
		exe, _ := os.Executable()
		root, err := manifestRootFromEntry(exe)
		if err != nil {
			return "", nil, err
		}
		s.root = root
	}
	result := discoverSelectedDeployments(s.root, s.deployment)
	candidate, err := selectJmctlCandidate(result, s.root)
	if err != nil {
		if s.deployment != "" {
			return "", nil, fmt.Errorf("%w: 未能唯一匹配 --deployment %q: %v", errRefused, s.deployment, err)
		}
		return "", nil, fmt.Errorf("%w: %v", errRefused, err)
	}
	if !candidate.CanManage() || candidate.Manifest == nil {
		return "", nil, fmt.Errorf("%w: %s %s", ErrServiceNotManaged, candidate.Root, strings.Join(candidate.Conflicts, "，"))
	}
	return candidate.Root, candidate.Manifest, nil
}

func (s targetSelection) resolve(role string) (componentTarget, error) {
	root, m, err := s.manifest()
	if err != nil {
		return componentTarget{}, err
	}
	return selectManifestComponent(root, m, role, s.worker)
}

func selectManifestComponent(root string, m *jmctlManifest, role, worker string) (componentTarget, error) {
	if role == "cp" {
		role = "control-plane"
	}
	target := componentTarget{Role: role, Root: root, Manifest: m}
	if worker != "" && (role != "worker" || !validWorkerName(worker)) {
		return target, fmt.Errorf("%s: 无效的 Worker 目标 %q", role, worker)
	}
	var names []string
	for _, c := range m.Components {
		if c.Role != role || (worker != "" && worker != c.NodeName) {
			continue
		}
		names = append(names, c.NodeName)
		target.Component = c
	}
	if len(names) == 0 {
		return target, fmt.Errorf("安装清单中未找到 %s/%s", role, worker)
	}
	if len(names) > 1 {
		return target, fmt.Errorf("匹配多个 %s，请用 --worker 或 --name 指定节点：%s", role, strings.Join(names, "，"))
	}
	c := target.Component
	if !c.Managed || c.InstallPhase == "detached" {
		return target, fmt.Errorf("%w: %s/%s", ErrServiceNotManaged, role, c.NodeName)
	}
	if role == "worker" {
		if !validWorkerName(c.NodeName) {
			return target, fmt.Errorf("清单中的 Worker 名称无效: %q", c.NodeName)
		}
		target.Worker = c.NodeName
		data := componentDataRoot(target)
		for _, other := range m.Components {
			if other.Role == "worker" && c.NodeName == other.NodeName || (other.Role != "worker" && other.Role != "control-plane") {
				continue
			}
			otherData := componentDataRoot(componentTarget{Root: root, Role: other.Role, Worker: other.NodeName, Component: other})
			if sameJmctlPath(data, otherData) {
				return target, fmt.Errorf("%w: %s 与 %s 数据目录冲突", ErrServiceNotManaged, c.NodeName, other.NodeName)
			}
		}
		workers := filepath.Join(root, "workers")
		if pathWithinJmctlRoot(workers, data) && !pathWithinJmctlRoot(filepath.Join(workers, c.NodeName), data) || pathWithinJmctlRoot(filepath.Join(root, "cp"), data) {
			return target, fmt.Errorf("%w: 数据目录不属于 Worker %s", ErrServiceNotManaged, c.NodeName)
		}
	}
	return target, nil
}

func componentDataRoot(target componentTarget) string {
	if target.Component.DataPath != "" {
		return filepath.Join(target.Root, filepath.FromSlash(target.Component.DataPath))
	}
	if target.Role == "control-plane" {
		return filepath.Join(target.Root, "cp", "data")
	}
	return filepath.Join(target.Root, "workers", target.Worker, "data")
}

func componentConfigPath(target componentTarget) string {
	if target.Component.ConfigPath != "" {
		return filepath.Join(target.Root, filepath.FromSlash(target.Component.ConfigPath))
	}
	if target.Role == "control-plane" {
		return filepath.Join(target.Root, "cp", "control-plane.yml")
	}
	return filepath.Join(target.Root, "workers", target.Worker, "worker.yml")
}

func componentLogPath(target componentTarget) string {
	name := "control-plane.log"
	if target.Role == "worker" {
		name = "worker.log"
	}
	return filepath.Join(componentDataRoot(target), "var", "log", name)
}

func componentServiceUnit(target componentTarget) string {
	if strings.TrimSpace(target.Component.ServiceName) != "" {
		return target.Component.ServiceName
	}
	return defaultManagedServiceName(*target.Manifest, target.Component)
}

func parseLinesFlag(value string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > 10000 {
		return 0, errors.New("lines 必须是 1 到 10000 之间的整数")
	}
	return n, nil
}
