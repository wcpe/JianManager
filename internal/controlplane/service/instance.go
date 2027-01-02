package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/memguard"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var (
	ErrInstanceNotFound   = errors.New("实例不存在")
	ErrInvalidTransition  = errors.New("无效的状态转换")
	ErrInstanceRunning    = errors.New("实例正在运行，需先停止")
	ErrInstanceStopped    = errors.New("实例已停止")
	ErrInstanceNotRunning = errors.New("实例未运行")
	ErrQuotaExceeded      = errors.New("组配额已满")
	// ErrInvalidInstanceRole 实例角色不在允许枚举内（backend/proxy/universal/beacon）。
	ErrInvalidInstanceRole = errors.New("无效的实例角色")
	// ErrInvalidInstanceType 实例类型不在允许枚举内（minecraft_java/generic）。
	ErrInvalidInstanceType = errors.New("无效的实例类型")
	// ErrStartCommandRequired 非 docker 实例缺启动命令（docker 可空，交镜像 entrypoint 自管启动）。
	ErrStartCommandRequired = errors.New("非 docker 实例必须提供启动命令")
	// ErrInvalidLaunchSpec 结构化启动规格不是可派生启动命令的有效 JSON。
	ErrInvalidLaunchSpec = errors.New("无效的结构化启动规格")
)

// PreflightError 启动预检未通过错误：携带面向用户的原因，供 HTTP 层映射 422 PREFLIGHT_FAILED。
type PreflightError struct {
	Reason string
}

func (e *PreflightError) Error() string { return e.Reason }

// validTransitions 合法的状态转换。
var validTransitions = map[model.InstanceStatus][]model.InstanceStatus{
	model.InstanceStatusStopped: {model.InstanceStatusStarting},
	// STARTING 允许直接 STOPPING：用户常需中止「卡在启动中」的实例（docker 拉镜像/MC 建世界慢启动尤甚）。
	// 缺此转换时「停止」被状态机拦下、不下发 Worker，容器继续跑、终端不停（修 #5）。
	model.InstanceStatusStarting: {model.InstanceStatusRunning, model.InstanceStatusStopping, model.InstanceStatusCrashed},
	model.InstanceStatusRunning:  {model.InstanceStatusStopping, model.InstanceStatusCrashed},
	model.InstanceStatusStopping: {model.InstanceStatusStopped, model.InstanceStatusCrashed},
	model.InstanceStatusCrashed:  {model.InstanceStatusStarting},
}

// operationLockSet 按对象 ID 串行化状态改变，实例和滚动编排各持有自己的锁表。
// 只有取还锁时占用映射锁，等待、数据库读写和 RPC 均在锁表临界区外。
type operationLockSet struct {
	operationLocksMu sync.Mutex
	operationLocks   map[uint]*instanceOperationLock
}

type instanceOperationLock struct {
	mu   sync.Mutex
	refs int
}

// InstanceService 实例管理服务。
type InstanceService struct {
	deployment *Deployment
	db         *gorm.DB
	groupSvc   *GroupService
	pool       *cpgrpc.ClientPool
	// settings 提供平台设置生效值（graceful_stop.timeout），随启动下发使优雅停止超时真生效；
	// 为 nil 时不下发，Worker 回退本地 env/默认。
	settings   SettingsReader
	logHolders *LogTargetHolderService
	events     *EventService

	// bgCtx/bgCancel 管理后台 Worker 委托 goroutine 的生命周期；bgWG 用于优雅关闭时 join，
	// bgMu 保护「取消」与「登记新委托」之间的竞态（避免 WaitGroup 的 Add-after-Wait）。
	// 委托是 fire-and-forget 的（见 Start/Stop/Restart/Kill），无 join 会在进程/测试退出后
	// 仍向已关闭的依赖写库。参见 Shutdown。
	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup
	bgMu     sync.Mutex

	// delegateBypass 是测试用委托旁路（见 SetDelegateBypassForTest）：打开后 spawnDelegate
	// 同步消费一次委托并立即释放生命周期锁，不产生异步副作用。
	delegateBypass bool

	// operationLocks 将同实例生命周期请求与其异步 Worker 委托串行到同一临界区，
	// 防止删除越过在途启动后，旧实例指针又在 Worker 重建注册并启动孤儿进程。
	operationLockSet

	// nodePortAllocMu 节点级端口分配互斥：同节点「占用快照 → 端口落库」全程串行，
	// 防跨实例并发分配选中同一端口（occupiedPortsForNode 是无事务快照，实例级操作锁
	// 防不了跨实例）。进程内互斥，生产单 CP 实例前提下成立；多 CP 实例部署需 DB 层
	// 唯一约束 + 冲突重试，暂超范围（见 ports.go 注释）。
	nodePortAllocMu sync.Mutex

	// beaconPush 是的 Beacon 拓扑推送钩子（可选协同）。为 nil 表示未部署协同，
	// 或未开启 beacon.push-enabled——此时全部触发点直接返回，实例创建/删除/改名照常成功。
	// 由 main 装配阶段经 SetBeaconPush 注入，避免 service 层反向依赖装配顺序。
	beaconPush *BeaconPushService
}

// SetEventService 注入生命周期完成通知。Worker 的进程事件可能早于面板的状态回写。
func (s *InstanceService) SetEventService(events *EventService) { s.events = events }

func (s *InstanceService) SetLogTargetHolderService(holders *LogTargetHolderService) {
	s.logHolders = holders
}

// lockNodePortAlloc 获取节点级端口分配互斥；返回的释放函数必须且只能调用一次。
// 调用方（建服/克隆/代理端口分配、EnsureProbePort 补口）须覆盖占用快照到端口落库的全程。
func (s *InstanceService) lockNodePortAlloc() func() {
	s.nodePortAllocMu.Lock()
	return s.nodePortAllocMu.Unlock
}

// NewInstanceService 创建实例服务。
func NewInstanceService(db *gorm.DB, groupSvc *GroupService, pool *cpgrpc.ClientPool) *InstanceService {
	ctx, cancel := context.WithCancel(context.Background())
	return &InstanceService{
		db:       db,
		groupSvc: groupSvc,
		pool:     pool,
		bgCtx:    ctx,
		bgCancel: cancel,
	}
}

// acquireInstanceOperation 获取单实例生命周期锁；返回函数必须且只能调用一次。
// 引用计数让无等待者的锁及时移除，避免实例反复创建删除后长期积累锁对象。
func (s *InstanceService) acquireInstanceOperation(id uint) func() {
	return s.operationLockSet.acquire(id)
}

func (s *operationLockSet) acquire(id uint) func() {
	s.operationLocksMu.Lock()
	if s.operationLocks == nil {
		s.operationLocks = make(map[uint]*instanceOperationLock)
	}
	lock := s.operationLocks[id]
	if lock == nil {
		lock = &instanceOperationLock{}
		s.operationLocks[id] = lock
	}
	lock.refs++
	s.operationLocksMu.Unlock()

	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		s.operationLocksMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(s.operationLocks, id)
		}
		s.operationLocksMu.Unlock()
	}
}

// SetSettingsReader 注入平台设置读取器。在 main 装配阶段调用，避免构造期循环依赖。
func (s *InstanceService) SetSettingsReader(r SettingsReader) {
	s.settings = r
}

// SetBeaconPush 注入 Beacon 拓扑推送服务。在 main 装配阶段调用。
//
// **可选协同，绝非依赖**：传 nil（未配置 beacon.endpoint 或未开 push-enabled）时全部推送
// 触发点直接返回——实例创建/删除/改名照常成功，无任何报错或降级提示。
func (s *InstanceService) SetBeaconPush(p *BeaconPushService) {
	s.beaconPush = p
}

// pushTopologyAsync 是的推送触发点：把一次**拓扑变更**异步推给 Beacon。
//
// 只有四类事件会走到这里：实例创建 / 删除 / 改名 / 改归属（role、tags）。
// **实例启停与重启刻意不推送**：高频操作（批量重启 60 台 = 120 次推送），
// 且 Beacon 的在线状态本就由 agent 心跳自维护，推送只会造成重复真源。
//
// 本方法恒不返回错误、恒不阻塞：未配置协同时内部直接返回（连 goroutine 都不起），
// 失败只写审计（不重试、不回滚）。调用点因此可以像写一行注释一样追加它。
//
// 审计主体刻意记系统（userID=0，与 orphan_runtime 自动处置同口径）：本方法位于 service 层，
// 拿不到 HTTP 请求的登录用户（Create/Update/Delete 签名里没有 ctx/actor）。「谁改的」已由
// 中间件的 instance.create/update/delete 审计承载；beacon_push_* 审计只回答
// 「这次同步到 Beacon 成没成」，故以实例名作 target、事件类型作 detail。
func (s *InstanceService) pushTopologyAsync(event string, inst *model.Instance) {
	if s.beaconPush == nil {
		return
	}
	s.beaconPush.PushInstance(0, "", event, inst)
}

// gracefulStopTimeoutSeconds 取优雅停止超时（秒）的生效值（平台设置 graceful_stop.timeout）。
// 设置以 Go duration 文本存储（如 "30s"）；解析失败或未注入设置时返回 0，由 Worker 回退默认。
// 语义：仅随「启动」下发，故设置变更对其后新启动的实例生效，已运行实例保留启动时的值。
func (s *InstanceService) gracefulStopTimeoutSeconds() int32 {
	if s.settings == nil {
		return 0
	}
	d, err := time.ParseDuration(s.settings.EffectiveValue(SettingKeyGracefulStopTimeout))
	if err != nil || d <= 0 {
		return 0
	}
	return int32(d.Seconds())
}

func normalizeCPULimit(v float64) float64 {
	if v <= 0 {
		return 0
	}
	return v
}

func normalizeResourceLimitMB(v int64) int64 {
	if v <= 0 {
		return 0
	}
	return v
}

// CreateInstanceRequest 创建实例请求。
type CreateInstanceRequest struct {
	NodeID uint               `json:"nodeId" binding:"required"`
	Name   string             `json:"name" binding:"required,min=1,max=128"`
	Type   model.InstanceType `json:"type" binding:"required"`
	Role   model.InstanceRole `json:"role"`
	// Kind 服务端类别：plugin / proxy / binary。留空由 Create 按 type+role 回退推断，
	// 但各搭建入口应显式传入（它们知道用户的 coreType，比推断准确）。
	Kind             model.InstanceKind `json:"kind"`
	ProcessType      model.ProcessType  `json:"processType" binding:"required"`
	StartCommand     string             `json:"startCommand"`
	JDKID            uint               `json:"jdkId"`
	JavaMajorVersion int                `json:"javaMajorVersion"`
	LaunchSpec       string             `json:"launchSpec"`
	WorkDir          string             `json:"workDir"`
	EnvVars          map[string]string  `json:"envVars"`
	// Image 是 docker 模式的容器镜像引用；仅 processType=docker 时使用。
	Image string `json:"image"`
	// CPULimit/MemLimitMB/DiskLimitMB 是 docker 模式资源限额；仅 processType=docker 使用，0=不限制。
	CPULimit    float64 `json:"cpuLimit"`
	MemLimitMB  int64   `json:"memLimitMb"`
	DiskLimitMB int64   `json:"diskLimitMb"`
	AutoStart   bool    `json:"autoStart"`
	AutoRestart bool    `json:"autoRestart"`
	// ConsoleEncoding 控制台编码显式配置：""/auto=自动+类型记忆，utf8/gbk=钉死。
	ConsoleEncoding string `json:"consoleEncoding"`
	GroupID         uint   `json:"groupId"`
	ServerPort      int    `json:"serverPort"`
	QueryPort       int    `json:"queryPort"`
	ProbePort       int    `json:"probePort"`

	// importWorkDir / importInPlace 仅供包内导入流程预置工作目录：
	// 就地=原目录绝对路径、搬迁=系统预留的目标相对路径，绕过下方系统分配。
	// 未导出故 JSON 绑定不可注入——外部 API 依旧无法手填任意工作目录（原则不破）。
	importProxyKind string
	importWorkDir   string
	importInPlace   bool
	importPending   bool
}

// Create 创建内部编排的实例。搭建和克隆在分配端口前已经持有分配锁。
func (s *InstanceService) Create(req CreateInstanceRequest) (*model.Instance, error) {
	return s.create(req, false)
}

// CreateManual 手动建服必须校验选定节点和显式指定的端口，不得创建无节点或重复占口的记录。
func (s *InstanceService) CreateManual(req CreateInstanceRequest) (*model.Instance, error) {
	return s.create(req, true)
}

func (s *InstanceService) create(req CreateInstanceRequest, manual bool) (*model.Instance, error) {
	if !validConsoleEncoding(req.ConsoleEncoding) {
		return nil, fmt.Errorf("%w: %s（合法值 auto/utf8/gbk）", ErrInvalidConsoleEncoding, req.ConsoleEncoding)
	}

	req.StartCommand = sanitizeStartCommand(req.StartCommand)

	// MC 结构化启动：提供 launchSpec 时由其派生 java 启动命令，
	// 取代自由文本 start_command；启动时由 Worker 注入绑定 JDK 的 JAVA_HOME/PATH。
	if spec, err := parseLaunchSpec(req.LaunchSpec); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidLaunchSpec, err)
	} else if spec != nil {
		derived, derr := deriveStartCommand(spec)
		if derr != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidLaunchSpec, derr)
		}
		req.StartCommand = derived
	}

	// 非 docker 实例必须有启动命令；docker 实例可空——交镜像 entrypoint 自管启动。
	if strings.TrimSpace(req.StartCommand) == "" && req.ProcessType != model.ProcessTypeDocker {
		return nil, ErrStartCommandRequired
	}

	req.CPULimit = normalizeCPULimit(req.CPULimit)
	req.MemLimitMB = normalizeResourceLimitMB(req.MemLimitMB)
	req.DiskLimitMB = normalizeResourceLimitMB(req.DiskLimitMB)

	// 工作目录系统分配：MC 实例始终系统分配（忽略用户手填）；
	// 其它类型（generic）调用方未传则同样系统分配（创建向导隐藏工作目录、统一自动生成），
	// 显式传入则保留（API 调用方仍可指定）。一律落数据根 var/servers 下相对路径保证便携。
	// 导入流程经包内未导出字段预置工作目录，是系统分配的唯一例外。
	workDir := req.WorkDir
	switch {
	case req.importWorkDir != "":
		workDir = req.importWorkDir
	case req.Type == model.InstanceTypeMinecraftJava || workDir == "":
		workDir = allocWorkDirRel(req.Name)
	}

	// 角色化：未指定或非法时落 universal（grandfather 既有创建路径）。
	role := req.Role
	if !model.ValidInstanceRole(role) {
		role = model.InstanceRoleUniversal
	}

	// 归一口径（与搭建路径 createBeaconInstance 一致）：Beacon 配套服务不是 MC Java 进程，
	// role=beacon 时 type 一律归一为 generic，避免手工 API / 后续路径再次写入 minecraft_java 脏值
	// （历史脏值另有 database.backfillBeaconInstanceType 幂等回填）。仅看 role，不看 name。
	// 归一逻辑收敛到 model.NormalizeInstanceType，与 Update 共用一份口径防漂移。
	instType := model.NormalizeInstanceType(req.Type, role)
	// 不适用 ServerProbe 的实例（代理/Beacon/通用二进制）一律不落探针端口，
	// 防手工 API 直落非 0 probe_port（此前会写出 port>0 的探针配置、心跳每拍抓 /metrics 必失败）。
	probePort := req.ProbePort
	if !model.IsProbeApplicable(instType, role) {
		probePort = 0
	}

	// 类别：调用方显式给了就用它；否则按归一后的 type+role 回退推断。
	// 放在归一之后——role=beacon 会把 type 改成 generic，若先推断会得到错误的「二进制」/「插件服」边界。
	kind := req.Kind
	if !model.ValidInstanceKind(kind) {
		probe := &model.Instance{Type: instType, Role: role}
		kind = probe.KindOrInfer()
	}

	instance := &model.Instance{
		NodeID:            req.NodeID,
		Name:              req.Name,
		Type:              instType,
		Role:              role,
		Kind:              kind,
		ProcessType:       req.ProcessType,
		StartCommand:      req.StartCommand,
		JDKID:             req.JDKID,
		JavaMajorVersion:  req.JavaMajorVersion,
		LaunchSpec:        req.LaunchSpec,
		WorkDir:           workDir,
		ImportedProxyKind: req.importProxyKind, WorkDirInPlace: req.importInPlace,
		Image:           req.Image,
		CPULimit:        req.CPULimit,
		MemLimitMB:      req.MemLimitMB,
		DiskLimitMB:     req.DiskLimitMB,
		AutoStart:       req.AutoStart,
		AutoRestart:     req.AutoRestart,
		ConsoleEncoding: normalizeConsoleEncoding(req.ConsoleEncoding),
		ServerPort:      req.ServerPort,
		QueryPort:       req.QueryPort,
		ProbePort:       probePort,
		Status:          model.InstanceStatusStopped,
	}
	if req.importPending {
		instance.ImportState = model.ImportStatePending
		instance.StatusReason = importPendingReason
	}
	if len(req.EnvVars) > 0 {
		raw, err := json.Marshal(req.EnvVars)
		if err != nil {
			return nil, fmt.Errorf("序列化实例环境变量失败: %w", err)
		}
		instance.EnvVars = string(raw)
	}

	if err := s.insertInstance(instance, req, manual); err != nil {
		return nil, err
	}
	// 注册会在 Worker 上创建工作目录。异步导入必须等搬迁成功，才能注册并发布拓扑。
	if req.importPending {
		return instance, nil
	}
	if err := s.registerOnWorker(instance); err != nil {
		slog.Warn("实例已创建但未注册到 Worker，启动时将重试", "instanceId", instance.UUID, "error", err)
	}
	s.pushTopologyAsync(beaconPushEventCreate, instance)
	return instance, nil
}

func (s *InstanceService) insertInstance(instance *model.Instance, req CreateInstanceRequest, manual bool) error {
	if manual && (instance.ServerPort != 0 || instance.QueryPort != 0 || instance.ProbePort != 0) {
		release := s.lockNodePortAlloc()
		defer release()
		if err := s.checkCreatePorts(instance); err != nil {
			return err
		}
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 与下线事务锁定同一行，避免端口分配或规格校验期间节点已被删除或置为维护。
		// 内部编排容许尚无注册记录的占位节点。已归档节点明确拒绝，不得视为占位。
		var target model.Node
		err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", req.NodeID).Take(&target).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if manual {
				return ErrNodeNotFound
			}
		} else if err != nil {
			return fmt.Errorf("查询目标节点失败: %w", err)
		} else if target.DeletedAt.Valid {
			return ErrNodeNotFound
		} else if target.Maintenance {
			return ErrNodeInMaintenance
		}
		// 配额检查：实例数 / Bot 数 / 存储空间
		if req.GroupID > 0 {
			var quota model.GroupQuota
			if err := tx.Where("group_id = ?", req.GroupID).First(&quota).Error; err != nil {
				return fmt.Errorf("查询组配额失败: %w", err)
			}

			// 实例数配额
			var currentCount int64
			tx.Model(&model.GroupInstance{}).Where("group_id = ?", req.GroupID).Count(&currentCount)
			if quota.MaxInstances > 0 && int(currentCount) >= quota.MaxInstances {
				return fmt.Errorf("%w: 实例数 %d/%d", ErrQuotaExceeded, currentCount, quota.MaxInstances)
			}

			// Bot 数配额：组内关联 Bot 已达上限时拒绝新建实例
			// 参见验收：配额检查覆盖 MaxBots。
			if quota.MaxBots > 0 {
				var botCount int64
				tx.Model(&model.Bot{}).
					Joins("JOIN group_instances ON group_instances.instance_id = bots.instance_id").
					Where("group_instances.group_id = ?", req.GroupID).
					Count(&botCount)
				if int(botCount) >= quota.MaxBots {
					return fmt.Errorf("%w: Bot 数 %d/%d", ErrQuotaExceeded, botCount, quota.MaxBots)
				}
			}

			// 存储配额：口径与运行期强制、配额页**同源同实现**。
			//
			// 走 groupUsedStorageMB：组内各实例的真实工作目录占用，逐实例回退备份大小。
			// 三处（创建检查 / groupDiskFreeMB / GetQuotaUsage）都调这一个函数——
			// 此前各写一遍 SUM(备份大小)，换口径时只改一处的后果正是
			// 「创建时判通过、运行期立刻判超限」。
			if quota.MaxStorageMB > 0 {
				usedMB, uerr := groupUsedStorageMB(tx, req.GroupID)
				if uerr != nil {
					return fmt.Errorf("统计组存储用量失败: %w", uerr)
				}
				if int(usedMB) >= quota.MaxStorageMB {
					return fmt.Errorf("%w: 存储 %d/%d MB", ErrQuotaExceeded, int(usedMB), quota.MaxStorageMB)
				}
			}
		}

		if err := tx.Create(instance).Error; err != nil {
			return fmt.Errorf("创建实例失败: %w", err)
		}
		if s.logHolders != nil && target.UUID != "" {
			generation := fmt.Sprintf("instance:%s@worker:%s", instance.UUID, target.UUID)
			if err := s.logHolders.recordCurrentTx(tx, instance.ID, target.UUID, generation,
				fmt.Sprintf("inst:%d", instance.ID), time.Now().UTC()); err != nil {
				return fmt.Errorf("登记实例日志 holder 失败: %w", err)
			}
		}

		// 分配给用户组
		if req.GroupID > 0 {
			gi := &model.GroupInstance{
				GroupID:    req.GroupID,
				InstanceID: instance.ID,
			}
			if err := tx.Create(gi).Error; err != nil {
				return fmt.Errorf("分配实例到组失败: %w", err)
			}
		}

		return nil
	})
}

// InstanceFilter 聚合实例列表的多维筛选条件。
// 各字段为零值（nil / 空串）时表示该维度不参与过滤；多维之间为 AND 组合。
// 群组(NetworkID)、节点/状态/角色/组用 DB 侧过滤；环境(Env)/标签(Tag)因 Tags 以
// JSON 字符串存储，DB 侧用 LIKE 粗筛，最终由应用层精确校验（避免子串误命中）。
type InstanceFilter struct {
	NodeID    *uint
	Status    *model.InstanceStatus
	GroupID   *uint
	Role      *model.InstanceRole
	NetworkID *uint
	Env       string
	Tag       string
}

// applyDBFilters 把可下推到 DB 的筛选条件附加到查询上。
// 表名前缀统一用 instances.，兼容携带 JOIN 的查询。
func applyDBFilters(q *gorm.DB, f InstanceFilter) *gorm.DB {
	if f.NodeID != nil {
		q = q.Where("instances.node_id = ?", *f.NodeID)
	}
	if f.Status != nil {
		q = q.Where("instances.status = ?", *f.Status)
	}
	if f.Role != nil {
		q = q.Where("instances.role = ?", *f.Role)
	}
	if f.NetworkID != nil {
		// 群组是 M:N 软标签：经 network_members 关联过滤。
		q = q.Joins("JOIN network_members ON network_members.instance_id = instances.id").
			Where("network_members.network_id = ?", *f.NetworkID)
	}
	// 环境/标签：DB 侧用 LIKE 缩小候选集，精确判定交给应用层（filterByTags）。
	if env := strings.TrimSpace(f.Env); env != "" {
		q = filterInstanceTags(q, env, "")
	}
	if tag := strings.TrimSpace(f.Tag); tag != "" {
		q = q.Where("instances.tags LIKE ?", "%"+tag+"%")
	}
	return q
}

// filterByTags 对 DB 粗筛后的实例做环境/标签精确过滤。
// DB LIKE 仅缩小范围，可能误命中子串（如标签 `production` 命中 env 过滤 `prod`），
// 故按解析后的标签集合精确判定。Env/Tag 均空时原样返回。
func filterByTags(instances []model.Instance, env, tag string) []model.Instance {
	if strings.TrimSpace(env) == "" && strings.TrimSpace(tag) == "" {
		return instances
	}
	out := make([]model.Instance, 0, len(instances))
	for _, inst := range instances {
		tags := model.ParseTags(inst.Tags)
		if model.MatchEnv(tags, env) && model.MatchTag(tags, tag) {
			out = append(out, inst)
		}
	}
	return out
}

// List 返回实例列表，支持按节点/状态/组/角色/群组/环境/标签多维组合过滤。
func (s *InstanceService) List(f InstanceFilter) ([]model.Instance, error) {
	var instances []model.Instance
	q := applyDBFilters(s.db.Model(&model.Instance{}), f)
	if f.GroupID != nil {
		q = q.Joins("JOIN group_instances ON group_instances.instance_id = instances.id").
			Where("group_instances.group_id = ?", *f.GroupID)
	}

	if err := q.Find(&instances).Error; err != nil {
		return nil, fmt.Errorf("查询实例列表失败: %w", err)
	}
	out := filterByTags(instances, f.Env, f.Tag)
	// 列表也下发能力画像（§2.4/§2.5）：前端列表优先用后端画像，本地兜底表仅作降级。
	attachCapabilitiesAll(out)
	s.labelInstances(out)
	return out, nil
}

// ListByGroups 返回指定组集合内的实例列表，用于非平台管理员的权限过滤。
// 在权限组约束之上叠加 InstanceFilter 的多维筛选。
func (s *InstanceService) ListByGroups(groupIDs []uint, f InstanceFilter) ([]model.Instance, error) {
	if len(groupIDs) == 0 {
		return []model.Instance{}, nil
	}
	var instances []model.Instance
	q := s.db.Model(&model.Instance{}).
		Joins("JOIN group_instances ON group_instances.instance_id = instances.id").
		Where("group_instances.group_id IN ?", groupIDs)
	q = applyDBFilters(q, f)

	if err := q.Find(&instances).Error; err != nil {
		return nil, fmt.Errorf("查询实例列表失败: %w", err)
	}
	out := filterByTags(instances, f.Env, f.Tag)
	attachCapabilitiesAll(out)
	s.labelInstances(out)
	return out, nil
}

// ──实例规模化：服务端分页搜索 + 维度聚合 ─────────────────────────────

const (
	// defaultInstancePageSize 分页默认每页条数；maxInstancePageSize 上限（约束响应体大小）。
	defaultInstancePageSize = 50
	maxInstancePageSize     = 200
)

// instanceSortColumns 把排序参数白名单映射到列名（防 SQL 注入；非法值回退 name）。
var instanceSortColumns = map[string]string{
	"name":       "instances.name",
	"status":     "instances.status",
	"createdAt":  "instances.created_at",
	"nodeId":     "instances.node_id",
	"serverPort": "instances.server_port",
	"role":       "instances.role",
}

// InstanceSearchParams 分页搜索参数。嵌 InstanceFilter 复用多维筛选，
// 另加自由文本 Query（名称子串）、Sort/Order、Page/PageSize。
type InstanceSearchParams struct {
	InstanceFilter
	// 组织目录（含后代）和用户组、网络群组是三个独立维度。
	InstanceGroupID *uint
	ProcessType     model.ProcessType
	SearchNodes     bool `json:"-"`
	Query           string
	// UUID 按实例 uuid 精确查。
	//
	// 用途：前端持有的是 URL 里的实例 uuid（下钻深链 `?instance=<uuid>`），但下游接口要的是
	// 数字 id（例如进程详情按 instanceId 取）。此前前端只能拉全量实例列表再本地 find，
	// 千级规模下约 1MB/轮且带 30 秒兜底轮询——加这个参数后一次精确查询即可。
	UUID     *string
	Sort     string
	Order    string
	Page     int
	PageSize int

	// 仅由已鉴权的处理器填充。非 nil 的空集合必须收敛到零行。
	AllowedInstanceIDs []uint `json:"-"`
	AllowedNodeIDs     []uint `json:"-"`
}

// Normalize 归一化分页/排序边界：Page≥1、PageSize∈[1,max]（默认 50）、Sort 白名单、Order∈{asc,desc}。
// 幂等，handler 与 service 各调一次均安全。
func (p *InstanceSearchParams) Normalize() {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.PageSize <= 0 {
		p.PageSize = defaultInstancePageSize
	}
	if p.PageSize > maxInstancePageSize {
		p.PageSize = maxInstancePageSize
	}
	if _, ok := instanceSortColumns[p.Sort]; !ok {
		p.Sort = "name"
	}
	if strings.ToLower(p.Order) == "desc" {
		p.Order = "desc"
	} else {
		p.Order = "asc"
	}
}

// NodeCount 单节点实例计数（聚合）。
type NodeCount struct {
	NodeID uint  `json:"nodeId" gorm:"column:node_id"`
	Count  int64 `json:"count" gorm:"column:cnt"`
}

// InstanceAggregate 实例维度计数：供前端筛选 chip / 分组头不拉全集即得计数。
// ByStatus/ByRole/ByProcessType 含全部枚举键（零补 0）；ByNode 仅含出现的节点（按 nodeId 升序）。
//
// 加 ByProcessType 的动机：统计页原先为画「按进程类型分布」而拉全量实例列表（千级约 1MB + 30 秒
// 兜底轮询）。聚合里补上这一维后，前端不必再为一张分布图付全量代价。
type InstanceAggregate struct {
	Total         int64            `json:"total"`
	ByStatus      map[string]int64 `json:"byStatus"`
	ByNode        []NodeCount      `json:"byNode"`
	ByRole        map[string]int64 `json:"byRole"`
	ByProcessType map[string]int64 `json:"byProcessType"`
}

// applySearchFilters 把可下推维度附加到查询；env/tag 在 SQL 中按 JSON 数组元素精确匹配
// （分页路径不能再 Go 后置过滤，否则破坏 page/total 一致性），并加名称子串 q。
// 不含 GroupID / 权限作用域（由 scopedBase 按管理员/非管理员分别 JOIN）。
func applySearchFilters(q *gorm.DB, p InstanceSearchParams) *gorm.DB {
	if p.UUID != nil {
		q = q.Where("instances.uuid = ?", *p.UUID)
	}
	if p.NodeID != nil {
		q = q.Where("instances.node_id = ?", *p.NodeID)
	}
	if p.Status != nil {
		q = q.Where("instances.status = ?", *p.Status)
	}
	if p.Role != nil {
		q = q.Where("instances.role = ?", *p.Role)
	}
	if p.NetworkID != nil {
		q = q.Joins("JOIN network_members ON network_members.instance_id = instances.id").
			Where("network_members.network_id = ?", *p.NetworkID)
	}
	q = filterInstanceTags(q, p.Env, p.Tag)
	if p.ProcessType != "" {
		q = q.Where("instances.process_type = ?", p.ProcessType)
	}
	if value := strings.TrimSpace(p.Query); value != "" {
		q = matchWorkspaceKeyword(q, value, p.SearchNodes)
	}
	return q
}

// scopedBase 构造带筛选 + 可选显式组过滤 + 可选权限作用域的基查询（每次返回新查询，调用方可独立终结）。
// scope==nil 表示平台管理员（不限组）；scope 非空限定到这些可访问组（非管理员）。
// GroupInstance.InstanceID 唯一，JOIN 不产重复行，故 Count 计数准确。
func (s *InstanceService) scopedBase(scope []uint, p InstanceSearchParams) *gorm.DB {
	q := applySearchFilters(s.db.Model(&model.Instance{}), p)
	if p.InstanceGroupID != nil {
		ids, err := NewInstanceGroupService(s.db).subtreeGroupIDs(*p.InstanceGroupID)
		if errors.Is(err, ErrInstanceGroupNotFound) {
			return q.Where("1 = 0")
		}
		if err != nil {
			q.AddError(err)
			return q
		}
		// 只把组织节点 ID 带入子查询。成员可重复挂载，不能 JOIN 放大分页与聚合计数。
		q = q.Where("instances.id IN (?)", s.db.Model(&model.InstanceGroupMember{}).
			Select("instance_id").Where("group_id IN ?", ids))
	}
	if p.AllowedInstanceIDs != nil {
		q = q.Where("instances.id IN ?", p.AllowedInstanceIDs)
	}
	if p.AllowedNodeIDs != nil {
		q = q.Where("instances.node_id IN ?", p.AllowedNodeIDs)
	}
	if p.GroupID != nil {
		q = q.Joins("JOIN group_instances gi_filter ON gi_filter.instance_id = instances.id").
			Where("gi_filter.group_id = ?", *p.GroupID)
	}
	if scope != nil {
		q = q.Joins("JOIN group_instances gi_scope ON gi_scope.instance_id = instances.id").
			Where("gi_scope.group_id IN ?", scope)
	}
	return q
}

// TopologyInstanceBrief 是 GET /topology 里的全量实例最小投影（453）：
// 让未注册实例（beacon / 独立服务 / 已建未挂 BC 的后端）也能上拓扑图。
// 一次全表查询组装（无 N+1），字段与拓扑前端消费面一致。
type TopologyInstanceBrief struct {
	ID         uint                 `json:"id"`
	Name       string               `json:"name"`
	Type       model.InstanceType   `json:"type"`
	Role       model.InstanceRole   `json:"role"`
	Status     model.InstanceStatus `json:"status"`
	NodeID     uint                 `json:"nodeId"`
	ServerPort int                  `json:"serverPort"`
	// Tags 为 JSON 列原文（与列表接口一致，空标签为 ""），前端统一 parseTags 解析。
	Tags string `json:"tags"`
}

// AllBriefs 返回实例的最小投影（453），供 GET /topology 一次带出。
// scope==nil 表示平台管理员（全量，不收敛）；scope 非 nil 时按可访问实例集合收敛
// （非管理员；空切片=无可访问实例 → 空结果），口径与 SearchInstances/scopedBase 一致。
// 单条 SELECT 固定列查询，无 per-instance 二次查询；id asc 保序，前端聚合稳定。
func (s *InstanceService) AllBriefs(scope []uint) ([]TopologyInstanceBrief, error) {
	if scope != nil && len(scope) == 0 {
		return []TopologyInstanceBrief{}, nil
	}
	var rows []struct {
		ID         uint
		Name       string
		Type       model.InstanceType
		Role       model.InstanceRole
		Status     model.InstanceStatus
		NodeID     uint
		ServerPort int
		Tags       string
	}
	q := s.db.Model(&model.Instance{}).
		Select("id, name, type, role, status, node_id, server_port, tags").
		Order("id asc")
	if scope != nil {
		q = q.Where("instances.id IN ?", scope)
	}
	if err := q.Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询实例概况失败: %w", err)
	}
	out := make([]TopologyInstanceBrief, 0, len(rows))
	for _, r := range rows {
		out = append(out, TopologyInstanceBrief{
			ID:         r.ID,
			Name:       r.Name,
			Type:       r.Type,
			Role:       r.Role,
			Status:     r.Status,
			NodeID:     r.NodeID,
			ServerPort: r.ServerPort,
			Tags:       r.Tags,
		})
	}
	return out, nil
}

// SearchInstances 分页搜索实例。返回当前页实例 + 筛选下全量 total。
// scope==nil=平台管理员；非空=限定可访问组；非空且为空集=无可访问组，直接空结果。
func (s *InstanceService) SearchInstances(scope []uint, p InstanceSearchParams) ([]model.Instance, int64, error) {
	p.Normalize()
	if scope != nil && len(scope) == 0 {
		return []model.Instance{}, 0, nil
	}

	// Session 让总数和明细共享已解析的筛选范围，且不互相继承分页或排序条件。
	base := s.scopedBase(scope, p).Session(&gorm.Session{})
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("统计实例数失败: %w", err)
	}

	col := instanceSortColumns[p.Sort]
	var items []model.Instance
	if err := base.
		Order(col + " " + p.Order + ", instances.id asc").
		Limit(p.PageSize).Offset((p.Page - 1) * p.PageSize).
		Find(&items).Error; err != nil {
		return nil, 0, fmt.Errorf("查询实例列表失败: %w", err)
	}
	attachCapabilitiesAll(items)
	s.labelInstances(items)
	return items, total, nil
}

// AggregateInstances 在同筛选 + 作用域下按状态/节点/角色分组计数。
func (s *InstanceService) AggregateInstances(scope []uint, p InstanceSearchParams) (InstanceAggregate, error) {
	agg := InstanceAggregate{
		ByStatus:      map[string]int64{},
		ByRole:        map[string]int64{},
		ByProcessType: map[string]int64{},
	}
	// 预置全枚举键为 0，前端 chip 不缺键。
	for _, st := range []model.InstanceStatus{
		model.InstanceStatusStopped, model.InstanceStatusStarting, model.InstanceStatusRunning,
		model.InstanceStatusStopping, model.InstanceStatusCrashed, model.InstanceStatusDamaged,
	} {
		agg.ByStatus[string(st)] = 0
	}
	for _, r := range []model.InstanceRole{
		model.InstanceRoleBackend, model.InstanceRoleProxy,
		model.InstanceRoleUniversal, model.InstanceRoleBeacon,
	} {
		agg.ByRole[string(r)] = 0
	}
	for _, pt := range []model.ProcessType{
		model.ProcessTypeDirect, model.ProcessTypeDaemon, model.ProcessTypeDocker, model.ProcessTypeRCON,
	} {
		agg.ByProcessType[string(pt)] = 0
	}
	if scope != nil && len(scope) == 0 {
		return agg, nil
	}

	type countRow struct {
		Grp string `gorm:"column:grp"`
		Cnt int64  `gorm:"column:cnt"`
	}

	// 每个维度独立聚合，整个请求只读一次分组目录。
	base := s.scopedBase(scope, p).Session(&gorm.Session{})
	if err := base.Count(&agg.Total).Error; err != nil {
		return agg, fmt.Errorf("统计实例总数失败: %w", err)
	}

	var statusRows []countRow
	if err := base.Select("instances.status as grp, count(*) as cnt").
		Group("instances.status").Scan(&statusRows).Error; err != nil {
		return agg, fmt.Errorf("按状态聚合失败: %w", err)
	}
	for _, r := range statusRows {
		agg.ByStatus[r.Grp] = r.Cnt
	}

	var roleRows []countRow
	if err := base.Select("instances.role as grp, count(*) as cnt").
		Group("instances.role").Scan(&roleRows).Error; err != nil {
		return agg, fmt.Errorf("按角色聚合失败: %w", err)
	}
	for _, r := range roleRows {
		agg.ByRole[r.Grp] = r.Cnt
	}

	var ptRows []countRow
	if err := base.Select("instances.process_type as grp, count(*) as cnt").
		Group("instances.process_type").Scan(&ptRows).Error; err != nil {
		return agg, fmt.Errorf("按进程类型聚合失败: %w", err)
	}
	for _, r := range ptRows {
		agg.ByProcessType[r.Grp] = r.Cnt
	}

	if err := base.Select("instances.node_id as node_id, count(*) as cnt").
		Group("instances.node_id").Order("instances.node_id asc").Scan(&agg.ByNode).Error; err != nil {
		return agg, fmt.Errorf("按节点聚合失败: %w", err)
	}

	return agg, nil
}

// GetByID 按 ID 获取实例。
func (s *InstanceService) GetByID(id uint) (*model.Instance, error) {
	var instance model.Instance
	if err := s.db.First(&instance, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInstanceNotFound
		}
		return nil, fmt.Errorf("查询实例失败: %w", err)
	}
	// 详情/单查路径支付能力画像（§2.4）：按当前 (type, role) 现算，不落库。
	AttachCapabilities(&instance)
	s.labelInstance(&instance)
	return &instance, nil
}

var ErrInstanceTagsChanged = errors.New("实例标签已变化，请刷新后重新编辑")

// UpdateInstanceFields 实例可更新字段（nil 表示不变）。
// tags 用于环境/标签多维分组：写入前规范化（去空/去重/保序），
// 环境维度复用 `env:` 前缀标签，不单独建字段。
type UpdateInstanceFields struct {
	// DaemonMemoryMB 仅修改单实例 daemon 内存声明（MiB），0 恢复自动估算。
	DaemonMemoryMB *int64
	ServerPort     *int
	QueryPort      *int
	Name           *string
	StartCommand   *string
	// LaunchSpec MC 结构化启动规格 JSON（配置源明面化：startup.launchSpec 内联项写入）。
	// nil=不变；写入仅更新持久化字段并同步 Worker 下次启动规格，不在 Update 内重派生 start_command
	// （start_command 由 Create 派生，二者保持一致由调用方负责）。
	LaunchSpec   *string
	AutoStart    *bool
	AutoRestart  *bool
	JDKID        *uint
	EnvVars      *map[string]string
	Tags         *[]string
	ExpectedTags *[]string
	// Role 实例角色（backend/proxy/universal/beacon）；nil=不变。
	// 允许改角色是为了纠正建实例时的误选（如把 BungeeCord 建成了 backend，
	// 导致群组拓扑与注册关系都认不出它是代理）。变更只写本表，不做级联：
	// 原为 proxy 的 server_registrations 保留，避免误删运维数据。
	//
	// 与 Type 的约束：改 role=beacon 会强制把 type 归一为 generic，并把 probe_port 归零；
	// 改为不适用探针的 role/type 时 probe_port 一并归零。见 Update 内的不变量收口。
	Role *model.InstanceRole
	// Type 实例类型（minecraft_java/generic）；nil=不变。
	//
	// 用途：role 与 type 是**两个独立字段**，改 role 不会替调用方猜测 type。
	// 特别是「beacon→backend」时实例的 type 仍是 generic（Beacon 搭建/幂等回填会把它归一为
	// generic），此时若要恢复为可加载探针的 MC 服务端，必须**同时显式**传 Type=minecraft_java
	// ——否则实例会永久停留在 IsProbeApplicable=false，且此前无任何 API 可修回（本字段即为修回入口）。
	// 非法值直接拒绝（不静默回落）。role=beacon 时本字段被忽略并强制归一为 generic（硬不变量）。
	Type *model.InstanceType
	// CPULimit/MemLimitMB/DiskLimitMB 是 docker 模式资源限额；nil=不变，0=清除限制。
	CPULimit    *float64
	MemLimitMB  *int64
	DiskLimitMB *int64
	// ConsoleEncoding 控制台编码显式配置；nil=不变。合法值：""/auto/utf8/gbk。
	ConsoleEncoding *string
}

// 接管和拓扑同步也可能更新标签。拒绝用先前读取的标签覆盖并发绑定。
func (s *InstanceService) instanceUpdateQuery(i *model.Instance, f UpdateInstanceFields) *gorm.DB {
	q := s.db.Model(i)
	if f.Tags != nil {
		q = q.Where("COALESCE(tags,'')=?", i.Tags)
	}
	return q
}

// Update 更新实例配置。各字段为 nil 时表示不变。
func (s *InstanceService) Update(id uint, f UpdateInstanceFields) (*model.Instance, error) {
	releaseOperation := s.acquireInstanceOperation(id)
	defer releaseOperation()
	if opHold(s.db, id) || applyingPair(s.db, id) {
		return nil, ErrDeskBlocked
	}

	instance, err := s.GetByID(id)
	if err != nil {
		return nil, err
	}

	if instance.ImportState != "" {
		return nil, ErrImportNotReady
	}

	// 推送判定要在写入**前**取旧值：GORM 的 Updates(map) 会把新值反射写回 instance 指针，
	// 写入后再读 instance 已是新值，改名/改归属的比较必然相等（会静默漏推）。
	if f.Tags != nil {
		if f.ExpectedTags != nil && !sameTags(model.ParseTags(instance.Tags), *f.ExpectedTags) {
			return nil, ErrInstanceTagsChanged
		}
		proposed := *instance
		raw, _ := json.Marshal(model.NormalizeTags(*f.Tags))
		proposed.Tags = string(raw)
		before, after := classifyTarget(instance), classifyTarget(&proposed)
		if before.production && (!after.production || deskEnvironment(instance) == "prod" && deskEnvironment(&proposed) != "prod") {
			return nil, ErrProductionConfirmation
		}
		bound := before.environment != "" || before.namespace != "" || s.deployment != nil && s.deployment.Role == ProductionPlane
		changedRoute := before.environment != after.environment || before.namespace != after.namespace || bound && before.alias != after.alias
		if s.deployment != nil && (before.conflict || changedRoute || !s.deployment.accepts(&proposed)) {
			return nil, ErrPlaneMismatch
		}
		if deskEnvironment(instance) == "staging" && deskEnvironment(&proposed) != "staging" {
			return nil, ErrProductionConfirmation
		}
	}
	prevName, prevRole, prevTags := instance.Name, instance.Role, instance.Tags

	updates := map[string]interface{}{}
	if f.Name != nil {
		updates["name"] = *f.Name
	}
	if f.StartCommand != nil {
		sanitized := sanitizeStartCommand(*f.StartCommand)
		updates["start_command"] = sanitized
	}
	if f.LaunchSpec != nil {
		if spec, err := parseLaunchSpec(*f.LaunchSpec); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidLaunchSpec, err)
		} else if spec != nil {
			derived, derr := deriveStartCommand(spec)
			if derr != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidLaunchSpec, derr)
			}
			// 与 Create 同语义：结构化规格是启动命令的权威来源，派生结果必须落库——
			// 只存规格不写命令会让 Worker 下发沿用旧命令，重启后规格根本不生效。
			updates["start_command"] = sanitizeStartCommand(derived)
		}
		updates["launch_spec"] = *f.LaunchSpec
	}
	if f.AutoStart != nil {
		updates["auto_start"] = *f.AutoStart
	}
	if f.AutoRestart != nil {
		updates["auto_restart"] = *f.AutoRestart
	}
	if f.JDKID != nil {
		updates["jdk_id"] = *f.JDKID
	}
	if f.Role != nil {
		// 与 Create 的 grandfather 语义刻意不同：Create 对未指定/非法值静默回落 universal
		// （兼容不传 role 的既有创建路径）；Update 是用户显式改角色，静默回落会让调用方
		// 误以为改成功，故非法值直接拒绝。
		if !model.ValidInstanceRole(*f.Role) {
			return nil, fmt.Errorf("%w: %s", ErrInvalidInstanceRole, *f.Role)
		}
		updates["role"] = *f.Role
	}
	if f.Type != nil {
		// 与 role 同口径：显式改 type 时非法值直接拒绝，静默回落会让调用方误以为改成功。
		if !model.ValidInstanceType(*f.Type) {
			return nil, fmt.Errorf("%w: %s", ErrInvalidInstanceType, *f.Type)
		}
		updates["type"] = *f.Type
	}
	if f.ConsoleEncoding != nil {
		if !validConsoleEncoding(*f.ConsoleEncoding) {
			return nil, fmt.Errorf("%w: %s（合法值 auto/utf8/gbk）", ErrInvalidConsoleEncoding, *f.ConsoleEncoding)
		}
		updates["console_encoding"] = normalizeConsoleEncoding(*f.ConsoleEncoding)
	}
	if f.DaemonMemoryMB != nil {
		if f.EnvVars != nil {
			return nil, fmt.Errorf("daemonMemoryMb 与 envVars 不可同时更新")
		}
		command, ok := updates["start_command"].(string)
		if !ok {
			command = instance.StartCommand
		}
		env, err := patchDaemonMemory(instance, command, *f.DaemonMemoryMB)
		if err != nil {
			return nil, err
		}
		f.EnvVars = &env
	}
	if f.EnvVars != nil {
		raw, err := json.Marshal(*f.EnvVars)
		if err != nil {
			return nil, fmt.Errorf("序列化实例环境变量失败: %w", err)
		}
		updates["env_vars"] = string(raw)
	}
	if f.Tags != nil {
		// 规范化后持久化为 JSON；空集合落 "null"，ParseTags 读回为空，等价清空标签。
		raw, err := json.Marshal(model.NormalizeTags(*f.Tags))
		if err != nil {
			return nil, fmt.Errorf("序列化实例标签失败: %w", err)
		}
		updates["tags"] = string(raw)
	}
	// docker 资源限额：传指针即写入（含 0=清除限制）。变更对下一次启动生效（启动时随 spec 定型）。
	if f.CPULimit != nil {
		updates["cpu_limit"] = normalizeCPULimit(*f.CPULimit)
	}
	if f.MemLimitMB != nil {
		updates["mem_limit_mb"] = normalizeResourceLimitMB(*f.MemLimitMB)
	}
	if f.DiskLimitMB != nil {
		updates["disk_limit_mb"] = normalizeResourceLimitMB(*f.DiskLimitMB)
	}

	// 不变量收口：role 与 type/probe_port 必须自洽，且**与创建路径共用同一口径**，
	// 否则「改 role」会把探索路径刚消灭的脏值（beacon 的 type=minecraft_java）重新制造出来。
	//
	// 此前缺陷：
	//   - role→beacon 只写 role、不归一 type，仍留 minecraft_java；也不归零 probe_port；
	//   - beacon→backend 时 type 仍是 generic（归一回填所致），而 UpdateInstanceFields 没有 Type 字段，
	//     该实例永久 IsProbeApplicable=false 且无 API 可修回（本块 + 上面的 f.Type 即为修回入口）。
	//
	// 归一规则（复用 model.NormalizeInstanceType，role=beacon ⇒ type=generic）只保证必要约束，
	// 不反向强推 minecraft_java（generic 对 universal/backend/proxy 均合法）。
	// 仅在调用方传了 role/type 时收口：未触碰这两者的普通更新（改名/标签/限额等）不产生额外副作用，
	// 历史脏值由 database 启动期幂等归正兜底。
	if f.Role != nil || f.Type != nil {
		effRole := instance.Role
		if f.Role != nil {
			effRole = *f.Role
		}
		effType := instance.Type
		if f.Type != nil {
			effType = *f.Type
		}
		// 这一步同时修正「已传 type=minecraft_java 但 role 为 beacon」的被忽略写入。
		normType := model.NormalizeInstanceType(effType, effRole)
		if normType != instance.Type {
			updates["type"] = normType
		} else {
			// 归一后与现值一致：撤掉此前按 f.Type 写入的值，避免把 type 改回脏值。
			delete(updates, "type")
		}
		// probe_port 随适用性单向收敛：不适用（代理/Beacon/通用二进制）一律归零，防改 role 后
		// 残留一个永不被采集的探针端口。反向不在此补分配——probe_port=0 是「探针未部署」的合法
		// 状态（与 Create 的手工 API 路径一致），端口在安装探针时经 EnsureProbePort 懒分配。
		if !model.IsProbeApplicable(normType, effRole) && instance.ProbePort != 0 {
			updates["probe_port"] = 0
		}
	}

	portUpdate := f.ServerPort != nil || f.QueryPort != nil
	if portUpdate {
		if err := s.updateStoppedPorts(instance, f, updates); err != nil {
			return nil, err
		}
	} else if len(updates) > 0 {
		result := s.instanceUpdateQuery(instance, f).Updates(updates)
		if result.Error != nil {
			return nil, fmt.Errorf("更新实例失败: %w", result.Error)
		}
		if f.Tags != nil && result.RowsAffected != 1 {
			return nil, ErrInstanceTagsChanged
		}
	}

	updated, err := s.GetByID(id)
	if err != nil {
		return nil, err
	}
	launchSpecChanged := f.StartCommand != nil || f.LaunchSpec != nil || f.AutoRestart != nil || f.JDKID != nil || f.EnvVars != nil || f.ConsoleEncoding != nil
	if (portUpdate || launchSpecChanged) && s.pool != nil {
		// 保存只更新 Worker 的下次启动规格，不触发任何生命周期动作；同步失败由后续 Start/Restart 重注册兜底。
		if err := s.registerOnWorkerLocked(updated); err != nil {
			slog.Warn("实例启动规格已保存但同步在线 Worker 失败", "instanceId", updated.UUID, "error", err)
		}
	}

	// 拓扑推送（§3.1）：只推**幂等语义变更**——改名（serverId 语义变更）与改归属
	// （role/tags 影响区服分派）。其它字段（启动命令/环境变量/JDK/资源限额）属实例内部配置，
	// 不改变拓扑，推了只是噪声。
	//
	// 两个维度同时变更只推一次：一次注册携带改名后的完整归属，Beacon 按 serverId 幂等 upsert，
	// 推两次纯属浪费。未配置协同时内部直接返回，本函数的成功返回不受其影响。
	if f.Name != nil || f.Role != nil || f.Tags != nil {
		renamed := f.Name != nil && strings.TrimSpace(*f.Name) != strings.TrimSpace(prevName)
		reowned := (f.Role != nil && *f.Role != prevRole) ||
			(f.Tags != nil && !sameTags(model.ParseTags(prevTags), *f.Tags))
		if event := beaconUpdateEvent(renamed, reowned); event != "" {
			s.pushTopologyAsync(event, updated)
		}
	}
	return updated, nil
}

// deleteStopSettleInterval / deleteStopSettleMargin 是删除编排的停止收敛节奏。
// StopInstance 对 daemon 策略是「发起停止」即返回（wrapper 端优雅关服、超时强杀进程树兜底），
// 进程真正退出并释放文件锁可能滞后整个优雅停止窗口，Windows 上 Worker 的 RemoveAll 在此
// 窗口内会撞锁失败——删除编排在窗口内按 interval 重试清理，而非把「删除失败请重试」抛给用户；
// margin 是优雅停止超时之外的额外等待余量。测试经这两个变量缩短节奏。
var (
	deleteStopSettleInterval = 2 * time.Second
	deleteStopSettleMargin   = 15 * time.Second
)

// Delete 删除实例。运行中/启动中/停止中的实例先同步停止（：Worker 侧优雅停，
// 超时强杀进程树），停成才继续删；停不成中止删除并返回可操作错误——此前 CP 删记录而
// Worker 运行态守卫拒杀进程，DB 与现实脱钩，java 进程沦为无主孤儿继续占端口。
// 随后经 gRPC 让 Worker 清理实例数据（工作目录 + 派生索引 + 注册表条目），成功后再删记录，
// 兑现删除确认文案「所有数据将被删除」；否则系统分配的 hash 后缀目录不复用，
// 反复建删会无限堆积孤儿目录。清理失败则中止删除（记录保留可重试），不静默孤儿化。
func (s *InstanceService) Delete(id uint) error {
	return s.deleteInternal(id, 0)
}

// DeleteForExpectedNode Agent 专用删除：锁内重验 node 归属，变化则拒绝。
func (s *InstanceService) DeleteForExpectedNode(id, expectedNodeID uint) error {
	if expectedNodeID == 0 {
		return fmt.Errorf("expectedNodeID 无效")
	}
	return s.deleteInternal(id, expectedNodeID)
}

func (s *InstanceService) deleteInternal(id, expectedNodeID uint) error {
	releaseOperation := s.acquireInstanceOperation(id)
	defer releaseOperation()
	if opHold(s.db, id) || applyingPair(s.db, id) {
		return ErrDeskBlocked
	}

	instance, err := s.GetByID(id)
	if err != nil {
		return err
	}
	if expectedNodeID != 0 && instance.NodeID != expectedNodeID {
		return ErrAgentForbidden
	}
	if instance.ImportState == model.ImportStatePending {
		return ErrImportPending
	}
	if instance.RuntimeDriftPID > 0 && !instance.WorkDirInPlace {
		return fmt.Errorf("%w: 工作目录存在未纳管进程（PID %d），请先核对并接管后再删除", ErrInstanceRunning, instance.RuntimeDriftPID)
	}
	if instance.Status == model.InstanceStatusDamaged || instance.ProvisionSpec != "" || strings.HasPrefix(instance.StatusReason, "搭建中") {
		if err := ensureProvisionIdle(s.db, id); err != nil {
			return err
		}
	}
	stoppedForDelete := false
	switch instance.Status {
	case model.InstanceStatusRunning, model.InstanceStatusStarting, model.InstanceStatusStopping:
		if err := s.stopForDelete(instance); err != nil {
			return err
		}
		stoppedForDelete = true
	}

	// N-6：先算好该实例快照底链的清理计划，事务内据此清理。
	//
	// 时序：必须在事务**之前**算（事务会删掉这些 Backup 行，行没了就查不到依赖关系）。
	snapshotCleanup := s.planSnapshotCleanup(instance.ID)

	if err := s.removeWorkerDataSettled(instance, stoppedForDelete); err != nil {
		return fmt.Errorf("清理实例数据失败: %w", err)
	}

	if err := s.db.Transaction(func(tx *gorm.DB) error {
		// 资源分组与控制台目录独立存储，必须在同一事务中清理两种关联。
		if err := tx.Where("instance_id = ?", id).Delete(&model.GroupInstance{}).Error; err != nil {
			return err
		}
		if err := tx.Where("instance_id = ?", id).Delete(&model.InstanceGroupMember{}).Error; err != nil {
			return err
		}
		// 级联删除群组服关系：作为代理或后端的注册记录、群组成员关系。
		tx.Where("proxy_id = ? OR backend_id = ?", id, id).Delete(&model.ServerRegistration{})
		tx.Where("instance_id = ?", id).Delete(&model.NetworkMember{})
		// 级联清理崩溃快照。
		tx.Where("instance_id = ?", id).Delete(&model.InstanceCrashSnapshot{})
		// 级联清理二进制版本绑定：绑定以 instance_id 为外键语义、无 DB 级 FK，
		// 不显式清会残留成孤儿行——实例 UUID 重建（同名新建）时可能被误认作既有绑定，
		// 使「当前版本」显示上一次实例的制品（真机发现：删实例后 instance_binary_bindings 仍留痕）。
		tx.Where("instance_id = ?", id).Delete(&model.InstanceBinaryBinding{})
		// N-6：级联清理实例快照与其**快照专属**底链（origin=snapshot）。
		//
		// 缺陷现场：原先这里只清上面四张表，快照行与其底链全部滞留。而 B-1 让
		// origin='snapshot' 的底链豁免 backup.retention_days，快照自身的保留策略又只对
		// **现存快照行**生效（按 created_at/条数裁，与实例是否存活无关）——删了实例后
		// 这批底链既不被实例清理、也不再被任何策略扫描到，记录只增不减（B-1 的新泄漏路径）。
		//
		// 手工备份（origin=''）一律不动：它们有独立的保留策略（backup.retention_days），
		// 误删就是替用户销毁数据。
		tx.Where("instance_id = ?", id).Delete(&model.InstanceSnapshot{})
		// R9：计划在事务外算出，与事务内执行之间存在 TOCTOU 窗口——期间用户可能新建
		// 增量备份把某条底链占为 parent。此处复算一次可删集合（删除语句自带
		// NOT EXISTS 判定，不在两条语句间留窗口），避免绕过 BackupService.Delete
		// 的「拒删有子备份」护栏而割裂用户的增量链。
		if deletable := deletableBacklinkIDsInTx(tx, snapshotCleanup.deletable); len(deletable) > 0 {
			tx.Where("id IN ?", deletable).Delete(&model.Backup{})
		}
		// R27：**在同一事务内**把剩下仍残留的 origin=snapshot 底链降级为普通备份。
		//
		// 这些行正是「被（可能刚新增的）增量备份占为父、因而没被上面删掉」的那批：
		// 快照行已在本事务内删除，它们不再需要豁免 backup.retention_days，继续挂着
		// origin=snapshot 只会让它们永久逃过唯一还在扫描它们的策略（N-6 要消除的泄漏）。
		//
		// 为什么放进事务（改动点）：原先该 UPDATE 写在**提交之后**且失败仅 slog.Warn，
		// 于是失败时实例与快照行都已删除、底链仍带 snapshot 标记且不再被任何策略扫描——
		// 泄漏以更窄的路径复活且无痕迹。放进事务后要么一起成功、要么整体回滚
		// （删除失败，用户可重试），不一致窗口消失。
		if err := demoteRemainingSnapshotBacklinksInTx(tx, id); err != nil {
			return err
		}
		// 删除实例
		return tx.Delete(&model.Instance{}, id).Error
	}); err != nil {
		return err
	}

	// 旧的单空间推送只能注册实例。删除不应重新注册已退役的服务。
	// Beacon 资产归档由明确指定命名空间的运维流程单独处理。
	return nil
}

// snapshotCleanupPlan 删实例时对快照底链的清理计划（N-6）。
type snapshotCleanupPlan struct {
	// deletable 可安全删除的底链 Backup ID（origin=snapshot，且无任何子备份依赖）。
	deletable []uint
	// demote 不能删（被子备份引用）但需回归常规裁剪的底链 Backup ID。
	demote []uint
}

// planSnapshotCleanup 计算删实例时要处理的快照底链（N-6）。必须在删除事务**之前**调用：
// 事务会删掉这些行，行没了就查不出依赖关系。
//
// 只处理 origin='snapshot' 的行。用户手工备份（origin=”）既不在本计划内、也有独立的
// backup.retention_days 裁剪，绝不能被实例删除牵连。
//
// 为什么要区分 deletable/demote：底链是**全量**基，可能已被用户的手工**增量**备份
// （的 ParentID 链）占为父。直接删除会让用户的增量备份失去基准（BackupService.Delete
// 正是为此拒绝删有子备份的行）。这类底链保留行但清除 snapshot 标记，使其回归
// backup.retention_days 的裁剪范围——泄漏仍在「有策略管辖」的集合里，而不是无主滞留。
//
// R11（失败降级方向）：本函数在**查询依赖失败**时只做保守的 `deletable` 清空，
// 不把底链放进 `demote`。计划在事务外算出、事务内据以删除（R9 的 TOCTOU 由事务内的
// 二次护栏兜住），故失败降级只需保证「不删任何东西」——把全部底链降级为普通备份会让
// 本可保持快照语义的归档在 backup.retention_days 到期后被常规裁剪清掉，
// 方向与注释「不能删的才降级」相反（demote 的语义是「被引用、删不得」）。
func (s *InstanceService) planSnapshotCleanup(instanceID uint) snapshotCleanupPlan {
	var plan snapshotCleanupPlan
	if s.db == nil || instanceID == 0 {
		return plan
	}
	var backlinkIDs []uint
	if err := s.db.Model(&model.Backup{}).
		Where("instance_id = ? AND origin = ?", instanceID, model.BackupOriginSnapshot).
		Pluck("id", &backlinkIDs).Error; err != nil || len(backlinkIDs) == 0 {
		if err != nil {
			slog.Warn("查询快照底链失败，跳过底链级联清理", "instanceId", instanceID, "error", err)
		}
		return plan
	}
	// 一次查出「被引用为父」的集合，避免逐条 COUNT。
	var referenced []uint
	if err := s.db.Model(&model.Backup{}).
		Where("parent_id IN ?", backlinkIDs).
		Distinct().Pluck("parent_id", &referenced).Error; err != nil {
		// 查不出依赖关系时保守处理：**一条都不删也不降级**（与「查不出依赖」同口径）。
		// 降级是「该底链被手工增量引用、删不得」的处置手段；查询失败不能冒充该前提，
		// 否则会把本可继续作为快照底链豁免常规裁剪的归档拖入 backup.retention_days 的
		// 裁剪范围，用户在保留期后静默丢失快照数据（只有一条 slog.Warn，无告警计数）。
		slog.Warn("查询快照底链的子备份依赖失败，本次不处理任何底链（不删也不降级）",
			"instanceId", instanceID, "backlinkCount", len(backlinkIDs), "error", err)
		return plan
	}
	blocked := make(map[uint]bool, len(referenced))
	for _, id := range referenced {
		blocked[id] = true
	}
	for _, id := range backlinkIDs {
		if blocked[id] {
			plan.demote = append(plan.demote, id)
			continue
		}
		plan.deletable = append(plan.deletable, id)
	}
	return plan
}

// deletableBacklinkIDsInTx 事务内复算「可安全删除的底链」（R9）。
//
// 为什么需要它：计划在事务外算出，到事务内执行之间存在 TOCTOU 窗口——期间用户可能
// 新建一条增量备份把某条底链占为 parent，而事务内的 `tx.Where("id IN ?").Delete(...)`
// 会绕过 `BackupService.Delete` 的「拒删有子备份」护栏，导致用户增量链断裂
// （`resolveChain` 随后报「父备份缺失」）。
//
// 实现为**删除语句自身的条件**而非先查后删：`NOT EXISTS` 子查询与 DELETE 在同一条
// 语句里求值，窗口不复存在。软删语义下子备份判定必须显式带 `deleted_at IS NULL`
// ——已软删的增量备份不再依赖该底链，不应拦住清理（否则底链永远删不掉）。
func deletableBacklinkIDsInTx(tx *gorm.DB, candidates []uint) []uint {
	if len(candidates) == 0 {
		return nil
	}
	var keep []uint
	if err := tx.Model(&model.Backup{}).
		Where("id IN ?", candidates).
		Where("NOT EXISTS (SELECT 1 FROM backups AS child WHERE child.parent_id = backups.id AND child.deleted_at IS NULL)").
		Pluck("id", &keep).Error; err != nil {
		return nil
	}
	return keep
}

// demoteRemainingSnapshotBacklinksInTx 在删除事务**内**把该实例残留的 origin=snapshot
// 底链降级为普通备份（R27），使其回归 backup.retention_days 的裁剪范围（N-6 方案②）。
//
// 这些行是「被（可能刚新增的）增量备份占为父、因而没被删除」的那批：快照行已在本事务内
// 删除，它们不再需要豁免常规裁剪，继续挂着 origin=snapshot 只会永久逃过唯一还在扫描
// 它们的策略。判据用「instance_id + origin」而非计划里的 ID 列表，自动覆盖
// 「事务内复查才发现被新增子备份保住」的行（R9）。
//
// 返回 error 由调用方回滚整个删除事务：不一致窗口就此消失（原先写在提交后、失败仅 Warn，
// 会导致实例与快照行已删而底链永久滞留且无痕迹）。
func demoteRemainingSnapshotBacklinksInTx(tx *gorm.DB, instanceID uint) error {
	return tx.Model(&model.Backup{}).
		Where("instance_id = ? AND origin = ?", instanceID, model.BackupOriginSnapshot).
		Update("origin", model.BackupOriginManual).Error
}

// stopForDelete 删除前的同步停止编排。与 Stop 的异步委托不同：删除必须确证
// 进程处置已发起且 Worker 受理，才能继续删目录/删记录，故同步调 StopInstance 并等待结果。
func (s *InstanceService) stopForDelete(instance *model.Instance) error {
	if s.protects(instance) {
		return ErrProductionConfirmation
	}

	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w：实例所属节点记录不存在，无法停止并清理 Worker 数据；已中止删除，实例记录保留", ErrInstanceRunning)
		}
		return fmt.Errorf("查找节点失败: %w", err)
	}
	if node.Status != model.NodeStatusOnline {
		return fmt.Errorf("%w：节点 %s 已离线，无法停止运行中的实例；请待节点恢复后重试删除", ErrInstanceRunning, node.Name)
	}
	if s.pool == nil {
		return fmt.Errorf("%w：节点 %s 未连接，无法停止运行中的实例；请待节点恢复后重试删除", ErrInstanceRunning, node.Name)
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return fmt.Errorf("%w：节点 %s 未连接，无法停止运行中的实例；请待节点恢复后重试删除", ErrInstanceRunning, node.Name)
	}
	if instance.Status != model.InstanceStatusStopping {
		if err := s.transition(instance.ID, model.InstanceStatusStopping, "停止"); err != nil {
			return fmt.Errorf("%w：%v", ErrInstanceRunning, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), delegateRPCTimeout("stop", s.gracefulStopTimeoutSeconds()))
	defer cancel()
	resp, err := client.Worker.StopInstance(ctx, &workerpb.InstanceActionRequest{InstanceUuid: instance.UUID})
	if err != nil {
		return fmt.Errorf("%w：停止运行中的实例失败: %v", ErrInstanceRunning, err)
	}
	if resp != nil && !resp.Success {
		if strings.Contains(resp.Error, "未运行") {
			s.updateStatusFromTo(instance.ID, model.InstanceStatusStopping, model.InstanceStatusStopped)
			return nil
		}
		return fmt.Errorf("%w：停止运行中的实例失败: %s", ErrInstanceRunning, resp.Error)
	}
	s.updateStatusFromTo(instance.ID, model.InstanceStatusStopping, model.InstanceStatusStopped)
	return nil
}

// removeWorkerDataSettled 删除前的 Worker 数据清理。与 Stop 的异步委托不同：删除必须确证
// Worker 已受理清理，才能继续删目录/删记录；刚停过的实例允许在停止收敛窗口内重试清理。
func (s *InstanceService) removeWorkerDataSettled(instance *model.Instance, stoppedForDelete bool) error {
	deadline := time.Now().Add(deleteStopSettleMargin)
	for {
		err := s.removeWorkerDataOnce(instance)
		if err == nil || !stoppedForDelete || time.Now().After(deadline) {
			return err
		}
		time.Sleep(deleteStopSettleInterval)
	}
}

func (s *InstanceService) removeWorkerDataOnce(instance *model.Instance) error {
	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("%w：实例所属节点记录不存在，无法停止并清理 Worker 数据；已中止删除，实例记录保留", ErrNodeOffline)
		}
		return fmt.Errorf("查找节点失败: %w", err)
	}
	if node.Status != model.NodeStatusOnline {
		return fmt.Errorf("%w：节点 %s 已离线，无法停止并清理 Worker 数据；已中止删除，实例记录保留",
			ErrNodeOffline, node.Name)
	}
	if s.pool == nil {
		return fmt.Errorf("%w：节点 %s 未连接，无法清理 Worker 数据；已中止删除，实例记录保留",
			ErrNodeOffline, node.Name)
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {

		return fmt.Errorf("%w：节点 %s 未连接，无法清理 Worker 数据；已中止删除，实例记录保留",
			ErrNodeOffline, node.Name)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// 就地导入实例：显式指示 Worker 跳过目录删除，
	// 原目录归用户自管。失败或中断的搬迁也不能删除可能属于别人的目标目录。
	resp, err := client.Worker.RemoveInstance(ctx, &workerpb.RemoveInstanceRequest{
		InstanceUuid: instance.UUID,
		WorkDir:      instance.WorkDir,
		SkipWorkDir:  instance.WorkDirInPlace || instance.ImportState != "",
	})
	if err != nil {
		return fmt.Errorf("gRPC RemoveInstance 失败: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("Worker 清理失败: %s", resp.Error)
	}
	if resp.WorkDirSkipped {
		// 托管区外的历史手填目录：Worker 拒绝越界删除但放行记录删除，仅告警留痕。
		slog.Warn("删除实例：Worker 跳过工作目录清理", "instanceId", instance.UUID, "reason", resp.SkipReason)
	}
	return nil
}

// Start 启动实例（委托给 Worker Node）。
func (s *InstanceService) Start(id uint) error {
	return s.startInternal(id, 0)
}

// StartForExpectedNode Agent 专用启动：锁内重验 node 归属，变化则拒绝派发。
func (s *InstanceService) StartForExpectedNode(id, expectedNodeID uint) error {
	if expectedNodeID == 0 {
		return fmt.Errorf("expectedNodeID 无效")
	}
	return s.startInternal(id, expectedNodeID)
}

func (s *InstanceService) startInternal(id, expectedNodeID uint) error {
	return s.startWithGuard(id, expectedNodeID, nil)
}

func (s *InstanceService) startWithGuard(id, expectedNodeID uint, before func(*model.Instance) error) error {
	return s.guardedStart(id, expectedNodeID, before, false)
}

// 联合交付自己的启动还必须在回调内匹配同一次停服凭据。其余启动入口均不得穿插。
func (s *InstanceService) guardedStart(id, expectedNodeID uint, before func(*model.Instance) error, paired bool) error {
	releaseOperation := s.acquireInstanceOperation(id)
	delegateOwnsOperation := false
	defer func() {
		if !delegateOwnsOperation {
			releaseOperation()
		}
	}()
	if (before == nil && opHold(s.db, id)) || (!paired && applyingPair(s.db, id)) {
		return ErrDeskBlocked
	}

	instance, err := s.GetByID(id)
	if err != nil {
		return err
	}
	if s.protects(instance) && before == nil {
		return ErrProductionConfirmation
	}
	if expectedNodeID != 0 && instance.NodeID != expectedNodeID {
		return ErrAgentForbidden
	}

	// 损毁实例不可直接启动：搭建任一阶段失败进 DAMAGED，须先「重建」复用参数重跑搭建，
	// 成功→STOPPED 再启动。返回 *PreflightError（HTTP 422）带明确原因，前端启动按钮亦禁用。
	if instance.Status == model.InstanceStatusDamaged {
		return &PreflightError{Reason: "实例已损毁（搭建未完成），请先重建再启动"}
	}

	// 在途长操作闸：搭建/导入/克隆异步化后实例秒回 STOPPED 可点启动，
	// 但核心可能还在下载、目录还在搬迁/拷贝——此时启动会得到半截工作目录。
	// 若有未终态的 provision/import/clone 任务关联本实例即拒。
	if err := longOpInFlightGate(s.db, id); err != nil {
		return err
	}

	// 内存水位预警闸（CP 侧）：按节点最近心跳预判，不足直接拒绝不下发 RPC。
	// Worker 侧启动前还有实时闸兜底（心跳数据最多滞后一个心跳周期）。
	if err := s.memoryGate(instance); err != nil {
		return err
	}

	// 启动前同步预检：转 STARTING 前同步问 Worker 校验 JDK/jar/工作目录，
	// 失败即带具体原因返回、状态不进 STARTING，终结「配置错误也要启动中→崩溃兜一圈」。
	if err := s.preflightStart(instance); err != nil {
		return err
	}

	if before != nil {
		if err := before(instance); err != nil {
			return err
		}
	} else if err := s.transition(id, model.InstanceStatusStarting, "启动"); err != nil {
		return err
	}

	// 委托给 Worker Node；生命周期锁移交给后台委托，RPC 与状态回写结束后释放。
	// 返回 false 表示控制面已进入关闭流程、委托未派出：必须显式报错——旧实现丢弃该返回值并
	// return nil，调用方拿到「成功」而 Worker 侧一步都没执行，实例停在 STARTING 直到心跳纠正。
	if !s.spawnDelegate(instance, "start", expectedNodeID, releaseOperation) {
		return fmt.Errorf("实例 %s 启动失败：控制面正在关闭，本次动作未执行", instance.UUID)
	}
	delegateOwnsOperation = true

	return nil
}

// longOpInFlightGate 拦截「工作目录尚未就绪就点启动」（二轮②补漏扩展）：
// 搭建（provision，核心下载中）/二进制搭建（binary_provision，制品取件中）/
// 导入（import，migrate 搬迁中）/克隆（clone，目录拷贝中）
// 任一未终态（pending/running）任务关联本实例即拒启，文案按 kind 区分并引导看任务中心。
// 包级函数：单实例 Start 与批量 start/restart（补漏）共用同一道闸。
func longOpInFlightGate(db *gorm.DB, instanceID uint) error {
	var kinds []string
	err := db.Model(&model.Task{}).
		Where("instance_id = ? AND kind IN ? AND state IN ?",
			instanceID,
			[]string{model.TaskKindProvision, model.TaskKindBinaryProvision, model.TaskKindImport, model.TaskKindClone, model.TaskKindWorldBackup},
			[]model.TaskState{model.TaskStatePending, model.TaskStateRunning}).
		Order("id").
		Pluck("kind", &kinds).Error
	if err != nil || len(kinds) == 0 {
		return nil // 查询异常不阻断正常启动
	}
	switch kinds[0] {
	case model.TaskKindWorldBackup:
		return fmt.Errorf("实例正在执行世界备份，请等待备份任务完成后再启动")
	case model.TaskKindImport:
		return fmt.Errorf("实例正在导入中（目录搬迁未完成），请等待任务中心的导入任务完成后再启动")
	case model.TaskKindClone:
		return fmt.Errorf("实例正在克隆中（工作目录复制未完成），请等待任务中心的克隆任务完成后再启动")
	case model.TaskKindBinaryProvision:
		return fmt.Errorf("实例正在搭建中（二进制尚未取件完成），请等待任务中心的搭建任务完成后再启动")
	default:
		return fmt.Errorf("实例正在搭建中（核心下载未完成），请等待任务中心的搭建任务完成后再启动")
	}
}

// memoryGate 启动前按节点心跳数据预判内存水位。
// 心跳过旧（>90s，节点观测不可信）或字段缺失时放行——实时判定交给 Worker 闸；
// 这里只拦「数据可信且明显塞不下」的启动，避免白走一趟 RPC 和状态翻转。
func (s *InstanceService) memoryGate(instance *model.Instance) error {
	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		return nil // 节点记录异常交给后续委托路径报错，不在闸上拦
	}
	if node.MemoryMB <= 0 || node.MemoryUsedMB <= 0 ||
		node.LastHeartbeat == nil || time.Since(*node.LastHeartbeat) > 90*time.Second {
		return nil
	}
	availMB := node.MemoryMB - node.MemoryUsedMB
	limit := effectiveMemLimitMB(instance)
	isDaemon := instance.ProcessType == model.ProcessTypeDaemon
	if isDaemon {
		// Docker 限额和历史配额收紧值不是 daemon 的启动规格。
		var env map[string]string
		if strings.TrimSpace(instance.EnvVars) != "" && json.Unmarshal([]byte(instance.EnvVars), &env) != nil {
			return &PreflightError{Reason: "无法读取实例环境变量中的内存配置"}
		}
		limits, err := memguard.DaemonLimits(env)
		if err != nil {
			return &PreflightError{Reason: err.Error()}
		}
		limit = limits.MemoryMB
	}
	required, err := memguard.LaunchMB(instance.StartCommand, limit, isDaemon)
	if err != nil {
		return &PreflightError{Reason: err.Error()}
	}
	reserve := memguard.ReserveMB(node.MemoryMB)
	if err := memguard.Check(availMB, required, reserve); err != nil {
		return fmt.Errorf("节点 %s %w", node.Name, err)
	}
	return nil
}

// Stop 停止实例（委托给 Worker Node）。
func (s *InstanceService) Stop(id uint) error {
	return s.stopInternal(id, 0)
}

// StopForExpectedNode Agent 专用停止：锁内重验 node 归属。
func (s *InstanceService) StopForExpectedNode(id, expectedNodeID uint) error {
	if expectedNodeID == 0 {
		return fmt.Errorf("expectedNodeID 无效")
	}
	return s.stopInternal(id, expectedNodeID)
}

func (s *InstanceService) stopInternal(id, expectedNodeID uint) error {
	releaseOperation := s.acquireInstanceOperation(id)
	delegateOwnsOperation := false
	defer func() {
		if !delegateOwnsOperation {
			releaseOperation()
		}
	}()
	if opHold(s.db, id) || applyingPair(s.db, id) {
		return ErrDeskBlocked
	}

	instance, err := s.GetByID(id)
	if err != nil {
		return err
	}
	if s.protects(instance) {
		return ErrProductionConfirmation
	}
	if expectedNodeID != 0 && instance.NodeID != expectedNodeID {
		return ErrAgentForbidden
	}

	if err := s.transition(id, model.InstanceStatusStopping, "停止"); err != nil {
		return err
	}

	// 同 Start：委托未派出（控制面关闭中）时必须报错，不能丢弃返回值当作已受理。
	if !s.spawnDelegate(instance, "stop", expectedNodeID, releaseOperation) {
		return fmt.Errorf("实例 %s 停止失败：控制面正在关闭，本次动作未执行", instance.UUID)
	}
	delegateOwnsOperation = true
	return nil
}

// Restart 重启实例。
func (s *InstanceService) Restart(id uint) error {
	return s.restartInternal(id, 0)
}

// RestartForExpectedNode Agent 专用重启：锁内重验 node 归属。
func (s *InstanceService) RestartForExpectedNode(id, expectedNodeID uint) error {
	if expectedNodeID == 0 {
		return fmt.Errorf("expectedNodeID 无效")
	}
	return s.restartInternal(id, expectedNodeID)
}

func (s *InstanceService) restartInternal(id, expectedNodeID uint) error {
	releaseOperation := s.acquireInstanceOperation(id)
	delegateOwnsOperation := false
	defer func() {
		if !delegateOwnsOperation {
			releaseOperation()
		}
	}()
	if opHold(s.db, id) || applyingPair(s.db, id) {
		return ErrDeskBlocked
	}

	instance, err := s.GetByID(id)
	if err != nil {
		return err
	}
	if s.protects(instance) {
		return ErrProductionConfirmation
	}
	if expectedNodeID != 0 && instance.NodeID != expectedNodeID {
		return ErrAgentForbidden
	}

	// 重启最终会重新启动实例，必须与 Start 共用同一道长操作闸；所有复用 Restart 的入口自动覆盖。
	if err := longOpInFlightGate(s.db, id); err != nil {
		return err
	}

	// 重启 = 停止 + 启动，启动侧守卫必须同样生效（真机：代理后端注册被清空后点「重启」
	// 绕过启动预检，BungeeCord 读到空 servers 立崩、JVM 非 daemon 线程残留假活成僵尸）。
	// DAMAGED 守卫与启动预检（节点连通 / jar / JDK / 代理后端）与 Start 同栈；
	// 内存水位闸刻意不进重启——旧进程随即释放同额内存，按新增启动计算会误拒。
	if instance.Status == model.InstanceStatusDamaged {
		return &PreflightError{Reason: "实例已损毁（搭建未完成），请先重建再启动"}
	}
	if err := s.preflightStart(instance); err != nil {
		return err
	}

	// 状态分支：「有活进程可停」才走重启的两段式（停止 → 启动）。
	//
	// 为什么不在 validTransitions 里放行 STOPPED/CRASHED → STOPPING：允许表是所有调用方
	// （前端按钮态、Agent、定时任务）共享的「这个状态能做什么」的事实源。放行后「停止」
	// 这类对无进程实例毫无意义的动作也显得合法，会真向 Worker 下发一条没有对象的停止委托
	// （换来「未运行」类噪音失败）；真正要修的只是「重启」这一个复合动作在无进程时该怎么走。
	// 故分支就写在这里，允许表原样不动。
	if !hasLiveProcess(instance.Status) {
		// STOPPED / CRASHED 没有进程可重启：Worker 侧下发 restart 只会得到「未运行」类失败。
		// 语义上「重启一个已停止/崩溃的实例」就是启动，因此跳过停止阶段，改走启动路径：
		// 保留启动侧全部守卫（上面的长操作闸 + DAMAGED + 预检，均已执行）与 transition 对
		// status_reason 的清空，只把目标状态换成 STARTING、委托动作换成 start
		// （Worker 的 start 分支会先等上一代进程退出，仍能处理残留进程）。
		//
		// 内存水位闸此处仍不参与：与运行中实例的重启同口径保留，避免同一入口因状态不同
		// 而产生两套拒绝标准。
		if err := s.transition(id, model.InstanceStatusStarting, "重启-启动"); err != nil {
			return err
		}
		// 同 Start：委托未派出（控制面关闭中）时必须报错，不能丢弃返回值当作已受理。
		if !s.spawnDelegate(instance, "start", expectedNodeID, releaseOperation) {
			return fmt.Errorf("实例 %s 重启失败：控制面正在关闭，本次动作未执行", instance.UUID)
		}
		delegateOwnsOperation = true
		return nil
	}

	if err := s.transition(id, model.InstanceStatusStopping, "重启-停止"); err != nil {
		return err
	}

	// 同 Start：委托未派出（控制面关闭中）时必须报错，不能丢弃返回值当作已受理。
	if !s.spawnDelegate(instance, "restart", expectedNodeID, releaseOperation) {
		return fmt.Errorf("实例 %s 重启失败：控制面正在关闭，本次动作未执行", instance.UUID)
	}
	delegateOwnsOperation = true
	return nil
}

// hasLiveProcess 判断该状态下是否存在「可以被停止/重启」的进程。
//
// 只有 STOPPED（已彻底停止）与 CRASHED（进程已消失）没有活进程；STARTING / RUNNING /
// STOPPING 都意味着进程存在或即将存在（停止在途仍需按停止链路走）。DAMAGED 属搭建未完成，
// 由 Restart 自己的守卫拦下，不在此列——即便误入也因缺少合法转换而被状态机拒绝。
func hasLiveProcess(status model.InstanceStatus) bool {
	switch status {
	case model.InstanceStatusStopped, model.InstanceStatusCrashed:
		return false
	default:
		return true
	}
}

// Kill 强制终止实例。
func (s *InstanceService) Kill(id uint) error {
	return s.killInternal(id, 0)
}

// KillForExpectedNode Agent 专用强杀：锁内重验 node 归属，变化则拒绝派发。
func (s *InstanceService) KillForExpectedNode(id, expectedNodeID uint) error {
	if expectedNodeID == 0 {
		return fmt.Errorf("expectedNodeID 无效")
	}
	return s.killInternal(id, expectedNodeID)
}

func (s *InstanceService) killInternal(id, expectedNodeID uint) error {
	releaseOperation := s.acquireInstanceOperation(id)
	delegateOwnsOperation := false
	defer func() {
		if !delegateOwnsOperation {
			releaseOperation()
		}
	}()
	if opHold(s.db, id) || applyingPair(s.db, id) {
		return ErrDeskBlocked
	}

	instance, err := s.GetByID(id)
	if err != nil {
		return err
	}
	if s.protects(instance) {
		return ErrProductionConfirmation
	}
	if expectedNodeID != 0 && instance.NodeID != expectedNodeID {
		return ErrAgentForbidden
	}

	// 强制终止仍允许打断卡住的启动或停止，但受理不等于进程已退出。
	// 在回执到达前保护 STOPPING，失败沿用同一条节点状态复核路径。
	if instance.Status == model.InstanceStatusDamaged {
		return ErrInvalidTransition
	}
	if err := beginLifecycle(s.db, instance, model.InstanceStatusStopping, delegateRPCTimeout("kill", 0)); err != nil {
		return err
	}

	// 同 Start：委托未派出（控制面关闭中）时必须报错，不能丢弃返回值当作已受理。
	if !s.spawnDelegate(instance, "kill", expectedNodeID, releaseOperation) {
		return fmt.Errorf("实例 %s 强制终止失败：控制面正在关闭，本次动作未执行", instance.UUID)
	}
	delegateOwnsOperation = true
	return nil
}

// adoptRuntimeTimeout 是「接管外来运行时」CP 侧 RPC 截止时间。
// Worker 侧需先优雅停止外来进程（等待退出，超时升级 SIGKILL 进程树）再以受管方式重新拉起，
// 故预算须覆盖「一次优雅停止 + 一次启动」，取较宽裕的 60s。
const adoptRuntimeTimeout = 60 * time.Second

// AdoptForeignRuntime 接管实例工作目录下的外来活进程：委托 Worker 先停外来进程再以受管方式拉起。
//
// 与 Start/Kill 同源：取实例 → 取节点 → 取 pool client → 下发 RPC → 失败写 status_reason。
// 差异在反馈方式——接管需要立刻告知结果是「已接管」还是「失败原因」，故走**同步**委托（与
// SendCommand/InspectManagedProcess 一致），不在后台异步回写；失败即把原因落 status_reason 并返回错误。
// 成功后 Worker 已持有受管进程，CP 同步清漂移标记 + 置 RUNNING，使面板无需等待下一拍心跳即见结果。
func (s *InstanceService) AdoptForeignRuntime(id uint) error {
	// 与其它生命周期操作共用同一把单实例锁：接管内含「停进程 + 拉起进程」，不得与删除/启停并发穿叉。
	releaseOperation := s.acquireInstanceOperation(id)
	defer releaseOperation()
	if opHold(s.db, id) || applyingPair(s.db, id) {
		return ErrDeskBlocked
	}

	instance, _, client, err := s.managedProcessClient(id)
	if err != nil {
		return err
	}

	if err := importReady(instance); err != nil {
		return err
	}
	if instance.Status != model.InstanceStatusStopped && instance.Status != model.InstanceStatusCrashed {
		return ErrInvalidTransition
	}
	if err := longOpInFlightGate(s.db, id); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), adoptRuntimeTimeout)
	defer cancel()

	// 随附生效限额（N-3 口径）：Worker 接管内部复用启动逻辑，docker 实例的 cgroup 限额须在此送达，
	// 不依赖「启动前的幂等重注册一定成功」。
	resp, err := client.Worker.AdoptForeignRuntime(ctx, &workerpb.InstanceActionRequest{
		InstanceUuid: instance.UUID,
		WithLimits:   true,
		CpuLimit:     effectiveCPULimit(instance),
		MemLimitMb:   effectiveMemLimitMB(instance),
	})
	if err != nil {
		reason := "接管外来运行时失败: " + err.Error()
		s.updateStatusReasonOnly(instance.ID, reason)
		return errors.New(reason)
	}
	if resp == nil || !resp.Success {
		reason := "接管外来运行时失败: " + resp.GetError()
		s.updateStatusReasonOnly(instance.ID, reason)
		return errors.New(reason)
	}

	// 接管成功：Worker 已停外来进程并以受管方式拉起。清漂移标记 + 置 RUNNING、清崩溃原因。
	// 直接置态（不经状态机）：接管是「把平台外的运行态收编回平台」的逃生式对齐，与 Kill 同类，
	// 不受 validTransitions 约束；下一拍心跳会以 Worker 上报再次正向对齐，此处即时回写只为面板即时可见。
	if err := s.db.Model(&model.Instance{}).Where("id = ?", id).
		Updates(map[string]any{
			"status":                model.InstanceStatusRunning,
			"status_reason":         "",
			"runtime_drift_pid":     int64(0),
			"runtime_drift_cmdline": "",
			"runtime_drift_at":      nil,
		}).Error; err != nil {
		return fmt.Errorf("接管成功但回写状态失败: %w", err)
	}

	slog.Info("已接管实例外来运行时", "instanceId", instance.UUID)
	return nil
}

// SendCommand 向运行中的实例下发一行控制台命令（复用既有 SendCommand RPC）。
// 仅 RUNNING 实例可下发（其它状态进程 stdin 不存在，返回 ErrInstanceNotRunning）；命令不改变实例状态。
// 与 Start/Stop 的异步委托不同：命令需即时反馈成功/失败，故走同步委托（与 GetMetrics 一致），
// 不经 spawnDelegate，因此测试中 Shutdown 禁用异步委托后仍可观测结果。
func (s *InstanceService) SendCommand(id uint, command string) error {
	if opHold(s.db, id) || applyingPair(s.db, id) {
		return ErrDeskBlocked
	}
	return s.sendCommandInternal(id, command, 0)
}

// SendCommandForExpectedNode Agent 专用命令：重验 node 归属后同步下发。
func (s *InstanceService) SendCommandForExpectedNode(id uint, command string, expectedNodeID uint) error {
	if expectedNodeID == 0 {
		return fmt.Errorf("expectedNodeID 无效")
	}
	if opHold(s.db, id) || applyingPair(s.db, id) {
		return ErrDeskBlocked
	}
	return s.sendCommandInternal(id, command, expectedNodeID)
}

func (s *InstanceService) sendCommandInternal(id uint, command string, expectedNodeID uint) error {
	instance, err := s.GetByID(id)
	if err != nil {
		return err
	}
	if s.protects(instance) && (deskEnvironment(instance) != "prod" || productionCommand(command)) {
		return ErrProductionConfirmation
	}
	if expectedNodeID != 0 && instance.NodeID != expectedNodeID {
		return ErrAgentForbidden
	}
	if instance.Status != model.InstanceStatusRunning {
		return fmt.Errorf("%w：当前状态 %s", ErrInstanceNotRunning, instance.Status)
	}

	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		return fmt.Errorf("查找节点失败: %w", err)
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return fmt.Errorf("节点 %s 未连接", node.UUID)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resp, err := client.Worker.SendCommand(ctx, &workerpb.SendCommandRequest{
		InstanceUuid: instance.UUID,
		Command:      command,
	})
	if err != nil {
		return fmt.Errorf("gRPC SendCommand 失败: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("Worker SendCommand 失败: %s", resp.Error)
	}
	return nil
}

// registerOnWorker 在单实例生命周期锁内重读当前记录后注册，拒绝删除后的旧实例指针重新登记 Worker。
func (s *InstanceService) registerOnWorker(instance *model.Instance) error {
	releaseOperation := s.acquireInstanceOperation(instance.ID)
	defer releaseOperation()

	current, err := s.GetByID(instance.ID)
	if err != nil || current.UUID != instance.UUID {
		return ErrInstanceNotFound
	}
	return s.registerOnWorkerLocked(current)
}

// EnsureProbePort 确保实例已分配探针 /metrics 端口（补口，真机：导入实例装探针后监控永无数据）。
// 导入/历史实例不经 allocPortsForNode，probe_port 保持 0：探针 config 被写成 port: 0（探针绑 OS 随机端口），
// Worker 心跳又按 ProbePort>0 过滤采集，形成「探针桥已连接但监控永无数据」的静默断链。
// 已有端口时幂等直返（changed=false）；否则分配、落库并幂等重注册 Worker（刷新其内存表 ProbePort，
// 使下一拍心跳立即采集，无需等待实例重启）。重注册失败不阻断（Worker 离线时下次启动/重连重推补齐）。
func (s *InstanceService) EnsureProbePort(instance *model.Instance) (changed bool, err error) {
	// 防御性守卫：不适用探针的实例（代理/Beacon/通用二进制）永不补分配探针端口。
	// 否则会为这类实例写回一个永远不会被采集的 probe_port，并让调用方误以为「探针端口已就绪」。
	if !model.IsProbeApplicable(instance.Type, instance.Role) {
		return false, nil
	}
	if instance.ProbePort > 0 {
		return false, nil
	}
	release := s.acquireInstanceOperation(instance.ID)
	defer release()

	// 锁内重读：并发部署/删除期间状态可能已变；重读后仍缺端口才补口。
	current, err := s.GetByID(instance.ID)
	if err != nil {
		return false, err
	}
	if err := importReady(current); err != nil {
		return false, err
	}
	if current.ProbePort > 0 {
		instance.ProbePort = current.ProbePort
		return false, nil
	}
	// 节点级端口分配互斥：占用快照 + 探针端口落库全程持锁，防同节点跨实例并发
	// 补口选中同一端口（实例级操作锁只防同实例重入）。重注册（网络 IO）不持锁。
	var port int
	releaseAlloc := s.lockNodePortAlloc()
	allocErr := func() error {
		p, err := allocProbePortForNode(s.db, current.NodeID)
		if err != nil {
			return fmt.Errorf("为实例 %s 补分配探针端口失败: %w", current.Name, err)
		}
		if err := s.db.Model(&model.Instance{}).Where("id = ?", current.ID).Update("probe_port", p).Error; err != nil {
			return fmt.Errorf("持久化探针端口失败: %w", err)
		}
		port = p
		return nil
	}()
	releaseAlloc()
	if allocErr != nil {
		return false, allocErr
	}
	current.ProbePort = port
	instance.ProbePort = port
	slog.Info("已为缺探针端口实例补分配端口", "instanceId", current.ID, "name", current.Name, "probePort", port)

	// 幂等重注册：Worker 侧「已存在」分支刷新内存表 ProbePort（含运行中实例），心跳下一拍即采集。
	if regErr := s.registerOnWorkerLocked(current); regErr != nil {
		slog.Warn("补分配探针端口后重注册 Worker 失败（不阻断部署；下次启动/重连重推自动补齐）",
			"instanceId", current.UUID, "probePort", port, "error", regErr)
	}
	return true, nil
}

// registerOnWorkerLocked 注册当前实例；调用方必须持有对应实例生命周期锁。
func (s *InstanceService) registerOnWorkerLocked(instance *model.Instance) error {
	return s.registerOnWorkerContext(s.bgCtx, instance)
}

func (s *InstanceService) registerOnWorkerContext(parent context.Context, instance *model.Instance) error {
	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		return fmt.Errorf("查找节点失败: %w", err)
	}

	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return fmt.Errorf("节点 %s 未连接", node.UUID)
	}

	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	spec, err := s.buildCreateInstanceRequest(instance)
	if err != nil {
		return err
	}

	resp, err := client.Worker.CreateInstance(ctx, spec)
	if err != nil {
		return fmt.Errorf("Worker CreateInstance 失败: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("Worker CreateInstance 失败: %s", resp.Error)
	}
	return nil
}

// buildCreateInstanceRequest 把一条实例模型翻译成下发给 Worker 的实例规格。
// 解出 EnvVars JSON、解析绑定 JDK 安装路径（注入 JAVA_HOME/PATH）、派生优雅停止命令、
// 计算 docker 端口映射。registerOnWorker（单实例补注册）与 ResyncNode（重连整节点重推）
// 共用此翻译，确保两条路径下发给 Worker 的规格完全一致。
func (s *InstanceService) buildCreateInstanceRequest(instance *model.Instance) (*workerpb.CreateInstanceRequest, error) {
	if err := importReady(instance); err != nil {
		return nil, err
	}
	// 把存储为 JSON 字符串的 EnvVars 解出来，原样下发给 Worker 注入到进程环境。
	var envVars map[string]string
	if strings.TrimSpace(instance.EnvVars) != "" {
		if err := json.Unmarshal([]byte(instance.EnvVars), &envVars); err != nil {
			return nil, fmt.Errorf("解析实例环境变量失败: %w", err)
		}
	}

	// Native servers have no JVM heap flags. Use the reviewed launch budget
	// for the same daemon admission check used for Java instances.
	if isBedrock(instance) {
		spec, err := parseLaunchSpec(instance.LaunchSpec)
		if err != nil || spec == nil || spec.MemoryMb < 1 {
			return nil, ErrInvalidLaunchSpec
		}
		if envVars == nil {
			envVars = make(map[string]string)
		}
		envVars["JM_DAEMON_MEMORY_MB"] = fmt.Sprint(spec.MemoryMb)
	}
	// 解析实例绑定的 JDK 安装路径下发给 Worker：Worker 启动时据此注入 JAVA_HOME 并把
	// <jdk>/bin 接入 PATH，结构化启动命令里的 `java` 即指向它。
	jdkPath, err := s.resolveJDKPath(instance)
	if err != nil {
		return nil, err
	}

	// 探针端口下发给 Worker 前做适用性收敛：代理/通用二进制/Beacon 不适用探针，
	// 下发的 probe_port 一律置 0——worker 侧心跳采集按 ProbePort>0 过滤，从而不再对这类实例
	// 每拍抓取 /metrics 必失败。此举同时兜底历史脏数据（早期误配的 probe_port 仍留在库中）。
	probePort := 0
	if model.IsProbeApplicable(instance.Type, instance.Role) {
		probePort = instance.ProbePort
	}

	logMode := "STDIO_PRIMARY"
	if instance.Type == model.InstanceTypeMinecraftJava {
		logMode = "FILE_PRIMARY"
	}
	var logNode model.Node
	if err := s.db.Select("uuid").First(&logNode, instance.NodeID).Error; err != nil {
		return nil, fmt.Errorf("解析日志 holder 身份失败: %w", err)
	}
	// 下发日志采集规则名，使 Worker 能按核心类型选择正确的活动日志路径
	// （如 BungeeCord 的 proxy.log.0 在实例根目录，而非 logs/latest.log）。
	// 推导失败不阻断注册——回退 bukkit，行为与本项落地前逐字一致。
	return &workerpb.CreateInstanceRequest{
		InstanceUuid:               instance.UUID,
		LogTargetId:                fmt.Sprintf("inst:%d", instance.ID),
		LogAcquireMode:             logMode,
		LogSourceGeneration:        fmt.Sprintf("instance:%s@worker:%s", instance.UUID, logNode.UUID),
		LogRuleKey:                 s.logRuleKeyForInstance(instance),
		Name:                       instance.Name,
		ProcessType:                string(instance.ProcessType),
		Type:                       string(instance.Type),
		StartCommand:               withConsoleEncoding(instance.StartCommand),
		ConsoleEncoding:            instance.ConsoleEncoding,
		StopCommand:                gracefulStopCommand(instance.Role),
		WorkDir:                    instance.WorkDir,
		EnvVars:                    envVars,
		AutoRestart:                instance.AutoRestart,
		JdkPath:                    jdkPath,
		ProbePort:                  int32(probePort),
		ServerPort:                 int32(instance.ServerPort),
		QueryPort:                  int32(instance.QueryPort),
		GracefulStopTimeoutSeconds: s.gracefulStopTimeoutSeconds(),
		Image:                      instance.Image,
		PortMappings:               dockerPortMappings(instance),
		CpuLimit:                   effectiveCPULimit(instance),
		MemLimitMb:                 effectiveMemLimitMB(instance),
		DiskLimitMb:                instance.DiskLimitMB,
	}, nil
}

// ErrInvalidConsoleEncoding 控制台编码配置取值非法（合法值 auto/utf8/gbk）。
var ErrInvalidConsoleEncoding = errors.New("非法控制台编码配置")

// validConsoleEncoding 报告控制台编码配置取值是否合法。
func validConsoleEncoding(v string) bool {
	switch v {
	case "", "auto", "utf8", "gbk":
		return true
	}
	return false
}

// normalizeConsoleEncoding 归一控制台编码取值：空与 auto 同义，统一落 "auto"。
func normalizeConsoleEncoding(v string) string {
	if v == "" {
		return "auto"
	}
	return v
}

// javaToken 是命令中允许被插入编码参数的 java 可执行名。
// 只认 `java` 本身（含带路径写法），避免误改 docker run、sh -c 等其它命令行。
const javaToken = "java"

// consoleEncodingJVMArgs 把 JVM 的控制台（stdout/stderr）编码钉为 UTF-8。
//
// 为什么需要它：JVM 的控制台编码不由平台决定，而由**启动进程的 locale** 决定。
// 真机取证（节点 LANG=zh_CN、无 .UTF-8 后缀）：
//   - JDK 8/17：file.encoding=GBK
//   - JDK 21/25：native.encoding=GBK、stdout.encoding=GBK
//
// 于是 Java 把中文按 GBK 写出，而平台按 UTF-8 读，产生 `���Ĳ���` 这类乱码。
//
// 为什么是这四个属性、且**不含 file.encoding**：
//   - sun.stdout/sun.stderr.encoding 覆盖 JDK 8~17；
//   - stdout/stderr.encoding 覆盖 JDK 19+（JEP 400 之后）；
//   - 两套并存对各自版本互不干扰，实测 JDK 8/17/21/25 全部输出正确；
//   - 故意**不设** file.encoding：它决定插件读写配置文件的编码，改动会波及既有
//     中文插件（大量插件以 GBK 存配置）。治乱码不能以改变应用文件语义为代价。
//
// 编码一旦在源头确定，下游就不再需要猜测——这正是 process 包流式解码器快路径的前提。
var consoleEncodingJVMArgs = []string{
	"-Dsun.stdout.encoding=UTF-8",
	"-Dsun.stderr.encoding=UTF-8",
	"-Dstdout.encoding=UTF-8",
	"-Dstderr.encoding=UTF-8",
}

// withConsoleEncoding 在下发给 Worker 的启动命令里补齐 JVM 控制台编码参数。
//
// 为什么在**下发时**补而不是只靠创建时派生：start_command 是创建时由 deriveStartCommand
// 派生并落库的字符串（见 InstanceService.Create），派生结果随后不再重算。因此只改
// deriveStartCommand 只能救新实例，存量实例会带着旧命令继续 GBK 输出。
// 本函数每次下发都补齐，对存量实例立即生效且无需改库；已带参数时原样返回（幂等）。
//
// 适用范围刻意收窄：
//   - 只在命令首 token 是 java（或形如 /path/to/java）时注入——非 Java 进程没有 JVM 属性；
//   - 只补 stdout/stderr 编码，不补 file.encoding（不影响插件读写配置文件的语义）；
//   - 命令里已出现任一编码参数即视为「调用方自己管编码」，完全不介入。
func withConsoleEncoding(startCommand string) string {
	cmd := strings.TrimSpace(startCommand)
	if cmd == "" {
		return startCommand
	}
	// 只在**首 token 之后**插入，其余部分逐字节原样保留。
	// 绝不重新拼装整条命令：命令里含引号（`-jar "paper 1.21.jar"`）、转义与 Windows
	// 路径分隔符，按空白切分再 join 会静默改写引号语义，属于破坏性改动。
	end := strings.IndexAny(cmd, " \t")
	if end < 0 {
		// 只有可执行名、没有任何参数（如裸 `java`）：不注入，保持原样。
		return startCommand
	}
	head, tail := cmd[:end], cmd[end:]

	if !isJavaExecutable(head) {
		return startCommand
	}
	if containsConsoleEncodingArg(tail) {
		return startCommand
	}
	// tail 自带前导空白，拼接后自然分隔。
	rewritten := head + " " + strings.Join(consoleEncodingJVMArgs, " ") + tail

	// 还原原串末尾空白，使改写对原串的可见差异最小。
	if n := len(startCommand) - len(strings.TrimSpace(startCommand)); n > 0 {
		rewritten += strings.Repeat(" ", n)
	}
	return rewritten
}

// containsConsoleEncodingArg 判断参数区是否已出现任一种控制台编码参数。
func containsConsoleEncodingArg(args string) bool {
	for _, p := range consoleEncodingJVMArgs {
		key := p[:strings.Index(p, "=")+1]
		if strings.Contains(args, key) {
			return true
		}
	}
	return false
}

// isJavaExecutable 判断首个 token 是否为 java 可执行文件。
// 允许 `java`、`/usr/bin/java`、`C:\jdk\bin\java`、`java.exe` 等形态；
// 不接受 `bash`、`docker`、`sh` 等其它可执行名。
func isJavaExecutable(token string) bool {
	base := token
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	return base == javaToken || base == javaToken+".exe"
}

// effectiveCPULimit 合并「运维配置的 cgroup 限额」与「运行期配额强制登记待收紧的限额」（M-1）。
//
// 取较小非零值：throttle 档的本意是收紧，绝不能因待收紧项而放宽运维显式配置的限额。
// 两者皆为 0（都未设限）时返回 0，保持 Docker 默认（不限制）。
func effectiveCPULimit(instance *model.Instance) float64 {
	return minPositiveFloat(instance.CPULimit, instance.ThrottleCPULimit)
}

// effectiveMemLimitMB 同 effectiveCPULimit，对内存维度取较小非零值。
func effectiveMemLimitMB(instance *model.Instance) int64 {
	return minPositiveInt64(instance.MemLimitMB, instance.ThrottleMemLimitMB)
}

// minPositiveFloat 取两个限额里较小的正数；都为 0 时返回 0。
func minPositiveFloat(a, b float64) float64 {
	switch {
	case a <= 0:
		return b
	case b <= 0:
		return a
	case b < a:
		return b
	default:
		return a
	}
}

// minPositiveInt64 取两个限额里较小的正数；都为 0 时返回 0。
func minPositiveInt64(a, b int64) int64 {
	switch {
	case a <= 0:
		return b
	case b <= 0:
		return a
	case b < a:
		return b
	default:
		return a
	}
}

// ResyncNode 在 Worker 重连/重注册成功后，把该节点全部实例规格一次性重推给 Worker。
// 修 bug #2：Worker 重启后只经 PID 文件恢复 RUNNING daemon 实例，STOPPED 实例在 Worker 内存
// 注册表丢失，致文件/配置/归档 op 报「实例不存在」。CP 是真源，重连后重推让 Worker 重新认识停机实例
// （Worker 据此按 STOPPED 填表、不启动进程；已恢复的 RUNNING 实例在 Worker 侧按 UUID 命中跳过）。
//
// 由 onWorkerConnect 回调触发（Register 成功或心跳重连后），异步执行、失败仅告警不阻断
// （与 registerOnWorker 失败的容错一致；个别实例启动路径仍有 registerOnWorker 兜底）。
func (s *InstanceService) ResyncNode(nodeUUID string) {
	var node model.Node
	if err := s.db.Where("uuid = ?", nodeUUID).First(&node).Error; err != nil {
		slog.Warn("重连重推：查节点失败", "nodeUUID", nodeUUID, "error", err)
		return
	}

	var instances []model.Instance
	if err := s.db.Where("node_id = ?", node.ID).Order("id").Find(&instances).Error; err != nil {
		slog.Warn("重连重推：查实例列表失败", "nodeUUID", nodeUUID, "error", err)
		return
	}
	if len(instances) == 0 {
		return
	}

	// 与单实例生命周期动作、删除共用同一组锁。锁内重读可剔除等待期间已删除的记录；
	// 若重推先获得锁，删除会等待 RPC 完成后再移除 Worker 注册，两个顺序都不会留下旧快照重建。
	releaseOperations := make([]func(), 0, len(instances))
	instanceIDs := make([]uint, 0, len(instances))
	for i := range instances {
		releaseOperations = append(releaseOperations, s.acquireInstanceOperation(instances[i].ID))
		instanceIDs = append(instanceIDs, instances[i].ID)
	}
	defer func() {
		for i := len(releaseOperations) - 1; i >= 0; i-- {
			releaseOperations[i]()
		}
	}()
	if err := s.db.Where("id IN ? AND node_id = ?", instanceIDs, node.ID).Order("id").Find(&instances).Error; err != nil {
		slog.Warn("重连重推：锁内刷新实例列表失败", "nodeUUID", nodeUUID, "error", err)
		return
	}
	if len(instances) == 0 {
		return
	}

	client, ok := s.pool.Get(nodeUUID)
	if !ok {
		slog.Warn("重连重推：节点未连接", "nodeUUID", nodeUUID)
		return
	}

	specs := make([]*workerpb.CreateInstanceRequest, 0, len(instances))
	for i := range instances {
		if instances[i].ImportState != "" {
			continue
		}
		spec, err := s.buildCreateInstanceRequest(&instances[i])
		if err != nil {
			// 单条实例规格构造失败（如绑定 JDK 已删）不应拖垮整批重推：跳过该条，其余照常重推。
			slog.Warn("重连重推：构造实例规格失败，跳过", "instanceId", instances[i].UUID, "error", err)
			continue
		}
		specs = append(specs, spec)
	}
	if len(specs) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resp, err := client.Worker.ResyncInstances(ctx, &workerpb.ResyncInstancesRequest{Instances: specs})
	if err != nil {
		slog.Warn("重连重推实例规格失败", "nodeUUID", nodeUUID, "count", len(specs), "error", err)
		return
	}
	// 计数对账（可观测性）：Worker 对单条注册失败只记 Worker 侧日志且不计数，
	// 会出现 registered+skipped < pushed 的「推送成功但一台都没注册」。这类静默部分失败
	// 必须升格 WARN 指明缺口与根因去向，否则 CP 侧只留下一条看似正常的 INFO。
	if missing := len(specs) - int(resp.Registered) - int(resp.Skipped); missing > 0 {
		slog.Warn("重连重推存在未注册实例",
			"nodeUUID", nodeUUID,
			"pushed", len(specs),
			"registered", resp.Registered,
			"skipped", resp.Skipped,
			"missing", missing,
			"hint", "逐条根因见对应 Worker 日志「重连同步实例失败」")
		return
	}
	slog.Info("已向 Worker 重推实例规格", "nodeUUID", nodeUUID, "pushed", len(specs), "registered", resp.Registered, "skipped", resp.Skipped)
}

// mcContainerServerPort 是 MC 服务端在容器内的约定监听端口（多数 MC 镜像固定 25565）。
// docker 模式把端口池分配的宿主端口映射到此容器内端口。
const mcContainerServerPort = 25565

// dockerPortMappings 为 docker 模式实例派生容器↔宿主端口映射。
// 非 docker 模式返回 nil（direct/daemon 直接监听宿主端口，无需映射）。
// MC 实例：宿主 ServerPort 映射到容器内 25565（tcp + query 同号 udp）；
// 其它类型：缺乏容器内端口约定，宿主端口与容器内端口同号直通（host=container）。
func dockerPortMappings(instance *model.Instance) []*workerpb.PortMapping {
	if instance.ProcessType != model.ProcessTypeDocker {
		return nil
	}
	var out []*workerpb.PortMapping
	if instance.Type == model.InstanceTypeMinecraftJava {
		if instance.ServerPort > 0 {
			out = append(out,
				&workerpb.PortMapping{ContainerPort: mcContainerServerPort, HostPort: int32(instance.ServerPort), Protocol: "tcp"},
				&workerpb.PortMapping{ContainerPort: mcContainerServerPort, HostPort: int32(instance.ServerPort), Protocol: "udp"},
			)
		}
		return out
	}
	// 通用容器：宿主端口与容器内端口同号直通。
	if instance.ServerPort > 0 {
		out = append(out, &workerpb.PortMapping{ContainerPort: int32(instance.ServerPort), HostPort: int32(instance.ServerPort), Protocol: "tcp"})
	}
	return out
}

// gracefulStopCommand 按实例角色派生优雅停止命令（daemon 模式写入进程 stdin）。
// 代理（BungeeCord/Waterfall/Velocity）控制台用 `end`，不认 MC 的 `stop`；若误发 `stop`
// 代理不退出，会一直挂到超时强杀，期间旧进程仍占监听端口，重启时端口冲突崩溃。
// 后端/通用实例沿用 MC 的 `stop`。
func gracefulStopCommand(role model.InstanceRole) string {
	if role == model.InstanceRoleProxy {
		return "end"
	}
	return "stop"
}

// EnsureRegistered 确保实例已在其 Worker 注册（幂等：已存在视为成功）。
// 供克隆等需要源/目标实例在册的流程复用（STOPPED 实例在 Worker 重启后可能不在管理器中）。
func (s *InstanceService) EnsureRegistered(inst *model.Instance) error {
	err := s.registerOnWorker(inst)
	if err != nil && strings.Contains(err.Error(), "已存在") {
		return nil
	}
	return err
}

// resolveJDKPath 解析实例绑定的 JDK 在节点上的安装路径，下发给 Worker 作 JAVA_HOME。
// 优先按 JDKID 精确匹配；未绑定但指定了 Java 大版本时，回退到本节点该大版本的 JDK；
// 都没有则返回空字符串（generic/universal 实例无需注入 JDK）。
func (s *InstanceService) resolveJDKPath(instance *model.Instance) (string, error) {
	if instance.JDKID > 0 {
		var jdk model.NodeJDK
		if err := s.db.First(&jdk, instance.JDKID).Error; err != nil {
			return "", fmt.Errorf("绑定的 JDK(id=%d) 不存在: %w", instance.JDKID, err)
		}
		return jdk.Path, nil
	}
	if instance.JavaMajorVersion > 0 {
		var jdk model.NodeJDK
		err := s.db.Where("node_id = ? AND major_version = ?", instance.NodeID, instance.JavaMajorVersion).First(&jdk).Error
		if err == nil {
			return jdk.Path, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", fmt.Errorf("查询 JDK 失败: %w", err)
		}
	}
	return "", nil
}

// SetDelegateBypassForTest 打开/关闭测试用委托旁路。
//
// 打开后 spawnDelegate 不再启动后台委托，而是同步消费一次、立即释放实例生命周期锁，并仍返回
// 「已受理」，使无 Worker 连接的用例可以只观测同步状态转换。
//
// 为什么需要它：这个诉求原先由 Shutdown 兼办，但 Shutdown 同时把服务置为「正在关闭」——而关闭中
// 的生命周期请求现在会明确报错（不再丢弃 spawnDelegate 的返回值假装成功），两者语义已不可兼得。
func (s *InstanceService) SetDelegateBypassForTest(on bool) {
	s.bgMu.Lock()
	s.delegateBypass = on
	s.bgMu.Unlock()
}

// spawnDelegate 在后台异步委托实例动作给 Worker，并登记到 bgWG 以便优雅关闭时 join。
// releaseOperation 由后台委托在 RPC 与状态回写结束后调用，使删除与后续生命周期请求等待在途动作。
// expectedNodeID>0 时派发前再次重读实例归属；变化则拒绝 Worker RPC。
// Shutdown 之后（bgCtx 取消）不再发起新委托，返回 false 让调用方自行释放生命周期锁。
func (s *InstanceService) spawnDelegate(instance *model.Instance, action string, expectedNodeID uint, releaseOperation func()) bool {
	s.bgMu.Lock()
	if s.delegateBypass {
		s.bgMu.Unlock()
		// 测试旁路：同步消费委托并释放生命周期锁（releaseOperation 约定只调用一次），
		// 对调用方而言等同于「委托已受理」。
		releaseOperation()
		return true
	}
	if s.bgCtx.Err() != nil {
		s.bgMu.Unlock()
		return false
	}
	s.bgWG.Add(1)
	s.bgMu.Unlock()

	go func() {
		defer s.bgWG.Done()
		defer releaseOperation()
		if expectedNodeID != 0 {
			current, err := s.GetByID(instance.ID)
			if err != nil || current.NodeID != expectedNodeID {
				slog.Warn("实例归属变化，取消 Agent 生命周期派发",
					"instanceId", instance.UUID, "expectedNodeId", expectedNodeID)
				return
			}
			instance = current
		}
		s.delegateToWorker(instance, action)
	}()
	return true
}

// Shutdown 停止接受新的后台 Worker 委托并等待在途委托完成。
// 用途：① 进程优雅关闭时确保异步状态回写收尾、不泄漏 goroutine；
// ② 无 Worker 连接的测试中于装配后立即调用以禁用异步委托——否则委托因节点不可达
// 把状态异步覆盖为 CRASHED，并可能在用例结束关闭 DB 后仍写库，引入竞态。
func (s *InstanceService) Shutdown() {
	s.bgMu.Lock()
	s.bgCancel()
	s.bgMu.Unlock()
	s.bgWG.Wait()
}

const (
	// delegateRPCTimeoutDefault 是实例生命周期动作委托给 Worker 的默认 RPC 超时。
	delegateRPCTimeoutDefault = 30 * time.Second
	// lifecycleWaitRPCTimeoutMargin 是**需要等上一代进程退出**的动作（start/stop/restart）在
	// 「生效优雅停止超时」之外的余量：覆盖 Worker 侧等待预算之后的进程启动与状态检查开销
	// （见 worker daemon.PriorExitBudget = 优雅停止超时 + 收尾余量 10s）。
	lifecycleWaitRPCTimeoutMargin = 60 * time.Second
	// gracefulStopTimeoutDefaultSeconds 是平台设置 graceful_stop.timeout 的基线默认值（秒），
	// 与 settings.go 的 defaultValue 保持一致；CP 未装配 settings 时按此兜底。
	gracefulStopTimeoutDefaultSeconds = 30
)

// delegateRPCTimeout 返回把生命周期动作委托给 Worker 的 RPC 超时。
//
// daemon 的 stop 等待托管与业务进程退出，start 与 restart 还需核实上一代已经退出。
// 委托预算覆盖实际优雅停止时长和 Worker 收尾时间，避免慢关服时控制面先判超时。
// kill 不等待优雅停止，沿用默认超时。
func delegateRPCTimeout(action string, gracefulStopSeconds int32) time.Duration {
	switch action {
	case "start", "stop", "restart":
	default:
		return delegateRPCTimeoutDefault
	}
	if gracefulStopSeconds <= 0 {
		gracefulStopSeconds = gracefulStopTimeoutDefaultSeconds
	}
	return time.Duration(gracefulStopSeconds)*time.Second + lifecycleWaitRPCTimeoutMargin
}

// delegateToWorker 委托实例操作给 Worker Node。
func (s *InstanceService) delegateToWorker(instance *model.Instance, action string) {
	defer s.events.refreshInstance(instance.UUID)
	// 捕获派发前的事实版本，迟到响应只能回写这一版本，不能覆盖新心跳或后续操作。
	var observed model.Instance
	if err := s.db.First(&observed, instance.ID).Error; err != nil || observed.UUID != instance.UUID || observed.NodeID != instance.NodeID {
		return
	}
	// 查找节点
	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		slog.Error("查找节点失败", "instanceId", instance.UUID, "error", err)
		writeLifecycleObservation(s.db, &observed, observed.Status, "操作未确认，等待心跳收敛: 查找节点失败: "+err.Error())
		return
	}

	// 获取 gRPC 客户端
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		slog.Error("节点未连接", "nodeUUID", node.UUID)
		writeLifecycleObservation(s.db, &observed, observed.Status, "操作未确认，等待心跳收敛: 节点未连接")
		return
	}

	// 超时按动作取：start/restart 须覆盖 Worker 侧「优雅停止 + 等待上一代进程退出 + 启动」全链路
	// （见 delegateRPCTimeout），与其它动作共用 30s 会把仍在正常启动/重启的实例误标 CRASHED。
	ctx, cancel := context.WithTimeout(s.bgCtx, delegateRPCTimeout(action, s.gracefulStopTimeoutSeconds()))
	defer cancel()

	// N-3：启动/重启请求**随附生效限额**，不依赖「启动前的幂等重注册一定成功」。
	//
	// 缺陷现场：effectiveCPULimit/effectiveMemLimitMB 原先唯一消费点是 registerOnWorkerLocked
	// → CreateInstance，而启动路径对重注册失败只记 Debug 日志且不阻断；Worker 于是沿用旧
	// spec 里的 cgroup 限额——配额巡检登记的「待收紧限额」静默不生效，而审计已记 success=true。
	// 现在限额直接进动作请求，Worker 在启动前落地（见 worker grpc applyActionLimits）。
	req := &workerpb.InstanceActionRequest{
		InstanceUuid: instance.UUID,
		WithLimits:   true,
		CpuLimit:     effectiveCPULimit(instance),
		MemLimitMb:   effectiveMemLimitMB(instance),
	}

	var err error
	var resp *workerpb.InstanceActionResponse
	switch action {
	case "start":
		// 确保实例已注册到 Worker（Create 时可能 Worker 离线）
		if regErr := s.registerOnWorkerLocked(instance); regErr != nil {
			slog.Debug("实例已在 Worker 注册或注册失败", "instanceId", instance.UUID, "error", regErr)
		}
		resp, err = client.Worker.StartInstance(ctx, req)
	case "stop":
		resp, err = client.Worker.StopInstance(ctx, req)
	case "restart":
		// Restart 不经过 Start 的预检链路，须先幂等重注册；同步失败时禁止继续用 Worker 缓存旧规格重启。
		if regErr := s.registerOnWorkerLocked(instance); regErr != nil {
			reason := "重启前同步最新启动规格失败，已取消重启: " + regErr.Error()
			slog.Error("重启前同步最新启动规格失败，已取消重启", "instanceId", instance.UUID, "error", regErr)
			// 新规格同步失败时动作尚未派发，保留待确认事实，不需要额外查询来假定崩溃。
			writeLifecycleObservation(s.db, &observed, observed.Status, reason)
			return
		}
		resp, err = client.Worker.RestartInstance(ctx, req)
	case "kill":
		resp, err = client.Worker.KillInstance(ctx, req)
	}

	if err != nil {
		slog.Error("Worker 操作失败", "action", action, "instanceId", instance.UUID, "error", err)
		reconcileLifecycleObservation(s.db, client.Worker, &observed, "Worker 操作结果未确认: "+err.Error())
		return
	}

	if resp == nil {
		reconcileLifecycleObservation(s.db, client.Worker, &observed, "Worker 未返回操作回执")
		return
	}
	if !resp.Success {
		slog.Error("Worker 操作未成功", "action", action, "instanceId", instance.UUID, "error", resp.Error)
		reconcileLifecycleFailure(s.db, client.Worker, &observed, action, resp.Error)
		return
	}

	// 操作成功，更新状态
	if action == "start" {
		// 仅当仍处 STARTING 时才置 RUNNING：启动委托回来前用户可能已点停止（STARTING→STOPPING），
		// 此时迟到的 start 成功不得把已在停止中的实例「复活」成 RUNNING（修 #5 启动中停止竞态）。
		if observed.Status == model.InstanceStatusStarting {
			completeLifecycle(s.db, client.Worker, &observed, model.InstanceStatusRunning)
		}
		slog.Info("Worker 操作成功", "action", action, "instanceId", instance.UUID)
		return
	}

	var targetStatus model.InstanceStatus
	switch action {
	case "stop", "kill":
		targetStatus = model.InstanceStatusStopped
	case "restart":
		targetStatus = model.InstanceStatusRunning
	}

	completeLifecycle(s.db, client.Worker, &observed, targetStatus)
	slog.Info("Worker 操作成功", "action", action, "instanceId", instance.UUID)
}

// reconcileLifecycleObservation 传输失败/取消不是崩溃证据；复用现有状态查询，失败则交给心跳收敛。
func reconcileLifecycleObservation(db *gorm.DB, worker workerpb.WorkerServiceClient, observed *model.Instance, reason string) {
	unconfirmed := "操作结果待确认，状态查询/心跳收敛: " + reason
	reconcileLifecycleResult(db, worker, observed, unconfirmed, unconfirmed)
}

// reconcileLifecycleFailure 保留 Worker 已明确返回的失败结果；只有运行态可能仍需心跳收敛。
func reconcileLifecycleFailure(db *gorm.DB, worker workerpb.WorkerServiceClient, observed *model.Instance, action, reason string) {
	label := map[string]string{"start": "启动", "stop": "停止", "restart": "重启", "kill": "强制停止"}[action]
	if label == "" {
		label = "操作"
	}
	failure := label + "失败: " + reason
	reconcileLifecycleResult(db, worker, observed, failure, "操作失败，状态待心跳收敛: "+failure)
}

func (s *InstanceService) updateStatusAsync(id uint, status model.InstanceStatus) {
	if err := s.UpdateStatus(id, status); err != nil {
		slog.Error("更新实例状态失败", "instanceId", id, "status", status, "error", err)
	}
}

// updateStatusFromTo 仅当实例当前状态为 from 时才置为 to（条件更新，单条 SQL 原子）。
// 用于异步委托回写时避免覆盖期间发生的并发状态变更（如启动成功覆盖已发起的停止）。
func (s *InstanceService) updateStatusFromTo(id uint, from, to model.InstanceStatus) {
	if err := s.db.Model(&model.Instance{}).Where("id = ? AND status = ?", id, from).Updates(map[string]any{"status": to, "lifecycle_deadline_at": nil}).Error; err != nil {
		slog.Error("条件更新实例状态失败", "instanceId", id, "from", from, "to", to, "error", err)
	}
}

// updateStatusReasonAsync 异步置状态 + 原因：委托失败时写入崩溃原因（供前端显示具体错误，不再只见「崩溃」无因）。
//
// 写原因时一并把 status_reason_source 复位为空：这里写的是 CP 的生命周期失败原因，必须与心跳携带的
// 巡检原因区分开——若该行上一拍挂着巡检原因（来源标记为 worker），不复位就会被下一拍健康心跳当作
// 自己的原因清掉，本函数刚写的失败原因又变成「查不出来」。
func (s *InstanceService) updateStatusReasonAsync(id uint, status model.InstanceStatus, reason string) {
	if err := s.db.Model(&model.Instance{}).Where("id = ?", id).
		Updates(map[string]any{
			"status":               status,
			"status_reason":        reason,
			"status_reason_source": "",
		}).Error; err != nil {
		slog.Error("更新实例状态/原因失败", "instanceId", id, "status", status, "error", err)
	}
}

// sanitizeStartCommand 去除启动命令外层多余的引号包裹。
// 用户从其他来源复制命令时可能带入单引号或双引号包裹，导致 cmd.exe 执行失败。
// 仅当整个命令被同种引号完整包裹时才去除，避免误删路径中的引号。
func sanitizeStartCommand(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if len(cmd) < 2 {
		return cmd
	}
	// 仅当整个字符串被一对引号包裹时才去除
	first, last := cmd[0], cmd[len(cmd)-1]
	if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
		inner := strings.TrimSpace(cmd[1 : len(cmd)-1])
		// 内容不包含同类引号 → 说明是多余的外层包裹
		if !strings.ContainsRune(inner, rune(first)) {
			return inner
		}
	}
	return cmd
}

// transition 执行状态转换。
func (s *InstanceService) transition(id uint, target model.InstanceStatus, action string) error {
	instance, err := s.GetByID(id)
	if err != nil {
		return err
	}

	allowed := validTransitions[instance.Status]
	valid := false
	for _, s := range allowed {
		if s == target {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("%s: 当前状态 %s 无法转换到 %s: %w", action, instance.Status, target, ErrInvalidTransition)
	}

	op := "stop"
	if target == model.InstanceStatusStarting {
		op = "start"
	}
	if action == "重启-停止" {
		op = "restart"
	}
	if err := beginLifecycle(s.db, instance, target, delegateRPCTimeout(op, s.gracefulStopTimeoutSeconds())); err != nil {
		return fmt.Errorf("%s失败: %w", action, err)
	}

	slog.Info("实例状态变更", "instanceId", instance.UUID, "from", instance.Status, "to", target, "action", action)
	return nil
}

// UpdateStatus 直接更新实例状态（供 Worker 回调使用）。
func (s *InstanceService) UpdateStatus(id uint, status model.InstanceStatus) error {
	return s.db.Model(&model.Instance{}).Where("id = ?", id).Update("status", status).Error
}

// MetricsData 实例指标数据。
type MetricsData struct {
	// DirectOnlinePlayers 仅供显式要求直探人数的调用使用，不改变默认响应。
	DirectOnlinePlayers *int32 `json:"-"`
	// 仅监控页显式请求时投影额外字段，普通指标和自动化调用保持原响应。
	*ObservedRegionsData
	TPS           float32 `json:"tps"`
	OnlinePlayers int32   `json:"onlinePlayers"`
	MemoryMB      int64   `json:"memoryMb"`
	// 以下为 ServerProbe 富指标；探针不可用时为零值，ProbeAvailable=false。
	MSPTMillis     float32       `json:"msptMillis"`
	Threads        int32         `json:"threads"`
	CPUPercent     float64       `json:"cpuPercent"`
	CPUAvailable   bool          `json:"cpuAvailable"`
	HeapMaxMB      int64         `json:"heapMaxMb"`
	UptimeSeconds  float64       `json:"uptimeSeconds"`
	Worlds         []WorldMetric `json:"worlds"`
	ProbeAvailable bool          `json:"probeAvailable"`
	// 以下为 MC 直探（SLP/Query447）补充字段与显式可用性位。
	// 采集优先级链 `探针 → SLP → Query → 不可用`；*Available=false 即「不可用」，前端据此渲染，
	// 不再依赖 -1/-- 伪值。
	PlayersAvailable     bool     `json:"playersAvailable"`
	Motd                 string   `json:"motd"`
	MotdAvailable        bool     `json:"motdAvailable"`
	Version              string   `json:"version"`
	VersionAvailable     bool     `json:"versionAvailable"`
	Favicon              string   `json:"favicon"`
	MaxPlayers           int32    `json:"maxPlayers"`
	MaxPlayersAvailable  bool     `json:"maxPlayersAvailable"`
	PlayerNames          []string `json:"playerNames"`
	PlayerNamesAvailable bool     `json:"playerNamesAvailable"`
	PlayerNamesPartial   bool     `json:"playerNamesPartial"`
	Plugins              []string `json:"plugins"`
	PluginsAvailable     bool     `json:"pluginsAvailable"`
	Map                  string   `json:"map"`
	MapAvailable         bool     `json:"mapAvailable"`
	SlpAvailable         bool     `json:"slpAvailable"`
	QueryAvailable       bool     `json:"queryAvailable"`
	// SourceMask 本拍命中来源位：1=探针 2=SLP 4=Query（供前端标注数据来源）。
	SourceMask uint8 `json:"sourceMask"`
}

// WorldMetric 单个世界的负载（来自 ServerProbe），供前端监控页展示。
type WorldMetric struct {
	Name         string `json:"name"`
	LoadedChunks int64  `json:"loadedChunks"`
	Entities     int64  `json:"entities"`
	TileEntities int64  `json:"tileEntities"`
}

// metricsFetchTimeout 计算实时指标链路（Worker.GetInstanceMetrics）的 CP 侧截止时间（复审 N2）。
//
// Worker 侧编排链是**串行**的：探针 `/metrics`（HTTP 硬编码 `directprobe.ProbeScrapeTimeoutCap`）→
// SLP(t_slp) → Query(t_query)，故单实例最坏时延 = 5s + t_slp + t_query。固定 10s 在默认 3s 下即已偏紧
// （5+3+3=11s > 10s），在超时上界时更会必然超时：gRPC 被 DROP，实例详情页直接「获取指标失败」。
// 因此按生效直探超时 + 该实例**实际配置的来源端口**给出预算，再留固定余量，
// 保证截止严格大于最坏时延（未配置的来源不占用预算）。
func (s *InstanceService) metricsFetchTimeout(inst *model.Instance) time.Duration {
	slp := defaultDirectProbeTimeout
	query := defaultDirectProbeTimeout
	if s.settings != nil {
		slp = parseDurationOr(s.settings.EffectiveValue(SettingKeyDirectProbeSLPTimeout), defaultDirectProbeTimeout)
		query = parseDurationOr(s.settings.EffectiveValue(SettingKeyDirectProbeQueryTimeout), defaultDirectProbeTimeout)
	}
	budget := realtimeMetricsBudgetMargin
	if inst.ProbePort > 0 {
		budget += probeScrapeTimeoutCap
	}
	if inst.ServerPort > 0 {
		budget += slp
	}
	if inst.QueryPort > 0 {
		budget += query
	}
	return budget
}

// GetMetrics 通过 gRPC 从 Worker 获取实例指标。
func (s *InstanceService) GetMetrics(id uint) (*MetricsData, error) {
	return s.GetMetricsWithObservedRegions(context.Background(), id, false)
}

// GetMetricsWithObservedRegions 复用实时指标调用；按需补查只开放布尔开关，不接受工具或探针参数。
func (s *InstanceService) GetMetricsWithObservedRegions(parent context.Context, id uint, includeObservedRegions bool) (*MetricsData, error) {
	instance, err := s.GetByID(id)
	if err != nil {
		return nil, err
	}

	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		return nil, fmt.Errorf("查找节点失败: %w", err)
	}

	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return nil, fmt.Errorf("节点 %s 未连接", node.UUID)
	}

	// 实时链路预算随生效直探超时与来源端口动态给出（复审 N2）：固定 10s 会被
	// Worker 侧的串行 `探针→SLP→Query` 最坏时延追上而 DROP，详情页误报「获取指标失败」。
	ctx, cancel := context.WithTimeout(parent, s.metricsFetchTimeout(instance))
	defer cancel()

	// 下发探针端口（适用性收敛）+ MC 直探端口（server_port / query_port）：
	// Worker 据此走 `探针 → SLP → Query → 不可用` 编排链，探针缺失时用直探回填基础信息。
	// 不适用探针的实例（代理/Beacon/通用二进制）探针端口一律下发 0——与 CreateInstance/Resync
	// 同口径收敛，兜底历史脏数据，避免 Worker 对 localhost:probe_port 空抓。
	probePort := 0
	applicable := model.IsProbeApplicable(instance.Type, instance.Role)
	if applicable {
		probePort = instance.ProbePort
	}
	resp, err := client.Worker.GetInstanceMetrics(ctx, &workerpb.GetInstanceMetricsRequest{
		InstanceUuid:           instance.UUID,
		ProbePort:              int32(probePort),
		ServerPort:             int32(instance.ServerPort),
		QueryPort:              int32(instance.QueryPort),
		IncludeObservedRegions: includeObservedRegions && applicable,
	})
	if err != nil {
		return nil, fmt.Errorf("获取指标失败: %w", err)
	}

	data := &MetricsData{
		TPS:                 resp.Tps,
		OnlinePlayers:       resp.OnlinePlayers,
		DirectOnlinePlayers: resp.DirectOnlinePlayers,
		MemoryMB:            resp.MemoryMb,
		MSPTMillis:          resp.MsptMillis,
		Threads:             resp.Threads,
		HeapMaxMB:           resp.HeapMaxMb,
		UptimeSeconds:       resp.UptimeSeconds,
		ProbeAvailable:      resp.ProbeAvailable,
		// 447：直探补充字段与显式可用性位（清除 -1/-- 占位）。
		PlayersAvailable:     resp.PlayersAvailable,
		Motd:                 resp.Motd,
		MotdAvailable:        resp.MotdAvailable,
		Version:              resp.Version,
		VersionAvailable:     resp.VersionAvailable,
		Favicon:              resp.Favicon,
		MaxPlayers:           resp.MaxPlayers,
		MaxPlayersAvailable:  resp.MaxPlayersAvailable,
		PlayerNames:          resp.PlayerNames,
		PlayerNamesAvailable: resp.PlayerNamesAvailable,
		PlayerNamesPartial:   resp.PlayerNamesPartial,
		Plugins:              resp.Plugins,
		PluginsAvailable:     resp.PluginsAvailable,
		Map:                  resp.Map,
		MapAvailable:         resp.MapAvailable,
		SlpAvailable:         resp.SlpAvailable,
		QueryAvailable:       resp.QueryAvailable,
		SourceMask:           sourceMaskFromBytes(resp.SourceMask),
	}
	if cpu := instanceCPUPercent(resp.ProcessCpuFraction); cpu != nil {
		data.CPUPercent = *cpu
		data.CPUAvailable = true
	}
	if includeObservedRegions {
		snapshot := resp.GetObservedRegionSnapshot()
		if !applicable {
			snapshot = &workerpb.ObservedRegionSnapshot{Freshness: "not_folia"}
		}
		regions := projectObservedRegions(snapshot)
		data.ObservedRegionsData = &regions
	}
	for _, w := range resp.Worlds {
		data.Worlds = append(data.Worlds, WorldMetric{
			Name:         w.Name,
			LoadedChunks: w.LoadedChunks,
			Entities:     w.Entities,
			TileEntities: w.TileEntities,
		})
	}
	return data, nil
}

// sourceMaskFromBytes 把 proto 的 bytes 来源位转成 uint8（缺省/超长视为 0/截断）。
func sourceMaskFromBytes(b []byte) uint8 {
	if len(b) == 0 {
		return 0
	}
	return b[0]
}

// InstanceEnvData 实例环境（环境变量页签）：configured=自定义启动 env（可编辑源），
// runtime=运行时进程实际环境（含继承，只读）；runtimeAvailable=false 表示未运行/平台受限。
type InstanceEnvData struct {
	Configured       map[string]string `json:"configured"`
	Runtime          map[string]string `json:"runtime"`
	RuntimeAvailable bool              `json:"runtimeAvailable"`
	Note             string            `json:"note"`
}

// GetInstanceEnv 返回实例自定义启动环境变量 + 运行时进程实际环境。
// configured 恒返回（解自 instance.EnvVars）；runtime 尽力而为——节点未连/未运行/平台受限时
// runtimeAvailable=false + note，不阻塞 configured 返回（上区编辑不受运行态影响）。
type ManagedProcessInfo struct {
	PID               int32   `json:"pid"`
	ParentPID         int32   `json:"parentPid"`
	Name              string  `json:"name"`
	IsRoot            bool    `json:"isRoot"`
	CPUPercent        float64 `json:"cpuPercent"`
	RSSBytes          int64   `json:"rssBytes"`
	ReadBytesPerSec   uint64  `json:"readBytesPerSec"`
	WriteBytesPerSec  uint64  `json:"writeBytesPerSec"`
	User              string  `json:"user"`
	CommandSummary    string  `json:"commandSummary"`
	UptimeSeconds     float64 `json:"uptimeSeconds"`
	ThreadCount       int32   `json:"threadCount"`
	SampledAt         string  `json:"sampledAt"`
	UnavailableReason string  `json:"unavailableReason"`
}

type ManagedProcessInstanceSummary struct {
	ID       uint   `json:"id"`
	UUID     string `json:"uuid"`
	Name     string `json:"name"`
	NodeID   uint   `json:"nodeId"`
	NodeUUID string `json:"nodeUuid"`
	NodeName string `json:"nodeName"`
}

type ManagedProcessDiagnostic struct {
	Code       string `json:"code"`
	Severity   string `json:"severity"`
	Title      string `json:"title"`
	Evidence   string `json:"evidence"`
	Suggestion string `json:"suggestion"`
}

type ManagedProcessHistory struct {
	WindowSeconds       int     `json:"windowSeconds"`
	SampleCount         int     `json:"sampleCount"`
	LatestSampledAt     string  `json:"latestSampledAt"`
	RSSDeltaBytes       int64   `json:"rssDeltaBytes"`
	AvgCPUPercent       float64 `json:"avgCpuPercent"`
	AvgWriteBytesPerSec float64 `json:"avgWriteBytesPerSec"`
}

type ManagedProcessDetail struct {
	Instance    ManagedProcessInstanceSummary `json:"instance"`
	RootPID     int64                         `json:"rootPid"`
	Target      ManagedProcessInfo            `json:"target"`
	Ancestors   []ManagedProcessInfo          `json:"ancestors"`
	Children    []ManagedProcessInfo          `json:"children"`
	Diagnostics []ManagedProcessDiagnostic    `json:"diagnostics"`
	History     ManagedProcessHistory         `json:"history"`
}

type ManagedProcessActionResult struct {
	Success      bool    `json:"success"`
	Action       string  `json:"action"`
	PID          int32   `json:"pid"`
	AffectedPids []int32 `json:"affectedPids"`
	Message      string  `json:"message"`
}

type ManagedProcessError struct {
	Code    string
	Message string
}

func (e *ManagedProcessError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

func (s *InstanceService) InspectManagedProcess(id uint, pid int32) (*ManagedProcessDetail, error) {
	if pid <= 0 {
		return nil, &ManagedProcessError{Code: "INVALID_PID", Message: "pid 必须为正整数"}
	}
	instance, node, client, err := s.managedProcessClient(id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.Worker.InspectManagedProcess(ctx, &workerpb.ManagedProcessInspectRequest{InstanceUuid: instance.UUID, Pid: pid})
	if err != nil {
		return nil, fmt.Errorf("探查受管进程失败: %w", err)
	}
	if !resp.Success {
		return nil, &ManagedProcessError{Code: resp.Code, Message: resp.Message}
	}
	history, rows, err := s.managedProcessHistory(instance.UUID, pid, processStartedAt(resp))
	if err != nil {
		return nil, fmt.Errorf("查询进程历史样本失败: %w", err)
	}
	diagnostics := managedProcessDiagnostics(history, rows)
	return managedProcessDetailFromProto(resp, instance, node, history, diagnostics), nil
}

func (s *InstanceService) TerminateManagedProcess(id uint, pid int32, mode string) (*ManagedProcessActionResult, error) {
	mode = strings.TrimSpace(mode)
	if pid <= 0 {
		return nil, &ManagedProcessError{Code: "INVALID_PID", Message: "pid 必须为正整数"}
	}
	if mode != "terminate" && mode != "kill_tree" {
		return nil, &ManagedProcessError{Code: "INVALID_REQUEST", Message: "不支持的进程处置模式"}
	}
	instance, _, client, err := s.managedProcessClient(id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.Worker.TerminateManagedProcess(ctx, &workerpb.ManagedProcessActionRequest{InstanceUuid: instance.UUID, Pid: pid, Mode: mode})
	if err != nil {
		return nil, fmt.Errorf("处置受管进程失败: %w", err)
	}
	if !resp.Success {
		return nil, &ManagedProcessError{Code: resp.Code, Message: resp.Message}
	}
	return &ManagedProcessActionResult{Success: true, Action: resp.Mode, PID: resp.Pid, AffectedPids: resp.AffectedPids, Message: resp.Message}, nil
}

func (s *InstanceService) managedProcessClient(id uint) (*model.Instance, *model.Node, *cpgrpc.Client, error) {
	instance, err := s.GetByID(id)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := importReady(instance); err != nil {
		return nil, nil, nil, err
	}
	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		return nil, nil, nil, fmt.Errorf("查找节点失败: %w", err)
	}
	if s.pool == nil {
		return nil, nil, nil, fmt.Errorf("%w: %s", ErrNodeOffline, node.UUID)
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return nil, nil, nil, fmt.Errorf("%w: %s", ErrNodeOffline, node.UUID)
	}
	return instance, &node, client, nil
}

const managedProcessHistoryWindow = 30 * time.Minute

func (s *InstanceService) managedProcessHistory(instanceUUID string, pid int32, startedAt time.Time) (ManagedProcessHistory, []model.ProcessMetricSnapshot, error) {
	var rows []model.ProcessMetricSnapshot
	// 采样入库统一存 UTC（metric.go 写入 sampledAt.UTC()），查询窗口须用 UTC 时间对齐，
	// 否则本地时区（如 +08:00）比较会把窗口起点推后 8 小时、永远查不到样本（真机验收抓到）。
	from := time.Now().UTC().Add(-managedProcessHistoryWindow)
	// 跨代过滤：快照只记 instance_uuid + pid，没有进程启动时间；30 分钟内发生 PID 复用
	// （重启/子进程周转）时，前一代样本会被算进当前进程的平均 CPU、RSS 首尾差与诊断。
	// Worker 的进程详情带了 started_at，早于它的样本不可能属于当前这个进程，直接裁掉。
	if !startedAt.IsZero() && startedAt.After(from) {
		from = startedAt.UTC()
	}
	err := s.db.Where("instance_uuid = ? AND pid = ? AND sampled_at >= ?", instanceUUID, pid, from).
		Order("sampled_at ASC").Find(&rows).Error
	if err != nil {
		return ManagedProcessHistory{}, nil, err
	}
	return summarizeManagedProcessHistory(rows), rows, nil
}

func summarizeManagedProcessHistory(rows []model.ProcessMetricSnapshot) ManagedProcessHistory {
	history := ManagedProcessHistory{WindowSeconds: int(managedProcessHistoryWindow.Seconds()), SampleCount: len(rows)}
	if len(rows) == 0 {
		return history
	}
	first, last := rows[0], rows[len(rows)-1]
	history.LatestSampledAt = last.SampledAt.UTC().Format(time.RFC3339)
	history.RSSDeltaBytes = int64(last.RSSBytes) - int64(first.RSSBytes)
	for _, row := range rows {
		history.AvgCPUPercent += row.CPUPercent
		history.AvgWriteBytesPerSec += float64(row.WriteBytesPerSec)
	}
	history.AvgCPUPercent /= float64(len(rows))
	history.AvgWriteBytesPerSec /= float64(len(rows))
	return history
}

func managedProcessDiagnostics(history ManagedProcessHistory, rows []model.ProcessMetricSnapshot) []ManagedProcessDiagnostic {
	if history.SampleCount < 3 {
		return []ManagedProcessDiagnostic{managedProcessInsufficientSamples(history)}
	}
	diagnostics := make([]ManagedProcessDiagnostic, 0, 4)
	if latestSampleStale(rows[len(rows)-1].SampledAt) {
		diagnostics = append(diagnostics, ManagedProcessDiagnostic{Code: "stale_samples", Severity: "warning", Title: "采样陈旧", Evidence: "最近进程样本超过 90 秒未更新。", Suggestion: "请先确认 Worker 心跳和节点连通性，再判断进程趋势。"})
	}
	if history.AvgCPUPercent >= 80 {
		diagnostics = append(diagnostics, ManagedProcessDiagnostic{Code: "high_cpu", Severity: "warning", Title: "CPU 持续高占用", Evidence: fmt.Sprintf("最近 %d 个样本平均 CPU %.1f%%。", history.SampleCount, history.AvgCPUPercent), Suggestion: "优先检查插件、脚本或任务循环；必要时先通过实例控制台做业务内降载。"})
	}
	if history.AvgWriteBytesPerSec >= 10*1024*1024 {
		diagnostics = append(diagnostics, ManagedProcessDiagnostic{Code: "high_write_io", Severity: "warning", Title: "IO 写入偏高", Evidence: fmt.Sprintf("最近 %d 个样本平均写入 %.1f MiB/s。", history.SampleCount, history.AvgWriteBytesPerSec/1024/1024), Suggestion: "请检查日志刷屏、存档频繁写入或备份任务。"})
	}
	return append(diagnostics, rssGrowthDiagnostic(rows)...)
}

func managedProcessInsufficientSamples(history ManagedProcessHistory) ManagedProcessDiagnostic {
	return ManagedProcessDiagnostic{Code: "insufficient_samples", Severity: "info", Title: "样本不足", Evidence: fmt.Sprintf("最近 %d 秒仅有 %d 个样本，不能判断趋势。", history.WindowSeconds, history.SampleCount), Suggestion: "等待至少 3 个采样周期后再查看诊断结论。"}
}

func latestSampleStale(sampledAt time.Time) bool {
	return time.Since(sampledAt) > 90*time.Second
}

func rssGrowthDiagnostic(rows []model.ProcessMetricSnapshot) []ManagedProcessDiagnostic {
	mid := len(rows) / 2
	firstMax, secondMin := maxRSS(rows[:mid]), minRSS(rows[mid:])
	if secondMin <= firstMax {
		return nil
	}
	delta := int64(secondMin - firstMax)
	if firstMax == 0 {
		return nil
	}
	if delta < 256*1024*1024 && float64(delta)/float64(firstMax) < 0.2 {
		return nil
	}
	return []ManagedProcessDiagnostic{{Code: "rss_growth", Severity: "warning", Title: "RSS 持续增长", Evidence: fmt.Sprintf("后半窗口最小 RSS 比前半窗口最大 RSS 高 %d MiB。", delta/1024/1024), Suggestion: "RSS 是操作系统观察值，请结合 JVM/插件指标确认是否存在内存泄漏。"}}
}

func maxRSS(rows []model.ProcessMetricSnapshot) uint64 {
	var out uint64
	for _, row := range rows {
		if row.RSSBytes > out {
			out = row.RSSBytes
		}
	}
	return out
}

func minRSS(rows []model.ProcessMetricSnapshot) uint64 {
	if len(rows) == 0 {
		return 0
	}
	out := rows[0].RSSBytes
	for _, row := range rows[1:] {
		if row.RSSBytes < out {
			out = row.RSSBytes
		}
	}
	return out
}

func managedProcessDetailFromProto(resp *workerpb.ManagedProcessInspectResponse, instance *model.Instance, node *model.Node, history ManagedProcessHistory, diagnostics []ManagedProcessDiagnostic) *ManagedProcessDetail {
	out := &ManagedProcessDetail{
		Instance: managedProcessInstanceSummary(instance, node),
		RootPID:  resp.RootPid, Target: managedProcessInfoFromProto(resp.Target), History: history,
		Ancestors:   make([]ManagedProcessInfo, 0, len(resp.Ancestors)),
		Children:    make([]ManagedProcessInfo, 0, len(resp.Children)),
		Diagnostics: diagnostics,
	}
	if out.Diagnostics == nil {
		out.Diagnostics = []ManagedProcessDiagnostic{}
	}
	for _, ancestor := range resp.Ancestors {
		out.Ancestors = append(out.Ancestors, managedProcessInfoFromProto(ancestor))
	}
	for _, child := range resp.Children {
		out.Children = append(out.Children, managedProcessInfoFromProto(child))
	}
	return out
}

func managedProcessInstanceSummary(instance *model.Instance, node *model.Node) ManagedProcessInstanceSummary {
	return ManagedProcessInstanceSummary{ID: instance.ID, UUID: instance.UUID, Name: instance.Name, NodeID: node.ID, NodeUUID: node.UUID, NodeName: node.Name}
}

// processStartedAt 取进程详情里目标进程的启动时刻（UTC）；Worker 未上报时返回零值。
//
// 用途：把「同一 PID 的前一代」挡在历史统计之外——快照本身没有代次，只有启动时刻
// 能可靠区分「这个进程」与「之前踩过同一 PID 的进程」。
func processStartedAt(resp *workerpb.ManagedProcessInspectResponse) time.Time {
	if resp == nil || resp.Target == nil || resp.Target.StartedAtUnixMs <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(resp.Target.StartedAtUnixMs).UTC()
}

func managedProcessInfoFromProto(info *workerpb.ManagedProcessInfo) ManagedProcessInfo {
	if info == nil {
		return ManagedProcessInfo{}
	}
	return ManagedProcessInfo{
		PID:               info.Pid,
		ParentPID:         info.Ppid,
		Name:              info.Name,
		IsRoot:            info.IsRoot,
		CPUPercent:        info.CpuPercent,
		RSSBytes:          info.RssBytes,
		ReadBytesPerSec:   info.ReadBytesPerSec,
		WriteBytesPerSec:  info.WriteBytesPerSec,
		User:              info.User,
		CommandSummary:    info.CommandSummary,
		UptimeSeconds:     info.UptimeSeconds,
		ThreadCount:       info.ThreadCount,
		SampledAt:         formatUnixMillis(info.SampledAtUnixMs),
		UnavailableReason: info.UnavailableReason,
	}
}

func formatUnixMillis(value int64) string {
	if value <= 0 {
		return ""
	}
	return time.UnixMilli(value).UTC().Format(time.RFC3339)
}

func (s *InstanceService) GetInstanceEnv(id uint) (*InstanceEnvData, error) {
	instance, err := s.GetByID(id)
	if err != nil {
		return nil, err
	}
	data := &InstanceEnvData{Configured: map[string]string{}}
	if strings.TrimSpace(instance.EnvVars) != "" {
		if err := json.Unmarshal([]byte(instance.EnvVars), &data.Configured); err != nil {
			data.Note = "解析已配置环境变量失败: " + err.Error()
			return data, nil
		}
	}
	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		data.Note = "查找节点失败"
		return data, nil
	}
	if node.Status != model.NodeStatusOnline {
		data.Note = "节点离线，无法读取运行时环境"
		return data, nil
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		data.Note = "节点未连接，无法读取运行时环境"
		return data, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.Worker.GetInstanceEnv(ctx, &workerpb.GetInstanceEnvRequest{InstanceUuid: instance.UUID})
	if err != nil {
		data.Note = "读取运行时环境失败: " + err.Error()
		return data, nil
	}
	data.Runtime = resp.Env
	data.RuntimeAvailable = resp.Available
	if resp.Note != "" {
		data.Note = resp.Note
	}
	return data, nil
}

// preflightStart 启动前同步预检：查节点连通 → 确保实例已注册 → 调 Worker 预检 RPC。
// 节点未连接返回 ErrNodeOffline（HTTP 409）；预检未过返回 *PreflightError（HTTP 422）并写 statusReason；
// 老 Worker 无该 RPC（Unimplemented）则跳过预检、保持现有异步启动行为不变（向后兼容）。
func (s *InstanceService) preflightStart(instance *model.Instance) error {
	return s.preflightStartContext(s.bgCtx, instance)
}

func (s *InstanceService) preflightStartContext(parent context.Context, instance *model.Instance) error {
	if instance.RuntimeDriftPID > 0 {
		return &PreflightError{Reason: fmt.Sprintf("实例工作目录已有未纳管进程（PID %d），请先核对并接管，或等待进程退出后刷新", instance.RuntimeDriftPID)}
	}
	if err := importReady(instance); err != nil {
		return err
	}
	// 代理启动前置校验（FIX，真机复现 BungeeCord「No servers defined」崩溃）：
	// 无启用后端注册的代理直接启动，BungeeCord/Velocity 会在读到空 servers 段时抛
	// IllegalArgumentException: No servers defined 崩溃。此为纯 CP 侧 DB 校验，先于节点连通/Worker RPC，
	// 给出可直接修复的明确原因（HTTP 422），把「崩一圈才知道」提前为「启动前拦截」。
	if instance.Role == model.InstanceRoleProxy {
		var enabled int64
		if err := s.db.Model(&model.ServerRegistration{}).
			Where("proxy_id = ? AND enabled = ?", instance.ID, true).
			Count(&enabled).Error; err != nil {
			slog.Warn("代理启动预检：统计启用后端注册失败，跳过该项校验", "instanceId", instance.UUID, "error", err)
		} else if enabled == 0 {
			reason := "代理未注册任何启用的后端服务器：直接启动会因「No servers defined」崩溃。请先为该代理添加并启用至少一个后端子服，再启动。"
			s.updateStatusReasonOnly(instance.ID, reason)
			return &PreflightError{Reason: reason}
		}
	}

	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		return ErrNodeOffline
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return ErrNodeOffline
	}

	// 启动前幂等重注册：Worker 对已注册实例幂等返回成功，故走到这里报错的
	// 一定是真实失败（如工作目录不可创建、节点配置漂移）。失败必须升格为预检失败并携带
	// 根因——否则预检只会报下游症状「实例未注册: <uuid>」，真正的根因（如 mkdir /app:
	// permission denied）被 Debug 日志吞掉，排障得跨两台机器的日志对时序。
	if regErr := s.registerOnWorkerContext(parent, instance); regErr != nil {
		reason := "启动前实例重注册失败: " + regErr.Error()
		slog.Warn("预检前实例注册失败，预检终止", "instanceId", instance.UUID, "error", regErr)
		s.updateStatusReasonOnly(instance.ID, reason)
		return &PreflightError{Reason: reason}
	}

	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	if spec, e := parseLaunchSpec(instance.LaunchSpec); e != nil {
		return ErrInvalidLaunchSpec
	} else if spec != nil && spec.LauncherDigest != "" {
		files := spec.JavaArgFiles
		limit := int64(1 << 20)
		if spec.CoreKind == "bedrock" {
			if !isBedrock(instance) {
				return ErrDeskBlocked
			}
			files = []string{"bedrock_server"}
			limit = 512 << 20
		}
		if len(files) != 1 || !safeLaunchRelPath(files[0]) || !validSum(spec.LauncherDigest) {
			return ErrInvalidLaunchSpec
		}
		hash, err := client.Worker.HashFile(ctx, &workerpb.HashFileRequest{InstanceUuid: instance.UUID, Path: files[0], MaxBytes: limit})
		if err != nil || hash == nil || hash.TooLarge || hash.Error != "" || hash.Sha256 != spec.LauncherDigest {
			return &PreflightError{Reason: "启动参数文件已变化，请重新核对启动规格"}
		}
	}
	resp, err := client.Worker.PreflightStartInstance(ctx, &workerpb.InstanceActionRequest{
		InstanceUuid: instance.UUID,
	})
	if err != nil {
		if status.Code(err) == codes.Unimplemented {
			slog.Debug("Worker 未实现启动预检，跳过", "instanceId", instance.UUID)
			return nil
		}
		reason := "启动预检不可达: " + err.Error()
		s.updateStatusReasonOnly(instance.ID, reason)
		return &PreflightError{Reason: reason}
	}

	if resp.Success {
		return nil
	}

	reason := resp.Error
	if reason == "" {
		reason = "启动预检未通过"
	}
	s.updateStatusReasonOnly(instance.ID, reason)
	return &PreflightError{Reason: reason}
}

// updateStatusReasonOnly 仅更新 status_reason，不动 status（预检失败：状态保持、不进 STARTING）。
// 同 updateStatusReasonAsync：写 CP 原因的同时复位来源标记，避免被下一拍心跳当作巡检原因清掉。
func (s *InstanceService) updateStatusReasonOnly(id uint, reason string) {
	if err := s.db.Model(&model.Instance{}).Where("id = ?", id).
		Updates(map[string]any{
			"status_reason":        reason,
			"status_reason_source": "",
		}).Error; err != nil {
		slog.Error("更新实例状态原因失败", "instanceId", id, "error", err)
	}
}

// 停服后，写配置、传输制品和读回之间仍须阻止普通操作加载半套版本。
func applyingPair(db *gorm.DB, id uint) bool {
	if !db.Migrator().HasTable(&model.DeliveryBatch{}) {
		return false
	}
	var n int64
	return db.Table("delivery_batches b").Joins("JOIN delivery_targets t ON t.batch_id=b.id").
		Where("t.target_id=? AND b.jar_lock_id<>'' AND b.state IN ?", id, []model.DeliveryBatchState{model.DeliveryBatchPreparing, model.DeliveryBatchApplying}).Count(&n).Error != nil || n != 0
}
