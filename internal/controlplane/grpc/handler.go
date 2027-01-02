package grpc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// nodeSecretHeader 心跳请求中携带 node_secret 的 gRPC metadata header 名。
// 与 internal/worker/heartbeat 中的常量保持一致。
const nodeSecretHeader = "node-secret"

// enrollTokenHeader 注册请求中携带 enrollment token 的 gRPC metadata header 名。
// 与 internal/worker/register 中的常量保持一致。token 经 metadata 传递、不改 proto。
const enrollTokenHeader = "enroll-token"

// nodeUUIDHeader 注册请求中携带本地持久化 node_uuid 的 gRPC metadata header 名。
// 与 internal/worker/register 中的常量保持一致。升级后的 Worker 重注册时经 metadata 出示
// node_uuid + node_secret 证明身份，CP 据此按 UUID（而非可重复的 name）匹配既有节点，
// 杜绝「另一台机器用同名注册覆写旧节点身份」的 BUG-A。uuid 经 metadata 传递、不改 proto。
const nodeUUIDHeader = "node-uuid"

// MetricIngester 把心跳负载里的节点/实例指标落库为时序样本。
// 在 grpc 包内以接口声明、由 service.MetricService 实现，避免 grpc→service 反向依赖
// （service 已 import grpc）；接口只引用中立的 workerpb，无循环。
type MetricIngester interface {
	IngestHeartbeat(req *workerpb.HeartbeatRequest) error
}

// TaskIngester 把心跳负载里的运行中任务快照汇聚落库 + 终态副作用。
// 同 MetricIngester 以接口声明、由 service.TaskService 实现，避免 grpc→service 反向依赖。
type TaskIngester interface {
	IngestSnapshots(nodeUUID string, snaps []*workerpb.TaskSnapshot) error
	// PendingCancelTaskIDsByNodeUUID 返回该节点「已请求取消且未终态」的任务 id，供心跳下发 cancel_task_ids。
	PendingCancelTaskIDsByNodeUUID(nodeUUID string) []string
}

// EnrollmentValidator 校验并消费 enrollment token。
// 在 grpc 包内以接口声明、由 service.EnrollTokenService 实现，避免 grpc→service 反向依赖。
// ConsumeForNewNode 仅当 token 当前有效（未消费/未吊销/未过期）时原子消费、返回 nil；
// 否则返回非 nil（注册据此拒绝新节点）。
type EnrollmentValidator interface {
	ConsumeForNewNode(plaintext, nodeUUID string) (presetNodeName string, err error)
	// ValidateOnly 只判断 token 当前是否有效，**不消费**（启动进度上报用）。
	//
	// 为什么必须有一个只读版本：启动进度上报发生在 Register **之前**，
	// 若那里就把 token 消费掉，紧接着的正式注册会因「token 已失效」被拒——
	// 观测功能把主流程弄坏，是最不可接受的失败方式。
	ValidateOnly(plaintext string) bool
}

// NodeProxyResolver 计算某节点的期望出站代理 + generation，供心跳响应下发。
// 同 MetricIngester 以接口声明、由 service.NodeProxyService 实现，避免 grpc→service 反向依赖。
// 返回 url/noProxy 为期望代理（url 空=期望直连），generation 为其哈希（Worker 据此判定是否重建）。
type NodeProxyResolver interface {
	EffectiveNodeProxyByUUID(nodeUUID string) (url, noProxy, generation string)
}

// DirectProbeTimeoutResolver 提供 MC 直探（SLP / Query）当前生效超时，供心跳响应下发。
// 同 MetricIngester 以接口声明、由 service.SettingsService 实现，避免 grpc→service 反向依赖。
// 返回 <=0 表示未配置（Worker 回退内置默认）。
type DirectProbeTimeoutResolver interface {
	DirectProbeTimeouts() (slp, query time.Duration)
}

// HealthPolicySnapshot 是一次实例健康巡检策略的只读快照，供心跳响应下发 Worker。
// 值 <=0 的周期/阈值表示未配置，Worker 侧归一取默认。
type HealthPolicySnapshot struct {
	Enabled                 bool
	ScanInterval            time.Duration
	ProbeKind               string
	SuspicionThreshold      int
	Action                  string
	CircuitBreakerThreshold int
	CircuitBreakerWindow    time.Duration
	// StartupWarmup 启动宽限期（复审项 2）；SelfHealMaxRestarts 假死自愈次数上限（复审项 7）。
	StartupWarmup       time.Duration
	SelfHealMaxRestarts int
}

// HealthPolicyResolver 提供实例健康巡检当前生效策略，供心跳响应下发。
// 同 MetricIngester 以接口声明、由 service.SettingsService 实现，避免 grpc→service 反向依赖。
type HealthPolicyResolver interface {
	HealthScanPolicy() HealthPolicySnapshot
}

// LogAcqPolicySnapshot 是某节点当前生效的日志采集配置的只读快照，供心跳响应下发。
//
// GzScanInterval <=0 表示未配置（关闭定时扫描）；PathOverrides 为空表示无覆盖。
type LogAcqPolicySnapshot struct {
	RulesEnabled    bool
	RealtimeTail    bool
	GzImportEnabled bool
	GzScanInterval  time.Duration
	// PathOverrides 是实例级路径覆盖：targetID（`inst:<id>`）→ 相对实例工作目录的路径
	// （安全约束：不接受绝对路径，也不接受折叠 .. 后逃出工作目录的路径）。
	PathOverrides map[string]string
}

// LogAcqPolicyResolver 提供某节点当前生效的日志采集配置，供心跳响应下发。
//
// 按 nodeUUID 解析以支持 Worker 级覆盖（两层语义：Worker 覆盖 > 平台默认）；
// 同 HealthPolicyResolver 以接口声明、由 service.SettingsService 实现，避免反向依赖。
type LogAcqPolicyResolver interface {
	LogAcqPolicy(nodeUUID string) LogAcqPolicySnapshot
}

// HealthAlertNotifier 在健康巡检上报熔断时投递站内信告警（T4「发站内信告警」）。
// 由 service 侧实现（组装站内信 + 收件人查询），以接口声明避免 grpc→service 反向依赖。
// 未注入则只落审计与日志（仍保证「不静默」）。
type HealthAlertNotifier interface {
	NotifyInstanceCircuitBroken(nodeUUID, instanceUUID, reason string)
}

// OrphanRuntimeIngester 心跳反向对账入口；由 service.OrphanRuntimeTracker 实现。
// 声明在 grpc 包避免 controlplane/grpc → service 循环依赖。
type OrphanRuntimeIngester interface {
	ObserveHeartbeat(nodeUUID string, reported []*workerpb.InstanceState)
}

// ControlPlaneHandler 接收 Worker 主动上报；反向调用走 Worker 端实现。
// 两端共享 WorkerService，由生成的默认实现处理本端不提供的方法。
type ControlPlaneHandler struct {
	workerpb.UnimplementedWorkerServiceServer
	db      *gorm.DB
	pool    *ClientPool
	metrics MetricIngester      // 时序指标入库（nil 时心跳不落时序）
	tasks   TaskIngester        // 任务进度入库（nil 时心跳不落任务）
	enroll  EnrollmentValidator // enrollment token 校验消费
	// devMode 开发模式（server.dev_mode）：仅此模式下未注入 enrollment 校验器时
	// 新节点注册退化为自助注册；生产（dev_mode=false）未注入即拒绝新节点（fail-closed）。
	devMode     bool
	proxy       NodeProxyResolver          // 节点期望代理解析（nil 时心跳响应不携带代理）
	directProbe DirectProbeTimeoutResolver // MC 直探超时解析（nil 时心跳响应不携带直探超时）
	// healthPolicy 实例健康巡检策略解析（nil 时心跳响应不携带巡检策略）。
	healthPolicy HealthPolicyResolver
	// logAcqPolicy 日志采集配置解析（nil 时心跳响应不携带该配置，）。
	logAcqPolicy LogAcqPolicyResolver
	// healthNotifier 健康熔断站内信告警投递（nil 时只落审计/日志，）。
	healthNotifier HealthAlertNotifier
	// healthAlerted 记录各实例最近一次已告警的熔断原因，避免每拍重复发信（按 nodeUUID+uuid 去重）。
	healthAlertedMu sync.Mutex
	healthAlerted   map[string]string
	wsTokenSecret   string                // CP↔Worker WS 令牌密钥（空时注册/心跳响应不携带）
	orphans         OrphanRuntimeIngester // 反向对账（nil 时不启用）
	// evidence 进程侧证据拉取客户端（nil 时 syncInstanceStates 退化为旧行为③）。
	evidence EvidenceProbeClient
	// orphanAudit 孤儿处置审计落库器（nil 时丢弃上报456）。
	orphanAudit OrphanAuditRecorder
	// resyncTrigger 心跳兜底触发的幂等重推节流入口（②）；nil 时不触发。
	resyncTrigger func(nodeUUID string)
	// resyncTriggerNow 注册成功等权威连接事件触发的即时重推入口；nil 时退化复用 resyncTrigger。
	resyncTriggerNow func(nodeUUID string)
	// reconcileGrace 记录「DB 运行态但清单缺失、进程侧证据未确认停机」的连续心跳拍数（③）。
	reconcileMu    sync.Mutex
	reconcileGrace map[string]int
	// reconcileDispatcher 派发一次证据对账任务（F10）；nil 时同步内联执行（保持既有语义，
	// 测试默认）。生产装配为「按节点单飞 + 异步」的派发器，把最长 8s 的证据拉取移出心跳应答关键路径。
	reconcileDispatcher func(nodeUUID string, task func())
}

// NewControlPlaneHandler 创建处理器。
func NewControlPlaneHandler(db *gorm.DB, pool *ClientPool) *ControlPlaneHandler {
	return &ControlPlaneHandler{db: db, pool: pool, reconcileGrace: make(map[string]int), healthAlerted: make(map[string]string)}
}

// SetResyncTrigger 注入实例规格重推的幂等入口（②）。
// 心跳兜底走该节流入口；未注入独立的重连处理器时，注册也沿用该入口。
func (h *ControlPlaneHandler) SetResyncTrigger(fn func(nodeUUID string)) {
	h.resyncTrigger = fn
}

// SetResyncTriggerNow 注入连接事件的即时重推入口，避免重连被冷却窗口吞掉。
func (h *ControlPlaneHandler) SetResyncTriggerNow(fn func(nodeUUID string)) {
	h.resyncTriggerNow = fn
}

// SetReconcileDispatcher 注入证据对账任务的派发器（F10）。
// 注入后，心跳里的「清单缺失实例 + 进程侧证据」对账在派发器上执行（生产为异步单飞、移出心跳应答
// 关键路径，避免最长 8s 的证据拉取阻塞心跳）；不注入则同步内联执行（保持既有语义）。
func (h *ControlPlaneHandler) SetReconcileDispatcher(fn func(nodeUUID string, task func())) {
	h.reconcileDispatcher = fn
}

// triggerResync 触发幂等重推（未注入/空节点则忽略）。
func (h *ControlPlaneHandler) triggerResync(nodeUUID string) {
	if h.resyncTrigger != nil && nodeUUID != "" {
		h.resyncTrigger(nodeUUID)
	}
}

// 新进程注册时旧进程的心跳冷却仍可能生效，不能据此推断新进程已经收到实例清单。
func (h *ControlPlaneHandler) triggerRegisteredResync(nodeUUID string) {
	if nodeUUID == "" {
		return
	}
	if h.resyncTriggerNow != nil {
		h.resyncTriggerNow(nodeUUID)
		return
	}
	h.triggerResync(nodeUUID)
}

// SetMetricIngester 注入时序指标入库器；不注入则心跳仅更新节点当前值不落时序。
func (h *ControlPlaneHandler) SetMetricIngester(m MetricIngester) {
	h.metrics = m
}

// SetTaskIngester 注入任务进度入库器；不注入则心跳不处理任务快照。
func (h *ControlPlaneHandler) SetTaskIngester(t TaskIngester) {
	h.tasks = t
}

// SetEnrollmentValidator 注入 enrollment token 校验器。
// 注入后：新节点（name 未命中）注册必须携带有效 enrollment token。
// 未注入时仅 dev_mode=true 允许退化（任何 name 可自助注册）；生产未注入 → 新节点注册被拒
// （fail-closed，避免装配漏注入静默变成开放注册）。
func (h *ControlPlaneHandler) SetEnrollmentValidator(v EnrollmentValidator) {
	h.enroll = v
}

// SetDevMode 注入开发模式开关（装配层取 server.dev_mode）。
// 只在「未注入 enrollment 校验器」的退化分支上有区分：dev 允许自助注册，生产拒绝。
func (h *ControlPlaneHandler) SetDevMode(devMode bool) {
	h.devMode = devMode
}

// SetNodeProxyResolver 注入节点期望代理解析器。
// 注入后每次心跳响应携带该节点期望代理（url/no_proxy/generation），Worker 据 generation
// 变化运行时重建出站 client；不注入则心跳响应不带代理（退化为 Worker 仅用本地 yaml/env，向后兼容）。
func (h *ControlPlaneHandler) SetNodeProxyResolver(r NodeProxyResolver) {
	h.proxy = r
}

// SetDirectProbeTimeoutResolver 注入 MC 直探超时解析器。
// 注入后每次心跳响应携带直探超时毫秒值，Worker 据此配置采集编排链（无需重启 Worker）；
// 不注入则心跳响应不带该字段（0），Worker 回退内置默认 3s（向后兼容）。
func (h *ControlPlaneHandler) SetDirectProbeTimeoutResolver(r DirectProbeTimeoutResolver) {
	h.directProbe = r
}

// SetHealthPolicyResolver 注入实例健康巡检策略解析器。
// 注入后每次心跳响应携带巡检策略（enabled/interval/probe_kind/阈值/动作），Worker 据此配置
// 巡检器（无需重启 Worker）；不注入则心跳响应不带该字段，Worker 回退本地 worker.yml。
func (h *ControlPlaneHandler) SetHealthPolicyResolver(r HealthPolicyResolver) {
	h.healthPolicy = r
}

// SetLogAcqPolicyResolver 注入日志采集配置解析器。
// 注入后每次心跳响应携带该节点生效的采集配置（规则开关/gz/实时采集/路径覆盖），
// Worker 比对生效值变化才热应用（无需重启）；不注入则心跳响应不带该字段，
// Worker 回退本地 worker.yml（向后兼容）。
func (h *ControlPlaneHandler) SetLogAcqPolicyResolver(r LogAcqPolicyResolver) {
	h.logAcqPolicy = r
}

// SetHealthAlertNotifier 注入健康熔断站内信告警投递器；不注入则只落审计/日志。
func (h *ControlPlaneHandler) SetHealthAlertNotifier(n HealthAlertNotifier) {
	h.healthNotifier = n
}

// SetOrphanRuntimeIngester 注入实例反向对账跟踪器。
// 注入后每拍心跳在正向对账之后观察 Worker 在管清单；不注入则反向对账关闭（向后兼容/测试默认）。
func (h *ControlPlaneHandler) SetOrphanRuntimeIngester(o OrphanRuntimeIngester) {
	h.orphans = o
}

// SetWSTokenSecret 注入 CP↔Worker WS 令牌密钥。
// 注入后注册响应（首注册/重注册）与每拍心跳响应均携带该密钥，Worker 持久化并热应用到
// 终端/插件桥校验；不注入（零值）则响应不携带，Worker 回退本地 jwt_secret（向后兼容）。
func (h *ControlPlaneHandler) SetWSTokenSecret(s string) {
	h.wsTokenSecret = s
}

// Register 处理 Worker Node 注册。
//
// 已有节点重注册必须同时出示 node-uuid 与 node-secret；Host 和名称不是身份凭据。
// 新节点首次注册不携带身份，但必须凭有效 enrollment token 准入。
func (h *ControlPlaneHandler) Register(ctx context.Context, req *workerpb.RegisterRequest) (*workerpb.RegisterResponse, error) {
	claimedUUID := nodeUUIDFromContext(ctx)
	claimedSecret := nodeSecretFromContext(ctx)
	if (claimedUUID == "") != (claimedSecret == "") {
		return nil, status.Error(codes.Unauthenticated, "节点身份必须同时携带 node_uuid 和 node_secret")
	}
	if claimedUUID != "" {
		var node model.Node
		err := h.db.Where("uuid = ?", claimedUUID).First(&node).Error
		if err == nil {
			// 命中既有节点：必须 secret 匹配方可重注册（防伪造 uuid 冒认身份）。
			if node.Secret != claimedSecret {
				slog.Warn("节点注册被拒：node_secret 与 UUID 不匹配", "name", req.Name, "uuid", claimedUUID)
				return nil, status.Errorf(codes.PermissionDenied, "节点身份校验失败（node_secret 不匹配）")
			}
			return h.reregisterExisting(&node, req, "uuid")
		}
		if err == gorm.ErrRecordNotFound {
			return nil, status.Errorf(codes.NotFound, "节点 %s 不存在", claimedUUID)
		}
		if err != nil {
			return nil, err
		}
	}

	// 不带身份的请求只能是首次注册；同名既有节点一律拒绝，禁止 Host 伪身份重注册。
	var existing model.Node
	err := h.db.Where("name = ?", req.Name).First(&existing).Error
	switch {
	case err == nil:
		slog.Warn("节点注册被拒：既有节点缺少 UUID 身份", "name", req.Name, "uuid", existing.UUID)
		return nil, status.Error(codes.Unauthenticated, "既有节点重注册必须携带 node_uuid 和 node_secret")
	case err == gorm.ErrRecordNotFound:
		// 名字未占用：作为全新节点首注册。
		return h.createNewNode(ctx, req)
	default:
		return nil, err
	}
}

// reregisterExisting 对已确认身份的既有节点重注册：更新节点展示与资源信息，返回既有 UUID/secret。
func (h *ControlPlaneHandler) reregisterExisting(node *model.Node, req *workerpb.RegisterRequest, matchBy string) (*workerpb.RegisterResponse, error) {
	updates := map[string]interface{}{
		"host":           req.Host,
		"grpc_port":      0,
		"ws_port":        req.WsPort,
		"status":         model.NodeStatusOnline,
		"os":             req.Os,
		"arch":           req.Arch,
		"cpu_cores":      req.CpuCores,
		"memory_mb":      req.MemoryMb,
		"disk_total_mb":  req.DiskTotalMb,
		"last_heartbeat": time.Now(),
		// Registration does not contain a collector sample. Do not reuse the previous process's report.
		"log_ingest_healthy": false,
	}
	// 允许改名（UUID 锚定身份，name 降为可变标签，受唯一约束）；但**空名上报不清空既有名**——
	// worker 仅设 JIANMANAGER_NAME（identity.NodeName 为空）时每次重启会上报空名，否则会把好名字抹成空。
	if req.Name != "" {
		updates["name"] = req.Name
	}
	if err := h.db.Model(node).Updates(updates).Error; err != nil {
		slog.Error("更新节点失败", "name", req.Name, "error", err)
		return nil, err
	}
	slog.Info("节点已重新注册", "name", req.Name, "uuid", node.UUID, "matchBy", matchBy)

	// 重新注册对应一个可能清空了本地实例清单的新进程。
	h.triggerRegisteredResync(node.UUID)

	// 把首装期「按名字」记录的启动进度行归并到真实 UUID。
	// 必须做，否则面板会同时看到「按名字的启动中」与「该 UUID 已在线」两条，比没有进度更误导。
	RekeyStartupProgress(h.db, node.Name, node.UUID)

	// WS 令牌密钥随重注册下发：存量节点升级/重启即拿到密钥，无需人工同步。
	return &workerpb.RegisterResponse{NodeUuid: node.UUID, NodeSecret: node.Secret, WsTokenSecret: h.wsTokenSecret}, nil
}

// createNewNode 创建全新节点：凭有效 enrollment token 准入，
// 换发全新 UUID/secret。
//
// 未注入 enrollment 校验器时：仅 dev_mode=true 允许退化为自助注册（本地开发零配置）；
// 生产（dev_mode=false）一律拒绝——装配漏注入不得静默变成开放注册（fail-closed）。
func (h *ControlPlaneHandler) createNewNode(ctx context.Context, req *workerpb.RegisterRequest) (*workerpb.RegisterResponse, error) {
	newUUID := uuid.New().String()
	name := req.Name
	if h.enroll == nil && !h.devMode {
		slog.Error("新节点注册被拒：未注入 enrollment 校验器且非开发模式（fail-closed）", "name", req.Name)
		return nil, status.Error(codes.PermissionDenied,
			"新节点注册需要有效的 enrollment token（服务端未启用节点准入校验，请在面板「添加节点」重新生成）")
	}
	if h.enroll != nil {
		enrollToken := enrollTokenFromContext(ctx)
		presetName, cerr := h.enroll.ConsumeForNewNode(enrollToken, newUUID)
		if cerr != nil {
			slog.Warn("新节点注册被拒：enrollment token 无效", "name", req.Name)
			return nil, status.Errorf(codes.PermissionDenied,
				"新节点注册需要有效的 enrollment token（请在面板「添加节点」重新生成）")
		}
		// worker 未上报名（仅设 JIANMANAGER_NAME、未经 setup --name/JIANMANAGER_NODE_NAME 上报）时，
		// 采用 token 上「添加节点」预设的名，避免空名节点导致一键搭建「选择节点」按名过滤取不到。
		if name == "" {
			name = presetName
		}
	}

	now := time.Now()
	node := model.Node{
		UUID:          newUUID,
		Name:          name,
		Host:          req.Host,
		GRPCPort:      0,
		WSPort:        int(req.WsPort),
		Secret:        uuid.New().String(),
		Status:        model.NodeStatusOnline,
		OS:            req.Os,
		Arch:          req.Arch,
		CPUCores:      int(req.CpuCores),
		MemoryMB:      req.MemoryMb,
		DiskTotalMB:   req.DiskTotalMb,
		LastHeartbeat: &now,
	}
	if err := h.db.Create(&node).Error; err != nil {
		slog.Error("创建节点失败", "name", req.Name, "error", err)
		return nil, err
	}
	slog.Info("新节点已注册", "name", req.Name, "uuid", node.UUID)

	// 首装期的进度行按名字占位，注册成功后归并到真实 UUID 并清掉
	//（节点已可服务，进度不再有意义；不清理会让面板一直显示「启动中」）。
	RekeyStartupProgress(h.db, node.Name, node.UUID)
	MarkStartupProgressDone(h.db, node.UUID)

	// 首次注册与重连采用同一入口，空实例清单不会产生写入。
	h.triggerRegisteredResync(node.UUID)

	// WS 令牌密钥随首注册下发：一键安装的新节点开箱终端/插件桥可用。
	return &workerpb.RegisterResponse{NodeUuid: node.UUID, NodeSecret: node.Secret, WsTokenSecret: h.wsTokenSecret}, nil
}

// enrollTokenFromContext 从 gRPC metadata 取 enrollment token 明文；缺失返回空串。
func enrollTokenFromContext(ctx context.Context) string {
	return metadataValue(ctx, enrollTokenHeader)
}

// nodeUUIDFromContext 从 gRPC metadata 取 Worker 出示的 node_uuid；缺失返回空串。
func nodeUUIDFromContext(ctx context.Context) string {
	return metadataValue(ctx, nodeUUIDHeader)
}

// nodeSecretFromContext 从 gRPC metadata 取 Worker 出示的 node_secret；缺失返回空串。
func nodeSecretFromContext(ctx context.Context) string {
	return metadataValue(ctx, nodeSecretHeader)
}

// metadataValue 从入站 gRPC metadata 取首个指定 header 值；无 metadata 或无该 header 返回空串。
func metadataValue(ctx context.Context, header string) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	if vals := md.Get(header); len(vals) > 0 {
		return vals[0]
	}
	return ""
}

// Heartbeat 处理 Worker Node 心跳（双向流）。
func (h *ControlPlaneHandler) Heartbeat(stream workerpb.WorkerService_HeartbeatServer) error {
	// 节点身份由 StreamNodeAuthInterceptor 统一校验并写入上下文（本 RPC 不在豁免表内）。
	//
	// legacy 心跳（改造前的 Worker：metadata 只带 node-secret、node-uuid 在首条消息体里）
	// 在拦截器阶段无法核对 UUID，会被放行到本 handler，由下面的 legacy 分支按
	// 「首条消息的 node-uuid + metadata 的 node-secret」校验（与改造前语义一致）。
	ident, hasIdent := NodeIdentityFromContext(stream.Context())
	legacySecret := ""
	if !hasIdent {
		legacySecret = nodeSecretFromContext(stream.Context())
		if legacySecret == "" {
			return status.Error(codes.Unauthenticated, "心跳缺少节点身份")
		}
	}

	// 已认证流内的载荷必须始终属于同一节点：防止同一已认证流冒用其他节点。
	var lastNodeUUID string
	for {
		req, err := stream.Recv()
		if err != nil {
			// Worker 每拍心跳「发一拍→收响应→cancel 流」属正常收尾（每 worker 每 30s 一次），
			// 按 WARN 刷屏会淹没真异常（真机 2 小时 484 条）：Canceled/EOF 降 Debug，
			// 其余（网络中断/协议错）保留 WARN 并带节点标识。
			if err == io.EOF || status.Code(err) == codes.Canceled {
				slog.Debug("心跳流正常收尾", "nodeUUID", lastNodeUUID)
			} else {
				slog.Warn("心跳流异常断开", "nodeUUID", lastNodeUUID, "error", err)
			}
			return err
		}
		lastNodeUUID = req.NodeUuid

		if !hasIdent {
			// legacy 路径：首条消息的 node-uuid + metadata 的 node-secret 核对一次，
			// 之后整条流绑定到该 UUID（与改造前一致）。
			if ident == nil {
				id, verr := verifyNodeCreds(h.db, req.NodeUuid, legacySecret)
				if verr != nil {
					slog.Warn("心跳鉴权失败（legacy）", "nodeUUID", req.NodeUuid, "error", verr)
					return verr
				}
				ident = id
			} else if req.NodeUuid != ident.UUID {
				return status.Error(codes.PermissionDenied, "心跳流节点身份不一致")
			}
		} else if req.NodeUuid != ident.UUID {
			slog.Warn("心跳鉴权失败：流内节点 UUID 与已认证身份不一致",
				"expectedNodeUUID", ident.UUID, "nodeUUID", req.NodeUuid)
			return status.Error(codes.PermissionDenied, "心跳流节点身份不一致")
		}

		// 更新节点指标和心跳时间
		updates := map[string]interface{}{
			"log_ingest_healthy": req.LogIngestHealthy,
			"memory_usage":       req.MemoryUsage,
			"disk_usage":         req.DiskUsage,
			"memory_used_mb":     req.MemoryUsedMb,
			"disk_used_mb":       req.DiskUsedMb,
			"network_bytes_sent": req.NetworkBytesSent,
			"network_bytes_recv": req.NetworkBytesRecv,
			"load_avg1":          req.LoadAvg1,
			"last_heartbeat":     time.Now(),
			"status":             model.NodeStatusOnline,
		}
		// CPU 构成表明当前窗口有效，允许真实空闲值 0；旧 Worker 兼容正数标量。
		// 无效窗口全为零时保留已有当前值，不把缺测覆盖成空闲；时序入口另写 NULL 断点。
		if req.CpuUsage > 0 || req.CpuUser > 0 || req.CpuNice > 0 || req.CpuSystem > 0 ||
			req.CpuIdle > 0 || req.CpuIrq > 0 || req.CpuSoftirq > 0 || req.CpuSteal > 0 || req.Iowait > 0 {
			updates["cpu_usage"] = req.CpuUsage
		}
		// 主机级标量列。只在**上报了**才写（用指针区分「未上报」与「读数为 0」）。
		//
		// 为什么必须区分：老 Worker 不报这些字段，若无条件写零值，
		// 面板会把「不知道负载」显示成「负载 0」——前者要升级 Worker，后者意味着机器空闲，
		// 运维动作完全不同。
		if req.LoadAvg5 != 0 || req.LoadAvg15 != 0 {
			updates["load_avg5"] = req.LoadAvg5
			updates["load_avg15"] = req.LoadAvg15
		}
		if req.ProcsTotal > 0 {
			updates["procs_running"] = req.ProcsRunning
			updates["procs_total"] = req.ProcsTotal
		}
		// CPU 构成同理：全为 0 视为未上报（真实读数不可能七个分量全为 0，
		// 因为 idle 分量必然占大头）。
		if req.CpuUser != 0 || req.CpuIdle != 0 || req.CpuSystem != 0 {
			updates["cpu_user"] = req.CpuUser
			updates["cpu_nice"] = req.CpuNice
			updates["cpu_system"] = req.CpuSystem
			updates["cpu_idle"] = req.CpuIdle
			updates["cpu_irq"] = req.CpuIrq
			updates["cpu_soft_irq"] = req.CpuSoftirq
			updates["cpu_steal"] = req.CpuSteal
		}
		for key, value := range managedRuntimeUpdates(req.ManagedRuntime) {
			updates[key] = value
		}

		if err := h.db.Model(&model.Node{}).Where("uuid = ?", req.NodeUuid).Updates(updates).Error; err != nil {
			slog.Warn("更新心跳数据失败", "nodeUUID", req.NodeUuid, "error", err)
		}

		// 多值维度（分挂载点 / 整机 top-N）落独立快照表。
		//
		// 不进 nodes 表：它们是「一台机器 N 条」，宽表表达不了（见 model 注释）。
		// 失败只告警不阻断心跳——观测数据不该让存活判定失败。
		if err := h.upsertHostSnapshots(req); err != nil {
			slog.Warn("写入主机级观测快照失败", "nodeUUID", req.NodeUuid, "error", err)
		}

		// 归属过滤（隔离边界）：认证只证明「这条流属于本节点」，不证明载荷里每个实例都属于本节点。
		// 不加这一层，一个持有合法凭据的节点可以上报别的节点的实例 UUID，改写其状态/健康原因
		// 并向其历史曲线注入本机数据（实例状态 UPDATE 仅按 uuid）。这里以库中的
		// instances.node_id 为准，剔除不属于本节点的实例载荷，并记一条告警（不静默）。
		//
		// ownerChecked=false 表示归属校验本身失败：此时**整拍跳实例相关处理**，而不是当成
		// 「Worker 上报空清单」——后者会让正向对账把本节点所有运行实例置为 STOPPED。
		// 节点自身指标（上面的 nodes 表更新与主机快照）不受影响。
		req, ownerChecked := h.filterForeignInstances(req)
		if ownerChecked {
			// 同步实例状态并对账（即使 Worker 上报空也要对账：
			// Worker 重启未恢复某实例时，DB 会永远卡在 RUNNING 致所有生命周期操作 422）。
			h.syncInstanceStates(req.NodeUuid, req.Instances)

			// 运行态漂移：消费 Worker 上报的「实例工作目录下有外来活进程」，写/清 instances.runtime_drift_*。
			// 与反向对账（无主运行时）方向不同：此处只针对**已存在实例**记录观测，命中 0 行忽略。
			h.applyRuntimeDrift(req.Instances)

			// 实例工作目录占用：组配额存储口径的真实来源，落 instances.work_dir_bytes_*。
			// 同样只记观测、不阻断心跳——配额数据不该让存活判定失败。
			h.applyWorkDirUsages(req.WorkDirUsages)

			// 反向对账：Worker 有、CP 无记录的无主运行时跟踪/宽限/自动处置。
			// 在正向对账之后执行；不改写正向语义。nil 注入=关闭。
			if h.orphans != nil {
				h.orphans.ObserveHeartbeat(req.NodeUuid, req.Instances)
			}
		} else {
			slog.Warn("心跳实例归属校验失败，本拍跳过实例状态与对账", "nodeUUID", req.NodeUuid)
		}

		// ②：心跳作为重推的自然兜底触发源（低频；由 ResyncDeduper 按节点节流吸收）。
		h.triggerResync(req.NodeUuid)

		// 心跳负载落库为时序样本（节点指标 + 每实例 ServerProbe 快照）。
		// 失败不影响心跳本身（节点当前值已更新），仅记录告警。
		if h.metrics != nil {
			if err := h.metrics.IngestHeartbeat(req); err != nil {
				slog.Warn("时序指标入库失败", "nodeUUID", req.NodeUuid, "error", err)
			}
		}

		// 心跳负载里的运行中任务快照汇聚落库 + 终态副作用（落 NodeJDK / 发站内信）。
		// 失败不影响心跳本身，仅记录告警。
		if h.tasks != nil && len(req.Tasks) > 0 {
			if err := h.tasks.IngestSnapshots(req.NodeUuid, req.Tasks); err != nil {
				slog.Warn("任务进度入库失败", "nodeUUID", req.NodeUuid, "error", err)
			}
		}

		// 返回响应；携带该节点期望出站代理供 Worker 运行时应用。
		// generation 变化时 Worker 才重建出站 client（避免每拍重建）；重连/重启天然由后续心跳重发。
		resp := &workerpb.HeartbeatResponse{Timestamp: time.Now().Unix()}
		// WS 令牌密钥每拍携带：Worker 比对变化才热应用 + 持久化，
		// 仅能到达本处的流已完成 node_secret 鉴权，密钥可以安全下发。
		resp.WsTokenSecret = h.wsTokenSecret
		if h.proxy != nil {
			resp.ProxyUrl, resp.ProxyNoProxy, resp.ProxyGeneration = h.proxy.EffectiveNodeProxyByUUID(req.NodeUuid)
		}
		// 携带 MC 直探（SLP / Query）超时：取自平台设置 direct_probe.*，Worker 存内存
		// 并填入采集编排链，使超时真可配且无需重启 Worker。每次心跳重发，幂等。
		if h.directProbe != nil {
			slp, query := h.directProbe.DirectProbeTimeouts()
			resp.DirectProbeSlpTimeoutMs = int32(slp / time.Millisecond)
			resp.DirectProbeQueryTimeoutMs = int32(query / time.Millisecond)
		}
		// 携带实例健康巡检策略：取自平台设置 health.*，Worker 存内存并写入巡检器生效值。
		// enabled 用 optional（非 nil）表达「本 CP 已下发策略」，每次心跳重发、幂等。
		if h.healthPolicy != nil {
			p := h.healthPolicy.HealthScanPolicy()
			enabled := p.Enabled
			resp.HealthScanEnabled = &enabled
			resp.HealthScanIntervalMs = int32(p.ScanInterval / time.Millisecond)
			resp.HealthProbeKind = p.ProbeKind
			resp.HealthSuspicionThreshold = int32(p.SuspicionThreshold)
			resp.HealthAction = p.Action
			resp.HealthCircuitBreakerThreshold = int32(p.CircuitBreakerThreshold)
			resp.HealthCircuitBreakerWindowMs = int32(p.CircuitBreakerWindow / time.Millisecond)
			resp.HealthStartupWarmupMs = int32(p.StartupWarmup / time.Millisecond)
			resp.HealthSelfHealMaxRestarts = int32(p.SelfHealMaxRestarts)
		}
		// 携带该节点生效的日志采集配置：按 nodeUUID 解析以支持 Worker 级覆盖
		// （两层语义：Worker 覆盖 > 平台默认）。present 用 optional（非 nil）表达
		// 「本 CP 已下发配置」，每次心跳重发、幂等；Worker 比对生效值变化才热应用。
		if h.logAcqPolicy != nil {
			p := h.logAcqPolicy.LogAcqPolicy(req.NodeUuid)
			present := true
			resp.LogAcqPresent = &present
			resp.LogAcqRulesEnabled = p.RulesEnabled
			resp.LogAcqRealtimeTail = p.RealtimeTail
			resp.LogAcqGzImportEnabled = p.GzImportEnabled
			resp.LogAcqGzScanIntervalMs = int32(p.GzScanInterval / time.Millisecond)
			// 路径覆盖序列化为 JSON 文本（proto 侧是 string，见 proto 注释）。
			if len(p.PathOverrides) > 0 {
				if b, err := json.Marshal(p.PathOverrides); err == nil {
					resp.LogAcqPathOverridesJson = string(b)
				}
			}
		}
		// 携带该节点「已请求取消」的任务 id，Worker 据此真中断对应运行中任务。
		if h.tasks != nil {
			resp.CancelTaskIds = h.tasks.PendingCancelTaskIDsByNodeUUID(req.NodeUuid)
		}
		if err := stream.Send(resp); err != nil {
			return err
		}
	}
}

func managedRuntimeUpdates(snapshot *workerpb.ManagedRuntimeSnapshot) map[string]interface{} {
	updates := map[string]interface{}{
		"managed_runtime_observed_at":     nil,
		"worker_process_rss_bytes":        nil,
		"worker_process_cpu_pct":          nil,
		"bot_worker_rss_bytes":            nil,
		"bot_worker_cpu_pct":              nil,
		"bot_active_count":                nil,
		"bot_connecting_count":            nil,
		"bot_event_loop_p95_ms":           nil,
		"bot_capacity_max":                nil,
		"bot_capacity_unavailable_reason": "Worker 未上报受管运行时快照",
		"bot_available":                   false,
		"bot_unavailable_reason":          "Worker 未上报受管运行时快照",
	}
	if snapshot == nil {
		return updates
	}
	if snapshot.ObservedAtUnixMs > 0 {
		observedAt := time.UnixMilli(snapshot.ObservedAtUnixMs).UTC()
		updates["managed_runtime_observed_at"] = &observedAt
	}
	updates["worker_process_rss_bytes"] = snapshot.WorkerProcessRssBytes
	updates["worker_process_cpu_pct"] = snapshot.WorkerProcessCpuPct
	updates["bot_capacity_unavailable_reason"] = truncateRuntimeReason(snapshot.BotCapacityUnavailableReason)
	updates["bot_available"] = snapshot.BotAvailable
	if snapshot.BotAvailable {
		updates["bot_worker_rss_bytes"] = snapshot.BotWorkerRssBytes
		updates["bot_worker_cpu_pct"] = snapshot.BotWorkerCpuPct
		updates["bot_active_count"] = snapshot.BotActiveCount
		updates["bot_connecting_count"] = snapshot.BotConnectingCount
		updates["bot_event_loop_p95_ms"] = snapshot.BotEventLoopP95Ms
		updates["bot_capacity_max"] = snapshot.BotCapacityMax
		updates["bot_unavailable_reason"] = ""
		if updates["bot_capacity_max"] == nil && updates["bot_capacity_unavailable_reason"] == "" {
			updates["bot_capacity_unavailable_reason"] = "Bot Worker 未报告有效容量"
		}
		return updates
	}
	updates["bot_unavailable_reason"] = truncateRuntimeReason(snapshot.BotUnavailableReason)
	if updates["bot_unavailable_reason"] == "" {
		updates["bot_unavailable_reason"] = "Bot Worker 不可用"
	}
	if updates["bot_capacity_unavailable_reason"] == "" {
		updates["bot_capacity_unavailable_reason"] = updates["bot_unavailable_reason"]
	}
	return updates
}

func truncateRuntimeReason(reason string) string {
	const maxBytes = 256
	if len(reason) <= maxBytes {
		return reason
	}
	return reason[:maxBytes]
}

// StartOfflineDetector 启动离线检测器。
// 超过 90s 未收到心跳的节点标记为离线。
func StartOfflineDetector(db *gorm.DB) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()

		for range ticker.C {
			threshold := time.Now().Add(-90 * time.Second)
			result := db.Model(&model.Node{}).
				Where("status = ? AND last_heartbeat < ?", model.NodeStatusOnline, threshold).
				Update("status", model.NodeStatusOffline)

			if result.RowsAffected > 0 {
				slog.Info("节点已标记为离线", "count", result.RowsAffected)
			}
		}
	}()

	slog.Info("离线检测器已启动", "threshold", "90s")
}

// filterForeignInstances 校验心跳实例载荷的节点归属。
// Instances 还承担孤儿运行时对账：库中未知的 UUID 可保留为状态观察，
// 但正式的指标、进程快照与工作目录用量只接受已登记且属于本节点的实例。
// 查询失败时清空实例载荷并返回 ownerChecked=false；调用方跳过状态同步与对账，
// 不能把校验失败当作 Worker 主动上报空清单，否则会误停本节点的运行实例。
// 节点自身指标与心跳响应不受影响。
func (h *ControlPlaneHandler) filterForeignInstances(req *workerpb.HeartbeatRequest) (*workerpb.HeartbeatRequest, bool) {
	if req == nil {
		return req, true
	}
	hasInstances := len(req.Instances) > 0
	hasMetrics := len(req.InstanceMetrics) > 0
	hasWorkDir := len(req.WorkDirUsages) > 0
	hasProcess := len(req.ProcessMetrics) > 0
	if !hasInstances && !hasMetrics && !hasWorkDir && !hasProcess {
		return req, true
	}

	uuids := make([]string, 0, len(req.Instances)+len(req.InstanceMetrics)+len(req.WorkDirUsages)+len(req.ProcessMetrics))
	seen := map[string]struct{}{}
	add := func(uuid string) {
		if uuid == "" {
			return
		}
		if _, ok := seen[uuid]; ok {
			return
		}
		seen[uuid] = struct{}{}
		uuids = append(uuids, uuid)
	}
	for _, s := range req.Instances {
		if s != nil {
			add(s.InstanceUuid)
		}
	}
	for _, im := range req.InstanceMetrics {
		if im != nil {
			add(im.InstanceUuid)
		}
	}
	for _, w := range req.WorkDirUsages {
		if w != nil {
			add(w.InstanceUuid)
		}
	}
	for _, pm := range req.ProcessMetrics {
		if pm != nil {
			add(pm.InstanceUuid)
		}
	}

	// 同一次查询生成正式载荷的允许集合与状态观察的排除集合。
	// 未知 UUID 只可进入 Instances，不能由孤儿对账的例外流入正式指标。
	owned := map[string]struct{}{}
	foreign := map[string]struct{}{}
	if len(uuids) > 0 {
		var node model.Node
		if err := h.db.Select("id").Where("uuid = ?", req.NodeUuid).First(&node).Error; err != nil {
			slog.Warn("心跳实例归属校验失败：节点不存在，跳过本拍实例处理", "nodeUUID", req.NodeUuid, "error", err)
			return stripInstancePayload(req), false
		}
		var rows []struct {
			UUID   string
			NodeID uint
		}
		if err := h.db.Model(&model.Instance{}).Select("uuid", "node_id").
			Where("uuid IN ?", uuids).Scan(&rows).Error; err != nil {
			slog.Warn("心跳实例归属校验失败，跳过本拍实例处理", "nodeUUID", req.NodeUuid, "error", err)
			return stripInstancePayload(req), false
		}
		for _, r := range rows {
			if r.NodeID == node.ID {
				owned[r.UUID] = struct{}{}
			} else {
				foreign[r.UUID] = struct{}{}
			}
		}
	}

	// 仅状态观察允许未知实例；其他三种正式载荷必须命中 owned。
	filtered := 0
	keep := func(uuid string, allowUnknown bool) bool {
		if uuid == "" {
			return false
		}
		if _, ok := owned[uuid]; ok {
			return true
		}
		if _, bad := foreign[uuid]; allowUnknown && !bad {
			return true
		}
		filtered++
		return false
	}

	if hasInstances {
		out := req.Instances[:0]
		for _, s := range req.Instances {
			if s != nil && keep(s.InstanceUuid, true) {
				out = append(out, s)
			}
		}
		req.Instances = out
	}
	if hasMetrics {
		out := req.InstanceMetrics[:0]
		for _, im := range req.InstanceMetrics {
			if im != nil && keep(im.InstanceUuid, false) {
				out = append(out, im)
			}
		}
		req.InstanceMetrics = out
	}
	if hasWorkDir {
		out := req.WorkDirUsages[:0]
		for _, w := range req.WorkDirUsages {
			if w != nil && keep(w.InstanceUuid, false) {
				out = append(out, w)
			}
		}
		req.WorkDirUsages = out
	}
	if hasProcess {
		out := req.ProcessMetrics[:0]
		for _, pm := range req.ProcessMetrics {
			if pm != nil && keep(pm.InstanceUuid, false) {
				out = append(out, pm)
			}
		}
		req.ProcessMetrics = out
	}
	if filtered > 0 {
		slog.Warn("心跳实例载荷未通过登记或节点归属校验，已丢弃", "nodeUUID", req.NodeUuid, "filtered", filtered)
	}
	return req, true
}

// stripInstancePayload 把请求的实例载荷就地清空（用于归属校验失败时的 fail-closed）。
//
// 不复用 proto 结构体（`clone := *req`）：proto 消息内含 sync.Mutex，拷贝会触发 vet，
// 也可能在并发场景下复制锁状态。就地清空等价且安全。
func stripInstancePayload(req *workerpb.HeartbeatRequest) *workerpb.HeartbeatRequest {
	if req == nil {
		return nil
	}
	req.Instances = nil
	req.InstanceMetrics = nil
	req.WorkDirUsages = nil
	req.ProcessMetrics = nil
	return req
}

// syncInstanceStates 从心跳数据同步实例状态到数据库。
func (h *ControlPlaneHandler) syncInstanceStates(nodeUUID string, states []*workerpb.InstanceState) {
	emptyReason := ""
	reported := make([]string, 0, len(states))
	for _, s := range states {
		reported = append(reported, s.InstanceUuid)
	}
	// 每批只读一次。复核无结论时沿用最后确认时间，回写须仍属同一节点、同一操作。
	previous := make(map[string]*model.Instance, len(states))
	if len(reported) > 0 {
		var rows []model.Instance
		if err := h.db.Select("uuid", "node_id", "status", "updated_at", "lifecycle_revision", "lifecycle").
			Where("node_id = (?)", h.db.Model(&model.Node{}).Select("id").Where("uuid = ?", nodeUUID)).
			Where("uuid IN ?", reported).Find(&rows).Error; err != nil {
			slog.Warn("读取心跳前生命周期状态失败", "error", err)
			return
		}
		for i := range rows {
			previous[rows[i].UUID] = &rows[i]
		}
	}
	// 节点先采集状态，再采集探针和进程指标。一拍心跳可能跨过整次启停。
	// 只有已完成操作与心跳的运行/停止结论相反时，才通过现有反向隧道
	// 校对当前清单。整批至多查询一次，不逐实例拉取进程证据。
	live := sync.OnceValue(func() map[string]string {
		return h.liveInstanceStates(nodeUUID)
	})
	for _, s := range states {
		before := previous[s.InstanceUuid]
		if before == nil {
			continue
		}
		status := model.InstanceStatus(s.State)
		// 面板在派发前已写入过渡态、递增操作序号。较慢的心跳可能在启动或
		// 停止期间采样，却晚于最终回执到达，不能再为已结束的操作开启等待期。
		// 保留旧数据的首次对账、崩溃后自动重启，以及所有后续终态上报。
		if before.LifecycleRevision > 0 &&
			(before.Status == model.InstanceStatusRunning || before.Status == model.InstanceStatusStopped) &&
			(status == model.InstanceStatusStarting || status == model.InstanceStatusStopping) {
			continue
		}
		if before.LifecycleRevision > 0 &&
			((before.Status == model.InstanceStatusStopped && status == model.InstanceStatusRunning) ||
				(before.Status == model.InstanceStatusRunning && status == model.InstanceStatusStopped)) {
			if current := live(); current != nil && current[s.InstanceUuid] != s.State {
				// 清单不一致或未能核实，不写入这份旧样本的状态、原因和进程快照。
				continue
			}
		}
		// status_reason 的待写值（nil=本拍无可写原因，不动该列）。
		// 终验 Major：status 与 status_reason 的写入条件不同，必须拆成两条 UPDATE——
		// status 恒写（仅带 DAMAGED 守卫），status_reason 在泛化原因场景下额外带「库中原因为空」
		// 的 WHERE 条件。若二者挤在同一条 UPDATE，该条件会连带冻结 status：实例 RUNNING 被判假死
		// 写入非空 status_reason 后真崩溃，本拍命中 CRASHED 分支置 reasonEmptyCond=true，
		// 整条 UPDATE 因 status_reason 非空而不匹配 → status 永远停在 RUNNING（desync 卡死）。
		var reasonValue *string
		// reasonEmptyCond：仅当库中 status_reason 为空/未记录时才写巡检泛化原因（见下方分支）。
		reasonEmptyCond := false
		// reasonClearCond：本拍要清空库中 status_reason（巡检明确健康）。清空必须附加来源条件，
		// 只清心跳自己写的巡检原因（见下方 ② 与 statusReasonSourceWorker 说明）。
		reasonClearCond := false
		// 健康巡检原因 → instances.status_reason。
		//   - 熔断原因（health=="circuit_broken"）是需要在面板可见的具体升级原因 → 恒写入；
		//   - CRASHED 的巡检原因是泛化文案（如「实例已崩溃…」），**不得覆盖 CP 已写入的具体原因**
		//     （如「未绑定 JDK」「Worker 操作失败: …」）：仅在库中原因为空时补写；
		//   - 其余情况（假死/嫌疑）按上报写入，使假死在面板与健康墙可见；
		//   - 巡检明确健康（health=="healthy"）且无原因 → 清空历史原因（假死已恢复），
		//     但仅限心跳自己写的巡检原因；CP 写入的失败原因须留存（见 ②）。
		// 老 Worker 不上报 health/status_reason（均空），此分支不触发，保持既有语义。
		switch {
		case s.StatusReason == "" && status == model.InstanceStatusRunning && s.Health == healthFaultHealthy:
			reasonValue = &emptyReason
			reasonClearCond = true
		case s.StatusReason == "":
			// 心跳明确上报了一个**终态**（STOPPED/CRASHED）且未带原因：说明心跳自己此前写的
			// 巡检原因已经过期，必须清掉，否则面板会停在自相矛盾的组合上——
			// 真机实测：lobby-1 已落 STOPPED，却仍挂着上一拍对账写的
			// 「进程侧证据显示实例仍在运行（心跳清单暂缺，已延迟对账）」。
			//
			// 为什么之前清不掉：清空路径原本只覆盖「RUNNING + healthy」一种，而实例真正停下来时
			// 心跳报的正是 STOPPED + 空原因，根本落不到那条分支上。
			// 只清来源为 worker 的行（reasonClearCond 自带该条件），CP 写入的生命周期失败原因保留。
			//
			// STARTING/STOPPING 不在此列：那两态是过程态，心跳可能在中途丢掉巡检原因，
			// 此时清空会把「假死」这类仍是事实的结论抹掉。
			if status == model.InstanceStatusStopped || status == model.InstanceStatusCrashed {
				reasonValue = &emptyReason
				reasonClearCond = true
			}
		case s.Health == healthFaultCircuitBroken:
			reasonValue = &s.StatusReason
		case status == model.InstanceStatusCrashed:
			// 具体原因优先：仅当库中原因为空/未记录时写入泛化巡检原因。
			reasonValue = &s.StatusReason
			reasonEmptyCond = true
		default:
			reasonValue = &s.StatusReason
		}
		// DAMAGED（搭建失败损毁）是 CP 侧生命周期态，Worker 不感知：损毁实例在 Worker
		// 记账里本就是「没在跑」（STOPPED/CRASHED），与损毁不矛盾。此前无条件覆写会在搭建失败后的
		// 下一个心跳把 DAMAGED 降级成 STOPPED，启动守卫随即失效（真机回归）。仅当 Worker 上报
		// 运行类状态（进程确实活着）才允许覆盖 DAMAGED。
		damagedGuard := status == model.InstanceStatusStopped || status == model.InstanceStatusCrashed

		// 生命周期委托尚在预算内时，心跳可能采集于派发前。禁止用它覆盖新操作。
		// 过期或老版本留下的过渡态由定期复核兜底，旧 Worker 不上报快照仍兼容。
		statusQ := h.db.Model(&model.Instance{}).Where("uuid = ? AND node_id = ? AND lifecycle_revision = ? AND status = ?", s.InstanceUuid, before.NodeID, before.LifecycleRevision, before.Status).
			Where("lifecycle_deadline_at IS NULL OR lifecycle_deadline_at <= ?", time.Now())
		if damagedGuard {
			statusQ = statusQ.Where("status <> ?", model.InstanceStatusDamaged)
		}
		updates := map[string]any{}
		snapshot := LifecycleSnapshot(s.Lifecycle, before.Lifecycle)
		pending := LifecyclePending(status, snapshot)
		if snapshot != nil {
			updates["lifecycle"] = LifecycleJSON(snapshot)
		} else if before.Lifecycle != nil && status != model.InstanceStatusStarting && status != model.InstanceStatusStopping {
			updates["lifecycle"] = nil
		}
		next := before.Status
		// PID 是 Worker 该次确认的受管根进程（daemon 为 wrapper）。和状态用同一
		// 归属、代次及截止时间条件写入，不能用外部进程或上次运行的 PID 代替。
		updates["p_id"] = 0
		if !pending {
			if status == model.InstanceStatusRunning && s.Pid > 0 {
				updates["p_id"] = int(s.Pid)
			}
			updates["status"] = status
			next = status
		}
		if next == model.InstanceStatusStarting || next == model.InstanceStatusStopping {
			// 旧数据第一次被心跳刷新时固定原时限，后续未决读数不能反复延后主动复核。
			deadline := before.UpdatedAt.Add(90 * time.Second)
			if next != before.Status {
				// Worker 自行发起（如崩溃后重启），没有面板委托需要保护。
				// 允许下一拍立即收敛，不凭空制造 90 秒的在途锁。
				deadline = time.Now()
			}
			updates["lifecycle_deadline_at"] = gorm.Expr("COALESCE(lifecycle_deadline_at, ?)", deadline)
		} else if !pending {
			updates["lifecycle_deadline_at"] = nil
		}
		result := statusQ.Updates(updates)
		if result.Error != nil {
			slog.Warn("同步实例状态失败", "instanceUUID", s.InstanceUuid, "state", s.State, "error", result.Error)
			continue
		}
		if result.RowsAffected == 0 || (pending && s.Health != healthFaultCircuitBroken) {
			continue
		}

		// ② status_reason 单独写：泛化原因场景附加「库中原因为空」条件；DAMAGED 守卫与 status 一致，
		//    以免把巡检原因写到不打算改动状态的损毁实例上。
		//    来源标记一并与正文同写（见 statusReasonSourceWorker）：心跳写下的原因归心跳所有，
		//    下一拍健康心跳才清得掉、健康墙才据它判降级。
		//    清空路径（reasonClearCond）反过来只作用于 status_reason_source='worker' 的行：
		//    CP 写入的生命周期失败原因（如「重启前同步最新启动规格失败，已取消重启: …」）必须留存，
		//    不能被下一拍 RUNNING+healthy 的心跳抹平成空；同时把来源复位为空串，避免残留的
		//    'worker' 标记让「CP 随后写入的原因」被误判成心跳自有原因而在将来被清掉。
		if reasonValue != nil {
			reasonQ := h.db.Model(&model.Instance{}).Where("uuid = ? AND node_id = ? AND lifecycle_revision = ?", s.InstanceUuid, before.NodeID, before.LifecycleRevision).
				Where("lifecycle_deadline_at IS NULL OR lifecycle_deadline_at <= ?", time.Now())
			if damagedGuard {
				reasonQ = reasonQ.Where("status <> ?", model.InstanceStatusDamaged)
			}
			if reasonEmptyCond {
				reasonQ = reasonQ.Where("status_reason IS NULL OR status_reason = ''")
			}
			reasonSource := statusReasonSourceWorker
			if reasonClearCond {
				reasonQ = reasonQ.Where("status_reason_source = ?", statusReasonSourceWorker)
				reasonSource = ""
			}
			if err := reasonQ.Updates(map[string]interface{}{
				"status_reason":        *reasonValue,
				"status_reason_source": reasonSource,
			}).Error; err != nil {
				slog.Warn("同步实例状态原因失败", "instanceUUID", s.InstanceUuid, "state", s.State, "error", err)
			}
		}
		// 熔断上报 → 站内信告警（按实例去重，原因变化才重发）。
		h.maybeNotifyCircuitBroken(nodeUUID, s)
	}

	// 对账：本节点上 DB 认为在运行（RUNNING/STARTING/STOPPING）但 Worker 未上报的实例。
	// 旧行为一律置 STOPPED——但心跳清单只是「Worker 内存表」的快照，任何让内存表暂缺已运行实例的
	// 情形（：CP 重启后 63 实例集体失联）都会误判成「面板 STOPPED 而进程在跑」。
	// ③：先向该 Worker 拉进程侧证据，证据也认为不在跑才落 STOPPED；证据显示在跑则保持当前态。
	// ③ / F7：本拍清单里出现的实例，其「连续缺失」宽限计数必须复位——否则实例重新上报后
	// 计数不归零，下一拍再缺失就会累计到阈值而误落 STOPPED（宽限语义要求「连续 N 拍缺失」）。
	for _, uuid := range reported {
		h.clearReconcileGrace(uuid)
	}

	var node model.Node
	if err := h.db.Where("uuid = ?", nodeUUID).First(&node).Error; err != nil {
		return
	}
	// F10：证据对账（进程侧拉取，最长 evidenceProbeTimeout=8s）交由派发器执行，生产装配为
	// 「按节点单飞 + 异步」，把耗时移出心跳应答关键路径（与 spec §2.4「重推不应阻塞心跳」一致）；
	// 未注入派发器则同步内联（保持既有语义，测试默认）。
	if h.reconcileDispatcher != nil {
		h.reconcileDispatcher(node.UUID, func() { h.reconcileMissingInstances(node, reported) })
		return
	}
	h.reconcileMissingInstances(node, reported)
}

// runtimeDriftCmdlineMax 是写入 instances.runtime_drift_cmdline 的命令行字节上限，
// 与 model.Instance.RuntimeDriftCmdline 的 varchar(512) 列宽对齐。
const runtimeDriftCmdlineMax = 512

// applyRuntimeDrift 消费心跳上报的外来运行时漂移。
//
// 需求背景：农场由 tmux 在平台之外启动，DB 记 STOPPED 而磁盘在跑。Worker 在孤儿扫描中把
// 「已注册实例工作目录下存在活进程、但实例未被认作运行」这一观测经心跳的 foreign_pid/foreign_cmdline
// 上报，CP 据此落库，供前端提示「运行态漂移」并给出接管入口。
//
// 语义边界：
// 仅对**已存在实例**更新（按 uuid 匹配）；命中 0 行直接忽略，绝不越界到的孤儿语义
//
//	  （无主运行时的跟踪/宽限/自动处置由 OrphanRuntimeTracker 独立负责）。
//	- 上报状态属运行类（RUNNING/STARTING/STOPPING）时，进程归受管生命周期所有，不算漂移；
//	  本拍若无外来进程或已回归受管，则把漂移清零（要求库中原值非 0，避免每拍对全量实例产生无谓写）。
//	- 本函数只观测落库，不触发任何处置动作（接管须运维显式发起）。
func (h *ControlPlaneHandler) applyRuntimeDrift(states []*workerpb.InstanceState) {
	now := time.Now()
	for _, s := range states {
		if s == nil || s.InstanceUuid == "" {
			continue
		}

		if s.ForeignPid > 0 && !reportedRunningState(s.State) {
			err := h.db.Model(&model.Instance{}).
				Where("uuid = ?", s.InstanceUuid).
				Updates(map[string]any{
					"runtime_drift_pid":     int64(s.ForeignPid),
					"runtime_drift_cmdline": truncateCmdline(s.ForeignCmdline, runtimeDriftCmdlineMax),
					"runtime_drift_at":      now,
				}).Error
			if err != nil {
				slog.Warn("写入实例运行态漂移失败", "instanceUUID", s.InstanceUuid, "error", err)
			}
			continue
		}

		// 漂移消失：本拍无外来进程（ForeignPid==0）或实例已被受管拉起。仅在原值非 0 时清零，
		// 使稳态下每条心跳一个实例最多产生一次有效写。
		err := h.db.Model(&model.Instance{}).
			Where("uuid = ? AND runtime_drift_pid <> 0", s.InstanceUuid).
			Updates(map[string]any{
				"runtime_drift_pid":     int64(0),
				"runtime_drift_cmdline": "",
				"runtime_drift_at":      nil,
			}).Error
		if err != nil {
			slog.Warn("清除实例运行态漂移失败", "instanceUUID", s.InstanceUuid, "error", err)
		}
	}
}

// reportedRunningState 判断心跳上报状态是否属「运行类」（RUNNING/STARTING/STOPPING）。
func reportedRunningState(state string) bool {
	switch state {
	case string(model.InstanceStatusRunning), string(model.InstanceStatusStarting), string(model.InstanceStatusStopping):
		return true
	}
	return false
}

// truncateCmdline 按 UTF-8 边界把命令行截断到至多 maxBytes 字节；超长时以省略号结尾，
// 保证截断后的总长度仍不超过 maxBytes（varchar(512) 落库安全，不强依赖 MySQL 宽松模式）。
// 未超长时原样返回，不误伤正常路径。
func truncateCmdline(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	const ellipsis = "…" // 3 字节
	budget := maxBytes - len(ellipsis)
	if budget < 0 {
		budget = 0
	}
	var b strings.Builder
	b.Grow(budget)
	for _, r := range s {
		if b.Len()+utf8.RuneLen(r) > budget {
			break
		}
		b.WriteRune(r)
	}
	return b.String() + ellipsis
}

// 健康巡检结论标识（与 internal/worker/process 的 HealthFault* 取值对齐）。
const (
	healthFaultHealthy       = "healthy"
	healthFaultCircuitBroken = "circuit_broken"
)

// statusReasonSourceWorker 是 instances.status_reason_source 的 Worker 心跳来源标记：
// 该 status_reason 由心跳携带的健康巡检结论写入，心跳可以清空/覆盖；
// 其余取值（含空串=历史行）表示原因是 CP 写入的生命周期失败原因，心跳不得抹平。
const statusReasonSourceWorker = "worker"

// maybeNotifyCircuitBroken 在心跳上报健康熔断时为实例投递站内信告警（T4）。
// 按 nodeUUID+uuid 去重：原因未变化不重复发信；实例恢复（health 不再为熔断）时清除记录。
func (h *ControlPlaneHandler) maybeNotifyCircuitBroken(nodeUUID string, s *workerpb.InstanceState) {
	if s == nil || s.InstanceUuid == "" {
		return
	}
	key := nodeUUID + "|" + s.InstanceUuid
	if s.Health != healthFaultCircuitBroken {
		h.healthAlertedMu.Lock()
		delete(h.healthAlerted, key)
		h.healthAlertedMu.Unlock()
		return
	}
	reason := s.StatusReason
	h.healthAlertedMu.Lock()
	prev, seen := h.healthAlerted[key]
	if seen && prev == reason {
		h.healthAlertedMu.Unlock()
		return
	}
	h.healthAlerted[key] = reason
	notifier := h.healthNotifier
	h.healthAlertedMu.Unlock()
	if notifier != nil {
		notifier.NotifyInstanceCircuitBroken(nodeUUID, s.InstanceUuid, reason)
	}
}

// reconcileMissingInstances 处理库中运行、心跳清单却缺失的实例。
// 过渡态（包括升级前未记录期限的操作）交给主动复核，缺报本身不能证明停机。
func (h *ControlPlaneHandler) reconcileMissingInstances(node model.Node, reported []string) {
	q := h.db.Model(&model.Instance{}).Where("node_id = ? AND status = ? AND lifecycle_deadline_at IS NULL", node.ID, model.InstanceStatusRunning)
	if len(reported) > 0 {
		q = q.Where("uuid NOT IN ?", reported)
	}
	var missing []model.Instance
	if err := q.Select("uuid", "lifecycle_revision", "lifecycle", "updated_at").Find(&missing).Error; err != nil {
		slog.Warn("对账查询缺失实例失败", "nodeUUID", node.UUID, "error", err)
		return
	}
	// 证据 RPC 可跨越一次完整启停。状态名相同也要排除新的操作、新心跳和已迁移的实例。
	current := func(m *model.Instance) *gorm.DB {
		return h.db.Model(&model.Instance{}).
			Where("node_id = ? AND uuid = ? AND status = ?", node.ID, m.UUID, model.InstanceStatusRunning).
			Where("lifecycle_revision = ? AND lifecycle_deadline_at IS NULL AND updated_at = ?", m.LifecycleRevision, m.UpdatedAt)
	}
	legacy := make([]*model.Instance, 0, len(missing))
	uuids := make([]string, 0, len(missing))
	for i := range missing {
		m := &missing[i]
		if m.Lifecycle == nil {
			legacy = append(legacy, m)
			uuids = append(uuids, m.UUID)
			continue
		}
		// 已有独立进程事实时，旧探测的布尔值不能替代同代托管与业务进程的退出证据。
		h.clearReconcileGrace(m.UUID)
		pending := &model.InstanceLifecycle{
			Business: "unknown", Wrapper: "unknown", CheckedAtMs: time.Now().UnixMilli(),
			ConfirmedAtMs: m.Lifecycle.ConfirmedAtMs, CircuitReason: m.Lifecycle.CircuitReason,
			PendingReason: "心跳清单中暂时缺少此实例，等待 Worker 复核",
		}
		if err := current(m).Update("lifecycle", LifecycleJSON(pending)).Error; err != nil {
			slog.Warn("标记心跳清单缺失失败", "instanceUUID", m.UUID, "error", err)
		}
	}
	if len(legacy) == 0 {
		return
	}

	var evidence map[string]bool
	var evErr error
	if h.evidence != nil {
		ctx, cancel := context.WithTimeout(context.Background(), evidenceProbeTimeout)
		defer cancel()
		evidence, evErr = h.evidence.ProbeInstanceEvidence(ctx, node.UUID, uuids)
		if evErr != nil {
			slog.Warn("实例对账证据拉取失败，本轮按不可得宽限处理", "nodeUUID", node.UUID, "error", evErr)
		}
	}
	for _, m := range legacy {
		running, known := evidence[m.UUID]
		var reason string
		switch {
		case h.evidence == nil:
			// 未注入客户端时沿用旧清单语义。
		case evErr == nil && known:
			if running {
				reason = "进程侧证据显示实例仍在运行（心跳清单暂缺，已延迟对账）"
			}
		default:
			beats := h.bumpReconcileGrace(m.UUID)
			if beats < evidenceReconcileGraceBeats {
				reason = fmt.Sprintf("进程侧证据暂不可得，宽限对账中（第 %d/%d 拍）", beats, evidenceReconcileGraceBeats)
			}
		}
		if reason == "" || evErr == nil && known {
			h.clearReconcileGrace(m.UUID)
		}
		var result *gorm.DB
		if reason != "" {
			result = current(m).Updates(map[string]any{"status_reason": reason, "status_reason_source": statusReasonSourceWorker})
		} else {
			// 一次条件更新，只清心跳自身写入的原因，保留控制面记录的失败原因。
			result = current(m).Updates(map[string]any{
				"status":               model.InstanceStatusStopped,
				"status_reason":        gorm.Expr("CASE WHEN status_reason_source = ? THEN '' ELSE status_reason END", statusReasonSourceWorker),
				"status_reason_source": gorm.Expr("CASE WHEN status_reason_source = ? THEN '' ELSE status_reason_source END", statusReasonSourceWorker),
			})
		}
		if result.Error != nil {
			slog.Warn("回写心跳对账结果失败", "instanceUUID", m.UUID, "error", result.Error)
		} else if result.RowsAffected == 0 {
			h.clearReconcileGrace(m.UUID)
		}
	}
}
