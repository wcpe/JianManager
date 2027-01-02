package grpc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	psproc "github.com/shirou/gopsutil/v4/process"

	"github.com/wcpe/JianManager/internal/worker/metrics"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const instanceResourceSnapshotTimeout = 3 * time.Second

// instanceWorkDirSizeTimeout 工作目录大小统计的独立预算。
// 数十 GB 目录遍历可达数秒，故不与 3s 的进程快照预算共用——磁盘统计慢不该拖垮进程指标。
//
// N-5 修正：本预算必须在**独立 ctx** 上派生才真正可达。原先 instanceWorkDirBytes 收的是
// 进程快照的 3s 子 ctx（snapshotCtx），10s 的 WithTimeout 只能被父预算截断到 3s——
// 「独立预算」名存实亡，大目录遍历在 3s 被砍掉 → WorkDirAvailable=false →
// CP 磁盘维度整维无值（quota_metric_source.go 只在 WorkDirAvailable 时填 DiskBytes），
// 磁盘配额静默不生效。现在磁盘统计从入站 RPC ctx 派生，只受调用方 deadline 约束。
const instanceWorkDirSizeTimeout = 10 * time.Second

// GetInstanceResourceSnapshot 返回受管根进程及完整子进程树的资源快照。
// 每个资源指标单独标记可用性，避免以零值掩盖进程退出或系统权限限制。
func (s *Server) GetInstanceResourceSnapshot(ctx context.Context, req *workerpb.GetInstanceResourceSnapshotRequest) (*workerpb.GetInstanceResourceSnapshotResponse, error) {
	state, err := s.manager.GetState(req.InstanceUuid)
	if err != nil {
		return nil, instanceNotFound(req.InstanceUuid)
	}
	if state != process.StateRunning {
		resp := unavailableInstanceResourceSnapshot("实例未运行")
		resp.ProxyPlayersSupported = req.IncludeProxyPlayers
		return resp, nil
	}
	var proxy process.ConfigSampleState
	if req.IncludeProxyPlayers {
		proxy, _ = s.manager.ConfigSampleSnapshot(req.InstanceUuid)
	}
	resp := s.sampleProcessResource(ctx, req)
	resp.ProxyPlayersSupported = req.IncludeProxyPlayers
	if req.IncludeProxyPlayers && proxy.State == process.StateRunning {
		s.addProxyPlayers(ctx, req.InstanceUuid, proxy, resp)
	}
	return resp, nil
}

func (s *Server) sampleProcessResource(ctx context.Context, req *workerpb.GetInstanceResourceSnapshotRequest) *workerpb.GetInstanceResourceSnapshotResponse {
	pid := s.manager.GetInstancePID(req.InstanceUuid)
	if pid <= 0 {
		return unavailableInstanceResourceSnapshot("实例根进程不存在")
	}
	snapshotCtx, workDirCtx, cancel := resourceSnapshotContexts(ctx)
	defer cancel()
	// N-5：磁盘统计刻意**不**继承 snapshotCtx 的 3s 预算，而是用 workDirCtx——
	// 父预算截断会让 10s 的磁盘预算实际只剩 3s，与「独立预算」的注释和设计意图不符。
	// workDirCtx 仍派生自入站 ctx，故仍受调用方（CP 侧 quotaDiskTimeout=15s）deadline 约束。
	var disk func(context.Context) (int64, bool)
	if !req.OmitWorkDir {
		disk = func(_ context.Context) (int64, bool) { return s.instanceWorkDirBytes(workDirCtx, req.InstanceUuid) }
	}
	return snapshotInstanceProcessTree(snapshotCtx, int32(pid), disk)
}

// 压测按登记端口读取代理公布的人数，不把后端人数或旧心跳当成本次读数。
// 网络等待在管理器锁外。采集期间目标被重启或改端口时丢弃读数。
func (s *Server) addProxyPlayers(ctx context.Context, id string, target process.ConfigSampleState, resp *workerpb.GetInstanceResourceSnapshotResponse) {
	if ctx.Err() != nil {
		return
	}
	slpTimeout, queryTimeout := metrics.DirectProbeTimeouts()
	// 高负载下代理可能在 150 毫秒后才返回状态。拨号、状态读取和 Query 共用一秒，
	// 不延长用户配置的协议超时，也不重试 TCP 连接占用代理节流名额。
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var count int32
	available := false
	if left := time.Until(deadline); target.ServerPort > 0 && target.ServerPort <= 65535 && left >= 2*time.Millisecond {
		if target.QueryPort > 0 && slpTimeout > left*3/4 {
			slpTimeout = left * 3 / 4
		}
		if snap, err := metrics.PingSLPContext(ctx, "localhost", target.ServerPort, slpTimeout); err == nil && snap.PlayersOnline >= 0 {
			count, available = snap.PlayersOnline, true
		}
	}
	if left := time.Until(deadline); !available && target.QueryPort > 0 && target.QueryPort <= 65535 && ctx.Err() == nil && left >= time.Millisecond {
		if queryTimeout > left {
			queryTimeout = left
		}
		if snap, err := metrics.QueryServerContext(ctx, "localhost", target.QueryPort, queryTimeout); err == nil && snap.PlayersOnlineAvailable && snap.PlayersOnline >= 0 {
			count, available = snap.PlayersOnline, true
		}
	}
	if !available || ctx.Err() != nil || time.Now().After(deadline) {
		return
	}
	current, ok := s.manager.ConfigSampleSnapshot(id)
	if !ok || current != target {
		return
	}
	resp.OnlinePlayers = &count
	resp.OnlinePlayersObservedAtUnixMs = time.Now().UnixMilli()
}

// resourceSnapshotContexts 派生进程快照与磁盘统计两个**互不截断**的 ctx（N-5）。
//
// 存在的意义是把「磁盘统计有独立预算」这条容易写错的性质变成可断言的对象：若磁盘 ctx
// 从进程快照的 3s 子 ctx 派生（原实现经 snapshotInstanceProcessTree 的 wctx 参数如此），
// 10s 的 WithTimeout 会被父预算截断到 ≤3s——大目录遍历被砍 → WorkDirAvailable=false →
// CP 磁盘维度整维无值（quota_metric_source.go 只在 WorkDirAvailable 时填 DiskBytes）。
// 两者都从入站 rpcCtx 派生，因此仍受调用方 deadline 约束，不会无限挂起。
func resourceSnapshotContexts(rpcCtx context.Context) (context.Context, context.Context, context.CancelFunc) {
	// 注意：不要在闭包里引用被 return 赋值的具名返回值（闭包会被写回该名字，形成自调用死循环）。
	processCtx, processCancel := context.WithTimeout(rpcCtx, instanceResourceSnapshotTimeout)
	workDirCtx, workDirCancel := context.WithTimeout(rpcCtx, instanceWorkDirSizeTimeout)
	return processCtx, workDirCtx, func() {
		workDirCancel()
		processCancel()
	}
}

func unavailableInstanceResourceSnapshot(reason string) *workerpb.GetInstanceResourceSnapshotResponse {
	return &workerpb.GetInstanceResourceSnapshotResponse{UnavailableReason: reason}
}

func snapshotInstanceProcessTree(ctx context.Context, rootPID int32, workDirBytes func(context.Context) (int64, bool)) *workerpb.GetInstanceResourceSnapshotResponse {
	response := &workerpb.GetInstanceResourceSnapshotResponse{
		RootPid: int64(rootPID),
	}
	// 进程维度失败（根句柄建不出/进程树读不出）只影响进程指标——磁盘扫描不依赖进程树，
	// 照常执行；否则磁盘配额维度会因一个无关的进程读取故障整维静默无值。
	root, err := psproc.NewProcessWithContext(ctx, rootPID)
	if err != nil {
		response.UnavailableReason = "读取实例根进程失败: " + err.Error()
	} else if processes, terr := completeProcessTree(ctx, root); terr != nil {
		response.UnavailableReason = "读取实例子进程树失败: " + terr.Error()
	} else {
		response.ProcessCount = int32(len(processes))
		response.ProcessRssBytes, response.RssAvailable = processTreeRSS(ctx, processes)
		response.CpuPercent, response.CpuAvailable = processTreeCPU(ctx, processes)
		response.UptimeSeconds, response.UptimeAvailable = processUptime(ctx, root)
	}
	if workDirBytes != nil {
		response.WorkDirBytes, response.WorkDirAvailable = workDirBytes(ctx)
	}
	if response.UnavailableReason == "" {
		response.UnavailableReason = unavailableInstanceResourceReason(response)
	}
	return response
}

// instanceWorkDirBytes 统计实例工作目录占用（运行期配额强制的磁盘维度）。
//
// 与进程指标分开采集：磁盘占用看目录树大小而非进程 RSS。统计失败（实例不存在/目录不可读）
// 时返回 available=false，让 CP 侧明确「磁盘维度不可用」而不是把 0 当成「没占空间」
// ——0 在配额判定里等于未超限，会静默放过超配额的实例。
//
// 超时独立于进程指标（N-5）：调用方必须传入**已由 resourceSnapshotContexts 派生**的磁盘
// 专用 ctx（10s 预算）。此处不再自己叠一层 WithTimeout——父 ctx 若被 3s 进程预算截断，
// 再叠一层也只是把 10s 缩到 3s，同时让「预算到底多少」变得不可断言。
func (s *Server) instanceWorkDirBytes(dirCtx context.Context, instanceUUID string) (int64, bool) {
	inst, ok := s.manager.GetInstance(instanceUUID)
	if !ok || strings.TrimSpace(inst.WorkDir) == "" {
		return 0, false
	}
	if err := dirCtx.Err(); err != nil {
		return 0, false
	}

	var total int64
	// s-5：用 WalkDir（不调用 os.Lstat 之外的额外 stat）并在每项前检查 ctx——
	// 原先的 filepath.Walk 只能靠回调返回错误来中断，而它也只在**进入每个文件时**才有机会
	// 检查，遇到超大目录树时会长时间占住 goroutine，且无法被调用方的超时立即打断。
	// WalkDir 的 DirEntry 已携带类型与大小所需信息，顺带减少一次系统调用。
	err := filepath.WalkDir(inst.WorkDir, func(_ string, entry os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		// 定期检查取消：目录遍历可能持续数十秒，必须在入口处响应 ctx 而不是走完才返回。
		if err := dirCtx.Err(); err != nil {
			return err
		}
		if entry == nil || entry.IsDir() {
			return nil
		}
		// 只累加常规文件大小；符号链接/设备文件不占实际数据块，计入会虚高。
		info, ierr := entry.Info()
		if ierr != nil || info == nil {
			return nil
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, false
	}
	return total, true
}

// completeProcessTree 收集整棵进程树（含根）。
// 遍历与去重逻辑在 collectProcessTreeIn（纯算法，可用内存树验证），
// 这里仅把根句柄适配为 procNode。
func completeProcessTree(ctx context.Context, root *psproc.Process) ([]*psproc.Process, error) {
	if root == nil {
		return nil, nil
	}
	nodes, err := collectProcessTreeIn(ctx, &gopsutilNode{proc: root})
	if err != nil {
		return nil, err
	}
	processes := make([]*psproc.Process, 0, len(nodes))
	for _, node := range nodes {
		if proc := asProcess(node); proc != nil {
			processes = append(processes, proc)
		}
	}
	return processes, nil
}

func processTreeRSS(ctx context.Context, processes []*psproc.Process) (int64, bool) {
	return sumTreeRSSIn(ctx, wrapProcesses(processes))
}

func processTreeCPU(ctx context.Context, processes []*psproc.Process) (float64, bool) {
	return sumTreeCPUIn(ctx, wrapProcesses(processes))
}

func processUptime(ctx context.Context, root *psproc.Process) (float64, bool) {
	if root == nil {
		return 0, false
	}
	return uptimeIn(ctx, &gopsutilNode{proc: root})
}

// wrapProcesses 把 gopsutil 句柄批量适配为 procNode。
func wrapProcesses(processes []*psproc.Process) []procNode {
	out := make([]procNode, 0, len(processes))
	for _, proc := range processes {
		if proc != nil {
			out = append(out, &gopsutilNode{proc: proc})
		}
	}
	return out
}

func unavailableInstanceResourceReason(response *workerpb.GetInstanceResourceSnapshotResponse) string {
	var unavailable []string
	if !response.RssAvailable {
		unavailable = append(unavailable, "进程树 RSS 不可用")
	}
	if !response.CpuAvailable {
		unavailable = append(unavailable, "进程树 CPU 不可用")
	}
	if !response.UptimeAvailable {
		unavailable = append(unavailable, "根进程运行时长不可用")
	}
	return strings.Join(unavailable, "；")
}
