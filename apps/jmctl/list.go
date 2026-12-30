package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wcpe/JianManager/internal/platform/dataroot"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// instanceInfo 是 jmctl 从一份 <uuid>.pid 记录还原出的本机受管实例视图。
// 仅含展示与寻址所需字段，不引入 Worker 的任何重量级状态。
type instanceInfo struct {
	UUID       string // 实例 UUID
	Generation string
	WrapperPID int    // daemon wrapper 进程 PID
	JavaPID    int    // 被托管的 Java 进程 PID（诊断/展示）
	ProbePort  int    // 同版修复时复核存活实例的探针端口
	SocketAddr string // Unix Socket 路径 / Named Pipe 名称
	WorkDir    string // 实例工作目录
	Alive      bool   // wrapper 进程是否存活（IsPIDAlive 探测）
}

// 显式使用旧参数时保留无清单救援能力。默认优先在入口、工作目录及安装环境附近寻找清单，
// 不依赖系统服务，也不把另一部署的 Worker 当作当前目录的默认节点。
type emergencySelection struct {
	targetSelection
	dataDir, pidDir string
}

func (s *emergencySelection) bind(fs *flag.FlagSet) {
	s.targetSelection.bind(fs)
	bindTargetValue(fs, "data-dir", "数据根", &s.dataDir)
	bindTargetValue(fs, "pid-dir", "daemon PID 目录或数据根", &s.pidDir)
}

func (s emergencySelection) serversDir() (string, error) {
	var legacy string
	if s.dataDir != "" || s.pidDir != "" {
		var err error
		legacy, err = resolvePIDDir(s.dataDir, s.pidDir)
		if err != nil || s.targetSelection == (targetSelection{}) {
			return legacy, err
		}
	}
	if s.root == "" && s.deployment == "" {
		exe, _ := os.Executable()
		root, err := manifestRootFromEntry(exe)
		if err != nil {
			return "", err
		}
		cwd, _ := os.Getwd()
		for _, dir := range []string{cwd, strings.TrimSpace(os.Getenv("JIANMANAGER_INSTALL_ROOT"))} {
			if dir == "" {
				continue
			}
			if _, err := os.Lstat(jmctlManifestPath(dir)); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return "", err
			}
			abs, err := filepath.Abs(dir)
			if err != nil {
				return "", err
			}
			if root != "" && discoveryPathKey(root) != discoveryPathKey(abs) {
				return "", fmt.Errorf("发现多个安装根，请用 --dir 指定目标")
			}
			root = abs
		}
		if root == "" && s.worker == "" {
			legacyDir, legacyErr := resolvePIDDir("", "")
			if legacyErr == nil {
				return legacyDir, nil
			}
			// 独立应急入口找不到原有数据目录时，仍能离线找到仅安装文件的部署。
			// 不扫描全机进程、服务；仅有唯一且清单有效的目标才可省略 --dir。
			roots := indexedDeploymentRoots()
			if dir, err := defaultInstallRoot(); err == nil {
				if _, err := os.Lstat(jmctlManifestPath(dir)); !errors.Is(err, os.ErrNotExist) {
					roots = append(roots, dir)
				}
			}
			if len(roots) == 0 {
				return "", legacyErr
			}
			candidate, err := selectJmctlCandidate(discoverJmctlDeployments(roots), "")
			if err != nil {
				return "", err
			}
			root = candidate.Root
		}
		s.root = root
	}
	target, err := s.targetSelection.resolve("worker")
	if err != nil {
		return "", err
	}
	servers := filepath.Join(componentDataRoot(target), "var", "servers")
	if err := rejectInstallLinks(servers); err != nil {
		return "", err
	}
	if legacy != "" {
		abs, err := filepath.Abs(legacy)
		if err != nil || discoveryPathKey(abs) != discoveryPathKey(servers) {
			return "", fmt.Errorf("指定的 PID 目录与 Worker %q 不符", target.Worker)
		}
	}
	return servers, nil
}

// resolvePIDDir 解析 daemon PID 文件目录，与 Worker 实际写入路径对齐。
//
// Worker 把 <uuid>.pid 写到「服务器工作目录根」= 数据根下 var/servers（process.Manager 的
// pidDir 即 serversDir，见 cmd/worker/main.go）。jmctl 据此发现实例，故按以下优先级解析：
//  1. flag 显式指定（--data-dir 为正式名，指向数据根；--pid-dir 留作兼容别名，
//     既可指数据根也可直指 PID 目录，按实际布局识别）；
//  2. 环境变量 JIANMANAGER_DATA_DIR 指向的数据根下 var/servers；
//  3. 从可执行文件位置向上逐级找 <祖先>/data/var/servers——jmctl 装在
//     /opt/jianmanager/bin/ 时数据根在 /opt/jianmanager/data，cwd 推断会落空；
//  4. 默认数据根 ./data 下 var/servers（开发环境）。
//
// 2/3/4 三档要求目录实际存在才采用，否则继续回退；全部落空报错并提示用 --data-dir。
func resolvePIDDir(dataDirFlag, pidDirFlag string) (string, error) {
	// --data-dir：指数据根，取 <dir>/var/servers；目录不存在也直返（错误信息含用户给的路径更准确）。
	if v := strings.TrimSpace(dataDirFlag); v != "" {
		return filepath.Join(v, "var", "servers"), nil
	}
	// --pid-dir（别名）：优先按「直指 PID 目录」保留旧语义；若给出的是数据根（含 var/servers 子目录）则取其下。
	if v := strings.TrimSpace(pidDirFlag); v != "" {
		if dirExists(filepath.Join(v, "var", "servers")) {
			return filepath.Join(v, "var", "servers"), nil
		}
		return v, nil
	}

	// JIANMANAGER_DATA_DIR 显式设置时优先（存在性检查）。
	if env := strings.TrimSpace(os.Getenv("JIANMANAGER_DATA_DIR")); env != "" {
		serversDir := filepath.Join(env, "var", "servers")
		if dirExists(serversDir) {
			return serversDir, nil
		}
	}

	// 可执行文件向上逐级找 data/var/servers：覆盖 /opt/jianmanager/bin/jmctl（上溯两级
	// 命中 /opt/jianmanager/data）与 /opt/jianmanager/jmctl（一级）两种部署形态。
	if exe, err := os.Executable(); err == nil {
		if real, err2 := filepath.EvalSymlinks(exe); err2 == nil {
			exe = real
		}
		dir := filepath.Dir(exe)
		for i := 0; i < 5; i++ {
			cand := filepath.Join(dir, "data", "var", "servers")
			if dirExists(cand) {
				return cand, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	// cwd 默认数据根（开发环境）。
	if root, err := dataroot.Resolve(""); err == nil {
		serversDir := root.ServersDir()
		if dirExists(serversDir) {
			return serversDir, nil
		}
	}

	return "", fmt.Errorf("未找到 daemon PID 目录（数据根下 var/servers 不存在）；请用 --data-dir 显式指定数据根")
}

// dirExists 判断路径是否为已存在目录。
func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// scanInstances 扫描 pidDir 下所有 *.pid，还原为实例视图（含存活探测）。
// 损坏/无法解析的 PID 文件被跳过（不让单个坏文件阻断整次列举）。
// 结果按 UUID 升序，保证输出与前缀匹配的确定性。
func scanInstances(pidDir string) ([]instanceInfo, error) {
	entries, err := os.ReadDir(pidDir)
	if err != nil {
		return nil, fmt.Errorf("读取 PID 目录 %s 失败: %w", pidDir, err)
	}

	var insts []instanceInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".pid") {
			continue
		}
		pf := daemon.NewPIDFile(filepath.Join(pidDir, e.Name()))
		rec, err := pf.ReadRecord()
		if err != nil {
			continue // 跳过损坏记录
		}
		uuid := rec.InstanceUUID
		if uuid == "" {
			// 旧版裸 PID 文件无 uuid 字段，用文件名（去 .pid）兜底。
			uuid = strings.TrimSuffix(e.Name(), ".pid")
		}
		insts = append(insts, instanceInfo{
			UUID:       uuid,
			Generation: rec.Generation,
			WrapperPID: rec.WrapperPID,
			JavaPID:    rec.JavaPID,
			ProbePort:  rec.ProbePort,
			SocketAddr: rec.SocketAddr,
			WorkDir:    rec.WorkDir,
			Alive:      daemon.IsPIDAlive(rec.WrapperPID),
		})
	}
	sort.Slice(insts, func(i, j int) bool { return insts[i].UUID < insts[j].UUID })
	return insts, nil
}

// resolvePrefix 在实例集合中按 UUID 唯一前缀解析目标（类 docker/git 短 ID）。
// 唯一匹配返回该实例；多个匹配报错并列出候选；无匹配 / 空前缀报错。
func resolvePrefix(insts []instanceInfo, prefix string) (instanceInfo, error) {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return instanceInfo{}, fmt.Errorf("实例前缀为空；请提供 UUID 或其唯一前缀")
	}
	var matches []instanceInfo
	for _, in := range insts {
		if strings.HasPrefix(in.UUID, prefix) {
			matches = append(matches, in)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return instanceInfo{}, fmt.Errorf("没有实例的 UUID 以 %q 开头", prefix)
	default:
		var uuids []string
		for _, m := range matches {
			uuids = append(uuids, m.UUID)
		}
		return instanceInfo{}, fmt.Errorf("前缀 %q 匹配到多个实例，请补足以唯一确定：\n  %s",
			prefix, strings.Join(uuids, "\n  "))
	}
}

// runList 实现 `jmctl list`：扫描并打印本机全部 daemon 实例（非交互）。
func runList(args []string) error {
	const jmctlName = "jmctl"
	fs := newFlagSet("list")
	var selection emergencySelection
	selection.bind(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%s: 未知参数 %q", fs.Name(), fs.Arg(0))
	}
	pidDir, err := selection.serversDir()
	if err != nil {
		return err
	}
	insts, err := scanInstances(pidDir)
	if err != nil {
		return err
	}
	if len(insts) == 0 {
		fmt.Printf("PID 目录 %s 下无受管 daemon 实例\n", pidDir)
		return nil
	}

	// 合并 Worker 写的实例清单：PID 文件只有寻址信息，没有实例名与业务状态。
	// 清单缺失时（旧版 Worker 或刚升级）降级为只显示 UUID，不报错。
	idx := loadInstanceIndex(pidDir)
	names := idx.byUUID()

	fmt.Printf("PID 目录: %s\n\n", pidDir)
	fmt.Printf("%-36s  %-20s  %-10s  %-8s  %s\n", "UUID", "实例名", "状态", "存活", "工作目录")
	for _, in := range insts {
		alive := "否"
		if in.Alive {
			alive = "是"
		}
		name, state := "-", "-"
		if e, ok := names[in.UUID]; ok {
			if e.Name != "" {
				name = e.Name
			}
			if e.State != "" {
				state = e.State
			}
		}
		fmt.Printf("%-36s  %-20s  %-10s  %-8s  %s\n", in.UUID, name, state, alive, in.WorkDir)
	}

	// 一份可直接照做的下一步，解决「agent 连上来不知道能干什么」。
	fmt.Printf(`
下一步:
  %s emergency --instance <uuid 前缀>     进入控制台（Ctrl+C 优雅停服）
  %s stop <uuid 前缀>       优雅停服
  %s server status          查看部署概况（目录 / 配置 / 服务状态）

要从 Agent 远程管理（启动 / 重启 / 指标）请用 MCP：
  jm token create --name <名称>   生成 Agent 令牌并打印配置片段
`, jmctlName, jmctlName, jmctlName)
	return nil
}
