package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/wcpe/JianManager/internal/worker/daemon"
	workerprocess "github.com/wcpe/JianManager/internal/worker/process"
)

var legacyServiceCheck = checkLegacyServices
var legacyProcesses = process.Processes

// 导入前和发布前都重新查询。只报告阻断项，不输出服务环境或进程命令行，也不发送停机指令。
func checkLegacyOffline(root string) error {
	if err := rejectInstallLinks(root); err != nil {
		return err
	}
	if err := legacyServiceCheck(root); err != nil {
		return err
	}
	return checkComponentProcessesOffline(root)
}

// 未注册的组件也可能是手动启动的。只核对指定目录下程序、工作目录和引用路径。
func checkComponentProcessesOffline(root string) error {
	procs, err := legacyProcesses()
	if err != nil {
		return fmt.Errorf("无法确认组件进程已退出: %w", err)
	}
	for _, p := range procs {
		if p.Pid <= 0 || int(p.Pid) == os.Getpid() {
			continue
		}
		exe, err := p.Exe()
		if err == nil && filepath.IsAbs(exe) && pathWithin(root, exe) {
			return fmt.Errorf("旧目录内仍有进程 PID %d，请先安全停止", p.Pid)
		}
		// 同名程序可能在其他目录运行，需核对工作目录和显式的配置/数据根参数。
		name := exe
		if name == "" {
			name, _ = p.Name()
		}
		base := binaryBase(strings.ToLower(name))
		if !strings.HasPrefix(base, "jianmanager") && base != "worker" && !strings.HasPrefix(base, "worker-") &&
			!strings.HasPrefix(base, "control-plane") && base != "java" && base != "javaw" && base != "mcbot" {
			continue
		}
		if err != nil || !filepath.IsAbs(exe) {
			if alive, probeErr := daemon.ProbePID(int(p.Pid)); probeErr != nil || alive {
				return fmt.Errorf("无法确认候选进程 PID %d 的路径，请先核对权限和归属", p.Pid)
			}
			continue
		}
		cwd, cwdErr := p.Cwd()
		cmd, cmdErr := p.Cmdline()
		if filepath.IsAbs(cwd) && pathWithin(root, cwd) || legacyRootReferenced(root, cmd) {
			return fmt.Errorf("进程 PID %d 仍使用旧部署目录，请先安全停止", p.Pid)
		}
		if cwdErr != nil || cmdErr != nil || cwd == "" || cmd == "" {
			if alive, probeErr := daemon.ProbePID(int(p.Pid)); probeErr != nil || alive {
				return fmt.Errorf("无法确认候选进程 PID %d 的工作目录和启动参数，请先核对权限和归属", p.Pid)
			}
		}
	}
	return nil
}

// 服务参数可能带引号和空格，必须同时匹配目录边界，避免把同前缀的另一套安装算到本次目标。
func legacyRootReferenced(root, value string) bool {
	root = discoveryPathKey(root)
	if isWindows() {
		value = strings.ToLower(filepath.FromSlash(value))
	}
	for {
		before, after, found := strings.Cut(value, root)
		if !found {
			return false
		}
		if (before == "" || strings.ContainsAny(before[len(before)-1:], "=\"' \t\n")) &&
			(after == "" || strings.ContainsAny(after[:1], "/\\\"' \t\r\n;")) {
			return true
		}
		value = after
	}
}

// 旧 Worker 退出后 daemon、收养的游戏进程和容器仍可能存活。与 list 不同，损坏记录必须阻断导入。
func checkLegacyInstances(dataRoot string) error {
	dir := filepath.Join(dataRoot, "var", "servers")
	if err := rejectInstallLinks(dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != workerprocess.InstanceIndexFilename && !strings.HasSuffix(name, ".pid") && !strings.HasSuffix(name, ".adopted") {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || isInstallLink(info) || info.Size() > 16<<20 {
			return fmt.Errorf("实例记录不是普通文件或超过大小限制: %s", path)
		}
		if err := checkOfflineIndex(path, false); err != nil {
			return fmt.Errorf("请先核对旧实例记录 %s 并安全停服: %w", name, err)
		}
	}
	return nil
}

// Docker 的实例表可能晚于容器运行状态。仅在调用方还会向本机引擎核对时跳过缓存状态。
func checkOfflineIndex(path string, verifyDockerSeparately bool) error {
	if strings.HasSuffix(path, ".pid") {
		rec, err := daemon.NewPIDFile(path).ReadRecord()
		if err != nil || rec.WrapperPID <= 0 {
			return errors.New("无法解析 daemon PID")
		}
		if err := checkLegacyPID(rec.WrapperPID); err != nil {
			return err
		}
		return checkLegacyPID(rec.JavaPID)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if strings.HasSuffix(path, ".adopted") {
		var rec instanceRecord
		if json.Unmarshal(raw, &rec) != nil || rec.PID <= 0 {
			return errors.New("无法解析收养进程 PID")
		}
		return checkLegacyPID(rec.PID)
	}
	idx, err := workerprocess.DecodeInstanceIndex(raw, !verifyDockerSeparately)
	if err != nil {
		return errors.New("无法解析实例清单")
	}
	for _, instance := range idx.Instances {
		if verifyDockerSeparately && instance.ProcessType == string(workerprocess.ProcessTypeDocker) && instance.UUID != "" {
			continue
		}
		switch workerprocess.InstanceState(strings.ToUpper(instance.State)) {
		case workerprocess.StateStopped, workerprocess.StateCrashed:
		default:
			return errors.New("实例清单中有未确认停止的负载")
		}
		if err := checkLegacyPID(instance.PID); err != nil {
			return err
		}
	}
	return nil
}

func checkLegacyPID(pid int) error {
	if pid == 0 {
		return nil
	}
	if pid < 0 || pid > 1<<31-1 {
		return errors.New("实例 PID 无效")
	}
	if alive, err := daemon.ProbePID(pid); err != nil || alive {
		return fmt.Errorf("PID %d 仍存活或无法确认已退出", pid)
	}
	return nil
}

// 发布和续办均重新核对原引擎。已暂存的摘要必须与本次按正式路径计算的结果相同。
func (p *legacyPlan) checkWorkerImport(c legacyPart) (string, error) {
	if err := checkLegacyInstances(c.Data); err != nil {
		return "", err
	}
	source := filepath.Join(c.Data, "var", "servers")
	target := filepath.Join(p.Destination, c.relativeData(), "var", "servers")
	proof, err := workerprocess.VerifyDockerImport(context.Background(), source, target, p.dockerEngineID)
	if err != nil || p.pending == nil || p.pending.Phase != "publishing" {
		return proof, err
	}
	dir := target
	if _, err := os.Lstat(filepath.Join(p.Destination, "workers")); errors.Is(err, os.ErrNotExist) {
		dir = filepath.Join(p.Destination, importPendingDir, "ready", c.relativeData(), "var", "servers")
	}
	raw, err := os.ReadFile(filepath.Join(dir, workerprocess.DockerBindingFile))
	if errors.Is(err, os.ErrNotExist) && proof == "" {
		return "", nil
	}
	if err != nil || proof == "" || string(raw) != proof {
		return "", errors.New("目标节点 Docker 身份已变化，请核对原节点及导入目录")
	}
	return proof, nil
}

// 仅清理暂存副本中无法标识实例的历史结束记录，保留其他条目及未知字段。
func normalizeImportedIndex(dir string) error {
	path := filepath.Join(dir, workerprocess.InstanceIndexFilename)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	idx, err := workerprocess.DecodeInstanceIndex(raw, true)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	for key, data := range doc {
		if !strings.EqualFold(key, "instances") {
			continue
		}
		var records []json.RawMessage
		if err := json.Unmarshal(data, &records); err != nil || len(records) != len(idx.Instances) {
			return errors.New("导入实例清单不一致")
		}
		kept := records[:0]
		for i, inst := range idx.Instances {
			if inst.UUID != "" {
				kept = append(kept, records[i])
			} else if err := checkLegacyPID(inst.PID); err != nil {
				return err
			}
		}
		if len(kept) == len(records) {
			return nil
		}
		doc[key], err = json.Marshal(kept)
		if err != nil {
			return err
		}
	}
	raw, err = json.Marshal(doc)
	if err != nil {
		return err
	}
	if _, err := workerprocess.DecodeInstanceIndex(raw, false); err != nil {
		return err
	}
	return atomicWrite(path, raw, 0600)
}
