package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/shirou/gopsutil/v4/process"
)

// 旧版 server status 固定输出每种角色一条摘要。优先本次指定的数据根、工具
// 位置或当前目录所属部署。无归属时才汇总本机已发现的部署和旧服务。
func legacySCMStatus(dataRoot string) []serviceStatus {
	cwd, _ := os.Getwd()
	var root string
	for _, dir := range []string{dataRoot, filepath.Dir(executablePath()), cwd} {
		if dir == "" {
			continue
		}
		found, err := manifestRootFromEntry(filepath.Join(dir, jmctlManifestFile))
		if err != nil {
			return unknownWindowsStatus(err)
		}
		if found != "" {
			root = found
			break
		}
	}
	result := discoverSelectedDeployments(root, "")
	if root != "" && (len(result.Candidates) != 1 || !result.Candidates[0].CanManage()) {
		return unknownWindowsStatus(ErrServiceNotManaged)
	}
	return probeWindowsComponents(root, result.Candidates, windowsComponentProcesses)
}

func unknownWindowsStatus(err error) []serviceStatus {
	out := make([]serviceStatus, len(components))
	for i, c := range components {
		out[i] = serviceStatus{Name: c.Name, Source: "unknown", Note: err.Error()}
	}
	return out
}

func probeWindowsComponents(root string, candidates []jmctlDeploymentCandidate, scan func(string) (map[string]int, error)) []serviceStatus {
	results := make([]serviceStatus, len(components))
	var found map[string]int
	var scanErr error
	for i, spec := range components {
		// 多个同角色的服务优先显示运行中的一项。查询失败的服务不能判为停止。
		best := serviceStatus{Name: spec.Name, Source: "none"}
		probe := func(unit string, owner *jmctlDeploymentCandidate, c *jmctlManifestComponent) {
			if best.Running {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			var err error
			if owner != nil {
				err = verifyRegisteredTarget(ctx, owner.Root, *c)
			}
			var status serviceStatus
			if err == nil {
				status, err = queryManagedService(ctx, serviceTarget{Name: spec.Name, Unit: unit, Managed: true})
			}
			if errors.Is(err, ErrServiceTargetUnknown) {
				return
			}
			if err != nil {
				best = serviceStatus{Name: spec.Name, Unit: unit, Source: "unknown", Note: err.Error()}
			} else if status.Running || best.Source == "none" {
				if !status.Running {
					status.Note = "SCM 服务已停止"
				}
				best = status
			}
		}
		for _, owner := range candidates {
			if !owner.CanManage() {
				continue
			}
			for _, c := range owner.Manifest.Components {
				if c.Role == spec.Name && c.Managed && c.InstallPhase != "detached" && c.ServiceName != "" {
					probe(c.ServiceName, &owner, &c)
				}
			}
		}
		if root == "" {
			probe(spec.UnitPrefix, nil, nil)
			if spec.Name == "worker" {
				probe("JianManagerWorker", nil, nil)
			}
		}
		if best.Source == "none" {
			if found == nil && scanErr == nil {
				found, scanErr = scan(root)
			}
			switch {
			case found[spec.Binary] > 0:
				best.Source, best.Running, best.PID = "process", true, found[spec.Binary]
				best.Note = "只读进程探测，未核实服务托管"
			case scanErr != nil:
				best.Source, best.Note = "unknown", scanErr.Error()
			default:
				best.Note = "未找到已登记的 SCM 服务或组件进程"
			}
		}
		results[i] = best
	}
	return results
}

// 只读探测，不依据进程名执行控制操作。daemon 也运行 worker.exe，不能
// 把服务退出后仍存活的 wrapper 当作 Worker 主进程。
func windowsComponentProcesses(root string) (map[string]int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	all, err := process.ProcessesWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("枚举本机进程失败: %w", err)
	}
	found := make(map[string]int)
	for _, p := range all {
		if err := ctx.Err(); err != nil {
			return found, err
		}
		name, err := p.NameWithContext(ctx)
		if err != nil {
			continue
		}
		name = binaryBase(strings.ToLower(name))
		if name != "control-plane" && name != "worker" {
			continue
		}
		if root != "" {
			exe, err := p.ExeWithContext(ctx)
			if err != nil || !pathWithinJmctlRoot(root, exe) {
				continue
			}
		}
		if name == "worker" {
			args, err := p.CmdlineSliceWithContext(ctx)
			if err != nil || (len(args) > 1 && args[1] == "daemon") {
				continue
			}
		}
		found[name] = int(p.Pid)
	}
	return found, nil
}
