// Package memguard 内存水位启动守卫的共享估算与判定逻辑。
// CP 预警闸（按心跳预判）与 Worker 实时闸（启动前读系统内存）复用同一套
// 估算口径，避免两侧判定标准漂移。真机事故背景：验收开 Paper -Xmx2048M 把
// 4G 主机 OOM 至用户态僵死（SSH/面板全失联），启动前无任何水位防线。
package memguard

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// xmxRe 匹配启动命令中的 -Xmx<n><unit>（单位 k/m/g，大小写不敏感；无单位按字节向上取 MB）。
var xmxRe = regexp.MustCompile(`(?i)-Xmx(\d+)([kmg]?)`)

// ParseXmxMB 从启动命令解析 -Xmx 堆上限（MB）。解析不到返回 0；多个 -Xmx 取第一个。
func ParseXmxMB(startCommand string) int64 {
	m := xmxRe.FindStringSubmatch(startCommand)
	if m == nil {
		return 0
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0
	}
	switch strings.ToLower(m[2]) {
	case "g":
		return n * 1024
	case "m":
		return n
	case "k":
		return (n + 1023) / 1024
	default: // 裸字节
		return (n + 1024*1024 - 1) / (1024 * 1024)
	}
}

// jvmOverheadMB JVM 堆外保守开销（元空间/直接内存/线程栈/GC 结构）。
const jvmOverheadMB = 256

// defaultEstimateMB 解析不出内存声明时的保守默认（512 堆 + 开销）。
const defaultEstimateMB = 512 + jvmOverheadMB

// Limits 是本次启动明确声明的资源需求。daemon 与容器的配置来源互相独立。
type Limits struct {
	CPUCores float64
	MemoryMB int64
}

// DaemonLimits 只读取当前实例的显式声明。不能继承 Worker 进程环境或把历史
// Docker 限额、配额巡检的收紧值当成宿主进程的硬限。错误不回显环境变量值。
func DaemonLimits(env map[string]string) (Limits, error) {
	var limits Limits
	if raw, ok := env["JM_DAEMON_MEMORY_MB"]; ok {
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || n < 0 {
			return Limits{}, fmt.Errorf("JM_DAEMON_MEMORY_MB 必须为非负整数（MiB）")
		}
		if _, err := DaemonLimitMB(n); err != nil {
			return Limits{}, err
		}
		limits.MemoryMB = n
	}
	if raw, ok := env["JM_DAEMON_CPU_LIMIT"]; ok {
		n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return Limits{}, fmt.Errorf("JM_DAEMON_CPU_LIMIT 必须为非负核数")
		}
		limits.CPUCores = n
	}
	return limits, nil
}

// DaemonLimitMB 返回实际写入 memory.max 的 MiB 数。进程组还要容纳堆外内存和
// wrapper，给显式配置增加四分之一并向上取整。字节换算也必须可表示。
func DaemonLimitMB(mb int64) (int64, error) {
	const largest = math.MaxInt64 / (1024 * 1024)
	if mb < 0 || mb > largest || mb+(mb+3)/4 > largest {
		return 0, fmt.Errorf("无效的 daemon 内存上限 %d MiB", mb)
	}
	return mb + (mb+3)/4, nil
}

// LaunchMB 统一控制面预判和 Worker 准入。Docker 的配置本身就是容器硬上限。
func LaunchMB(command string, limitMB int64, daemon bool) (int64, error) {
	if !daemon {
		return EstimateStartMB(command, limitMB), nil
	}
	if limitMB != 0 {
		return DaemonLimitMB(limitMB)
	}
	// 仅有堆上限时，小堆需要固定开销，大堆至少保留四分之一的堆外余量。
	heap := ParseXmxMB(command)
	floor, err := DaemonLimitMB(heap)
	if err != nil {
		return 0, err
	}
	return max(EstimateStartMB(command, 0), floor), nil
}

// EstimateStartMB 估算一次实例启动的内存需求（MB）：
// docker 模式用 cgroup 上限 memLimitMB（>0 时优先）；宿主模式解析 -Xmx（堆 × 1.15 + 固定开销，
// 有余量地覆盖 RSS 高于堆的常态）；两者皆无用保守默认。
func EstimateStartMB(startCommand string, memLimitMB int64) int64 {
	if memLimitMB > 0 {
		return memLimitMB
	}
	if xmx := ParseXmxMB(startCommand); xmx > 0 {
		return xmx*115/100 + jvmOverheadMB
	}
	return defaultEstimateMB
}

// DefaultReserveMB 默认保留水位：max(512MB, 总内存 10%)——留给内核/系统服务/Worker 自身，
// 防止「刚好塞满」后系统抖一下就 OOM。
func DefaultReserveMB(totalMB int64) int64 {
	tenth := totalMB / 10
	if tenth > 512 {
		return tenth
	}
	return 512
}

// ReserveMB 返回当前节点的保留水位。
// 生产环境可以通过 JIANMANAGER_MEMORY_GUARD_RESERVE_MB 显式设置，
// 让控制面预警闸与 Worker 的 worker.yml 配置保持一致。未设置或非法时沿用默认策略。
func ReserveMB(totalMB int64) int64 {
	if raw := strings.TrimSpace(os.Getenv("JIANMANAGER_MEMORY_GUARD_RESERVE_MB")); raw != "" {
		if value, err := strconv.ParseInt(raw, 10, 64); err == nil && value >= 512 {
			return value
		}
	}
	return DefaultReserveMB(totalMB)
}

// Check 判定水位：可用 − 需求 < 保留 即拒绝，错误文案含三个数字可直接面向用户。
func Check(availMB, requiredMB, reserveMB int64) error {
	if requiredMB < 0 || availMB < requiredMB || availMB-requiredMB < reserveMB {
		return fmt.Errorf("节点可用内存不足：可用 %dMB，实例预估需 %dMB，需保留 %dMB 安全水位——已拒绝启动以防节点失去响应。请先停止其它实例、调低 -Xmx，或上调节点内存",
			availMB, requiredMB, reserveMB)
	}
	return nil
}
