package daemon

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/shirou/gopsutil/v4/mem"
	"github.com/wcpe/JianManager/internal/platform/memguard"
)

const bytesPerMiB = 1 << 20

// MemoryCeiling 是目标层级中一条实际存在的限制。可用量按字节相减后向下取整。
type MemoryCeiling struct {
	Group, File          string
	LimitMB, AvailableMB int64
}

// MemoryBudget 只在启动前读取，避免跨启动缓存可漂移的 systemd 层级。
type MemoryBudget struct {
	Isolated  bool
	Ceilings  []MemoryCeiling
	ChargedMB map[string]int64
	Pressure  MemoryPressure
}

func memoryNumber(dir, file string) (int64, error) {
	path := filepath.Join(dir, file)
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(string(raw))
	if s == "max" && (file == "memory.max" || file == "memory.high" || file == "memory.swap.max") {
		return math.MaxInt64, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s 的 %s 数值无效", filepath.Base(dir), file)
	}
	return n, nil
}

// ReadMemoryBudget 沿实际启动目标向上查到 cgroup v2 挂载点。迁出的 daemon 不在
// Worker 服务单元内；反之，前台运行和关闭隔离时必须计入 Worker 自己的上限。
func ReadMemoryBudget(isDaemon bool, instances []string) (MemoryBudget, error) {
	var view MemoryBudget
	if runtime.GOOS != "linux" {
		return view, nil
	}
	own, err := ownCgroupReader()
	if err != nil {
		if _, statErr := os.Stat(filepath.Join(cgroupMountRoot, "cgroup.controllers")); errors.Is(statErr, os.ErrNotExist) {
			return view, nil
		}
		return view, err
	}
	if !filepath.IsAbs(own) || filepath.Clean(own) != own {
		return view, fmt.Errorf("无法确认启动目标 cgroup")
	}
	target := own
	if root, ok := DaemonCgroupRoot(own); ok && isDaemon && CgroupIsolationEnabled() {
		target = root
		view.Isolated = true
		view.Pressure = readMemoryPressure(cgroupFSPath(target), "/proc/pressure/memory")
		// 先读取已计费量，再读父级余额。对新启动中尚未建组的实例保留完整额度。
		view.ChargedMB = make(map[string]int64, len(instances))
		for _, id := range instances {
			rel, valid := DaemonCgroupDirFor(own, id)
			if !valid {
				continue
			}
			n, err := memoryNumber(cgroupFSPath(rel), "memory.current")
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return view, err
			}
			view.ChargedMB[id] = n / bytesPerMiB
		}
	}
	err = view.readCeilings(cgroupFSPath(target))
	return view, err
}

// 包含挂载点本身，cgroup 命名空间根目录也可能有上限。
func (view *MemoryBudget) readCeilings(dir string) error {
	for {
		if err := view.readCeiling(dir); err != nil {
			return err
		}
		if dir == cgroupMountRoot {
			return nil
		}
		if filepath.Dir(dir) == dir {
			return errors.New("无法确认 cgroup 挂载点")
		}
		dir = filepath.Dir(dir)
	}
}

func (view *MemoryBudget) readCeiling(dir string) error {
	limit := int64(math.MaxInt64)
	var name string
	for _, file := range []string{"memory.max", "memory.high"} {
		n, err := memoryNumber(dir, file)
		if errors.Is(err, os.ErrNotExist) {
			// 未启用该层控制器，或者尚未创建实例根。
			continue
		}
		if err != nil {
			return err
		}
		if n < limit {
			limit, name = n, file
		}
	}
	if name == "" {
		return nil
	}
	used, err := memoryNumber(dir, "memory.current")
	if err != nil {
		return err
	}
	view.Ceilings = append(view.Ceilings, MemoryCeiling{
		Group: filepath.Base(dir), File: name, LimitMB: limit / bytesPerMiB, AvailableMB: max(0, limit-used) / bytesPerMiB,
	})
	return nil
}

// MemoryPressure 只统计近期内存全停顿，不能以 CPU 限流、历史累计值或 OOM 次数代替。
type MemoryPressure struct {
	Group     string
	FullAvg10 float64
}

// Check 在共享层级近期已有明显回收停顿时暂缓新负载。PSI 可选，缺少该指标
// 不影响硬限、容量和权限检查。10% 是 JM 的保守准入策略，并非内核阈值。
func (p MemoryPressure) Check() error {
	if p.FullAvg10 >= 10 {
		return fmt.Errorf("%s 内存压力过高（PSI full avg10=%.2f%%），拒绝启动或重启，请等待压力回落后重试", p.Group, p.FullAvg10)
	}
	return nil
}

// CurrentDaemonPressure 供 Worker 健康巡检和 wrapper 自动重启读取，不创建或修改组。
func CurrentDaemonPressure() MemoryPressure {
	if runtime.GOOS != "linux" {
		return MemoryPressure{}
	}
	own, err := ownCgroupReader()
	if err != nil || !filepath.IsAbs(own) || filepath.Clean(own) != own {
		return MemoryPressure{}
	}
	if root, ok := DaemonCgroupRoot(own); ok && CgroupIsolationEnabled() {
		own = root
	}
	return readMemoryPressure(cgroupFSPath(own), "/proc/pressure/memory")
}

func readMemoryPressure(dir, hostFile string) MemoryPressure {
	var result MemoryPressure
	consider := func(group, path string) {
		avg, _ := fullPressure(path)
		if avg > result.FullAvg10 {
			result = MemoryPressure{Group: group, FullAvg10: avg}
		}
	}
	consider("主机", hostFile)
	for {
		consider(filepath.Base(dir), filepath.Join(dir, "memory.pressure"))
		if dir == cgroupMountRoot || filepath.Dir(dir) == dir {
			break
		}
		dir = filepath.Dir(dir)
	}
	return result
}

func fullPressure(path string) (float64, uint64) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, 0
	}
	var avg float64
	var total uint64
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "full" {
			continue
		}
		for _, field := range fields[1:] {
			if value, ok := strings.CutPrefix(field, "avg10="); ok {
				if n, err := strconv.ParseFloat(value, 64); err == nil && n >= 0 && n <= 100 {
					avg = n
				}
			}
			if value, ok := strings.CutPrefix(field, "total="); ok {
				if n, err := strconv.ParseUint(value, 10, 64); err == nil {
					total = n
				}
			}
		}
		break
	}
	return avg, total
}

// CheckCapacity 由 Worker 初次准入和 wrapper 进程内重试共用。pending 是 Worker
// 对其他启动及在服实例增长的预留。wrapper 本代预算仍然有效，重试按当前余量复核。
func (view MemoryBudget) CheckCapacity(need, pending, reserveMB int64, host func() (int64, int64, error), requireHost bool) error {
	if host == nil {
		host = realReadSysMem
	}
	avail, total, err := host()
	if err != nil {
		if !requireHost {
			slog.Warn("内存水位读数失败，跳过宿主内存闸", "error", err)
		}
	} else {
		reserve := reserveMB
		if reserve <= 0 {
			reserve = memguard.DefaultReserveMB(total)
		}
		if err := memguard.Check(max(0, avail-pending), need, reserve); err != nil {
			return fmt.Errorf("%w（其它实例预留 %d MiB）", err, pending)
		}
	}
	for _, limit := range view.Ceilings {
		// 小于宿主的预算按该层容量计算，避免在每层重复扣除整机保留量。
		// 显式配置的管理余量是绝对值，不能擅自缩小。
		reserve := reserveMB
		if reserve <= 0 {
			reserve = max(16, (limit.LimitMB+9)/10)
		}
		if memguard.Check(max(0, limit.AvailableMB-pending), need, reserve) != nil {
			return fmt.Errorf("cgroup %s 内存不足（%s）：剩余 %d MiB，其他实例预留 %d MiB，本次需 %d MiB，管理保留 %d MiB，拒绝启动",
				limit.Group, limit.File, limit.AvailableMB, pending, need, reserve)
		}
	}
	if requireHost {
		if err != nil {
			return fmt.Errorf("无法读取主机可用内存，拒绝启动: %w", err)
		}
		if total <= 0 || avail > total {
			return fmt.Errorf("主机内存读数异常，拒绝启动")
		}
	}
	return nil
}

func realReadSysMem() (int64, int64, error) {
	vm, err := mem.VirtualMemory()
	if err != nil {
		return 0, 0, err
	}
	return int64(vm.Available / bytesPerMiB), int64(vm.Total / bytesPerMiB), nil
}

// checkRetryBudget 在旧业务进程已退出、wrapper 尚存时调用。实例自己的上限
// 已单独读回，故只查共享祖先，并只对本组已实际占用的内存去重。
func checkRetryBudget(dir string, cfg WrapperConfig) error {
	if runtime.GOOS != "linux" || cfg.HardMemoryMB <= 0 || cfg.MemoryGuardDisabled {
		return nil
	}
	current, err := memoryNumber(dir, "memory.current")
	if err != nil {
		return fmt.Errorf("无法读取原实例组用量: %w", err)
	}
	var view MemoryBudget
	if err := view.readCeilings(filepath.Dir(dir)); err != nil {
		return err
	}
	need := max(0, cfg.HardMemoryMB-current/bytesPerMiB)
	if err := view.CheckCapacity(need, 0, cfg.MemoryReserveMB, nil, true); err != nil {
		return err
	}
	return readMemoryPressure(dir, "/proc/pressure/memory").Check()
}
