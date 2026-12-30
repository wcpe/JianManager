package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/wcpe/JianManager/internal/worker/daemon"
)

type jmctlRepairResult struct {
	Role    string `json:"role"`
	Target  string `json:"target"`
	Source  string `json:"source,omitempty"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Changed bool   `json:"changed"`
	Message string `json:"message,omitempty"`
}

type repairFile struct {
	jmctlRepairResult
	before string
	data   []byte // 仅服务注册计划使用，程序始终从本地制品流式读取。
	mode   os.FileMode
}

var inspectRepairService = func(ctx context.Context, root string, c jmctlManifestComponent) (registrationState, error) {
	return inspectRegistration(ctx, root, c, queryRepairRegistration)
}

func runRepair(role string, args []string) error {
	if role == "" && len(args) > 0 && (args[0] == "cp" || args[0] == "worker" || args[0] == "control-plane") {
		role, args = args[0], args[1:]
	}
	fs := newFlagSet("repair")
	var s targetSelection
	var source string
	s.bind(fs)
	bindTargetValue(fs, "source", "同版制品目录", &source)
	asJSON := fs.Bool("json", false, "以 JSON 输出结果")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%w: repair 未知参数 %q", errUsage, fs.Arg(0))
	}
	if role == "" && s.worker != "" {
		role = "worker"
	}
	root, m, err := s.manifest()
	if err != nil {
		return err
	}
	unlock, err := lockDeployment(root)
	if err != nil {
		return err
	}
	defer unlock()
	services, tool, err := repairTargets(root, m, role, s.worker)
	if err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	if hasEmbeddedSource() {
		if source != "" {
			return fmt.Errorf("%w: 离线包与 --source 不能同时使用", errUsage)
		}
		mode := InstallAll
		if role == "cp" || role == "control-plane" {
			mode = InstallCP
		} else if role == "worker" {
			mode = InstallWorker
		}
		dir, cleanup, err := prepareEmbeddedSource(mode)
		if err != nil {
			return err
		}
		defer cleanup()
		source = dir
	}
	check := func() error {
		current, err := loadJmctlManifest(root)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, m) {
			return errors.New("安装清单已变化，请重新核对目标")
		}
		for _, t := range services {
			if err := checkRepairStopped(t); err != nil {
				return err
			}
		}
		return nil
	}
	if err := check(); err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	files, err := planRepair(root, services, tool, source)
	if err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	before, err := repairInstances(services)
	if err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	if err := applyRepair(root, files, check); err != nil {
		return err
	}
	after, err := repairInstances(services)
	if err != nil {
		return fmt.Errorf("%w: 修复后无法复核实例: %w", errPartial, err)
	}
	if !reflect.DeepEqual(before, after) {
		return fmt.Errorf("%w: 修复期间实例状态发生变化，请复核节点 PID、端口和工作目录", errPartial)
	}
	results := make([]jmctlRepairResult, 0, len(files))
	for _, f := range files {
		results = append(results, f.jmctlRepairResult)
	}
	if *asJSON {
		return printJSONValue(map[string]any{"schemaVersion": 1, "operation": "repair", "target": root, "result": "ok", "components": results, "warnings": []string{}, "nextAction": "", "error": nil})
	}
	for _, file := range results {
		fmt.Printf("%s: %s\n", file.Message, file.Target)
	}
	return nil
}

type repairInstanceState struct {
	daemons []instanceInfo
	index   map[string]instanceRecord
}

// 只核对所选节点的本机记录，不连接 daemon、不触碰游戏目录。
func repairInstances(services []componentTarget) (map[string]repairInstanceState, error) {
	states := make(map[string]repairInstanceState)
	for _, t := range services {
		if t.Role != "worker" {
			continue
		}
		dir := filepath.Join(componentDataRoot(t), "var", "servers")
		if err := rejectInstallLinks(dir); err != nil {
			return nil, err
		}
		daemons, err := scanInstances(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		states[t.Worker] = repairInstanceState{daemons, loadInstanceIndex(dir).byUUID()}
	}
	return states, nil
}

// 修复路径只从安装布局派生。清单不能把可替换的程序重定向到配置、身份、数据或其他节点。
func repairTargets(root string, m *jmctlManifest, role, worker string) ([]componentTarget, jmctlManifestComponent, error) {
	tool, err := selectManifestComponent(root, m, "jmctl", "")
	if err != nil {
		return nil, jmctlManifestComponent{}, err
	}
	var services []componentTarget
	if role != "" {
		if role != "worker" && role != "cp" && role != "control-plane" {
			return nil, tool.Component, fmt.Errorf("未知修复角色 %s", role)
		}
		t, err := selectManifestComponent(root, m, role, worker)
		if err != nil {
			return nil, tool.Component, err
		}
		services = append(services, t)
	} else {
		for _, c := range m.Components {
			if !c.Managed || c.InstallPhase == "detached" || (c.Role != "worker" && c.Role != "control-plane") {
				continue
			}
			t, err := selectManifestComponent(root, m, c.Role, c.NodeName)
			if err != nil {
				return nil, tool.Component, err
			}
			services = append(services, t)
		}
	}
	if len(services) == 0 {
		return nil, tool.Component, errors.New("未找到受管服务组件")
	}
	if err := validateStableLayout(root, m); err != nil {
		return nil, tool.Component, fmt.Errorf("核对程序路径和服务归属失败: %w", err)
	}
	for _, t := range services {
		if t.Component.Running {
			return nil, tool.Component, fmt.Errorf("目标组件 %s 仍在运行", componentServiceUnit(t))
		}
	}
	return services, tool.Component, nil
}

func checkRepairStopped(t componentTarget) error {
	state, err := inspectRepairService(context.Background(), t.Root, t.Component)
	if err != nil && !errors.Is(err, ErrServiceTargetUnknown) {
		return err
	}
	if err == nil && !state.Stopped {
		return fmt.Errorf("服务 %s 尚未停止，拒绝修复", componentServiceUnit(t))
	}
	return checkUpgradeWorkerStopped(t)
}

func checkUpgradeWorkerStopped(t componentTarget) error {
	if t.Role != "worker" {
		return nil
	}
	// 手工启动的 Worker 也会在自身数据目录旁记录主进程。实例 daemon 的 PID 不属于此检查。
	path := filepath.Join(filepath.Dir(componentDataRoot(t)), "logs", "worker.pid")
	if err := rejectInstallLinks(path); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return fmt.Errorf("Worker %s 的 PID 记录无法核验", t.Worker)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(parseServiceProperties(string(data))["pid"])
	if err != nil || pid <= 0 || daemon.IsPIDAlive(pid) {
		return fmt.Errorf("Worker %s 主进程仍在运行或 PID 记录无法核验", t.Worker)
	}
	return nil
}

func planRepair(root string, services []componentTarget, tool jmctlManifestComponent, source string) ([]repairFile, error) {
	var files []repairFile
	binaries := []jmctlManifestComponent{tool}
	toolPaths := map[string][]string{tool.Version: {filepath.Join(root, tool.ProgramPath)}}
	for _, t := range services {
		c := t.Component
		binaries = append(binaries, c)
		if t.Role == "worker" {
			copy := tool
			copy.Version, copy.SHA256 = c.Version, upgradeEmergencySHA(c, tool)
			copy.ProgramPath = filepath.ToSlash(filepath.Join(filepath.Dir(c.ProgramPath), "bin", installBinaryName("jmctl")))
			binaries = append(binaries, copy)
			toolPaths[c.Version] = append(toolPaths[c.Version], filepath.Join(root, copy.ProgramPath))
		}
		plan, err := managedRegistrationPlan(root, c)
		if err != nil {
			return nil, err
		}
		data, err := json.MarshalIndent(plan, "", "  ")
		if err != nil {
			return nil, err
		}
		files = append(files, repairPlanFile(filepath.Join(root, "services", plan.ServiceName+".json"), append(data, '\n'), 0600))
		if plan.SystemdUnit != "" {
			files = append(files, repairPlanFile(plan.unitPath(), []byte(plan.SystemdUnit), 0644))
		}
	}
	for _, c := range binaries {
		var candidates []string
		if c.Role == "jmctl" {
			candidates = toolPaths[c.Version]
		}
		f, err := planRepairBinary(root, c, source, candidates)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	seen := map[string]bool{}
	for i := range files {
		f := &files[i]
		key := discoveryPathKey(f.Target)
		if seen[key] {
			return nil, fmt.Errorf("重复的修复目标 %s", f.Target)
		}
		seen[key] = true
		if f.data != nil {
			if err := f.inspect(); err != nil {
				return nil, err
			}
		}
	}
	return files, nil
}

func repairPlanFile(path string, data []byte, mode os.FileMode) repairFile {
	return repairFile{jmctlRepairResult: jmctlRepairResult{Role: "service-plan", Target: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}, data: data, mode: mode}
}

func repairDigest(path string) (string, int64, error) {
	if err := rejectInstallLinks(path); err != nil {
		return "", 0, err
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%s 不是普通文件", path)
	}
	return sha256File(path)
}

func (f *repairFile) inspect() error {
	before, size, err := repairDigest(f.Target)
	if err != nil {
		return err
	}
	f.before = before
	f.Changed = before != f.SHA256
	if !f.Changed {
		f.Size = size
		f.Message = "目标文件已通过摘要校验"
	}
	return nil
}

// 本地来源如带 manifest.json，按角色和平台选择实际发行文件名。裸目录和缓存仍须匹配锁定摘要。
func planRepairBinary(root string, c jmctlManifestComponent, source string, candidates []string) (repairFile, error) {
	var f repairFile
	if !c.Managed || c.Running || c.InstallPhase == "detached" || !validInstallVersion(c.Version) || len(c.SHA256) != 64 || !isLowerHex(c.SHA256) {
		return f, errors.New("修复需要已停机、受管且锁定版本和摘要的组件")
	}
	path, err := jmctlSafePath(root, c.ProgramPath)
	if err != nil {
		return f, err
	}
	f.jmctlRepairResult = jmctlRepairResult{Role: c.Role, Target: path, SHA256: c.SHA256}
	if err := f.inspect(); err != nil || !f.Changed {
		return f, err
	}
	base := filepath.Base(path)
	if source != "" {
		dir, err := filepath.Abs(source)
		if err != nil {
			return f, err
		}
		if _, err := os.Lstat(filepath.Join(dir, "manifest.json")); err == nil {
			m, err := LoadArtifactManifest(dir)
			if err != nil {
				return f, err
			}
			goos, arch := targetOSArch()
			entry, err := m.SelectArtifact(c.Role, goos, arch)
			if err != nil || m.Version != c.Version || entry.SHA256 != c.SHA256 {
				return f, fmt.Errorf("来源清单中 %s 的版本、平台或摘要不符", c.Role)
			}
			f.Source, err = VerifyArtifact(dir, entry)
			if err != nil {
				return f, err
			}
			f.Size = entry.Size
			return f, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return f, err
		}
		candidates = append(candidates, filepath.Join(dir, c.ProgramPath), filepath.Join(dir, base))
	}
	candidates = append(candidates, filepath.Join(root, "versions", c.Version, base), filepath.Join(root, "var", "artifacts", c.Version, base), filepath.Join(root, "artifacts", base), filepath.Join(root, "var", "artifacts", base))
	for _, candidate := range candidates {
		if sameJmctlPath(candidate, path) {
			continue
		}
		digest, size, err := repairDigest(candidate)
		if err == nil && digest == c.SHA256 {
			f.Source, f.Size = candidate, size
			return f, nil
		}
	}
	return f, fmt.Errorf("没有找到 %s 摘要匹配的同版修复制品 %s", c.Role, c.SHA256)
}

// 在同一安装根暂存并核验全部文件，发布前再次确认服务停止、清单未变、目标没有被并发修改。
func applyRepair(root string, files []repairFile, check func() error) error {
	var pending []int
	for i, f := range files {
		if f.Changed {
			pending = append(pending, i)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	staging, err := os.MkdirTemp(root, ".jmctl-repair-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for _, i := range pending {
		f := &files[i]
		dst := filepath.Join(staging, strconv.Itoa(i))
		if f.data != nil {
			if err := os.WriteFile(dst, f.data, f.mode); err != nil {
				return err
			}
		} else if err := stageInstallBinary(f.Source, dst, f.SHA256); err != nil {
			return err
		}
		digest, size, err := sha256File(dst)
		if err != nil || digest != f.SHA256 {
			return fmt.Errorf("修复暂存文件校验失败: %s", f.Target)
		}
		f.Size = size
	}
	if check != nil {
		if err := check(); err != nil {
			return fmt.Errorf("%w: %w", errRefused, err)
		}
	}
	for _, i := range pending {
		f := &files[i]
		before, _, err := repairDigest(f.Target)
		if err != nil || before != f.before {
			return fmt.Errorf("%w: 目标文件已变化 %s", errRefused, f.Target)
		}
	}
	for n, i := range pending {
		f := &files[i]
		err := rejectInstallLinks(f.Target)
		if err == nil {
			err = os.MkdirAll(filepath.Dir(f.Target), 0750)
		}
		if err == nil {
			err = os.Rename(filepath.Join(staging, strconv.Itoa(i)), f.Target)
		}
		if err != nil {
			if n != 0 {
				return fmt.Errorf("%w: 已恢复 %d 个文件，%s 替换失败: %w", errPartial, n, f.Target, err)
			}
			return fmt.Errorf("原子替换 %s 失败: %w", f.Target, err)
		}
		digest, _, err := repairDigest(f.Target)
		if err != nil || digest != f.SHA256 {
			return fmt.Errorf("%w: 修复后文件校验失败: %s", errPartial, f.Target)
		}
		f.Message = "已恢复同版文件"
	}
	return nil
}

// repairJmctlComponent 是单文件入口，调用者须先检查目标服务。
func repairJmctlComponent(root string, c jmctlManifestComponent, sourceDir string) (jmctlRepairResult, error) {
	file, err := planRepairBinary(root, c, strings.TrimSpace(sourceDir), nil)
	if err != nil {
		return file.jmctlRepairResult, err
	}
	files := []repairFile{file}
	err = applyRepair(root, files, nil)
	return files[0].jmctlRepairResult, err
}
