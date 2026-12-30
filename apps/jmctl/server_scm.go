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

// 显式数据根是硬边界。旧目录没有清单时只读探测本目录里的程序，
// 未核实归属不能回退到工具目录、当前目录或整机同名服务。
func explicitDirectoryStatus(dataRoot string) []serviceStatus {
	root, err := manifestRootFromEntry(filepath.Join(dataRoot, jmctlManifestFile))
	if err != nil {
		return unknownDirectoryStatus(err)
	}
	if root == "" {
		out := probeScopedComponents(dataRoot, nil, localComponentProcesses)
		for i := range out {
			if out[i].Source == "none" {
				out[i].Source = "unknown"
				out[i].Note = "旧数据目录未登记服务，无法核实组件归属"
			}
		}
		return out
	}
	candidate, ok := discoverJmctlRoot(root)
	if !ok || !candidate.CanManage() {
		return unknownDirectoryStatus(ErrServiceNotManaged)
	}
	if sameJmctlPath(dataRoot, root) {
		return probeScopedComponents(root, []jmctlDeploymentCandidate{candidate}, localComponentProcesses)
	}
	// 单组件数据根绝不借用同一部署中的其他节点，包括未登记时的进程回退。
	var selected []jmctlManifestComponent
	for _, c := range candidate.Manifest.Components {
		if c.DataPath != "" && sameJmctlPath(dataRoot, filepath.Join(root, c.DataPath)) {
			selected = append(selected, c)
		}
	}
	if len(selected) != 1 {
		return unknownDirectoryStatus(ErrServiceNotManaged)
	}
	candidate.Manifest.Components = selected
	return probeScopedComponents(filepath.Dir(dataRoot), []jmctlDeploymentCandidate{candidate}, localComponentProcesses, selected[0].Role)
}

// 旧版 server status 固定输出每种角色一条摘要。未指定目录时才自动发现。
func legacySCMStatus(dataRoot string) []serviceStatus {
	if dataRoot != "" {
		return explicitDirectoryStatus(dataRoot)
	}
	cwd, _ := os.Getwd()
	var root string
	for _, dir := range []string{filepath.Dir(executablePath()), cwd} {
		if dir == "" {
			continue
		}
		found, err := manifestRootFromEntry(filepath.Join(dir, jmctlManifestFile))
		if err != nil {
			return unknownDirectoryStatus(err)
		}
		if found != "" {
			root = found
			break
		}
	}
	result := discoverSelectedDeployments(root, "")
	if root != "" && (len(result.Candidates) != 1 || !result.Candidates[0].CanManage()) {
		return unknownDirectoryStatus(ErrServiceNotManaged)
	}
	return probeScopedComponents(root, result.Candidates, localComponentProcesses)
}

func unknownDirectoryStatus(err error) []serviceStatus {
	out := make([]serviceStatus, len(components))
	for i, c := range components {
		out[i] = serviceStatus{Name: c.Name, Source: "unknown", Note: err.Error()}
	}
	return out
}

func probeScopedComponents(root string, candidates []jmctlDeploymentCandidate, scan func(string) (map[string]int, error), onlyRole ...string) []serviceStatus {
	results := make([]serviceStatus, len(components))
	var found map[string]int
	var scanErr error
	for i, spec := range components {
		if len(onlyRole) > 0 && onlyRole[0] != spec.Name {
			results[i] = serviceStatus{Name: spec.Name, Source: "unknown", Note: "不在所选组件数据目录内"}
			continue
		}
		// 多个同角色的服务优先显示运行中的一项。查询失败的服务不能判为停止。
		best := serviceStatus{Name: spec.Name, Source: "none"}
		probe := func(unit string, owner *jmctlDeploymentCandidate, c *jmctlManifestComponent) {
			if best.Running {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			var err error
			target := serviceTarget{Name: spec.Name, Unit: unit, Managed: true}
			if owner != nil {
				err = verifyRegisteredTarget(ctx, owner.Root, *c)
				target.Scope = c.ServiceScope
			}
			var status serviceStatus
			if err == nil {
				status, err = queryManagedService(ctx, target)
			}
			if errors.Is(err, ErrServiceTargetUnknown) {
				return
			}
			if err != nil {
				best = serviceStatus{Name: spec.Name, Unit: unit, Source: "unknown", Note: err.Error()}
			} else if status.Running || best.Source == "none" {
				if !status.Running && status.Source == "scm" {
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
				best.Note = "未找到已登记的系统服务或组件进程"
			}
		}
		results[i] = best
	}
	return results
}

// 只读探测，不依据进程名执行控制操作。daemon 也运行 worker.exe，不能
// 把服务退出后仍存活的 wrapper 当作 Worker 主进程。
func localComponentProcesses(root string) (map[string]int, error) {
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
