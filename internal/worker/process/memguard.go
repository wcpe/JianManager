package process

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"runtime"

	"github.com/wcpe/JianManager/internal/platform/memguard"
	"github.com/wcpe/JianManager/internal/worker/daemon"
)

// MemGuardConfig Worker 实时内存闸配置（worker.yml memory_guard 段）。
type MemGuardConfig struct {
	// ReserveMB 按 MiB 指定管理余量。零值分别按主机容量和各层 cgroup 容量计算。
	ReserveMB int64
	// Disabled 显式关闭守卫（应急逃生口，如误判阻塞关键启动时）。
	Disabled bool
}

// readSysMem 读系统内存（可用/总量，MB）；测试经 SetMemReader 注入假读数。
type readSysMem func() (availMB, totalMB int64, err error)

// SetMemGuard 注入内存闸配置（main 从 worker.yml 接线）。
func (m *Manager) SetMemGuard(cfg MemGuardConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.memGuard = cfg
}

// SetMemReader 注入系统内存读数器（仅测试）。
func (m *Manager) SetMemReader(r readSysMem) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.readMem = r
}

type launchProbe func(context.Context, string, float64, int64) error

type memoryClaim struct {
	inFlight int64
	running  int64
	legacy   *daemonStrategy
}

// 为读内存文件短暂释放 Manager 锁。预留在解锁前对其它启动可见，读完后
// 必须核对本次启动的规格和实例仍然一致；预检只取快照，不占额度。
type memoryPlan struct {
	id, command string
	kind        ProcessType
	limit, need int64
	cpu         float64
	probe       launchProbe
	cfg         MemGuardConfig
	host        readSysMem
	groups      func(bool, []string) (daemon.MemoryBudget, error)
	peers       map[string]memoryClaim
	legacyLimit func(daemon.PIDRecord) int64
	replacing   bool
	isolated    bool
}

func (inst *Instance) launchLimits() (memguard.Limits, error) {
	if inst.processType == ProcessTypeDaemon {
		return memguard.DaemonLimits(inst.EnvVars)
	}
	return memguard.Limits{CPUCores: inst.CPULimit, MemoryMB: inst.MemLimitMB}, nil
}

// 调用方持有 m.mu。待启动和正在启动的实例都需要预留；已经运行的 daemon
// 只为尚未实际使用的部分留额。配置变更只影响下一代的需求。
func (m *Manager) memoryPlanLocked(inst *Instance, final bool) (memoryPlan, error) {
	limits, err := inst.launchLimits()
	if err != nil {
		return memoryPlan{}, fmt.Errorf("%w: %w", errDaemonAdmission, err)
	}
	p := memoryPlan{
		id: inst.UUID, command: inst.StartCommand, kind: inst.processType,
		limit: limits.MemoryMB, cpu: limits.CPUCores, cfg: m.memGuard,
		host: m.readMem, groups: m.readMemoryBudget, probe: m.probeLaunch,
		replacing: mayOwnLiveProcess(inst.State),
	}
	if p.cfg.Disabled {
		return p, nil
	}
	p.need, err = memguard.LaunchMB(p.command, p.limit, p.kind == ProcessTypeDaemon)
	if err != nil {
		return p, err
	}
	p.peers = make(map[string]memoryClaim)
	p.legacyLimit = daemon.LegacyMemoryMaxMB
	for id, other := range m.instances {
		if other == inst {
			continue
		}
		var claim memoryClaim
		// 首次核算时按锁内的登记顺序占位。复核已获准的启动时，不能让后来
		// 尚在核算、即将被拒绝的请求反过来排挤它，否则两个请求会相互拒绝。
		if !final || other.State == StateStopping {
			claim.inFlight = other.pendingMemoryMB
		}
		if other.State == StateStarting {
			claim.inFlight = max(claim.inFlight, other.activeMemoryMB)
		} else if p.kind == ProcessTypeDaemon && other.processType == ProcessTypeDaemon && mayOwnLiveProcess(other.State) {
			budget := other.activeMemoryMB
			if budget == 0 {
				// 仍优先按完整的已同步规格估算，非法声明不得降级。锁内只保留待复核策略。
				old, readErr := other.launchLimits()
				if runtime.GOOS == "linux" && (readErr != nil || other.launchSpecPending ||
					(old.MemoryMB == 0 && memguard.ParseXmxMB(other.StartCommand) <= 0)) {
					d, ok := other.strategy.(*daemonStrategy)
					if readErr != nil || !ok || d == nil || other.State != StateRunning || d.spec.UUID != id || d.spec.WorkDir != other.WorkDir {
						return p, unknownPeerBudget(id)
					}
					claim.legacy = d
				} else if !other.launchSpecPending {
					budget, err = memguard.LaunchMB(other.StartCommand, old.MemoryMB, true)
					if err != nil {
						return p, err
					}
				}
			}
			claim.running = budget
		}
		if claim.inFlight > 0 || claim.running > 0 || claim.legacy != nil {
			p.peers[id] = claim
		}
	}
	return p, nil
}

func unknownPeerBudget(id string) error {
	return fmt.Errorf("%w: 无法确定在服实例 %s 的内存预算，保留原进程，请先核实其启动规格", errDaemonAdmission, id)
}

// 只补在服旧代的增长预留。不改变 PID 文件、启动配置、存量硬限或下一代的准入规则。
// 调用者不持有 Manager 锁；进程归属、文件、cgroup 的核验均在锁外完成。
func (d *daemonStrategy) legacyPeerBudgetMB(read func(daemon.PIDRecord) int64) int64 {
	id := d.spec.UUID
	if read == nil || id == "" || filepath.Base(id) != id || id == "." || id == ".." || !filepath.IsAbs(d.spec.WorkDir) {
		return 0
	}
	file := daemon.NewPIDFile(daemon.PIDFileName(d.pidDir, id))
	rec, err := file.ReadRecord()
	if err != nil || rec.InstanceUUID != id || rec.Generation == "" || rec.BudgetMB != 0 || rec.JavaRunID != "" ||
		rec.SafeStopID != "" || !samePath(rec.WorkDir, d.spec.WorkDir) {
		return 0
	}
	facts := d.observeProcesses()
	if !facts.Connected || facts.Wrapper != processRunning || facts.Business != processRunning {
		return 0
	}
	budget := read(*rec)
	after, err := file.ReadRecord()
	if err != nil || *after != *rec {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.recovered || d.closed || d.conn == nil || d.state != StateRunning || d.wrapperPID != rec.WrapperPID || d.generation != rec.Generation {
		return 0
	}
	return budget
}

func (p *memoryPlan) check() error {
	if p.cfg.Disabled {
		return nil
	}
	if p.groups == nil {
		p.groups = daemon.ReadMemoryBudget
	}
	var cg daemon.MemoryBudget
	if p.kind != ProcessTypeDocker {
		ids := make([]string, 0, len(p.peers)+1)
		if p.replacing {
			ids = append(ids, p.id)
		}
		for id := range p.peers {
			ids = append(ids, id)
		}
		var err error
		cg, err = p.groups(p.kind == ProcessTypeDaemon, ids)
		if err != nil {
			return fmt.Errorf("无法核实 cgroup 内存额度，拒绝启动: %w", err)
		}
	}
	p.isolated = cg.Isolated
	if p.kind == ProcessTypeDaemon && runtime.GOOS == "linux" {
		if !p.isolated {
			return fmt.Errorf("%w: 无法确认独立内存限制，请检查 cgroup v2、systemd 服务和隔离配置", errDaemonAdmission)
		}
		if err := cg.Pressure.Check(); err != nil {
			return fmt.Errorf("%w: %w", errDaemonAdmission, err)
		}
		heap := memguard.ParseXmxMB(p.command)
		if p.limit == 0 && heap <= 0 {
			return fmt.Errorf("%w: 无法确定实例内存上限，请显式设置 -Xmx 或实例环境变量 JM_DAEMON_MEMORY_MB", errDaemonAdmission)
		}
		if p.limit > 0 && heap > p.limit {
			return fmt.Errorf("%w: -Xmx 声明的堆 %d MiB 超出实例内存配置 %d MiB，请核对启动命令和限额", errDaemonAdmission, heap, p.limit)
		}
	}
	var pending int64
	for id, claim := range p.peers {
		if claim.legacy != nil {
			charged, ok := cg.ChargedMB[id]
			claim.running = claim.legacy.legacyPeerBudgetMB(p.legacyLimit)
			if !cg.Isolated || !ok || claim.running <= 0 || charged < 0 || charged > claim.running {
				return unknownPeerBudget(id)
			}
		}
		mb := claim.inFlight
		// 在没有独立 cgroup 记账的平台只保留在途额度。主机可用量已经扣除了
		// 运行中的进程，不能在它的整个生命周期内再扣一遍完整预算。
		if cg.Isolated {
			mb = max(mb, claim.running)
		}
		delta := max(0, mb-cg.ChargedMB[id])
		if delta > math.MaxInt64-pending {
			return fmt.Errorf("实例内存预留溢出，拒绝启动")
		}
		pending += delta
	}
	need := p.need
	if p.replacing {
		// 只抵扣已核实属于当前实例的内存，不能把同用户的其他进程算成可回收。
		need = max(0, need-cg.ChargedMB[p.id])
	}
	return cg.CheckCapacity(need, pending, p.cfg.ReserveMB, p.host, p.kind == ProcessTypeDaemon && runtime.GOOS == "linux")
}

// hardLimitMB 即使关闭了内存守卫，显式指定的硬限也必须执行。
func (p *memoryPlan) hardLimitMB() (int64, error) {
	if p.limit != 0 {
		return memguard.DaemonLimitMB(p.limit)
	}
	if p.isolated && !p.cfg.Disabled {
		return p.need, nil
	}
	return 0, nil
}

// checkLaunch 用于面板预检、执行启动和停旧进程前检查。实际创建 wrapper 时仍需复核。
func (p *memoryPlan) checkLaunch(ctx context.Context) (result error) {
	defer func() {
		if result != nil && p.kind == ProcessTypeDaemon && ctx.Err() == nil {
			slog.Warn("拒绝 daemon 启动或重启", "instanceId", p.id, "replacing", p.replacing, "budgetMiB", p.need, "error", result)
		}
	}()
	if err := p.check(); err != nil {
		return err
	}
	if p.kind != ProcessTypeDaemon || runtime.GOOS != "linux" {
		return nil
	}
	hardMB, err := p.hardLimitMB()
	if err != nil {
		return err
	}
	if hardMB == 0 && p.cpu == 0 {
		return nil
	}
	probe := p.probe
	if probe == nil {
		probe = daemon.ProbeLaunchCgroup
	}
	if err := probe(ctx, p.id, p.cpu, hardMB); err != nil {
		return fmt.Errorf("%w: 无法确认 cgroup 硬限，拒绝启动或重启: %w", errDaemonAdmission, err)
	}
	return nil
}

// reserveMemoryLocked 进入及返回时均持有 m.mu。外层 operationMu 保证同实例只有
// 一个启动者。只在锁内发布数字和复核规格，cgroup、/proc 和注入的读取器都在锁外执行。
func (m *Manager) reserveMemoryLocked(ctx context.Context, inst *Instance) (int64, error) {
	p, err := m.memoryPlanLocked(inst, false)
	if err != nil {
		return 0, err
	}
	inst.pendingMemoryMB = p.need
	m.mu.Unlock()
	err = p.checkLaunch(ctx)
	// 锁序 operationMu → m.mu。此处只复核本实例几个字段，随后交回调用方。
	m.mu.Lock()
	inst.pendingMemoryMB = 0
	if err != nil {
		return 0, err
	}
	limits, err := inst.launchLimits()
	if err != nil || m.instances[p.id] != inst || inst.strategyResetting || inst.launchSpecPending ||
		inst.StartCommand != p.command || inst.processType != p.kind || m.memGuard != p.cfg ||
		limits.MemoryMB != p.limit || limits.CPUCores != p.cpu {
		return 0, fmt.Errorf("实例启动规格已变化，请重新启动")
	}
	return p.need, nil
}

var errDaemonAdmission = errors.New("daemon 启动准入失败")

// 原启动已登记为 STARTING，不能把残留叶的内存作为可回收额度。
func (m *Manager) recheckDaemonMemory(spec CommandSpec, cfg *daemon.WrapperConfig) error {
	want, err := memguard.DaemonLimits(spec.EnvVars)
	if err != nil {
		return fmt.Errorf("%w: %w", errDaemonAdmission, err)
	}
	m.mu.RLock()
	inst := m.instances[spec.UUID]
	if inst == nil || inst.processType != ProcessTypeDaemon || inst.StartCommand != spec.StartCommand {
		m.mu.RUnlock()
		return fmt.Errorf("%w: 实例或启动规格已变化", errDaemonAdmission)
	}
	p, err := m.memoryPlanLocked(inst, true)
	m.mu.RUnlock()
	if err != nil {
		return fmt.Errorf("%w: %w", errDaemonAdmission, err)
	}
	if p.limit != want.MemoryMB || p.cpu != want.CPUCores {
		return fmt.Errorf("%w: 实例启动规格已变化", errDaemonAdmission)
	}
	p.replacing = false
	if err := p.check(); err != nil {
		return fmt.Errorf("%w: %w", errDaemonAdmission, err)
	}
	cfg.HardMemoryMB, err = p.hardLimitMB()
	if err != nil {
		return fmt.Errorf("%w: %w", errDaemonAdmission, err)
	}
	cfg.CPULimit = p.cpu
	cfg.MemLimitMB = p.limit
	cfg.BudgetMB = cfg.HardMemoryMB
	cfg.MemoryGuardDisabled = p.cfg.Disabled
	cfg.MemoryReserveMB = p.cfg.ReserveMB
	return nil
}

// reserveReplacement 在任何停止动作前试验真实的隔离能力，并在停机期间持有替换额度。
// 锁序 operationMu → m.mu，锁内只更新本实例预留和复制预算，探测与文件读取均在锁外。
func (m *Manager) reserveReplacement(ctx context.Context, inst *Instance) (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst.processType != ProcessTypeDaemon {
		return func() {}, nil
	}
	if inst.launchSpecPending || inst.strategyResetting {
		return nil, fmt.Errorf("实例启动规格未就绪，保留原进程")
	}
	need, err := m.reserveMemoryLocked(ctx, inst)
	if err != nil {
		return nil, err
	}
	inst.pendingMemoryMB = need
	return func() {
		m.mu.Lock()
		inst.pendingMemoryMB = 0
		m.mu.Unlock()
	}, nil
}
