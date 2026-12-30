package grpc

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/worker/bot"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 准入和登记共用一把锁。prepare 关闭准入后，在途业务要么已经完成，
// 要么能在复查时看到。取消请求不代表清理完成，只有执行方能摘掉任务。
type managedStopGate struct {
	mu       sync.Mutex
	stopping bool
	next     uint64
	active   map[uint64]process.StopTaskEvidence
}

type managedBotController interface {
	SetManagedStopping(bool)
	ManagedStopSnapshot(context.Context) ([]bot.ManagedStopShard, bool)
	StopManagedShard(context.Context, bot.ManagedStopShard) error
}

// ManagedBotStatus 仅查询已经存在的分片，不调用会触发按需启动的业务入口。
func (s *Server) ManagedBotStatus() bot.ManagedBotReport {
	s.botEventMu.Lock()
	manager := s.botMgr
	s.botEventMu.Unlock()
	if manager == nil {
		return bot.ManagedBotReport{State: "unconfigured"}
	}
	if provider, ok := manager.(interface{ ManagedBotStatus() bot.ManagedBotReport }); ok {
		return provider.ManagedBotStatus()
	}
	return bot.ManagedBotReport{State: "unknown"}
}

// TrySetManagedStopping 将在途检查和关闭准入串行化。已有任务（特别是分片
// 切换及其回退）仍依赖启动能力，不能先暂停再复查。
func (s *Server) TrySetManagedStopping(stopping bool) bool {
	if stopping {
		s.stopGate.mu.Lock()
		if s.stopGate.stopping || len(s.stopGate.active) != 0 {
			s.stopGate.mu.Unlock()
			return false
		}
		s.stopGate.stopping = true
		s.stopGate.mu.Unlock()
	}
	s.botEventMu.Lock()
	controller, _ := s.botMgr.(managedBotController)
	s.botEventMu.Unlock()
	if controller != nil {
		controller.SetManagedStopping(stopping)
	}
	if !stopping {
		// 先恢复分片启动能力，再接收下一次更新。
		s.stopGate.mu.Lock()
		s.stopGate.stopping = false
		s.stopGate.mu.Unlock()
	}
	return true
}

// ManagedStopEvidence 只读当前进程管理的分片和实际在途的任务。
// 返回值最后一项表示证据是否完整，缺少管理能力时不能把 Bot 视为空载。
func (s *Server) ManagedStopEvidence(ctx context.Context) ([]process.StopTargetEvidence, []process.StopTaskEvidence, bool) {
	g := &s.stopGate
	g.mu.Lock()
	tasks := make([]process.StopTaskEvidence, 0, len(g.active))
	for _, id := range slices.Sorted(maps.Keys(g.active)) {
		tasks = append(tasks, g.active[id])
	}
	g.mu.Unlock()

	s.botEventMu.Lock()
	manager := s.botMgr
	s.botEventMu.Unlock()
	if manager == nil {
		return nil, tasks, true
	}
	controller, ok := manager.(managedBotController)
	if !ok {
		return nil, tasks, false
	}
	shards, known := controller.ManagedStopSnapshot(ctx)
	return managedBotTargets(shards), tasks, known
}

func managedBotTargets(shards []bot.ManagedStopShard) []process.StopTargetEvidence {
	targets := make([]process.StopTargetEvidence, 0, len(shards))
	for _, shard := range shards {
		targets = append(targets, process.StopTargetEvidence{
			ID: fmt.Sprintf("bot-shard-%d", shard.Index), Name: fmt.Sprintf("Bot 分片 %d", shard.Index),
			Generation: shard.Generation, PID: shard.PID, Active: true, BotShards: 1, BotConnections: shard.Connections,
			BotSessions: slices.Clone(shard.Sessions),
		})
	}
	return targets
}

// StopManagedBots 在实例收尾之后重新核对所有分片，避免慢速保存期间发生的会话变化被忽略。
func (s *Server) StopManagedBots(ctx context.Context, expected []process.StopTargetEvidence) error {
	// 任务锁与事件锁不嵌套，各自只读准入位、在途计数或管理器指针。所有分片 RPC 在锁外。
	s.stopGate.mu.Lock()
	paused := s.stopGate.stopping && len(s.stopGate.active) == 0
	s.stopGate.mu.Unlock()
	s.botEventMu.Lock()
	controller, _ := s.botMgr.(managedBotController)
	s.botEventMu.Unlock()
	if !paused || controller == nil || len(expected) == 0 {
		return fmt.Errorf("Bot 停机准备已失效")
	}
	shards, known := controller.ManagedStopSnapshot(ctx)
	if !known || !reflect.DeepEqual(expected, managedBotTargets(shards)) {
		return fmt.Errorf("Bot 负载已变化")
	}
	for _, shard := range shards {
		if err := controller.StopManagedShard(ctx, shard); err != nil {
			return fmt.Errorf("Bot 分片 %d 停止未核实: %w", shard.Index, err)
		}
	}
	return ctx.Err()
}

func (g *managedStopGate) begin(method string, req any) (func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopping {
		return nil, status.Error(codes.FailedPrecondition, "Worker 正在准备停机，暂停接收新任务")
	}
	// 此订阅会触发惰性启动，暂停时拒绝新订阅。长连接本身不阻塞停机。
	if method == "StreamBotFleetEvents" {
		return func() {}, nil
	}
	g.next++
	key := g.next
	if g.active == nil {
		g.active = make(map[uint64]process.StopTaskEvidence)
	}
	kind := managedTaskKind(method)
	var id string
	switch r := req.(type) {
	case *workerpb.CreateWorldBackupRequest:
		id = r.GetRunId()
		// 世界恢复和世界备份共享同一个 RPC，判别规则与 CreateWorldBackup 一致。
		if strings.HasPrefix(id, "restore-") {
			kind = process.StopTaskRestore
		}
	case *workerpb.CreateBackupRequest:
		id = r.GetBackupUuid()
	case *workerpb.InstallJDKRequest:
		id = r.GetTaskId()
	case *workerpb.ApplyBotBatchRequest:
		id = r.GetBatchId()
	}
	if id == "" {
		id = fmt.Sprintf("%s-%d", method, key)
	}
	g.active[key] = process.StopTaskEvidence{
		ID: id, Kind: kind, Active: true, Stage: "执行 " + method,
		Recovery: "等待操作结束，核对结果后重新预检",
	}
	return func() {
		g.mu.Lock()
		delete(g.active, key)
		g.mu.Unlock()
	}, nil
}

// 已知只读查询和常驻事件流不参与停机。新增 RPC 默认参与，避免漏掉新写操作。
func managedTaskKind(method string) process.StopTaskKind {
	switch method {
	case "CreateBackup", "CreateWorldBackup":
		return process.StopTaskBackup
	case "RestoreBackup", "RestoreFromTrash", "LogRehydrate":
		return process.StopTaskRestore
	case "ImportServerDir", "CloneWorkDir", "LogMigratePartition", "LogImportArchives":
		return process.StopTaskMigration
	case "WriteFile", "WriteConfig", "UploadFile", "DownloadArchive", "DownloadFile",
		"DeleteFile", "RenameFile", "ChmodPath", "RemoveInstance", "DeployServerProbe", "DeployVelocityProbe":
		return process.StopTaskFileDeployment
	case "DownloadCore", "FetchBinary", "Store", "InstallForgeServer", "InstallJDK", "RemoveJDK",
		"PullImage", "RemoveImage", "UpgradeWorker", "ManageMcbot", "EvictArtifactCache", "ClearArtifactCache", "SetArtifactCacheCap":
		return process.StopTaskArtifactSwitch
	case "StartInstance", "RestartInstance", "CreateInstance", "CreateBot":
		return process.StopTaskStartup
	case "KillInstance", "StopInstance", "TerminateManagedProcess", "DisposeOrphanRuntime", "DeleteBot":
		return process.StopTaskShutdown
	case "AdoptForeignRuntime", "AdoptInPlaceRuntime", "ResyncInstances":
		return process.StopTaskTakeover
	case "StreamInstanceEvents", "StreamBotEvents", "StreamPluginEvents", "LogTail", "LogTailLive",
		"InspectManagedProcess", "PreflightStartInstance", "GetInstanceStatus", "ListInstances",
		"GetLogCapabilities", "LogSearch", "LogStats", "LogFields", "LogFacets", "LogStreams",
		"LogStreamFieldNames", "LogStreamFieldValues", "LogArchiveStatus", "LogRuntimeStatus", "LogCutoverReadiness",
		"ListFiles", "ReadFile", "HashFile", "CheckPathAccess", "ListArchiveEntries", "ReadArchiveEntry",
		"SearchFiles", "ListConfigFiles", "ReadConfig", "ValidateConfig", "GetNodeMetrics", "PullSelfLog",
		"GetInstanceMetrics", "GetInstanceResourceSnapshot", "GetInstanceEnv", "ListJDKs", "JDKCatalog",
		"ProbeJDK", "ScanRuntimes", "ProbeRuntime", "ListArtifactCache", "BrowseDir", "ListImages",
		"ListBots", "QueryServerState", "QueryBridgeStatus", "QueryBusinessStatus", "GetVersion", "CheckDocker",
		"InspectServerDir", "ProbeInstanceEvidence", "SampleGitOpsConfig":
		return ""
	default:
		return process.StopTaskOperation
	}
}

// ManagedRegistrar 在与消息大小守卫相同的注册边界拦截 Worker 和制品缓存服务。
// 复制描述符避免重连叠加拦截器，流仅包裹整个 handler，不干预底层分块收发。
func (s *Server) ManagedRegistrar(reg grpc.ServiceRegistrar) grpc.ServiceRegistrar {
	return &managedRegistrar{reg: reg, gate: &s.stopGate}
}

type managedRegistrar struct {
	reg  grpc.ServiceRegistrar
	gate *managedStopGate
}

func (r *managedRegistrar) RegisterService(desc *grpc.ServiceDesc, impl any) {
	wrapped := *desc
	wrapped.Methods = slices.Clone(desc.Methods)
	for i, m := range desc.Methods {
		// InstallJDK 自行登记，异步时需要把释放动作交给真正执行安装的协程。
		if managedTaskKind(m.MethodName) == "" || m.MethodName == "InstallJDK" {
			continue
		}
		wrapped.Methods[i].Handler = func(srv any, ctx context.Context, dec func(any) error, outer grpc.UnaryServerInterceptor) (any, error) {
			return m.Handler(srv, ctx, dec, func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
				run := func(ctx context.Context, req any) (any, error) {
					finish, err := r.gate.begin(m.MethodName, req)
					if err != nil {
						return nil, err
					}
					defer finish()
					return handler(ctx, req)
				}
				if outer != nil {
					return outer(ctx, req, info, run)
				}
				return run(ctx, req)
			})
		}
	}
	wrapped.Streams = slices.Clone(desc.Streams)
	for i, stream := range desc.Streams {
		if managedTaskKind(stream.StreamName) == "" {
			continue
		}
		wrapped.Streams[i].Handler = func(srv any, ss grpc.ServerStream) error {
			finish, err := r.gate.begin(stream.StreamName, nil)
			if err != nil {
				return err
			}
			defer finish()
			return stream.Handler(srv, ss)
		}
	}
	r.reg.RegisterService(&wrapped, impl)
}
