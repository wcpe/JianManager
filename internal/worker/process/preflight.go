package process

import (
	"context"
	"fmt"
	"github.com/wcpe/JianManager/internal/worker/daemon"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// minUnboundJavaMajor 是未绑定 JDK 的 MC 实例所需的最低 Java 大版本。
// 现代 MC（1.18+）需 Java 17+；未显式绑定 JDK 时以此为安全下限，拦截
// 「PATH 落到老 Java（如 8）跑现代 Paper 致 UnsupportedClassVersionError
// 静默崩在游戏服自身日志」（BUG-012）。绑定了 JDK 则不施此下限（CP 已按实例要求选定）。
const minUnboundJavaMajor = 17

// javaMajorProbe 探测某 java 的大版本：javaBin 为 java 可执行所在目录（空=用 PATH 的 java）。
// 返回 (大版本, 是否成功跑起来)。包级变量以便单测替换。
var javaMajorProbe = probeJavaMajor

// preflightJavaVersion 在启动 MC（java）实例前校验将实际使用的 java 版本，
// 不满足时返回明确错误（指引绑定/安装合适 JDK），避免游戏服以
// UnsupportedClassVersionError 静默崩在自身日志、面板只见 CRASHED 无因（BUG-012）。
//
// 规则：
//   - 非 java 启动命令（node/shell 等）→ 跳过，不误伤非 MC/非 java 实例。
//   - 绑定了 JDK（JavaHome/JDKBinPath 非空）→ 探测绑定的 bin/java；能跑即通过
//     （不施下限，CP 已按实例要求选定该 JDK），跑不起来则报错。
//   - 未绑定 → 探测 PATH 的 java；跑不起来或大版本 < minUnboundJavaMajor 则报错。
func preflightJavaVersion(spec CommandSpec) error {
	if !isJavaStartCommand(spec.StartCommand) {
		return nil
	}
	bound := spec.JDKBinPath != "" || spec.JavaHome != ""
	javaBin := spec.JDKBinPath
	if javaBin == "" && spec.JavaHome != "" {
		javaBin = filepath.Join(spec.JavaHome, "bin")
	}
	major, ok := javaMajorProbe(javaBin)
	if bound {
		if !ok {
			return fmt.Errorf("实例绑定的 JDK 无法运行（%s）：请检查该 JDK 是否完好，或为实例重新绑定可用 JDK", javaBin)
		}
		return nil
	}
	if !ok {
		return fmt.Errorf("实例未绑定 JDK 且 PATH 上无可用 java：请为实例绑定 JDK，或在该节点安装合适大版本的 JDK")
	}
	if major < minUnboundJavaMajor {
		return fmt.Errorf("实例未绑定 JDK，PATH 上的 java 为版本 %d（低于现代 MC 所需的 Java %d）：请为实例绑定合适大版本的 JDK，避免游戏服因 Java 版本不符崩溃", major, minUnboundJavaMajor)
	}
	return nil
}

// isJavaStartCommand 判断启动命令是否调用 java（首个 token 的可执行名为 java/java.exe）。
func isJavaStartCommand(cmd string) bool {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return false
	}
	exe := strings.ToLower(filepath.Base(strings.Trim(fields[0], `"`)))
	return exe == "java" || exe == "java.exe"
}

// probeJavaMajor 跑 `<javaBin>/java -version` 解析大版本；javaBin 空时用 PATH 的 java。
func probeJavaMajor(javaBin string) (int, bool) {
	exe := "java"
	if javaBin != "" {
		exe = filepath.Join(javaBin, "java")
	}
	out, err := exec.Command(exe, "-version").CombinedOutput()
	if err != nil {
		return 0, false
	}
	return parseJavaMajor(string(out))
}

// parseJavaMajor 从 `java -version` 输出解析大版本（`1.8.0_422`→8、`21.0.4`→21、`11.0.2`→11）。
func parseJavaMajor(out string) (int, bool) {
	m := regexp.MustCompile(`version "(\d+)(?:\.(\d+))?`).FindStringSubmatch(out)
	if m == nil {
		return 0, false
	}
	first, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	if first == 1 && m[2] != "" {
		// 旧式 1.X 命名 → 大版本取 X（如 1.8 → 8）。
		second, err := strconv.Atoi(m[2])
		if err != nil {
			return 0, false
		}
		return second, true
	}
	return first, true
}

// preflightListProcesses 是启动预检枚举本机进程的入口（测试可替换）。
// 与孤儿扫描共用 defaultListProcesses 的枚举实现（cmdline/cwd 快照）。
var preflightListProcesses = defaultListProcesses

// preflightPortFree 是端口占用探测入口（测试可替换）。
var preflightPortFree = checkPortFree

// PreflightCheckResult 单项启动预检结果。
type PreflightCheckResult struct {
	Name    string
	OK      bool
	Message string
}

// PreflightStart 对已注册实例做启动前同步预检：校验 java 运行时、工作目录、启动目标 jar，
// 供 CP 在转 STARTING 前同步拦截配置错误，终结「配置错误也要启动中→崩溃兜一圈」。
// docker 实例整体放行（本地 JDK/文件语义不适用）。实例未注册返回 error。
// 与 Start 内嵌的 preflightJavaVersion 同源复用、并存不冲突（纵深防御，防 CP 绕过与竞态窗口）。
//
// 在既有三项后补两项**现场占用**检查（docker 仍整体放行）：
//   - work_dir_busy：工作目录下已有活进程（可能为未纳管进程或残留）；
//   - port_free：实例 server-port 已被本机监听。
//
// 真机背景：外部启动的服务器在磁盘上跑、平台记 STOPPED，此时从面板点「启动」就会双开——
// 撞 world/session.lock、抢端口、两个进程写同一批文件。这两项把双开拦在转 STARTING 之前。
func (m *Manager) PreflightStart(uuid string) ([]PreflightCheckResult, error) {
	return m.PreflightStartContext(context.Background(), uuid)
}

// PreflightStartContext 将预检的截止时间传给隔离能力检查，预检不保留额度。
func (m *Manager) PreflightStartContext(ctx context.Context, uuid string) ([]PreflightCheckResult, error) {
	m.mu.RLock()
	inst, ok := m.instances[uuid]
	if !ok {
		m.mu.RUnlock()
		return nil, fmt.Errorf("实例未注册: %s", uuid)
	}
	if inst.backupOp != backupIdle {
		m.mu.RUnlock()
		return nil, ErrWorldBackupInProgress
	}
	// 实例配置字段由 Manager 锁保护（Create/SetLaunchConfig 均在 m.mu 下写），读时持读锁。
	startCmd := inst.StartCommand
	workDir := inst.WorkDir
	jdkPath := inst.JDKPath
	jdkBinPath := inst.JDKBinPath
	serverPort := inst.ServerPort
	ptype := inst.processType
	state := inst.State
	var plan memoryPlan
	var memoryErr error
	if ptype == ProcessTypeDaemon {
		plan, memoryErr = m.memoryPlanLocked(inst, false)
	}
	// 本实例自己的根进程 PID（daemon=wrapper、direct/docker=子进程）。重启时该进程仍在，
	// work_dir_busy 必须把它及其后代排除，否则会挡住 RUNNING 实例的重启（回归修复）。
	ownRootPID := 0
	if inst.strategy != nil {
		ownRootPID = inst.strategy.GetPID()
	}
	m.mu.RUnlock()

	if ptype == ProcessTypeDocker {
		return []PreflightCheckResult{{Name: "docker", OK: true, Message: "docker 实例跳过本地启动预检"}}, nil
	}

	if ptype == ProcessTypeDaemon {
		if err := daemon.ValidateSocketAddr(daemon.SocketAddr(m.pidDir, uuid)); err != nil {
			return []PreflightCheckResult{toPreflightCheck("socket", err)}, nil
		}
		if memoryErr == nil {
			memoryErr = plan.checkLaunch(ctx)
		}
		if memoryErr != nil {
			return []PreflightCheckResult{toPreflightCheck("memory", memoryErr)}, nil
		}
	}
	checks := []PreflightCheckResult{
		toPreflightCheck("java_runtime", preflightJavaVersion(CommandSpec{
			StartCommand: startCmd,
			JavaHome:     jdkPath,
			JDKBinPath:   jdkBinPath,
		})),
		toPreflightCheck("work_dir", checkWorkDir(workDir)),
		toPreflightCheck("launch_target", checkLaunchTarget(startCmd, workDir)),
	}
	// 的「现场占用」两项只在实例**当前不在运行类状态**时执行。
	//
	// 理由：这两项要防的是「面板记 STOPPED 而磁盘/端口仍被占」（外部启动或残留进程导致的双开）。
	// 而实例处于 RUNNING/STARTING/STOPPING 时，其工作目录与端口**本就被自己的进程正当占用**——
	// 重启 = 先停后启，CP 在**停止之前**调用本预检，此时若照常检查，任何 RUNNING 实例的「重启」
	// 都会被自己挡下（真机复现：r3-z1-g2 重启先被 work_dir_busy 拒、修掉后又因 port_free 拒）。
	// 运行类状态下无「双开」风险：后续 startLocked 会先等旧进程退净。
	if !mayOwnLiveProcess(state) {
		checks = append(checks,
			toPreflightCheck("work_dir_busy", checkWorkDirBusy(workDir, ownRootPID)),
			toPreflightCheck("port_free", preflightPortFree(serverPort)),
		)
	}
	return checks, nil
}

// checkWorkDirBusy 报告工作目录下是否已有活进程（防双开）。
//
// 判据是**预检专用**的 preflightWorkDirOccupied（cwd 优先），**刻意比孤儿扫描的 procInWorkDir 严格**：
// 命令行里出现工作目录路径只是「提到了它」，不代表进程在该目录运行。两者口径差异的理由见该函数注释。
// 命中即失败，message 含占用 PID 与处置指引（接管或清理）。
//
// **必须排除本实例自己的进程树**（ownRootPID 及其全部后代）：重启 = 先停后启，CP 在**停止之前**
// 就调用本预检，此刻实例自己的 wrapper/java 仍占着工作目录——若不排除，任何 RUNNING 实例的
// 「重启」都会被自己挡下（真机复现：r3-z1-g2 重启失败，占用 PID 正是它自己的 java）。
// 排除自身后判据才回到本意：**外部/残留**进程占用工作目录才是危险信号
// （面板 STOPPED 而磁盘在跑），而这类进程不是实例自己的后代。
//
// 枚举失败时**不拦启动**（只告警）：本项是「尽力而为的现场探测」，基础设施读取失败（/proc 权限等）
// 不应把正常启动挡在门外；真正的双开仍有端口检查与游戏服自身的 world 锁兜底。
func checkWorkDirBusy(workDir string, ownRootPID int) error {
	if workDir == "" {
		return nil // 空工作目录由 work_dir 项负责报错
	}
	procs, err := preflightListProcesses()
	if err != nil {
		slog.Warn("启动预检：进程枚举失败，跳过工作目录占用检查", "workDir", workDir, "error", err)
		return nil
	}
	clean := filepath.Clean(workDir)
	// 排除本进程：若实例工作目录恰是 Worker 数据根/其父目录，Worker 自己会被自己的 cwd 误判为占用。
	self := os.Getpid()
	// 计算本实例自己的进程树（根 + 全部后代），这些 PID 一律不算「外来占用」。
	own := ownProcessTree(procs, ownRootPID)
	for _, proc := range procs {
		if proc.PID <= 0 || proc.PID == self {
			continue
		}
		if _, isOwn := own[proc.PID]; isOwn {
			continue // 本实例自己的进程（wrapper/java）：重启场景下属预期
		}
		// 占用判据（预检专用，cwd 优先 + 可执行体必须是运行时）：判据的取舍与误报现场见
		// preflightWorkDirOccupied 的注释。这里**不**复用孤儿扫描的 procInWorkDir——
		// 那条「命令行含工作目录路径」的子串判据会把一条无关的 cp/mkdir 命令判成占用（issue #101）。
		if !preflightWorkDirOccupied(proc, clean) {
			continue
		}
		return fmt.Errorf("工作目录下已有活进程（pid=%d：%s），可能为未纳管进程或残留，请先接管或清理：%s",
			proc.PID, truncateCmdline(proc.Cmdline), clean)
	}
	return nil
}

// preflightWorkDirOccupied 报告进程是否「占着」工作目录——**启动预检专用**判据。
//
// ## 为什么不复用 procInWorkDir
//
// procInWorkDir 的第二判据是「命令行含工作目录路径」的子串匹配。那对孤儿扫描是**必需**的召回：
// wrapper 死了而 Java 还活着时，Java 的 cwd 可能取不到（/proc 权限、进程刚 exec），只能靠 cmdline
// 里的 jar 路径认出它；扫描漏报的后果是残留进程长期占着 session.lock 无人处置。
//
// 但同一判据用在预检上会**误报阻塞启动**（issue #101）：任何无关进程只要命令行里出现该路径字符串
// 就算占用。真机现场是运维向工作目录拷贝 server.jar 的那条命令——
//
//	bash -c 'WD=/…/pa…; cp /tmp/jmchain/paper.jar $WD/paper.jar'
//
// 它同时穿透两道过滤：cmdline 含工作目录路径（procInWorkDir 命中），又含 `paper`/`.jar`
// （looksLikeRuntimeCmdline 命中），于是**这条 cp 命令本身**被判成「工作目录下已有活进程」，
// 启动被 PREFLIGHT_FAILED 拒掉；命令退出后重试即成功——是误报而非真占用。
//
// ## 判据（cwd 优先，命令行谨慎回退）
//
//  1. **cwd 可读时以 cwd 为准**：只有 cwd 落在工作目录之下**且**可执行体像运行时（java / 基岩版）
//     才算占用。cwd 不在该目录之下即判不占用——命令行里出现该路径只是「提到了它」。
//     「可执行体像运行时」这道附加条件排掉的是 cwd 恰在目录里的运维动作：运维用 tmux 起的服，
//     目录里除了 java 还有 tmux 的 shell（`-bash`）、`tee` 管道、以及在目录里手工跑
//     `cp paper.jar …` 的 shell。它们占着这个目录却**不占端口、不持锁、不影响新进程启动**；
//     把它们当占用会得到真机见过的现象——服已停（java 早退出）只剩 tmux 空壳，面板却拒绝启动
//     并报「工作目录下已有活进程（pid=X：-bash），请先接管或清理」，而运维对着一台已停的服
//     根本无从「接管」，启动路径就死在这里。
//  2. **cwd 取不到时**（Windows 常见、/proc 权限受限）谨慎回退：要求命令行含工作目录路径
//     **且可执行体像运行时**，而不是「命令行任意位置出现 .jar」。后者正是上面那条 cp 命令穿透的原因。
//
// 已知的**刻意漏判**（换来不再误拒）：外部以 `cd /父目录 && java -jar <工作目录>/server.jar` 起的服，
// cwd 落在父目录而非工作目录，本项不再拦。这种启动方式下游戏的世界目录也在父目录、不持工作目录的
// world/session.lock，真正会冲突的是端口——由同一份预检里的 port_free 兜住。
//
// ## 取舍：预检宁可漏判，扫描不可漏报
//
// 两处判据**刻意不同口径**，且不得互相「统一」：
//   - 预检漏判（少拦一次双开）有兜底——同一份预检里的 port_free，以及游戏服自身的
//     world/session.lock 都会拦住真正的双开；反过来把正常启动误拒，运维没有任何绕过手段
//     （面板只会回 PREFLIGHT_FAILED，且往往重试才成功，表现为随机不可启动）。
//   - 孤儿扫描漏报没有兜底：残留进程长期占锁、平台显示停止而磁盘在跑，只能靠人工发现。
//
// 故收紧只发生在预检这一侧，procInWorkDir 与 looksLikeRuntimeCmdline 对扫描保持原样。
func preflightWorkDirOccupied(proc ScannedProcess, workDir string) bool {
	if workDir == "" {
		return false
	}
	// cwd 是进程身份的一部分：取到了就以它为准，不再看命令行里是否「提到」该路径。
	if proc.Cwd != "" {
		return pathUnder(proc.Cwd, workDir) && looksLikeRuntimeExecutable(proc.Cmdline)
	}
	// cwd 取不到：只能靠命令行，但要求**可执行体**像运行时——避免「命令行任意位置含 .jar」误判。
	return looksLikeRuntimeExecutable(proc.Cmdline) && strings.Contains(proc.Cmdline, workDir)
}

// ownProcessTree 返回以 rootPID 为根、在给定进程快照里的全部后代 PID（含 root 自身）。
// rootPID<=0 或无匹配时返回空集合。用「父指针逐级上溯」实现：对每个进程沿 ppid 链上溯，
// 命中 root 即计入——无需依赖进程表的拓扑顺序。
func ownProcessTree(procs []ScannedProcess, rootPID int) map[int]struct{} {
	own := make(map[int]struct{})
	if rootPID <= 0 {
		return own
	}
	parent := make(map[int]int, len(procs))
	for _, p := range procs {
		parent[p.PID] = p.PPID
	}
	own[rootPID] = struct{}{}
	for _, p := range procs {
		cur := p.PID
		for depth := 0; depth < 64; depth++ { // 深度上限防御异常 ppid 环
			if cur == rootPID {
				own[p.PID] = struct{}{}
				break
			}
			next, ok := parent[cur]
			if !ok || next <= 0 || next == cur {
				break
			}
			cur = next
		}
	}
	return own
}

// checkPortFree 探测端口在本机是否可监听（防双开抢端口）。
// 用 net.Listen("tcp", ":<port>") 试绑：成功即空闲（立即 Close 释放，无副作用），失败即视为被占用。
// port<=0（未配置/未知端口）不检查——由 CP 侧的端口分配负责。
// checkPortFree 探测端口在本机是否真的已被监听（防双开抢端口）。
//
// 为什么要「以监听为准 + 有界重试」而非单纯试绑：早先实现只用 `net.Listen("tcp", ":port")`
// 试绑、失败即判占用，真机出现**偶发误报**（同一实例重试启动即成功）——试绑会被本进程自身
// 瞬时状态（并发预检各自短暂的监听 socket、刚 Close 尚未完全释放）误伤，把一次正常启动挡在门外。
//
// 现判据分两步，任一确证「有人在听」才算占用：
//  1. **连接探测**（决定性证据）：能连上 `127.0.0.1`/`[::1]` 的该端口即说明确有监听者；
//  2. **试绑兜底**（覆盖只绑在特定网卡地址、回环连不上的监听者）：试绑失败时**有界重试一次**
//     （间隔 100ms），两次都失败才判占用——用重试吸收上述瞬时自碰撞。
//
// 端口空闲时两步都不会误报：连不上 + 试绑成功。
func checkPortFree(port int) error {
	if port <= 0 {
		return nil
	}
	if portListening(port) {
		return fmt.Errorf("端口 %d 在本节点已被监听（可能为未纳管进程或残留实例），请先接管或释放该端口后再启动", port)
	}
	// 试绑兜底：失败重试一次，吸收本进程自身的瞬时占用（并发预检 / 刚释放未完全）。
	for attempt := 0; attempt < 2; attempt++ {
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err == nil {
			_ = ln.Close()
			return nil
		}
		if attempt == 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return fmt.Errorf("端口 %d 在本节点已被监听（可能为未纳管进程或残留实例），请先接管或释放该端口后再启动", port)
}

// portListening 报告本机是否有进程在该端口上接受连接（v4/v6 各试一次回环）。
// 连接被拒即「无人监听」；任何其它错误（超时等）也按「无确证」处理，交由试绑兜底判定。
func portListening(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 300*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

// toPreflightCheck 把 err 归一为预检项结果：nil→通过，否则失败并带面向用户的原因。
func toPreflightCheck(name string, err error) PreflightCheckResult {
	if err != nil {
		return PreflightCheckResult{Name: name, OK: false, Message: err.Error()}
	}
	return PreflightCheckResult{Name: name, OK: true}
}

// checkWorkDir 校验实例工作目录存在且为目录。
func checkWorkDir(dir string) error {
	if dir == "" {
		return fmt.Errorf("实例工作目录未设置")
	}
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("实例工作目录不存在：%s", dir)
		}
		return fmt.Errorf("无法访问实例工作目录（%s）：%v", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("实例工作目录不是目录：%s", dir)
	}
	return nil
}

// checkLaunchTarget 若启动命令含 `-jar <path>`，校验该 jar（相对工作目录解析）存在；
// 解析不出 jar（自定义命令）则保守放行，不误拦非 -jar 启动方式（宁漏勿误伤）。
func checkLaunchTarget(startCommand, workDir string) error {
	jar := parseJarPath(startCommand)
	if jar == "" {
		return nil
	}
	path := jar
	if !filepath.IsAbs(path) {
		path = filepath.Join(workDir, jar)
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("启动目标 jar 不存在：%s（请确认已放入工作目录或完成搭建）", jar)
		}
		return fmt.Errorf("无法访问启动目标 jar（%s）：%v", jar, err)
	}
	return nil
}

// parseJarPath 从启动命令解析 `-jar` 后的 jar 路径；无则返回空串。
func parseJarPath(cmd string) string {
	fields := strings.Fields(cmd)
	for i, f := range fields {
		if f == "-jar" && i+1 < len(fields) {
			return strings.Trim(fields[i+1], `"`)
		}
	}
	return ""
}
