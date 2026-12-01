package heartbeat

import (
	"context"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	gopsprocess "github.com/shirou/gopsutil/v4/process"

	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	processMetricLimit        = 10
	processMetricTimeout      = 3 * time.Second
	processCommandSummarySize = 120
	processTreeLimit          = 128
)

type processIOState struct {
	readBytes  uint64
	writeBytes uint64
	sampledAt  int64
}

var (
	processIOMu    sync.Mutex
	processIOCache = map[string]processIOState{}
)

func collectProcessMetrics(snaps []process.InstanceSnapshot) []*workerpb.ProcessMetricSample {
	ctx, cancel := context.WithTimeout(context.Background(), processMetricTimeout)
	defer cancel()

	var out []*workerpb.ProcessMetricSample
	activeKeys := map[string]struct{}{}
	for _, snap := range snaps {
		if snap.State != string(process.StateRunning) || snap.PID <= 0 {
			continue
		}
		sampledAt := time.Now().UnixMilli()
		samples := sampleInstanceProcesses(ctx, snap, sampledAt)
		for _, sm := range samples {
			activeKeys[processMetricKey(sm.InstanceUuid, sm.Pid)] = struct{}{}
		}
		out = append(out, topProcessSamples(samples, processMetricLimit)...)
	}
	pruneProcessIOCache(activeKeys)
	return out
}

func sampleInstanceProcesses(ctx context.Context, snap process.InstanceSnapshot, sampledAt int64) []*workerpb.ProcessMetricSample {
	root, err := gopsprocess.NewProcessWithContext(ctx, int32(snap.PID))
	if err != nil {
		return nil
	}
	procs := processTree(ctx, root, processTreeLimit)
	out := make([]*workerpb.ProcessMetricSample, 0, len(procs))
	for _, p := range procs {
		if sm := sampleProcess(ctx, snap.UUID, p, sampledAt); sm != nil {
			out = append(out, sm)
		}
	}
	return out
}

// createTimeSkewToleranceLinuxMs 是 Linux 下创建时间因果剪枝的时钟余量（毫秒）。
// 与 internal/worker/grpc/proc_tree.go 同名常量同值同因：Linux 容器内 gopsutil 逐进程
// 估算开机基准可差约 1 秒，启动间隔不足 1 秒的真实父子边会被误判倒挂；2 秒余量吸收测量噪声。
// Windows 创建时间系内核精确值无估算噪声，零余量保持最严幻影判据。
const createTimeSkewToleranceLinuxMs int64 = 2000

// createTimeSkewToleranceMs 按平台取余量：Windows 零余量（精确时钟），其余按 Linux 噪声余量。
func createTimeSkewToleranceMs() int64 {
	if runtime.GOOS == "windows" {
		return 0
	}
	return createTimeSkewToleranceLinuxMs
}

// isPhantomEdge 判定父子边是否幻影：子进程创建时间显著早于其父（超出平台时钟余量）。
func isPhantomEdge(childCreated, parentCreated int64) bool {
	return childCreated+createTimeSkewToleranceMs() < parentCreated
}

// treeNode 是进程树枚举所需的最小只读能力。
// 生产实现包装 *gopsprocess.Process；测试可注入内存树，不启动任何真实进程。
type treeNode interface {
	pid() int32
	children(ctx context.Context) ([]treeNode, error)
	createTimeMs(ctx context.Context) (int64, error)
}

// gopsutilTreeNode 把 *gopsprocess.Process 适配为 treeNode。
type gopsutilTreeNode struct {
	proc *gopsprocess.Process
}

func (n *gopsutilTreeNode) pid() int32 { return n.proc.Pid }

func (n *gopsutilTreeNode) children(ctx context.Context) ([]treeNode, error) {
	children, err := n.proc.ChildrenWithContext(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]treeNode, 0, len(children))
	for _, child := range children {
		out = append(out, &gopsutilTreeNode{proc: child})
	}
	return out, nil
}

func (n *gopsutilTreeNode) createTimeMs(ctx context.Context) (int64, error) {
	return n.proc.CreateTimeWithContext(ctx)
}

// processTree 枚举实例进程树（含根），按 PID 去重并受规模上限保护。
//
// 创建时间因果剪枝（issue #108）：Windows 不重新挂靠孤儿进程，父 PID 复用后陈旧
// ParentProcessID 会把无关进程枚举成本实例子进程，污染 CPU/RSS 指标采样。
// 判据是纯因果的——子进程创建时间不可能显著早于其父；凡「子进程创建时间早于其声称的父
// 且超出时钟余量」的边一律不认。创建时间读取失败时按不信任该边处理，
// 宁可少算也不混入无法证明归属的进程。
// 与 internal/worker/grpc/proc_tree.go 的 collectProcessTreeIn 同一判据。
func processTree(ctx context.Context, root *gopsprocess.Process, limit int) []*gopsprocess.Process {
	if root == nil || limit <= 0 {
		return nil
	}
	nodes := processTreeNodes(ctx, &gopsutilTreeNode{proc: root}, limit)
	out := make([]*gopsprocess.Process, 0, len(nodes))
	for _, node := range nodes {
		if adapter, ok := node.(*gopsutilTreeNode); ok {
			out = append(out, adapter.proc)
		}
	}
	return out
}

// processTreeNodes 是纯算法遍历：只依赖 treeNode，可用内存树验证幻影剪枝。
func processTreeNodes(ctx context.Context, root treeNode, limit int) []treeNode {
	if root == nil || limit <= 0 {
		return nil
	}
	seen := map[int32]struct{}{}
	var out []treeNode
	// 已入树节点的创建时间缓存，作为父子边比对基准。根读不出时 fail-closed——
	// 归属基准缺失，所有子边不信任（只留根本身），与 grpc 侧 collectProcessTreeIn 同一判据。
	rootCreated, rootErr := root.createTimeMs(ctx)
	rootCreatedReadable := rootErr == nil
	parentCreated := map[int32]int64{root.pid(): rootCreated}
	var walk func(treeNode)
	walk = func(p treeNode) {
		if p == nil || len(out) >= limit {
			return
		}
		if _, ok := seen[p.pid()]; ok {
			return
		}
		seen[p.pid()] = struct{}{}
		out = append(out, p)
		if !rootCreatedReadable {
			return // 根创建时间不可读：所有子边不信任（fail-closed）
		}
		children, err := p.children(ctx)
		if err != nil {
			return
		}
		for _, child := range children {
			if child == nil {
				continue
			}
			childCreated, cerr := child.createTimeMs(ctx)
			if cerr != nil {
				continue // 读不出创建时间即无法证明归属，不信任该边
			}
			if isPhantomEdge(childCreated, parentCreated[p.pid()]) {
				continue // 幻影边：创建时间显著早于其声称的父（陈旧 ParentProcessID）
			}
			if _, dup := seen[child.pid()]; !dup {
				parentCreated[child.pid()] = childCreated
			}
			walk(child)
		}
	}
	walk(root)
	return out
}

func sampleProcess(ctx context.Context, instanceUUID string, p *gopsprocess.Process, sampledAt int64) *workerpb.ProcessMetricSample {
	name := optionalMetricValue(p.NameWithContext(ctx))
	cpuPercent, cpuErr := p.CPUPercentWithContext(ctx)
	if cpuErr != nil {
		cpuPercent = 0
	}
	mem, memErr := p.MemoryInfoWithContext(ctx)
	rss := uint64(0)
	rssAvailable := memErr == nil && mem != nil
	if rssAvailable {
		rss = mem.RSS
	}
	user := optionalMetricValue(p.UsernameWithContext(ctx))
	args := optionalMetricValue(p.CmdlineSliceWithContext(ctx))
	if name == "" && len(args) == 0 && rss == 0 && cpuPercent == 0 {
		return nil
	}
	readBps, writeBps := sampleProcessIO(ctx, instanceUUID, p, sampledAt)
	return &workerpb.ProcessMetricSample{
		InstanceUuid:     instanceUUID,
		Pid:              p.Pid,
		Name:             name,
		CpuPercent:       cpuPercent,
		RssBytes:         rss,
		CpuAvailable:     cpuErr == nil,
		RssAvailable:     rssAvailable,
		User:             user,
		CommandSummary:   sanitizeCommandSummary(args),
		SampledAtUnixMs:  sampledAt,
		ReadBytesPerSec:  readBps,
		WriteBytesPerSec: writeBps,
	}
}

// optionalMetricValue 把单项采样失败视为缺测，避免权限或进程退出中断其他指标采集。
func optionalMetricValue[T any](value T, err error) T {
	if err == nil {
		return value
	}
	var zero T
	return zero
}

func topProcessSamples(samples []*workerpb.ProcessMetricSample, limit int) []*workerpb.ProcessMetricSample {
	if len(samples) == 0 {
		return nil
	}
	sort.SliceStable(samples, func(i, j int) bool {
		if samples[i].CpuPercent == samples[j].CpuPercent {
			return samples[i].RssBytes > samples[j].RssBytes
		}
		return samples[i].CpuPercent > samples[j].CpuPercent
	})
	if limit > 0 && len(samples) > limit {
		return samples[:limit]
	}
	return samples
}

func sanitizeCommandSummary(args []string) string {
	if len(args) == 0 {
		return ""
	}
	clean := make([]string, 0, len(args))
	redactNext := false
	for _, arg := range args {
		if redactNext {
			clean = append(clean, "***")
			redactNext = false
			continue
		}
		lower := strings.ToLower(arg)
		if sensitiveCommandArg(lower) {
			if strings.Contains(arg, "=") {
				clean = append(clean, arg[:strings.Index(arg, "=")+1]+"***")
			} else {
				clean = append(clean, arg)
				redactNext = true
			}
			continue
		}
		clean = append(clean, arg)
	}
	return truncateCommandSummary(strings.Join(clean, " "))
}

func sensitiveCommandArg(lower string) bool {
	return strings.Contains(lower, "password") ||
		strings.Contains(lower, "passwd") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "access-key") ||
		strings.Contains(lower, "secret-key")
}

func truncateCommandSummary(summary string) string {
	if len(summary) <= processCommandSummarySize {
		return summary
	}
	return summary[:processCommandSummarySize-3] + "..."
}

func sampleProcessIO(ctx context.Context, instanceUUID string, p *gopsprocess.Process, sampledAt int64) (uint64, uint64) {
	ioCounters, err := p.IOCountersWithContext(ctx)
	if err != nil || ioCounters == nil {
		return 0, 0
	}
	return updateProcessIORate(processMetricKey(instanceUUID, p.Pid), processIOState{
		readBytes:  ioCounters.ReadBytes,
		writeBytes: ioCounters.WriteBytes,
		sampledAt:  sampledAt,
	})
}

func processMetricKey(instanceUUID string, pid int32) string {
	return instanceUUID + ":" + strconv.Itoa(int(pid))
}

func updateProcessIORate(key string, current processIOState) (uint64, uint64) {
	processIOMu.Lock()
	defer processIOMu.Unlock()

	previous, ok := processIOCache[key]
	processIOCache[key] = current
	if !ok {
		return 0, 0
	}
	return processIOBytesPerSec(previous, current)
}

func processIOBytesPerSec(previous, current processIOState) (uint64, uint64) {
	elapsedMillis := current.sampledAt - previous.sampledAt
	if elapsedMillis <= 0 {
		return 0, 0
	}
	readDelta := counterDelta(previous.readBytes, current.readBytes)
	writeDelta := counterDelta(previous.writeBytes, current.writeBytes)
	return bytesPerSecond(readDelta, elapsedMillis), bytesPerSecond(writeDelta, elapsedMillis)
}

func counterDelta(previous, current uint64) uint64 {
	if current < previous {
		return 0
	}
	return current - previous
}

func bytesPerSecond(delta uint64, elapsedMillis int64) uint64 {
	if delta == 0 {
		return 0
	}
	return uint64(float64(delta) / (float64(elapsedMillis) / 1000))
}

func pruneProcessIOCache(activeKeys map[string]struct{}) {
	processIOMu.Lock()
	defer processIOMu.Unlock()

	for key := range processIOCache {
		if _, ok := activeKeys[key]; !ok {
			delete(processIOCache, key)
		}
	}
}
