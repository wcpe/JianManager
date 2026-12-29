package process

import (
	"errors"
	"fmt"
	"log/slog"
	"math"

	"github.com/shirou/gopsutil/v4/mem"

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

func realReadSysMem() (int64, int64, error) {
	vm, err := mem.VirtualMemory()
	if err != nil {
		return 0, 0, err
	}
	return int64(vm.Available / 1024 / 1024), int64(vm.Total / 1024 / 1024), nil
}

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

type memoryClaim struct {
	inFlight int64
	running  int64
}

// 为读内存文件短暂释放 Manager 锁。预留在解锁前对其它启动可见，读完后
// 必须核对本次启动的规格和实例仍然一致；预检只取快照，不占额度。
type memoryPlan struct {
	id, command string
	kind        ProcessType
	limit, need int64
	cfg         MemGuardConfig
	host        readSysMem
	groups      func(bool, []string) (daemon.MemoryBudget, error)
	peers       map[string]memoryClaim
	replacing   bool
	bounded     bool
}

// 调用方持有 m.mu。待启动和正在启动的实例都需要预留；已经运行的 daemon
// 只为尚未实际使用的部分留额。配置变更只影响下一代的需求。
func (m *Manager) memoryPlanLocked(inst *Instance, final bool) (memoryPlan, error) {
	p := memoryPlan{
		id: inst.UUID, command: inst.StartCommand, kind: inst.processType,
		limit: inst.MemLimitMB, cfg: m.memGuard, host: m.readMem,
		groups: m.readMemoryBudget, replacing: mayOwnLiveProcess(inst.State),
	}
	if p.cfg.Disabled {
		return p, nil
	}
	var err error
	p.need, err = memguard.LaunchMB(p.command, p.limit, p.kind == ProcessTypeDaemon)
	if err != nil {
		return p, err
	}
	p.peers = make(map[string]memoryClaim)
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
			if budget == 0 && !other.launchSpecPending {
				// 旧版 PID 记录没有预算。重登收到完整规格后，至少按当前规格估算。
				budget, err = memguard.LaunchMB(other.StartCommand, other.MemLimitMB, true)
				if err != nil {
					return p, err
				}
			}
			claim.running = budget
		}
		if claim.inFlight > 0 || claim.running > 0 {
			p.peers[id] = claim
		}
	}
	return p, nil
}

func (p *memoryPlan) check() error {
	if p.cfg.Disabled {
		return nil
	}
	if p.host == nil {
		p.host = realReadSysMem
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
	p.bounded = cg.Isolated && len(cg.Ceilings) > 0
	var pending int64
	for id, claim := range p.peers {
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
	avail, total, err := p.host()
	if err != nil {
		// 兼容原有的宿主读数失败降级；仍须独立检查 cgroup。
		slog.Warn("内存水位读数失败，跳过宿主内存闸", "error", err)
	} else {
		reserve := p.cfg.ReserveMB
		if reserve <= 0 {
			reserve = memguard.DefaultReserveMB(total)
		}
		if err := memguard.Check(max(0, avail-pending), need, reserve); err != nil {
			return fmt.Errorf("%w（其它实例预留 %d MiB）", err, pending)
		}
	}
	for _, limit := range cg.Ceilings {
		// 小于宿主的预算按该层容量计算，避免在每层重复扣除整机保留量。
		// 显式配置的管理余量是绝对值，不能擅自缩小。
		reserve := p.cfg.ReserveMB
		if reserve <= 0 {
			reserve = max(16, (limit.LimitMB+9)/10)
		}
		if memguard.Check(max(0, limit.AvailableMB-pending), need, reserve) != nil {
			return fmt.Errorf("cgroup %s 内存不足（%s）：剩余 %d MiB，其他实例预留 %d MiB，本次需 %d MiB，管理保留 %d MiB，拒绝启动",
				limit.Group, limit.File, limit.AvailableMB, pending, need, reserve)
		}
	}
	return nil
}

// reserveMemoryLocked 进入及返回时均持有 m.mu。外层 operationMu 保证同实例只有
// 一个启动者。只在锁内发布数字和复核规格，cgroup、/proc 和注入的读取器都在锁外执行。
func (m *Manager) reserveMemoryLocked(inst *Instance) (int64, error) {
	p, err := m.memoryPlanLocked(inst, false)
	if err != nil || p.cfg.Disabled {
		return 0, err
	}
	inst.pendingMemoryMB = p.need
	m.mu.Unlock()
	err = p.check()
	// 锁序 operationMu → m.mu。此处只复核本实例几个字段，随后交回调用方。
	m.mu.Lock()
	inst.pendingMemoryMB = 0
	if err != nil {
		return 0, err
	}
	if m.instances[p.id] != inst || inst.StartCommand != p.command || inst.MemLimitMB != p.limit || inst.processType != p.kind || inst.strategyResetting || inst.launchSpecPending {
		return 0, fmt.Errorf("实例启动规格已变化，请重新启动")
	}
	return p.need, nil
}

var errDaemonAdmission = errors.New("daemon 启动准入失败")

// 原启动已登记为 STARTING，不能把残留叶的内存作为可回收额度。
func (m *Manager) recheckDaemonMemory(spec CommandSpec) (bool, error) {
	m.mu.RLock()
	inst := m.instances[spec.UUID]
	if inst == nil || inst.MemLimitMB != spec.MemLimitMB || inst.CPULimit != spec.CPULimit || inst.StartCommand != spec.StartCommand {
		m.mu.RUnlock()
		return false, fmt.Errorf("%w: 实例或启动规格已变化", errDaemonAdmission)
	}
	p, err := m.memoryPlanLocked(inst, true)
	m.mu.RUnlock()
	if err == nil {
		p.replacing = false
		err = p.check()
	}
	if err != nil {
		return false, fmt.Errorf("%w: %v", errDaemonAdmission, err)
	}
	return p.bounded, nil
}
