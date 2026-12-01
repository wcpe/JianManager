package grpc

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"strings"
	"time"

	psproc "github.com/shirou/gopsutil/v4/process"
)

// 进程树的「读取」与「判断」分层。
//
// 为什么分开：选游戏进程、收集整棵树、聚合 RSS/CPU 这些是纯算法，与操作系统无关；
// 而能否枚举到子进程、能否读出 java.exe 这个名字，取决于平台的系统调用。
// 两者混在一个函数里时，任何一次进程启动抖动都会让算法断言一起变红，
// 失败信息也分不清是「判断错了」还是「系统没读出来」。
//
// 因此：procNode 只声明读取能力，纯算法（*In 系列）只接收 procNode；
// 面向 gopsutil 的入口函数保留原签名，内部包一层 gopsutilNode 后交给纯算法。
// 生产路径的系统调用顺序与拆分前完全一致。

// procNode 是进程树遍历与聚合所需的最小只读能力。
// 生产实现是 gopsutilNode；测试可注入内存树，不启动任何真实进程。
type procNode interface {
	// PID 返回进程号。
	PID() int32
	// Name 返回进程名（Windows 上含 .exe）。
	Name(ctx context.Context) (string, error)
	// Children 返回直接子进程。
	Children(ctx context.Context) ([]procNode, error)
	// RSS 返回常驻内存字节数。
	RSS(ctx context.Context) (uint64, error)
	// CPUPercent 返回累计 CPU 百分比。
	CPUPercent(ctx context.Context) (float64, error)
	// CreatedAtUnixMs 返回进程创建时刻（毫秒）。
	CreatedAtUnixMs(ctx context.Context) (int64, error)
}

// gopsutilNode 把 *psproc.Process 适配为 procNode，不做任何额外缓存或改序。
type gopsutilNode struct {
	proc *psproc.Process
}

func (n *gopsutilNode) PID() int32 { return n.proc.Pid }

func (n *gopsutilNode) Name(ctx context.Context) (string, error) {
	return n.proc.NameWithContext(ctx)
}

func (n *gopsutilNode) Children(ctx context.Context) ([]procNode, error) {
	children, err := n.proc.ChildrenWithContext(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]procNode, 0, len(children))
	for _, child := range children {
		out = append(out, &gopsutilNode{proc: child})
	}
	return out, nil
}

func (n *gopsutilNode) RSS(ctx context.Context) (uint64, error) {
	memory, err := n.proc.MemoryInfoWithContext(ctx)
	if err != nil || memory == nil {
		return 0, fmt.Errorf("读取进程 %d 内存信息失败: %w", n.proc.Pid, err)
	}
	return memory.RSS, nil
}

func (n *gopsutilNode) CPUPercent(ctx context.Context) (float64, error) {
	return n.proc.CPUPercentWithContext(ctx)
}

func (n *gopsutilNode) CreatedAtUnixMs(ctx context.Context) (int64, error) {
	return n.proc.CreateTimeWithContext(ctx)
}

// asProcess 把 procNode 还原为 gopsutil 句柄；非本包实现返回 nil。
func asProcess(node procNode) *psproc.Process {
	if adapter, ok := node.(*gopsutilNode); ok {
		return adapter.proc
	}
	return nil
}

// procTreeMaxNodes 是受管实例进程树的规模上限。
// 受管实例树很小（wrapper/sh/java + 少量子工具），64 足够，同时防环。
const procTreeMaxNodes = 64

// createTimeSkewToleranceLinuxMs 是 Linux 下创建时间因果剪枝的时钟余量（毫秒）。
//
// 为什么 Linux 需要余量：gopsutil 在 Linux 容器内按「当前墙钟 - /proc/uptime」逐进程估算
// 开机基准，uptime 只保留两位小数且每个进程分别读取——同一棵树内父先采、子后采时基准
// 可差约 1 秒，启动间隔不足 1 秒的真实父子边会被误判倒挂（Docker 场景实证）。
// Windows 创建时间取自内核精确记录、无此估算噪声，余量为零——幻影判据在 Windows 上
// 必须保持最严，任何余量都会给陈旧 ParentProcessID 幻影放行窗口。
const createTimeSkewToleranceLinuxMs int64 = 2000

// createTimeSkewToleranceMs 按平台取余量：Windows 零余量（精确时钟），其余按 Linux 噪声余量。
func createTimeSkewToleranceMs() int64 {
	if runtime.GOOS == "windows" {
		return 0
	}
	return createTimeSkewToleranceLinuxMs
}

// isPhantomEdge 判定父子边是否幻影：子进程创建时间显著早于其父（超出平台时钟余量）。
// childCreated <= 0 表示读不出创建时间，调用方按不信任该边处理。
func isPhantomEdge(childCreated, parentCreated int64) bool {
	return childCreated+createTimeSkewToleranceMs() < parentCreated
}

// ├─ 纯算法：只依赖 procNode，可用内存树验证 ├─

// resolveGameProcIn 在给定进程树中选择游戏进程。
// 规则与拆分前一致：优先最深层的 java；无 java 命名者回退最深后代；无后代回退根。
//
// 遍历时同步应用创建时间因果剪枝（issue #108 复审）：Windows 上陈旧 ParentProcessID
// 幻影可能枚举出更深的假 java 后代，若无剪枝会把指标回退采样选到无关进程上。
// 与 collectProcessTreeIn 同一判据：创建时间读取失败的边不信任。
func resolveGameProcIn(ctx context.Context, root procNode) procNode {
	if root == nil {
		return nil
	}
	deepest, deepestDepth := root, -1
	var javaDeepest procNode
	javaDepth := -1
	seen := map[int32]struct{}{}
	// 已入树节点的创建时间缓存；根读不出时 fail-closed——归属基准缺失，所有子边不信任，
	// 直接回退根进程（不深入可能混有幻影的后代）。
	var rootCreated int64
	rootCreatedReadable := false
	if created, err := root.CreatedAtUnixMs(ctx); err == nil {
		rootCreated = created
		rootCreatedReadable = true
	}
	parentCreated := map[int32]int64{root.PID(): rootCreated}
	var walk func(node procNode, depth int)
	walk = func(node procNode, depth int) {
		if node == nil || len(seen) >= procTreeMaxNodes {
			return
		}
		if _, ok := seen[node.PID()]; ok {
			return
		}
		seen[node.PID()] = struct{}{}
		if depth > deepestDepth {
			deepestDepth, deepest = depth, node
		}
		if name, err := node.Name(ctx); err == nil {
			if n := strings.ToLower(name); n == "java" || n == "java.exe" {
				if depth > javaDepth {
					javaDepth, javaDeepest = depth, node
				}
			}
		}
		children, err := node.Children(ctx)
		if err != nil {
			return
		}
		if !rootCreatedReadable {
			return // 根创建时间不可读：所有子边不信任（fail-closed）
		}
		for _, child := range children {
			if child == nil {
				continue
			}
			childCreated, cerr := child.CreatedAtUnixMs(ctx)
			if cerr != nil {
				continue // 读不出创建时间即无法证明归属，不信任该边
			}
			if isPhantomEdge(childCreated, parentCreated[node.PID()]) {
				continue // 幻影边：创建时间显著早于其声称的父
			}
			parentCreated[child.PID()] = childCreated
			walk(child, depth+1)
		}
	}
	walk(root, 0)
	if javaDeepest != nil {
		return javaDeepest
	}
	return deepest
}

// collectProcessTreeIn 深度优先收集整棵进程树（含根），按 PID 去重并受规模上限保护。
//
// 为什么做创建时间校验（issue #108）：gopsutil 在 Windows 上枚举子进程靠
// CreateToolhelp32Snapshot + 比对 ParentProcessID，而 Windows **不会**重新挂靠孤儿进程——
// 父进程退出后其子进程仍保留陈旧 ParentProcessID。一旦该 PID 被内核复用给本实例根进程，
// 「旧父留下的孩子」就会被枚举成本实例的子进程。它会被计入 RSS/CPU 汇总、被面板展示，
// 甚至穿透 TerminateManagedProcess 的 PID_NOT_MANAGED 归属校验而被**误杀**。
//
// 判据是纯因果的：**子进程的创建时间不可能显著早于其父进程**。
// 沿父子边下溯时，凡「子进程创建时间早于其声称的父进程且超出时钟余量」的边一律不认
// （陈旧引用必然是这种形态）；余量（createTimeSkewToleranceMs）吸收 Linux 容器内逐进程
// 开机基准估算的测量噪声，防止把启动间隔不足 1 秒的真实后代误剪。
// 创建时间读取失败时按不信任该边处理：宁可少算一个真后代，也不放进一个无法证明归属的进程——
// 对 TerminateManagedProcess 而言这是唯一安全的方向。
func collectProcessTreeIn(ctx context.Context, root procNode) ([]procNode, error) {
	seen := make(map[int32]struct{})
	processes := make([]procNode, 0, 4)
	// 根自身的创建时间：作为第一层父子边的比对基准。根读不出创建时间时按 fail-closed 处理——
	// 归属基准缺失意味着任何子边都无法证明归属，全部不信任（只留根本身）。
	// 对 TerminateManagedProcess 这是唯一安全方向：宁可指标缺测，也不放进无法证明归属的进程。
	var rootCreated int64
	rootCreatedReadable := false
	if root != nil {
		if created, err := root.CreatedAtUnixMs(ctx); err == nil {
			rootCreated = created
			rootCreatedReadable = true
		}
	}
	// parentCreated 缓存已入树节点的创建时间，避免重复系统调用。
	parentCreated := make(map[int32]int64)
	if root != nil {
		parentCreated[root.PID()] = rootCreated
	}
	var walk func(procNode) error
	walk = func(current procNode) error {
		if current == nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, ok := seen[current.PID()]; ok {
			return nil
		}
		seen[current.PID()] = struct{}{}
		processes = append(processes, current)
		children, err := current.Children(ctx)
		if err != nil {
			return err
		}
		if !rootCreatedReadable {
			return nil // 根创建时间不可读：归属基准缺失，所有子边不信任（fail-closed）
		}
		for _, child := range children {
			if child == nil {
				continue
			}
			// 创建时间因果剪枝：子进程不可能比父进程更早创建。
			// 早于父 → 陈旧 ParentProcessID 幻影，剔除（只不入树，绝不处置它）。
			childCreated, cerr := child.CreatedAtUnixMs(ctx)
			if cerr != nil {
				continue // 读不出创建时间即无法证明归属，不信任该边
			}
			if isPhantomEdge(childCreated, parentCreated[current.PID()]) {
				continue // 幻影边：创建时间显著早于其声称的父
			}
			parentCreated[child.PID()] = childCreated
			if err := walk(child); err != nil {
				return err
			}
		}
		// 枚举结束后复验取消状态：末段子进程全部走剪枝路径时 walk 入口的 ctx 检查
		// 不会触发，预算耗尽不能只剪枝不报错——残缺的树不得当完整结果返回（终止操作依赖完整性）。
		return ctx.Err()
	}
	if err := walk(root); err != nil {
		return nil, err
	}
	return processes, nil
}

// sumTreeRSSIn 汇总整树 RSS；任一项读取失败或有溢出风险即整体不可用。
func sumTreeRSSIn(ctx context.Context, processes []procNode) (int64, bool) {
	var total uint64
	for _, current := range processes {
		rss, err := current.RSS(ctx)
		if err != nil || math.MaxUint64-total < rss {
			return 0, false
		}
		total += rss
	}
	if total > math.MaxInt64 {
		return 0, false
	}
	return int64(total), true
}

// sumTreeCPUIn 汇总整树 CPU 百分比；任一项读取失败即整体不可用。
func sumTreeCPUIn(ctx context.Context, processes []procNode) (float64, bool) {
	var total float64
	for _, current := range processes {
		cpuPercent, err := current.CPUPercent(ctx)
		if err != nil {
			return 0, false
		}
		total += cpuPercent
	}
	return total, true
}

// uptimeIn 由根进程创建时刻推算运行时长（秒）。
func uptimeIn(ctx context.Context, root procNode) (float64, bool) {
	createdAt, err := root.CreatedAtUnixMs(ctx)
	if err != nil || createdAt <= 0 {
		return 0, false
	}
	return float64(time.Now().UnixMilli()-createdAt) / 1000, true
}
