package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// daemonStrategy 通过独立 wrapper 子进程管理游戏服。
// Worker spawn wrapper 子进程（脱离 Worker 进程组），wrapper 作为 Java 父进程。
// 两者通过 Unix Socket / Named Pipe + 二进制帧协议通信。
// Worker 退出/重启时 wrapper 继续运行，Worker 重启后通过 PID 文件 reconnect。
type daemonStrategy struct {
	mu     sync.Mutex
	spec   CommandSpec
	mgr    *Manager
	pidDir string

	// 每台 wrapper 只保留最新的连接。首次建连、命令重连和停止共用拨号锁，
	// 避免后一次 Accept 在对端读取停止帧之前就替换连接。
	dialMu sync.Mutex

	// writeMu 串行化对控制连接的帧写入。Frame.Encode 分 5 次 Write（4 个头部字段 +
	// 载荷），而这条连接由多个调用方共享（console 命令、Kill/Stop、自动重启、并发重连）：
	// 不串行化时两次 Encode 会交错成坏帧，wrapper 解码失败即关闭该连接——表现为
	// 「命令看似下发成功，连接却随即失效」，正是本缺陷要根治的失联形态。
	writeMu sync.Mutex

	// wrapperCommand 为启动配置的受控 helper 测试接缝；nil 始终执行当前 Worker 的 daemon 子命令。
	wrapperCommand func(executable string) *exec.Cmd
	wrapperCmd     *exec.Cmd
	// wrapperPID 独立保存 PID 记录。Windows 上无法打开句柄时仍需保留已确认的 PID，供心跳与状态快照使用。
	wrapperPID int
	generation string
	recovered  bool
	oomExited  bool // 已回收本代 wrapper 且内核确认其独立组无存活进程。
	conn       net.Conn
	state      InstanceState
	safeStop   *safeStopDispatch // 仅受控停止可凭同代未发送证据重试，受 mu 保护。
	closed     bool

	// readWg 跟踪输出读取 goroutine
	readWg sync.WaitGroup
	// connectDone 在尝试连接 wrapper 完成后关闭（成功/失败）
	connectDone chan struct{}
	// 受 mu 保护。停止、换代、回收和关闭时唤醒正在退避的首次连接。
	cancelConnect context.CancelFunc
}

// newDaemonStrategy 构造 daemon 策略。
func newDaemonStrategy(mgr *Manager, spec CommandSpec) *daemonStrategy {
	return &daemonStrategy{
		spec:        spec,
		mgr:         mgr,
		pidDir:      mgr.pidDir,
		state:       StateStopped,
		connectDone: make(chan struct{}),
	}
}

// wrapperConfig 仅复制运行配置。Docker 限额和配额巡检的收紧值不能套用到 daemon。
// Linux 的独立内存保护由 Worker 根据实例启动规格重新核实。
func (d *daemonStrategy) wrapperConfig() daemon.WrapperConfig {
	return daemon.WrapperConfig{
		InstanceUUID:               d.spec.UUID,
		Generation:                 uuid.NewString(),
		StartCommand:               d.spec.StartCommand,
		StopCommand:                d.spec.StopCommand,
		WorkDir:                    d.spec.WorkDir,
		EnvVars:                    d.spec.EnvVars,
		JavaHome:                   d.spec.JavaHome,
		JDKBinPath:                 d.spec.JDKBinPath,
		AutoRestart:                d.spec.AutoRestart,
		PIDDir:                     d.pidDir,
		ProbePort:                  d.spec.ProbePort,
		GracefulStopTimeoutSeconds: d.spec.GracefulStopTimeoutSeconds,
	}
}

func (d *daemonStrategy) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("实例 %s 启动中止: %w", d.spec.UUID, err)
	}
	// 只有当前 Unix socket 路径明确缺失，才把旧地址记录作为需要人工接管的迁移残留快速拒绝。
	// 当前 socket 仍存在时，旧代可能已恢复控制且正在优雅退出，必须保留正常的上一代退出等待。
	// Named Pipe 与文件路径不同；查询出错也不能推断缺失，均继续走既有等待与防双开守卫。
	canonical := daemon.SocketAddr(d.pidDir, d.spec.UUID)
	socketMissing := false
	if runtime.GOOS != "windows" {
		_, err := os.Lstat(canonical)
		socketMissing = os.IsNotExist(err)
	}
	if rec, err := daemon.NewPIDFile(daemon.PIDFileName(d.pidDir, d.spec.UUID)).ReadRecord(); socketMissing && err == nil &&
		rec.InstanceUUID == d.spec.UUID && rec.SocketAddr != "" && rec.SocketAddr != canonical &&
		(d.mgr.pidAlive(rec.WrapperPID) || d.mgr.pidAlive(rec.JavaPID)) {
		d.mu.Lock()
		d.state = StateCrashed
		d.mu.Unlock()
		return fmt.Errorf("实例 %s 启动中止：旧部署残留需接管/清理，wrapperPid=%d javaPid=%d 记录地址=%s 当前地址=%s；请先恢复控制连接并停止旧实例，或显式接管/清理后再启动，拒绝新旧并存",
			d.spec.UUID, rec.WrapperPID, rec.JavaPID, rec.SocketAddr, daemon.SocketAddr(d.pidDir, d.spec.UUID))
	}
	// 重启前等待上一代 wrapper/Java 完全退出，避免快速 stop→start 时旧进程仍占监听端口/socket
	// 导致新进程端口冲突崩溃。不持 d.mu，以免长时间阻塞 State()/SendCommand 等查询；
	// pidDir/UUID 构造后不可变，无锁读取安全；并发启动已由 Manager 的 STARTING 状态串行化。
	//
	// 旧 wrapper 的停止只下发控制帧，接管与主动重启也可能交错。
	// 启动前仍须独立检查上一代的退出情况，预算耗尽时拒绝并发拉起。
	//
	// ctx 必须传下去（复审 P1-5）：等待预算可达分钟级，而调用方可能提前取消/超时。取消时返回
	// 可重试错误（daemon.ErrStartWaitCanceled）且**保持原状态**——「还没来得及判定」不是崩溃。
	if err := daemon.WaitForPriorExitContext(ctx, d.pidDir, d.spec.UUID, daemon.PriorExitBudget(d.spec.GracefulStopTimeoutSeconds)); err != nil {
		if errors.Is(err, daemon.ErrStartWaitCanceled) {
			return fmt.Errorf("实例 %s 启动中止: %w", d.spec.UUID, err)
		}
		d.mu.Lock()
		d.state = StateCrashed
		d.mu.Unlock()
		return fmt.Errorf("实例 %s 启动中止: %w", d.spec.UUID, err)
	}

	// 纵深防御：上一代 PID 文件可能被误删。socket 是实例级唯一地址，
	// 能拨通就说明确有 wrapper 在托管——拒绝启动，宁可本次失败也不新旧并存。
	served, probeErr := daemon.SocketServedContext(ctx, d.pidDir, d.spec.UUID)
	if probeErr != nil {
		// 取消 ⇒ 服务状态未知：绝不能按「无人监听」放行（那正好退化成双开）。
		return fmt.Errorf("实例 %s 启动中止: %w", d.spec.UUID, probeErr)
	}
	if served {
		d.mu.Lock()
		d.state = StateCrashed
		d.mu.Unlock()
		return fmt.Errorf("实例 %s 启动中止：检测到已有 wrapper 在托管该实例（socket 仍可拨通），拒绝新旧并存", d.spec.UUID)
	}

	// 清理可能残留的旧 socket 文件（Unix）
	addr := daemon.SocketAddr(d.pidDir, d.spec.UUID)
	daemon.RemoveSocket(addr)

	// 构造 wrapper 配置，通过环境变量传递（避免命令行转义问题）
	cfg := d.wrapperConfig()
	// 等待上一代退出期间预算和父组压力可能变化。只在复核后传递本代的限额。
	if d.spec.ProcessType == ProcessTypeDaemon && runtime.GOOS == "linux" {
		if err := d.mgr.recheckDaemonMemory(d.spec, &cfg); err != nil {
			return err
		}
	}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("编码 wrapper 配置失败: %w", err)
	}

	// wrapper 复用当前 worker 二进制，通过 daemon 子命令模式启动
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取 worker 可执行文件路径失败: %w", err)
	}

	cmd := exec.Command(exePath, "daemon")
	if d.wrapperCommand != nil {
		cmd = d.wrapperCommand(exePath)
	}
	cmd.Env = append(os.Environ(), daemon.EnvWrapperConfig+"="+string(cfgBytes))
	// wrapper 必须脱离 Worker 进程组：Worker 退出时 wrapper 不被牵连。
	// Linux/macOS: setsid 新建会话；Windows: CREATE_NEW_PROCESS_GROUP。
	setDetachedAttr(cmd)

	cg, err := daemon.BindLaunchCgroup(cmd, d.spec.UUID, cfg.CPULimit, cfg.HardMemoryMB)
	if err != nil {
		return fmt.Errorf("%w: %v", errDaemonAdmission, err)
	}
	if cg != nil {
		defer cg.Close()
	}
	// 内存硬限从创建进程时起就生效。wrapper 自身也可能在写 PID 记录前被内核杀死。
	baseline := daemon.MemoryAtLaunch(cg)

	// wrapper 的日志走独立流，避免与游戏服输出混淆
	cmd.Stdout = newSlogWriter(d.spec.UUID, "wrapper-stdout")
	cmd.Stderr = newSlogWriter(d.spec.UUID, "wrapper-stderr")

	// 请求只约束启动提交前的阶段，不能用 CommandContext 把已启动 wrapper 绑到 RPC。
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("启动 wrapper 未执行: %w", err)
	}
	if err := cmd.Start(); err != nil {
		if cg != nil {
			return fmt.Errorf("%w: 无法在目标 cgroup 创建 wrapper，请检查内核和委托权限: %v", errDaemonAdmission, err)
		}
		return fmt.Errorf("启动 wrapper 失败: %w", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	// 上一代已通过退出检查，但读取协程可能还没来得及解除旧连接。
	if d.conn != nil {
		_ = d.conn.Close()
		d.conn = nil
	}
	d.cancelConnectLocked()
	d.wrapperCmd = cmd
	d.wrapperPID = cmd.Process.Pid
	d.generation = cfg.Generation
	d.recovered = false
	d.oomExited = false
	d.state = StateRunning
	d.safeStop = nil
	slog.Info("daemon wrapper 已启动", "instanceId", d.spec.UUID, "wrapperPid", cmd.Process.Pid)

	// 每次 Start 重置 connectDone：daemon 策略实例在实例重启时被复用，connectLoop 退出会
	// close(connectDone)；若不重置，第二次 Start 的 connectLoop 会 close 已关闭的 channel 而 panic
	// （崩溃整个 Worker）。Reconnect 路径已自行重置，此处对应 Start/重启路径。
	d.connectDone = make(chan struct{})

	// 异步连接 wrapper 的 socket（wrapper 需要时间监听就绪）
	go d.connectLoop(addr, cmd, d.connectDone)

	// 回收 wrapper 进程（wrapper 正常运行时不会退出）
	go d.reapWrapper(cmd, baseline)
	return nil
}

// 调用方持有 d.mu。仅发送取消信号，不等待拨号协程。
func (d *daemonStrategy) cancelConnectLocked() {
	if d.cancelConnect != nil {
		d.cancelConnect()
		d.cancelConnect = nil
	}
}

func (d *daemonStrategy) pendingConnectLocked(cmd *exec.Cmd) bool {
	return !d.closed && d.wrapperCmd == cmd && d.state == StateRunning && d.conn == nil
}

// connectLoop 先快速建连。CPU 被限流时，wrapper 可能还没运行到 Listen。
// 后续只对同一代做有界退避重试，不重启实例、不发控制帧、不调用孤儿处置。
func (d *daemonStrategy) connectLoop(addr string, cmd *exec.Cmd, done chan struct{}) {
	defer close(done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// d.mu 只用于登记取消函数和复制本代身份。读取 PID 文件、等待、获取管理器锁均在锁外。
	d.mu.Lock()
	if !d.pendingConnectLocked(cmd) {
		d.mu.Unlock()
		return
	}
	d.cancelConnect = cancel
	pid, generation := d.wrapperPID, d.generation
	d.mu.Unlock()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if d.tryInitialConnect(ctx, addr, cmd) {
			return
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return
		}
	}

	slog.Warn("wrapper 首次连接延迟，保留进程并按接管间隔重试", "instanceId", d.spec.UUID, "wrapperPid", pid)
	pf := daemon.NewPIDFile(daemon.PIDFileName(d.pidDir, d.spec.UUID))
	for _, delay := range d.mgr.recoverRetrySequence() {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return
		}
		// PID 文件在监听就绪后才写入。锁外核实，避免误拨到其他代并替换其现有连接。
		rec, err := pf.ReadRecord()
		if err != nil || generation == "" || rec.Generation != generation || rec.InstanceUUID != d.spec.UUID ||
			rec.WrapperPID != pid || rec.SocketAddr != addr ||
			(rec.WorkDir != "" && d.spec.WorkDir != "" && !samePath(rec.WorkDir, d.spec.WorkDir)) || !d.mgr.pidAlive(pid) {
			continue
		}
		if d.tryInitialConnect(ctx, addr, cmd) {
			return
		}
	}
	slog.Warn("wrapper 首次连接重试耗尽，保留进程和 PID 记录", "instanceId", d.spec.UUID, "wrapperPid", pid)
}

// tryInitialConnect 返回 true 表示结束重试，可能已连接，也可能本次启动已失效。
func (d *daemonStrategy) tryInitialConnect(ctx context.Context, addr string, cmd *exec.Cmd) bool {
	d.dialMu.Lock()
	defer d.dialMu.Unlock()
	d.mu.Lock()
	skip := ctx.Err() != nil || !d.pendingConnectLocked(cmd)
	d.mu.Unlock()
	if skip {
		return true
	}
	conn, err := d.dialControl(addr)
	if err != nil {
		return false
	}
	// 在同一临界区检查关闭状态并登记读协程，避免与 Close 的 Wait 交错。
	d.mu.Lock()
	if ctx.Err() != nil || !d.pendingConnectLocked(cmd) {
		d.mu.Unlock()
		_ = conn.Close()
		return true
	}
	d.conn = conn
	d.readWg.Add(1)
	d.mu.Unlock()
	slog.Info("已连接 wrapper socket", "instanceId", d.spec.UUID, "addr", addr)
	go d.readLoop(conn)
	return true
}

// readLoop 从 wrapper 读取帧：stdout/stderr 转发到 onOutput，control 响应忽略。
func (d *daemonStrategy) readLoop(conn net.Conn) {
	defer d.readWg.Done()
	// 连接断开时收回引用（仅在它仍是当前连接时）：否则 controlConnected 会长期误判
	// 「仍持有长连接」，从而抑制证据采集在缺乏进程证据时的 socket 兜底探活——那会让
	// 的存活判定退化（进程其实在跑，却因探活被抑制而报不在跑）。
	// 身份比对不可省：换连后旧 readLoop 也会走到这里，不能把新连接一并清掉。
	defer func() {
		// 连接关闭意味着这条输出通道结束。无换行的尾部没有下一块可等，
		// 在这里排空；若 wrapper 只是重启而实例仍存活，后续输出会开启新的判定纪元。
		d.mgr.flushOutputStreams(d.spec.UUID)
		d.mu.Lock()
		recovered := d.conn == conn && d.recovered && !d.closed
		generation, pid := d.generation, d.wrapperPID
		if d.conn == conn {
			d.conn = nil
		}
		d.mu.Unlock()
		// 接管的 wrapper 没有本 Worker 的 Wait 协程。仅计数增量能证明 OOM。
		if recovered {
			d.mgr.captureDaemonOOM(d.spec.UUID, generation, pid, 0)
		}
	}()
	for {
		fr, err := daemon.Decode(conn)
		if err != nil {
			// 连接断开：wrapper 重启或退出
			slog.Info("wrapper socket 连接断开", "instanceId", d.spec.UUID, "error", err)
			return
		}
		d.mu.Lock()
		current := d.conn == conn
		d.mu.Unlock()
		if !current {
			return
		}
		switch fr.Channel {
		case daemon.ChannelStdout, daemon.ChannelStderr:
			{
				stream := "stdout"
				if fr.Channel == daemon.ChannelStderr {
					stream = "stderr"
				}
				// 按实例流式解码（跨块续传、源级粘滞），见 output_decoder.go。
				d.mgr.emitOutput(d.spec.UUID, stream, fr.Payload)
			}
		case daemon.ChannelControl:
			// wrapper 上抛的进程退出事件：daemon 模式退出码只有 wrapper 能拿到，
			// 经此扇出崩溃现场供组装快照上报 CP。老 wrapper 不发事件帧，此分支自然不触达。
			if fr.Type == daemon.TypeEvent {
				if ev, ok := daemon.DecodeExitEvent(fr.Payload); ok {
					// 退出事件先于 socket 关闭到达：崩溃快照同步取终端缓冲，必须先排空
					// 无换行的尾部输出；连接关闭时的兜底 flush 仍保留，兼容旧 wrapper。
					d.mgr.flushOutputStreams(d.spec.UUID)
					d.reportExitEvent(ev)
				}
			}
		}
	}
}

// reapWrapper 回收 wrapper 进程（仅在 wrapper 退出时触发）。
func (d *daemonStrategy) reapWrapper(cmd *exec.Cmd, baseline daemon.MemoryBaseline) {
	if cmd == nil {
		return
	}
	err := cmd.Wait()
	slog.Info("wrapper 进程退出", "instanceId", d.spec.UUID, "err", err)
	d.mu.Lock()
	// 重启复用同一 strategy：若上一代 wrapper 退出晚于新一轮 Start，d.wrapperCmd 已被替换，
	// 本 reaper 已陈旧——必须放手，否则会把新实例的 RUNNING 误改成 CRASHED/STOPPED。
	if d.wrapperCmd != cmd {
		d.mu.Unlock()
		return
	}
	d.cancelConnectLocked()
	if d.closed || d.state == StateStopping || d.state == StateStopped {
		// 主动停止/关闭：wrapper 正常退出
		d.state = StateStopped
	} else {
		// 未请求停止时 wrapper 退出 = 崩溃（含连续快速崩溃放弃重启）
		d.state = StateCrashed
	}
	generation := d.generation
	d.mu.Unlock()
	if _, sig := daemon.ExitInfo(cmd.ProcessState); sig == "killed" {
		initial := daemon.PIDRecord{InstanceUUID: d.spec.UUID, Generation: generation, Memory: baseline}
		if record, ok := daemon.InspectOOM(initial); ok && record.Empty {
			d.mu.Lock()
			if d.wrapperCmd == cmd && d.generation == generation {
				d.oomExited = true
			}
			d.mu.Unlock()
			d.mgr.reportDaemonOOM(record, 0)
		} else {
			d.mgr.captureDaemonOOM(d.spec.UUID, generation, cmd.Process.Pid, 0)
		}
	}
	// wrapper 的退出不等于业务退出。重新读取当前策略，迟到的回收协程不回写上一代状态。
	d.mgr.refreshLifecycle(d.spec.UUID)
}

func (d *daemonStrategy) Stop() error {
	d.dialMu.Lock()
	defer d.dialMu.Unlock()
	if err := d.checkStopIdentity(); err != nil {
		return err
	}
	d.mu.Lock()
	d.cancelConnectLocked()
	d.state = StateStopping
	d.safeStop = nil
	conn := d.conn
	d.mu.Unlock()

	// 停止是人工/正常的终结意图，必须先于 stop 帧下发「禁用自动重启」：wrapper 的自动重启判定
	// 基于启动期快照的 cfg.AutoRestart 与粘性开关，若不禁用，Java 先于 stop 生效而退出时它仍会
	// 按策略把 Java 拉起来——真机现象：手动 stop 之后 daemon 又把进程自动拉起过一次（短暂启动
	// 后退出）。禁用是粘性的，但只作用于当前 wrapper；下次启动会 spawn 全新 wrapper
	// （autoRestartOff 默认 false），不污染后续运行。
	if conn != nil {
		if err := d.sendControl(daemon.ControlDisableRestart); err != nil {
			slog.Warn("既有连接禁用自动重启失败，继续执行停止", "instanceId", d.spec.UUID, "error", err)
		}
		if err := d.sendControl(daemon.ControlStop); err == nil {
			return nil
		} else {
			// jmctl 等本机应急客户端可能替换 wrapper 当前连接，使 Worker 仍持有已断开的旧 conn。
			// 不能把 broken pipe 直接上抛：否则实例会落 CRASHED，而 Java 仍由 wrapper 托管，
			// 控制面又会禁用停止/强杀，最终形成无法从 UI 清理的孤儿进程。
			slog.Warn("既有 wrapper 控制连接写入失败，改用即时拨号停止",
				"instanceId", d.spec.UUID, "error", err)
			_ = conn.Close()
			d.mu.Lock()
			if d.conn == conn {
				d.conn = nil
			}
			d.mu.Unlock()
		}
	}

	// 尚未连接或旧连接已失效时，只拨一次。两帧使用同一个连接，防止后一帧挤掉前一帧。
	if d.sendControlViaFreshDial(daemon.ControlDisableRestart, daemon.ControlStop) {
		return nil
	}

	// 拨号也失败（socket 尚未就绪等极端情形）：直接强杀 wrapper 进程树（含 cmd.exe→Java），
	// 杜绝孤儿/端口占用。复用 Kill 路径的进程树终止（taskkill /T），与 commit 79c2e52 同源治理。
	d.mu.Lock()
	cmd := d.wrapperCmd
	d.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		// taskkill 按 PID 寻址，接管时的句柄也可能早已失效。避免向复用该 PID 的进程发信号。
		if runtime.GOOS == "windows" || cmd.Path == "" {
			alive, err := d.mgr.probePID(cmd.Process.Pid)
			if err != nil {
				return fmt.Errorf("确认托管进程失败: %w", err)
			}
			if !alive {
				return fmt.Errorf("停止 wrapper 进程树失败: %w", os.ErrProcessDone)
			}
			if !d.mgr.verifyProcessOwnership(cmd.Process.Pid, d.spec.UUID, d.spec.WorkDir, true) {
				return errors.New("托管进程归属不明，拒绝终止进程树")
			}
		}
		if err := killProcessTree(cmd); err != nil {
			return fmt.Errorf("停止 wrapper 进程树失败: %w", err)
		}
	}
	return nil
}

// sendControlViaFreshDial 在临时连接上依次发送控制帧，返回后不再保留该连接。
func (d *daemonStrategy) sendControlViaFreshDial(commands ...string) bool {
	addr := daemon.SocketAddr(d.pidDir, d.spec.UUID)
	conn, err := d.dialControl(addr)
	if err != nil {
		return false
	}
	defer conn.Close()
	for _, cmd := range commands {
		f := &daemon.Frame{
			Header:  daemon.Header{Channel: daemon.ChannelControl, Type: daemon.TypeCommand},
			Payload: []byte(cmd),
		}
		if err := f.Encode(conn); err != nil {
			return false
		}
	}
	return true
}

// DisableAutoRestart 实现崩溃熔断的 daemon 生效路径：向 wrapper 下发「禁用自动重启」
// 控制帧（粘性），使 wrapper 内部按启动期 env 快照完成的自动重启被真正拦住——Worker 无法
// 直接触及 wrapper 内部状态，必须经此控制通道。
//
// 幂等，连接不可用时即时拨号兜底。
func (d *daemonStrategy) DisableAutoRestart() error {
	if err := d.sendControl(daemon.ControlDisableRestart); err == nil {
		return nil
	} else if !d.sendControlViaFreshDial(daemon.ControlDisableRestart) {
		return fmt.Errorf("下发禁用自动重启控制帧失败: %w", err)
	}
	slog.Info("既有 wrapper 控制连接不可用，改用即时拨号下发禁用自动重启",
		"instanceId", d.spec.UUID, "addr", daemon.SocketAddr(d.pidDir, d.spec.UUID))
	return nil
}

// EnableAutoRestart 实现熔断人工解除的 daemon 复位路径：向 wrapper 下发「恢复自动重启」
// 控制帧（清 wrapper 内粘性 autoRestartOff），与 DisableAutoRestart 对称。
//
// 必要性（终验 Major）：熔断在 Java 仍在运行时触发时只发禁用帧、保 RUNNING；人工解除若只清 Worker
// 内存账而不复位 wrapper，Java 下次崩溃仍被 wrapper 拒绝重启，而 CP/Worker 却认为已解除。
//
// 幂等；连接不可用时即时拨号兜底（同 DisableAutoRestart）。wrapper 已收摊退出（熔断时确无 Java
// 在跑）时下发会失败——此场景实例已停/重建，下一次启动会 spawn 全新 wrapper（autoRestartOff 默认 false），
// 故失败无害，仅记日志。
func (d *daemonStrategy) EnableAutoRestart() error {
	if err := d.sendControl(daemon.ControlEnableRestart); err == nil {
		return nil
	} else if !d.sendControlViaFreshDial(daemon.ControlEnableRestart) {
		return fmt.Errorf("下发恢复自动重启控制帧失败: %w", err)
	}
	slog.Info("既有 wrapper 控制连接不可用，改用即时拨号下发恢复自动重启",
		"instanceId", d.spec.UUID, "addr", daemon.SocketAddr(d.pidDir, d.spec.UUID))
	return nil
}

func (d *daemonStrategy) Kill() error {
	d.mu.Lock()
	d.cancelConnectLocked()
	conn := d.conn
	cmd := d.wrapperCmd
	d.mu.Unlock()
	if conn != nil {
		if err := d.sendControl(daemon.ControlKill); err != nil {
			slog.Warn("向 wrapper 下发强制停止失败，继续终止进程树", "instanceId", d.spec.UUID, "error", err)
		}
	}
	// 兜底：直接终止 wrapper。必须杀整棵进程树（wrapper→cmd.exe→Java），不能只杀 wrapper PID——
	// 否则 Windows 上 wrapper 被单独杀掉后 Java 孤儿化、继续占监听端口，重启时新进程端口冲突
	// 崩溃（java.net.BindException: Address already in use）。复用 killProcessTree（taskkill /T）。
	if cmd != nil && cmd.Process != nil {
		if err := killProcessTree(cmd); err != nil {
			return fmt.Errorf("终止 wrapper 进程树失败: %w", err)
		}
		// 强杀不会执行 wrapper 的 defer 清理；仅当 PID 文件仍指向本次 wrapper 时清理，
		// 避免误删快速重启后已经写入的新一代 PID 记录。
		d.cleanupKilledWrapper(cmd.Process.Pid)
	}
	return nil
}

// cleanupKilledWrapper 清理被强杀 wrapper 遗留的 PID/Unix socket 文件。
// 只删除仍归属于 wrapperPID 的记录；若记录已被新 wrapper 接管则保持不动。
func (d *daemonStrategy) cleanupKilledWrapper(wrapperPID int) {
	if wrapperPID <= 0 {
		return
	}
	pidFile := daemon.NewPIDFile(daemon.PIDFileName(d.pidDir, d.spec.UUID))
	record, err := pidFile.ReadRecord()
	if err != nil || record.WrapperPID != wrapperPID {
		return
	}
	if err := pidFile.Remove(); err != nil {
		slog.Warn("强杀 wrapper 后删除 PID 文件失败", "instanceId", d.spec.UUID, "error", err)
	}
	daemon.RemoveSocket(daemon.SocketAddr(d.pidDir, d.spec.UUID))
}

func (d *daemonStrategy) SendCommand(command string) error {
	if err := d.sendFrame(&daemon.Frame{
		Header:  daemon.Header{Channel: daemon.ChannelStdin, Type: daemon.TypeData},
		Payload: []byte(command + "\n"),
	}); err != nil {
		return fmt.Errorf("实例 %s 下发命令失败: %w", d.spec.UUID, err)
	}
	return nil
}

// writeFrame 串行化对控制连接的帧写入（见 writeMu 字段说明）。
//
// 为什么必须：Frame.Encode 分多次 Write，跨 goroutine 交错会写出坏帧，wrapper 侧
// 解码失败随即关闭该连接——命令方各自看到「写入成功」，通道却已死。控制连接是共享
// 资源，写入必须整体互斥。
func (d *daemonStrategy) writeFrame(conn net.Conn, f *daemon.Frame) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	return f.Encode(conn)
}

// sendFrame 经控制长连接下发一帧；连接缺失或已失效时即时重连 wrapper 后重发一次。
//
// 必要性（生产事故 2026-09-27）：控制长连接可能被**外部原因**替换或关闭（本机 jmctl 应急客户端
// 拨号即会替换长连接；探针/巡检的一次性拨号同理），于是 SendCommand 会一直往死 socket 写，
// 恒返回 broken pipe 且**永不自愈**——实测 12 个实例全部失联，只有重启整个 Worker 才能恢复。
// 此处让「控制通道失效」可自愈：重连成功后 wrapper 的 Accept 会以本连接为当前长连接，命令随即可达。
func (d *daemonStrategy) sendFrame(f *daemon.Frame) error {
	// 与 sendControl/Kill/Stop 同一加锁纪律：d.conn 由多 goroutine 读写，
	// 不加锁读会与 reconnectAndSend/readLoop 的写入构成数据竞争。
	d.mu.Lock()
	conn := d.conn
	d.mu.Unlock()
	if conn == nil {
		return d.reconnectAndSend(f)
	}
	if err := d.writeFrame(conn, f); err != nil {
		slog.Info("控制连接下发失败，重连 wrapper 后重试", "instanceId", d.spec.UUID, "error", err)
		return d.reconnectAndSend(f)
	}
	return nil
}

// reconnectAndSend 重新拨号 wrapper 并下发一帧；成功后把新连接登记为当前控制长连接。
// 失败返回错误，调用方据此如实上报（不回退成静默成功）。
func (d *daemonStrategy) reconnectAndSend(f *daemon.Frame) error {
	// 串行化重连：wrapper 的 Accept「接受新连接即关闭旧连接」，若多个调用方并发拨号，
	// 后拨者会把先拨者刚登记的长连接立刻踢掉——轻则命令丢失，重则各自反复重连。
	// 同一时刻只允许一个重连在途。
	d.dialMu.Lock()
	defer d.dialMu.Unlock()

	// 双重检查：等锁期间可能已有调用方重连成功，直接复用其连接重发，无需再拨号。
	d.mu.Lock()
	if conn := d.conn; conn != nil {
		d.mu.Unlock()
		if err := d.writeFrame(conn, f); err == nil {
			return nil
		}
	} else {
		d.mu.Unlock()
	}

	addr := daemon.SocketAddr(d.pidDir, d.spec.UUID)
	conn, err := d.dialControl(addr)
	if err != nil {
		return fmt.Errorf("重连 wrapper 失败: %w", err)
	}
	// 先发帧再登记：拨号成功即意味着 wrapper 已 Accept 本连接，写它总是安全的。
	// 同样经 writeFrame：该连接即将成为共享的长连接，写入需与其他调用方互斥。
	if err := d.writeFrame(conn, f); err != nil {
		_ = conn.Close()
		return fmt.Errorf("经重连连接下发帧失败: %w", err)
	}

	// closed 复核与 readWg.Add 必须在同一临界区内完成：Close() 在持锁时置 closed 后才 Wait，
	// 同锁即可保证「Add 要么先于 Wait、要么被 closed 拦下」，不会触发 WaitGroup 复用告警。
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = conn.Close()
		return fmt.Errorf("实例 %s 的控制连接已关闭", d.spec.UUID)
	}
	d.cancelConnectLocked()
	old := d.conn
	d.conn = conn
	d.readWg.Add(1)
	d.mu.Unlock()

	if old != nil {
		// 旧连接已被 wrapper 替换/关闭；显式关闭确保资源释放（重复关闭返回错误，忽略）。
		_ = old.Close()
	}
	go d.readLoop(conn)
	return nil
}

// controlConnected 报告当前是否持有 wrapper 控制长连接（证据采集据此免于拨号替换长连接）。
func (d *daemonStrategy) controlConnected() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conn != nil
}

func (d *daemonStrategy) State() InstanceState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

// Close 断开与 wrapper 的连接，不杀游戏服（daemon 优雅退出语义）。
// wrapper 进程继续托管 Java，Worker 重启后可 reconnect。
// waitReadLoopsBounded 有界等待 readWg 归零：Wait 本身无 deadline ⇒ 旁路 goroutine + time.After；
// 超时返回 false 并由调用方强关连接（**不无界等待**）。
//
// **必须在返回前确保没有遗留的阻塞 Wait**（M1，2026-10-12 修复）：
// Go 的 `sync.WaitGroup` 禁止「上一次 Wait 尚未返回时再次 Add」——被唤醒的 Wait 会检查
// 计数是否非零并 panic：
//
//	panic: sync: WaitGroup is reused before previous Wait has returned
//
// 而该 panic 发生在**本函数自己起的 goroutine 内**，调用方的 recover 兜不住 ⇒ 直接终止
// 整个 Worker 进程（全部实例控制通道断；daemon 下实例本身存活但面板失联）。
//
// 生产时序（实测复现）：读环被楔住（读环会同步调 onOutput → WS Broadcast / 落盘，
// 任一处长阻塞都满足）⇒ 本函数超时返回 ⇒ 调用方强关 conn 并 `readWg.Add(1)` 起新环；
// 若旧环恰在此时 Done（被强关唤醒）与 Add 交错，Wait 被唤醒时计数非零 ⇒ panic。
//
// 修法：**超时后不返回，继续等到 Wait 真正结束**，再让调用方继续（进而 Add）。
// 于是任何时刻最多只有一个 Wait 在飞，且 Add 必然发生在它返回之后 —— 竞态窗口被彻底消除。
// 代价是"有界等待"退化为"等到旧环退出"，但这不构成无界等待：调用方在超时分支随即强关
// `oldConn`（见 Reconnect），`Read` 立即返回错误 ⇒ 旧读环必然在有限时间内 `Done`。
func (d *daemonStrategy) waitReadLoopsBounded(wg *sync.WaitGroup, budget time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(budget):
		// **不返回**：必须等 Wait 真正返回，否则遗留的 Wait 会与后续 Add 相撞而 panic。
		// 代价是"有界等待"退化为"等到旧环退出"，但调用方随即会强关 conn（见 Reconnect 超时分支），
		// 旧环必然在有限时间内退出；而 panic 是进程级不可恢复的，两者不可权衡。
		<-done
		return false
	}
}

func (d *daemonStrategy) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.cancelConnectLocked()
	d.closed = true
	conn := d.conn
	d.mu.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
	// 等待读取 goroutine 退出（带超时，避免卡住）。
	// **走同一有界等待方法**（M1，2026-10-12）：裸 Wait 同样会在超时后遗留阻塞的 Wait，
	// 与后续 Add（Reconnect 起新环）相撞即 panic。
	_ = d.waitReadLoopsBounded(&d.readWg, 2*time.Second)
	return nil
}

// sendControl 向 wrapper 下发控制命令。
func (d *daemonStrategy) sendControl(cmd string) error {
	d.mu.Lock()
	conn := d.conn
	d.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("wrapper 未连接")
	}
	f := &daemon.Frame{
		Header:  daemon.Header{Channel: daemon.ChannelControl, Type: daemon.TypeCommand},
		Payload: []byte(cmd),
	}
	return d.writeFrame(conn, f)
}

// Reconnect 在 Worker 重启后重新连接已存活的 wrapper。
// 成功返回 true。由 Manager.RecoverDaemonInstances 调用。
func (d *daemonStrategy) Reconnect(addr string) error {
	conn, err := d.dialControl(addr)
	if err != nil {
		return fmt.Errorf("reconnect wrapper 失败: %w", err)
	}
	// ② **先停旧环**（P0 ✓）：Reconnect 过去只起新环、不停旧环 ⇒ 双环并行 ⇒ 旧环继续从失效 conn 读帧，
	// 经 onOutput → EmitOutput → dispatch 扇出，与订阅者取消订阅竞争 ⇒ send on closed channel ✗。
	// 顺序（**任何一步都不无界** ✓）：① 短锁取旧 conn 快照 ✓；② 关旧 conn（停止信号 ✓：读必失败 ⇒ 旧环退出 ✓）；
	// ③ **不持 d.mu** 做有界 Wait（照 Close(543-559) 范式 ✓，Wait 无 deadline ⇒ 旁路 goroutine + time.After ✓）；
	// ④ 才进临界区注册新环（closed=false + Add(1) 同临界区 ✓，正是既有 507-510 纪律 ✓）。
	d.mu.Lock()
	oldConn := d.conn
	d.mu.Unlock()
	if oldConn != nil {
		_ = oldConn.Close()
	}
	if !d.waitReadLoopsBounded(&d.readWg, 3*time.Second) {
		// 超时 ⇒ 强关一次旧 conn 再短等（仍不无界 ✗）；此后照常起新环 ⇒ 旧环若仍在，输出可能重复 ✓
		// ⇒ 由"无重复输出"验证项直接观测 ✓（不掩盖 ✗）。
		if oldConn != nil {
			_ = oldConn.Close()
		}
		_ = d.waitReadLoopsBounded(&d.readWg, time.Second)
	}
	d.mu.Lock()
	d.cancelConnectLocked()
	d.conn = conn
	d.state = StateRunning
	d.safeStop = nil
	d.closed = false
	d.connectDone = make(chan struct{})
	close(d.connectDone)
	d.mu.Unlock()
	d.readWg.Add(1)
	go d.readLoop(conn)
	slog.Info("已恢复 daemon wrapper 连接", "instanceId", d.spec.UUID, "addr", addr)
	return nil
}

// setWrapperIdentity 同时保留接管的 PID 与代号，避免重连后拿到其他代的退出凭据。
func (d *daemonStrategy) setWrapperIdentity(rec *daemon.PIDRecord) {
	pid := rec.WrapperPID
	d.mu.Lock()
	defer d.mu.Unlock()
	if pid <= 0 {
		return
	}
	// PID 已由上游存活探测与归属复核确认，句柄获取失败不应抹掉它的观测身份。
	d.wrapperPID = pid
	d.generation = rec.Generation
	d.recovered = true
	d.oomExited = false
	d.wrapperCmd = nil
	if proc, err := os.FindProcess(pid); err == nil {
		d.wrapperCmd = exec.Command("") // 占位，进程已存在
		d.wrapperCmd.Process = proc
	}
}

// GetPID 返回已知的 wrapper 进程 PID；未启动且未恢复 PID 时返回 0。
func (d *daemonStrategy) GetPID() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.wrapperCmd != nil && d.wrapperCmd.Process != nil {
		return d.wrapperCmd.Process.Pid
	}
	return d.wrapperPID
}

// newSlogWriter 把 wrapper 子进程的标准输出/错误写到 slog。
type slogWriter struct {
	instanceID string
	stream     string
}

func newSlogWriter(instanceID, stream string) io.Writer {
	return &slogWriter{instanceID: instanceID, stream: stream}
}

func (w *slogWriter) Write(p []byte) (int, error) {
	slog.Debug("wrapper 输出", "instanceId", w.instanceID, "stream", w.stream, "data", string(p))
	return len(p), nil
}
