package process

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	containertypes "github.com/moby/moby/api/types/container"
	imagetypes "github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/moby/moby/client/pkg/versions"
)

// containerWorkDir 是实例工作目录在容器内的固定挂载点。
// 宿主侧系统分配目录 bind-mount 到此，使文件管理/备份/配置编辑走同一套宿主路径。
// 与 itzg/minecraft-server 等常见 MC 镜像约定一致（容器内 /data 即服务器目录）。
const containerWorkDir = "/data"

// dockerStopGracePeriod 是发送停止命令后等待容器自行退出的兜底上限。
// 超过则由 Docker 守护进程 SIGKILL（ContainerStop 的 timeout 语义）。
const dockerStopGracePeriod = 30 * time.Second

// Engine 可能已经执行启动，但调用方在收到 HTTP 回执前取消。
var errDockerStartPending = errors.New("容器启动结果待确认")

// dockerStrategy 通过本机 Docker Engine API 管理容器化实例。
// Worker 经本机 Docker 守护进程创建/启动/停止容器，stdio 经 attach 接现有终端与日志采集。
// 容器进程的隔离由 Docker 守护进程提供，故不叠 daemon wrapper（区别于 daemon 策略）。
type dockerStrategy struct {
	mu   sync.Mutex
	spec CommandSpec
	mgr  *Manager

	cli         dockerAPI
	containerID string
	// newClient 构造 Docker 客户端；默认 dockerClientFromEnv，测试可注入 fake。
	newClient func() (dockerAPI, error)
	// attach 是与容器 stdin/stdout/stderr 的劫持连接（tty=false 时为多路复用流）。
	attach *client.HijackedResponse
	state  InstanceState
	// crashCount 记录连续崩溃次数，用于指数退避（语义同 direct 策略）。
	crashCount int
	// startedAt 本次容器启动时刻，供崩溃快照计算运行时长。
	startedAt time.Time
	wg        sync.WaitGroup
	closed    bool
}

// newDockerStrategy 构造 docker 策略。
// Docker 客户端在 Start 时惰性创建（FromEnv 自动发现本机守护进程），
// 以免构造阶段就因守护进程不可达而失败、影响其它启动方式。
func newDockerStrategy(mgr *Manager, spec CommandSpec) *dockerStrategy {
	return &dockerStrategy{
		spec:  spec,
		mgr:   mgr,
		state: StateStopped,
	}
}

// containerNamePrefix 是 docker 策略容器名前缀（见 dockerStrategy.containerName）。
const containerNamePrefix = "jianmanager-"

// 平台受管容器标签（N5）：dockerStrategy 创建容器时打标，运行期扫描的 docker 残留
// 「归属复核」据它把「确为本平台创建」与「仅名字形如本平台」两档区分开（见 verifyContainerOwnership）。
const (
	// containerManagedLabelKey 标识容器由本平台创建。
	containerManagedLabelKey = "com.jianmanager.managed"
	// containerManagedLabelValue 受管标签取值。
	containerManagedLabelValue = "true"
	// containerInstanceLabelKey 记录容器所属实例 UUID，供与容器名交叉核对。
	containerInstanceLabelKey = "com.jianmanager.instance"
	// 同一个引擎可以供多套部署、多个节点使用，实例名不能证明所属节点。
	containerWorkerLabelKey = "com.jianmanager.worker"
)

// containerName 返回实例对应的容器名（jianmanager-<uuid>）。
// 命名稳定便于排障与孤儿回收，且天然防重名。
func (d *dockerStrategy) containerName() string {
	return containerNamePrefix + d.spec.UUID
}

// dockerClientFromEnv 从环境（FromEnv，含 DOCKER_HOST）创建本机 Docker 客户端。
func dockerClientFromEnv() (dockerAPI, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("连接本机 Docker 守护进程失败（请确认已安装并运行 Docker）: %w", err)
	}
	return engineClient{cli}, nil
}

// CheckDockerAvailable 探测本机 Docker 守护进程可用性：连客户端 + ServerVersion。
// 返回 Engine 版本；守护进程未装 / 未起 / 不可达时返回 error。供创建向导选 docker 模式前先测。
func CheckDockerAvailable(ctx context.Context) (string, error) {
	cli, err := dockerClientFromEnv()
	if err != nil {
		return "", err
	}
	defer cli.Close()
	return checkedDockerVersion(ctx, cli)
}

func checkedDockerVersion(ctx context.Context, cli dockerAPI) (string, error) {
	v, err := cli.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return "", fmt.Errorf("无法核对 Docker Engine（需要 API %s 或更高版本）: %w", client.MinAPIVersion, err)
	}
	if v.APIVersion == "" || versions.LessThan(v.APIVersion, client.MinAPIVersion) {
		return "", fmt.Errorf("请升级宿主 Docker Engine，当前 API %s，最低要求 %s", v.APIVersion, client.MinAPIVersion)
	}
	return v.Version, nil
}

// ensureClient 惰性创建并缓存 Docker 客户端。
func (d *dockerStrategy) ensureClient() error {
	if d.cli != nil {
		return nil
	}
	factory := d.newClient
	if factory == nil {
		factory = dockerClientFromEnv
	}
	cli, err := factory()
	if err != nil {
		return err
	}
	d.cli = cli
	return nil
}

func (d *dockerStrategy) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := d.ensureClient(); err != nil {
		d.state = StateCrashed
		return err
	}

	image := strings.TrimSpace(d.spec.Image)
	if image == "" {
		d.state = StateCrashed
		return fmt.Errorf("docker 模式缺少镜像名（image）")
	}

	// 核对本节点的实际引擎后才能清理、创建或启动容器。
	proof, err := d.mgr.dockerStartProof(ctx, d.cli)
	if err != nil {
		d.state = StateCrashed
		return err
	}

	// 启动前确保镜像存在：本地缺失则拉取。
	if err := ensureImage(ctx, d.cli, image); err != nil {
		d.state = StateCrashed
		return fmt.Errorf("准备镜像 %s 失败: %w", image, err)
	}

	// 清理可能残留的同名旧容器（上次异常退出未清理），避免 create 撞名。
	if current, err := d.mgr.dockerStartProof(ctx, d.cli); err != nil || current != proof {
		d.state = StateCrashed
		return errDockerBinding
	}
	if err := d.removeExistingContainer(ctx); err != nil {
		return err
	}

	exposed, bindings := portConfig(d.spec.PortMappings)
	owner, err := d.mgr.dockerOwner()
	if err != nil {
		return fmt.Errorf("确定容器所属节点失败: %w", err)
	}

	cfg := &containertypes.Config{
		Image:        image,
		Env:          dockerEnv(d.spec.EnvVars),
		WorkingDir:   containerWorkDir,
		ExposedPorts: exposed,
		// 平台受管标签（N5）：为运行期孤儿扫描的归属复核提供强证据（容器名可能被他人伪造同名）。
		Labels: map[string]string{
			containerManagedLabelKey:  containerManagedLabelValue,
			containerInstanceLabelKey: d.spec.UUID,
			containerWorkerLabelKey:   owner,
		},
		// tty=false + 三路 attach：stdout/stderr 多路复用，便于分流到日志采集。
		Tty:          false,
		OpenStdin:    true,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
	}
	// StartCommand 非空时覆盖镜像默认 entrypoint 的 CMD（结构化启动派生命令在容器内执行）；
	// 为空则交给镜像 entrypoint（如 itzg/minecraft-server 自管启动）。
	if cmd := strings.TrimSpace(d.spec.StartCommand); cmd != "" {
		cfg.Cmd = []string{"sh", "-c", cmd}
	}

	hostCfg := &containertypes.HostConfig{
		PortBindings: bindings,
	}
	// 资源限额注入 cgroup：CPU 核数→NanoCPUs、内存 MiB→字节。
	// 0 值表示不限制，保持 Docker 默认（不写 Resources 字段）。磁盘限额 v1 不注入
	// （bind-mount 工作目录的配额依赖存储驱动，HostConfig 无法简单施加）。
	applyResourceLimits(hostCfg, d.spec.CPULimit, d.spec.MemLimitMB)
	// 工作目录 bind-mount 进容器（数据根的宿主绝对路径）。
	if d.spec.WorkDir != "" {
		hostCfg.Mounts = []mount.Mount{{
			Type:   mount.TypeBind,
			Source: d.spec.WorkDir,
			Target: containerWorkDir,
		}}
	}

	created, err := d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{Config: cfg, HostConfig: hostCfg, Name: d.containerName()})
	if err != nil {
		d.state = StateCrashed
		return fmt.Errorf("创建容器失败: %w", err)
	}
	if created.ID == "" {
		return errors.New("Docker 未返回容器 ID")
	}
	if d.attach != nil {
		d.attach.Close()
		d.attach = nil
	}
	d.containerID = created.ID

	// attach 必须在 start 前建立，否则会丢失容器启动初期的输出。
	attach, err := d.cli.ContainerAttach(ctx, d.containerID, client.ContainerAttachOptions{
		Stream: true,
		Stdin:  true,
		Stdout: true,
		Stderr: true,
	})
	if err != nil {
		d.state = StateCrashed
		return fmt.Errorf("attach 容器失败: %w", err)
	}
	d.attach = &attach

	if err := ctx.Err(); err != nil {
		d.closeAttachLocked()
		return err
	}
	// Engine 可能执行启动后丢失回执。发令前必须先留下可跨 Worker 代次核对的容器 ID。
	if err := d.mgr.saveDockerRun(d.spec.UUID, d.containerID, proof); err != nil {
		d.closeAttachLocked()
		d.state = StateCrashed
		return fmt.Errorf("记录容器启动信息失败: %w", err)
	}
	if current, err := d.mgr.dockerStartProof(ctx, d.cli); err != nil || current != proof || ctx.Err() != nil {
		d.mgr.forgetDockerRun(d.containerID)
		d.closeAttachLocked()
		d.state = StateCrashed
		return errDockerBinding
	}
	if err := d.cli.ContainerStart(ctx, d.containerID, client.ContainerStartOptions{}); err != nil {
		// 不重放启动。按本次创建返回的 ID 复核，不能以请求取消推断新容器没有运行。
		d.state = StateStarting
		state := d.confirmStartLocked()
		if state == StateStarting && ctx.Err() == nil {
			// 短暂断线时在本次操作内再查一次，以免把已生效的启动报告成失败。
			select {
			case <-ctx.Done():
			case <-time.After(250 * time.Millisecond):
				state = d.confirmStartLocked()
			}
		}
		if d.containerID != "" {
			d.mgr.retainDockerBinding(proof)
		}
		switch state {
		case StateRunning:
			return nil
		case StateStarting:
			return fmt.Errorf("%w: %v", errDockerStartPending, err)
		default:
			return fmt.Errorf("启动容器失败: %w", err)
		}
	}
	d.mgr.retainDockerBinding(proof)
	d.activateLocked()
	return nil
}

func (d *dockerStrategy) closeAttachLocked() {
	if d.attach != nil {
		d.attach.Close()
		d.attach = nil
	}
}

func (d *dockerStrategy) activateLocked() {
	d.state = StateRunning
	d.startedAt = time.Now()
	slog.Info("docker 实例已启动", "instanceId", d.spec.UUID, "container", d.containerID[:min(12, len(d.containerID))], "image", d.spec.Image)
	d.wg.Add(2)
	go d.pipeOutput(d.attach.Reader)
	go d.waitLoop(d.cli, d.containerID)
}

// 仅在启动回执丢失时调用。请求已结束，给独立的只读复核设置短时限。
// 容器尚在创建或引擎暂时不可达时保留连接与过渡态，交给下一次心跳继续核对。
func (d *dockerStrategy) confirmStartLocked() InstanceState {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	info, err := d.cli.ContainerInspect(ctx, d.containerID)
	switch {
	case errdefs.IsNotFound(err):
		d.mgr.forgetDockerRun(d.containerID)
		d.containerID = ""
	case err != nil || info.State == nil:
		return StateStarting
	case info.State.Running:
		d.activateLocked()
		return StateRunning
	case info.State.Status == "created":
		// 删除未启动的创建结果时禁止强制删除。若并发启动已占用，等下次核对。
		err = d.cli.ContainerRemove(ctx, d.containerID, client.ContainerRemoveOptions{})
		if err != nil && !errdefs.IsNotFound(err) {
			return StateStarting
		}
		d.mgr.forgetDockerRun(d.containerID)
		d.containerID = ""
	case info.State.Status != "exited" && !info.State.Dead:
		return StateStarting
	}
	d.closeAttachLocked()
	d.state = StateStopped
	return d.state
}

// 在实例操作锁内复核，不持有管理器全局锁。启动、清理与重试不会互相穿透。
func (m *Manager) recheckDockerStart(inst *Instance, d *dockerStrategy) InstanceState {
	if !inst.operationMu.TryLock() {
		return StateStarting
	}
	defer inst.operationMu.Unlock()
	m.mu.RLock()
	current := m.instances[inst.UUID] == inst && inst.strategy == d && inst.State == StateStarting
	state := inst.State
	m.mu.RUnlock()
	if !current {
		return state
	}
	d.mu.Lock()
	if d.state != StateStarting || d.closed || d.attach == nil {
		d.mu.Unlock()
		return state
	}
	next := d.confirmStartLocked()
	startedAt := d.startedAt
	d.mu.Unlock()
	if next == StateStarting {
		return next
	}
	m.mu.Lock()
	if inst.State != StateStarting {
		state = inst.State
		m.mu.Unlock()
		return state
	}
	inst.State = next
	if next == StateRunning {
		inst.StartedAt = startedAt
	}
	m.mu.Unlock()
	m.emitObservedState(inst.UUID, StateStarting, next)
	return next
}

// pipeOutput 把容器多路复用输出解复用为 stdout/stderr 路由到 Manager 输出回调。
// tty=false 时 Docker 用 stdcopy 帧封装 stdout/stderr，StdCopy 负责拆帧。
func (d *dockerStrategy) pipeOutput(r io.Reader) {
	defer d.wg.Done()
	outW := &instanceWriter{manager: d.mgr, instanceID: d.spec.UUID, stream: "stdout"}
	errW := &instanceWriter{manager: d.mgr, instanceID: d.spec.UUID, stream: "stderr"}
	if _, err := stdcopy.StdCopy(outW, errW, r); err != nil && err != io.EOF {
		slog.Debug("docker 输出流结束", "instanceId", d.spec.UUID, "err", err)
	}
	// 与 direct/daemon 同理:容器退出前最后一段无换行输出仍卡在流式解码缓存里,
	// 流关闭必须排空,否则短诊断(往往正是崩溃原因)在终端与崩溃快照里双双丢失。
	d.mgr.flushOutputStreams(d.spec.UUID)
}

// waitLoop 等待容器退出并按需触发指数退避重启（语义同 direct.waitLoop）。
func (d *dockerStrategy) waitLoop(cli dockerAPI, containerID string) {
	defer d.wg.Done()

	statusCh, errCh := cli.ContainerWait(context.Background(), containerID, containertypes.WaitConditionNotRunning)
	// 容器退出码取自 ContainerWait（docker 记容器退出码）；Wait 出错无法获知时取 -1。
	var exitCode int64 = -1
	select {
	case st, ok := <-statusCh:
		if ok && st.Error == nil {
			d.mgr.forgetExitedDockerRun(containerID)
		}
		exitCode = st.StatusCode
	case err := <-errCh:
		slog.Debug("ContainerWait 错误", "instanceId", d.spec.UUID, "err", err)
	}

	d.mu.Lock()
	// 重启可能已经沿用本策略创建新容器。旧容器的退出不能关掉新终端或报告新进程崩溃。
	if d.containerID != containerID || d.closed {
		d.mu.Unlock()
		return
	}
	d.closeAttachLocked()
	// Stopping/Stopped 视为正常停止（容器被 Stop/Kill）。
	if d.state == StateStopping || d.state == StateStopped {
		d.state = StateStopped
		d.mu.Unlock()
		slog.Info("docker 实例已停止", "instanceId", d.spec.UUID)
		return
	}
	d.state = StateCrashed
	d.crashCount++
	crashCount := d.crashCount
	startedAt := d.startedAt
	d.mu.Unlock()

	// 同步崩溃状态到 Manager 记账并扇出（与 direct 策略一致，使 Start 守卫允许重启）。
	d.mgr.markStrategyState(d.spec.UUID, StateCrashed)

	// 非正常退出：容器退出码 + 时长扇出崩溃现场（容器无宿主信号语义，signal 留空）。
	// 容器被 cgroup OOM killer 杀掉时（State.OOMKilled=true）在退出码口径之外**单独标注**，
	// 因为容器退出码是 137 而宿主侧看不到信号——CP 侧配额巡检需要据此把这次崩溃归因为「配额超限」，
	// 而不是当成普通崩溃（这是 docker 模式唯一能拿到 OOM 事实的地方）。
	oomKilled := d.containerOOMKilled(cli, containerID)
	d.mgr.emitCrash(d.spec.UUID, CrashInfo{
		ExitCode:   int(exitCode),
		OOMKilled:  oomKilled,
		DurationMs: time.Since(startedAt).Milliseconds(),
		OccurredAt: time.Now(),
	})
	slog.Warn("docker 实例崩溃", "instanceId", d.spec.UUID, "exitCode", exitCode,
		"oomKilled", oomKilled, "crashCount", crashCount)

	// 熔断期间不再自动重启（窗口内崩溃重启超限即熔断）。
	if d.spec.AutoRestart && d.mgr.autoRestartAllowed(d.spec.UUID) {
		delay := backoffDelay(crashCount)
		slog.Info("将在延迟后自动重启", "instanceId", d.spec.UUID, "delay", delay, "crashCount", crashCount)
		time.Sleep(delay)

		stillCrashed := func(current IProcessCommand) bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return current == d && !d.closed && d.containerID == containerID && d.state == StateCrashed
		}
		if restartErr := d.mgr.restartAfterCrash(d.spec.UUID, stillCrashed); restartErr != nil {
			slog.Error("自动重启失败", "instanceId", d.spec.UUID, "error", restartErr)
		}
	}
}

func (d *dockerStrategy) Stop() error {
	d.mu.Lock()
	cli := d.cli
	containerID := d.containerID
	stopCmd := d.spec.StopCommand
	d.state = StateStopping
	d.mu.Unlock()

	if cli == nil || containerID == "" {
		return nil
	}

	// 优雅停止：先经 stdin 下发停止命令（MC 后端 stop / 代理 end），给进程自行落盘退出的机会；
	// 命令为空时回退默认 stop。随后 ContainerStop 在宽限期后兜底 SIGKILL。
	if stopCmd == "" {
		stopCmd = "stop"
	}
	if err := d.SendCommand(stopCmd); err != nil {
		slog.Warn("向容器发送优雅停止命令失败，继续请求 Docker 停止", "containerId", containerID, "error", err)
	}

	timeout := int(dockerStopGracePeriod.Seconds())
	if err := cli.ContainerStop(context.Background(), containerID, client.ContainerStopOptions{Timeout: &timeout}); err != nil {
		return fmt.Errorf("停止容器失败: %w", err)
	}
	return nil
}

func (d *dockerStrategy) Kill() error {
	d.mu.Lock()
	cli := d.cli
	containerID := d.containerID
	// 先置 Stopping，使并发的 waitLoop 把随后的容器退出视为正常停止而非崩溃。
	// 否则强杀（含 STARTING/RUNNING 中强停）时 waitLoop 见 state==Running 会误标 CRASHED 并扇出，
	// 前端表现为「点了停止反而变成崩溃」。
	d.state = StateStopping
	d.mu.Unlock()

	if cli == nil || containerID == "" {
		return verifyDetachedDocker(d.mgr, d.spec.UUID)
	}
	// 强制终止并删除容器，确保停止后端口/卷彻底释放（停/删干净）。
	if err := cli.ContainerKill(context.Background(), containerID, "SIGKILL"); err != nil {
		slog.Debug("ContainerKill 失败（可能已退出）", "instanceId", d.spec.UUID, "err", err)
	}
	if err := cli.ContainerRemove(context.Background(), containerID, client.ContainerRemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	d.mgr.forgetExitedDockerRun(containerID)
	return nil
}

func (d *dockerStrategy) SendCommand(command string) error {
	d.mu.Lock()
	attach := d.attach
	d.mu.Unlock()
	if attach == nil {
		return fmt.Errorf("实例 %s 的容器 stdin 不可用", d.spec.UUID)
	}
	_, err := attach.Conn.Write([]byte(command + "\n"))
	return err
}

func (d *dockerStrategy) State() InstanceState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

func (d *dockerStrategy) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	attach := d.attach
	d.attach = nil
	cli := d.cli
	d.mu.Unlock()

	// 释放 attach 连接（不终止容器，停止由 Stop/Kill 负责）。
	if attach != nil {
		attach.Close()
	}
	if cli != nil {
		return cli.Close()
	}
	return nil
}

// GetPID 返回容器主进程在宿主上的 PID，未运行时返回 0。
// 供 OS 层进程内存采集复用（与 direct/daemon 一致的指标路径）。
func (d *dockerStrategy) GetPID() int {
	// 启动可能正在拉镜像，不让一次心跳为获取 PID 阻塞整个管理器。
	if !d.mu.TryLock() {
		return 0
	}
	cli := d.cli
	containerID := d.containerID
	d.mu.Unlock()
	if cli == nil || containerID == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	info, err := cli.ContainerInspect(ctx, containerID)
	if err != nil || info.State == nil {
		return 0
	}
	return info.State.Pid
}

// containerOOMKilled 读取容器是否被 cgroup OOM killer 终止（归因）。
//
// ContainerInspect 而非 Wait 结果：Docker 的 Wait 只给退出码（OOM 被杀恒为 137），
// 与普通 SIGKILL/`exit 137` 无法区分；State.OOMKilled 才是权威标记。
// Inspect 失败时返回 false（宁可漏标一次归因，也不误报 OOM）。
func (d *dockerStrategy) containerOOMKilled(cli dockerAPI, containerID string) bool {
	if cli == nil || containerID == "" {
		return false
	}
	info, err := cli.ContainerInspect(context.Background(), containerID)
	if err != nil || info.State == nil {
		return false
	}
	return info.State.OOMKilled
}

// Stats 经 Docker Engine API 采集容器 CPU%/内存（cgroup 口径），返回内存占用、内存上限（字节）。
// 用途：Docker Desktop/WSL2 等场景下容器主进程不是宿主可见进程，GetPID→OS 进程内存采不到，
// 改用守护进程的 cgroup 统计兜底实例资源指标（修 #6「docker 资源看不到」，补可观测）。
// 用 stream=false（非 one-shot）让守护进程预热 precpu 基线，单次返回即可算出 CPU 增量。
func (d *dockerStrategy) Stats(ctx context.Context) (cpuPercent float64, memBytes int64, memLimitBytes int64, ok bool) {
	d.mu.Lock()
	cli := d.cli
	cid := d.containerID
	running := d.state == StateRunning
	d.mu.Unlock()
	if cli == nil || cid == "" || !running {
		return 0, 0, 0, false
	}

	resp, err := cli.ContainerStats(ctx, cid, false)
	if err != nil {
		return 0, 0, 0, false
	}
	defer resp.Body.Close()

	var v containertypes.StatsResponse
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return 0, 0, 0, false
	}
	return dockerCPUPercent(&v), int64(dockerMemUsage(v.MemoryStats)), int64(v.MemoryStats.Limit), true
}

// dockerCPUPercent 与实例 JVM 指标共用整机容量分母。系统增量已包含所有核，不能再乘在线核数。
// 基线未预热或计数器回退时用 -1 表示 CPU 缺测，保留独立可用的内存数据。
func dockerCPUPercent(v *containertypes.StatsResponse) float64 {
	prev, current := v.PreCPUStats, v.CPUStats
	if prev.SystemUsage == 0 || current.SystemUsage <= prev.SystemUsage ||
		current.CPUUsage.TotalUsage < prev.CPUUsage.TotalUsage {
		return -1
	}
	cpuDelta := current.CPUUsage.TotalUsage - prev.CPUUsage.TotalUsage
	sysDelta := current.SystemUsage - prev.SystemUsage
	if cpuDelta > sysDelta {
		return -1
	}
	return float64(cpuDelta) / float64(sysDelta) * 100
}

// dockerMemUsage 扣除页缓存得到容器真实内存占用（与 docker stats 一致）：
// cgroup v2 用 inactive_file，cgroup v1 用 total_inactive_file；缺失则用原始 usage。
func dockerMemUsage(m containertypes.MemoryStats) uint64 {
	if v, ok := m.Stats["inactive_file"]; ok && v < m.Usage {
		return m.Usage - v
	}
	if v, ok := m.Stats["total_inactive_file"]; ok && v < m.Usage {
		return m.Usage - v
	}
	return m.Usage
}

// dockerContainerRunning 探测指定名字的容器当前是否在跑（③ 进程侧证据残留扫描）。
// 守护进程不可达 / 查询失败返回 error，由调用方按「证据不可得」降级。
func dockerContainerRunning(ctx context.Context, name string) (bool, error) {
	cli, err := dockerClientFromEnv()
	if err != nil {
		return false, err
	}
	defer cli.Close()
	containers, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return false, err
	}
	for _, c := range containers {
		for _, n := range c.Names {
			if strings.TrimPrefix(n, "/") == name {
				return strings.EqualFold(string(c.State), "running"), nil
			}
		}
	}
	return false, nil
}

// 重连后内存中可能没有容器句柄。不能将句柄丢失当作已经停服，
// 尤其不能在 Docker 不可达或容器仍在运行时允许删除挂载的目录。
func verifyDetachedDocker(m *Manager, uuid string) error {
	cli, err := dockerClientFromEnv()
	if err != nil {
		return err
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.dockerStartProof(ctx, cli); err != nil {
		return err
	}
	d := dockerStrategy{mgr: m, cli: cli, spec: CommandSpec{UUID: uuid}}
	return d.removeExistingContainer(ctx)
}

// removeExistingContainer 只清理由本实例创建且已经停止的旧容器。即使查询后
// 容器恰好被拉起，非强制删除也会被 Docker 拒绝。调用方持有 d.mu。
func (d *dockerStrategy) removeExistingContainer(ctx context.Context) error {
	containers, err := d.cli.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return fmt.Errorf("核对同名容器失败: %w", err)
	}
	for _, c := range containers {
		for _, n := range c.Names {
			if strings.TrimPrefix(n, "/") != d.containerName() {
				continue
			}
			if c.ID == "" || c.Labels[containerManagedLabelKey] != containerManagedLabelValue || c.Labels[containerInstanceLabelKey] != d.spec.UUID {
				return fmt.Errorf("同名容器 %s 无法确认属于当前实例，请先核对", d.containerName())
			}
			if owner := c.Labels[containerWorkerLabelKey]; owner != "" {
				if current, err := d.mgr.dockerOwner(); err != nil || current != owner {
					return fmt.Errorf("同名容器 %s 不属于当前节点，请先核对", d.containerName())
				}
			}
			if c.State != "exited" && c.State != "dead" && c.State != "created" {
				return fmt.Errorf("同名容器 %s 尚未退出，请先核对运行状态", d.containerName())
			}
			if err := d.cli.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
				return fmt.Errorf("清理已停止容器失败: %w", err)
			}
			d.mgr.forgetExitedDockerRun(c.ID)
			return nil
		}
	}
	return nil
}

// dockerEnv 把实例自定义环境变量转为容器 Env 列表（KEY=VALUE）。
// docker 模式不注入宿主 JDK（JAVA_HOME/PATH），JDK 随镜像提供。
func dockerEnv(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// nanoCPUsPerCPU 是一个 CPU 核对应的 NanoCPUs 单位（Docker 以 10^-9 核计量 CPU 配额）。
const nanoCPUsPerCPU = 1_000_000_000

// bytesPerMiB 是 1 MiB 的字节数（内存限额以 MiB 下发、以字节注入）。
const bytesPerMiB = 1024 * 1024

// applyResourceLimits 把 CPU 核数与内存 MiB 上限注入 HostConfig 的 cgroup 限额字段。
// cpuLimit/memLimitMB 为 0 时不设对应字段（保持 Docker 默认=不限制）。负值按未设处理。
func applyResourceLimits(hostCfg *containertypes.HostConfig, cpuLimit float64, memLimitMB int64) {
	if cpuLimit > 0 {
		hostCfg.NanoCPUs = int64(cpuLimit * nanoCPUsPerCPU)
	}
	if memLimitMB > 0 {
		hostCfg.Memory = memLimitMB * bytesPerMiB
	}
}

// portConfig 把端口映射转为 Docker 的 ExposedPorts 与 PortBindings。
// 每条映射把容器内端口发布到宿主端口（宿主端口来自端口池）。
// 协议默认 tcp；MC query 等 UDP 端口由调用方在映射中显式标注。
func portConfig(mappings []PortMapping) (network.PortSet, network.PortMap) {
	exposed := network.PortSet{}
	bindings := network.PortMap{}
	for _, pm := range mappings {
		if pm.ContainerPort <= 0 || pm.HostPort <= 0 {
			continue
		}
		proto := pm.Protocol
		if proto == "" {
			proto = "tcp"
		}
		port, err := network.ParsePort(strconv.Itoa(pm.ContainerPort) + "/" + proto)
		if err != nil {
			continue
		}
		exposed[port] = struct{}{}
		bindings[port] = []network.PortBinding{{HostIP: netip.IPv4Unspecified(), HostPort: strconv.Itoa(pm.HostPort)}}
	}
	return exposed, bindings
}

// ensureImage 确保镜像在本地存在，缺失则从 registry 拉取。
// 拉取流必须读尽（drain）才算完成，否则 Docker 守护进程可能中断拉取。
func ensureImage(ctx context.Context, cli dockerAPI, ref string) error {
	images, err := cli.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return fmt.Errorf("列出本地镜像失败: %w", err)
	}
	if imagePresent(images, ref) {
		return nil
	}
	if err := cli.ImagePull(ctx, ref, client.ImagePullOptions{}); err != nil {
		return fmt.Errorf("拉取镜像失败: %w", err)
	}
	return nil
}

// imagePresent 判断本地镜像列表是否已含指定引用（按 RepoTags 匹配，自动补 :latest）。
func imagePresent(images []imagetypes.Summary, ref string) bool {
	want := ref
	if !strings.Contains(ref, ":") || strings.HasSuffix(ref, "/") {
		want = ref + ":latest"
	}
	for _, img := range images {
		for _, tag := range img.RepoTags {
			if tag == ref || tag == want {
				return true
			}
		}
	}
	return false
}
