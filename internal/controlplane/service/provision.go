package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// provisionCoreJar 是一键搭建时核心 jar 在工作目录内的固定文件名，
// 使结构化启动命令与具体 Paper/SpongeVanilla 构建文件名解耦。
const provisionCoreJar = "server.jar"

// ProvisionService 一键搭建 MC 子服（046）：解析核心 → 分配端口/目录 →
// 结构化启动 → 下载/安装核心 + 写基础配置。串起033/034/044/045/046 的运行时底座。
type ProvisionService struct {
	db       *gorm.DB
	pool     *cpgrpc.ClientPool
	instance *InstanceService
	core     *CoreService
	// bridge 用于建服时签发实例级插件桥 token 并写入探针 config。
	// 为 nil 时探针 config 不含 bridge 段（探针只跑 /metrics，不连反向 WS）。
	bridge *PluginBridgeService
	// artifacts 是版本化制品库；非 nil 时建服只下发 CP 本地下载引用，不再传 jar 字节。
	artifacts *ArtifactVersionService
	// tasks 任务中心：搭建的下载/写配置阶段经任务异步执行与展示；
	// nil 时（测试/未接线）回退同步执行（旧行为）。
	tasks *TaskService
	// binaryAssets 是制品库资产服务：coreType=binary 且 kind=asset 时据此取
	// 资产元数据与 sha256，再经签名分发通道交给 Worker。
	binaryAssets *AssetService
	// artifactVersions 是制品版本库服务：复用其签名分发通道（token 签发/校验与
	// 下载端点）交付 asset 来源，不另起第二套密码学体系。
	artifactVersions *ArtifactVersionService
	// binaryRoots 返回 node_file 来源的受控放行根；nil 时一律拒绝该来源。
	// 以函数而非切片注入，使运维改配置后无需重启即对后续搭建生效（与其它运行时可改项同口径）。
	binaryRoots func() []string
	// binaryBaseURL 返回 CP 公共基址（asset 来源拼下载地址用）；nil 时回退平台公共基址设置。
	binaryBaseURL func() string
}

// SetTaskService 注入任务中心（main 接线）：非 nil 后搭建走异步任务模式。
func (p *ProvisionService) SetTaskService(t *TaskService) { p.tasks = t }

// SetBinaryAssets 注入制品库资产服务（main 接线）：coreType=binary 的 asset 来源经此取件。
func (p *ProvisionService) SetBinaryAssets(a *AssetService) { p.binaryAssets = a }

// SetBinaryArtifactVersions 注入制品版本库服务（main 接线）：
// asset 来源复用其签名分发通道（spec §3.2 的「复用 artifact_version_delivery 的签名 token」）。
func (p *ProvisionService) SetBinaryArtifactVersions(a *ArtifactVersionService) {
	p.artifactVersions = a
}

// SetBinaryNodeFileRoots 注入 node_file 来源的受控放行根提供者（main 接线）。
// 传 nil 或不调用 = 放行根为空集，node_file 来源一律被拒（默认安全的关闭态）。
func (p *ProvisionService) SetBinaryNodeFileRoots(provider func() []string) {
	p.binaryRoots = provider
}

// NewProvisionService 创建一键搭建服务。
// bridge 可为 nil（未启用插件桥时）；非 nil 时建服自动为实例签发插件桥 token 并下发探针。
func NewProvisionService(db *gorm.DB, pool *cpgrpc.ClientPool, instance *InstanceService, core *CoreService, bridge *PluginBridgeService, artifacts ...*ArtifactVersionService) *ProvisionService {
	var artifactSvc *ArtifactVersionService
	if len(artifacts) > 0 {
		artifactSvc = artifacts[0]
	}
	return &ProvisionService{db: db, pool: pool, instance: instance, core: core, bridge: bridge, artifacts: artifactSvc}
}

// ProvisionServerRequest 一键搭建后端子服请求。
type ProvisionServerRequest struct {
	NodeID   uint   `json:"nodeId" binding:"required"`
	Name     string `json:"name" binding:"required,min=1,max=128"`
	CoreType string `json:"coreType" binding:"required"` // paper / spongevanilla / spongeforge / binary
	// MCVersion MC 核心版本；coreType=binary 不需要（二进制无「版本 → 构建」解析语义）。
	// 非 binary 时必填，由服务层校验（绑定层不做条件必填，避免 binary 被误拒）。
	MCVersion string   `json:"mcVersion"`
	Build     int      `json:"build"` // 0 = 最新构建
	JDKID     uint     `json:"jdkId"`
	MemoryMb  int      `json:"memoryMb"`
	JvmArgs   []string `json:"jvmArgs"`
	GroupID   uint     `json:"groupId"`
	// OnlineMode 子服是否向 Mojang 校验正版（缺省 false=代理就绪/离线；独立正版服可传 true）。
	OnlineMode *bool `json:"onlineMode"`
	// BinarySource 制品来源：coreType=binary 时必填，三类来源见 BinarySource。
	BinarySource *BinarySource `json:"binarySource,omitempty"`
	// StartCommand 显式启动命令（spec §3.4 决策 2A：复用 startCommand，不引入新结构）。
	// 仅 coreType=binary 使用；留空则由落盘文件名派生 `./<filename>`。
	// 需要附加参数时（如 `./beacon-1.1.0-linux-amd64 -config config.yml`）在此指定。
	StartCommand string `json:"startCommand,omitempty"`
	// InstallProbe 是建服时是否安装并接入 ServerProbe 探针；缺省（nil）视为安装。
	//
	// 为什么用指针：false 必须是「用户显式要一台纯服」，不能被零值冒充成默认。
	// 仅对 minecraft_java 后端生效；代理、Beacon、generic 核心一律跳过并由结果说明理由。
	InstallProbe *bool `json:"installProbe,omitempty"`
	// ProbeVersionID 指定探针版本；0 表示跟随全局默认（没有默认时按最新正式版准备）。
	ProbeVersionID uint `json:"probeVersionId,omitempty"`
}

// installProbeRequested 返回本次搭建是否应安装探针（缺省安装）。
func installProbeRequested(req ProvisionServerRequest) bool {
	return req.InstallProbe == nil || *req.InstallProbe
}

// ProvisionBukkitRequest 保留旧 /instances/provision/bukkit 的请求体兼容。
type ProvisionBukkitRequest = ProvisionServerRequest

// ValidateProvisionRequest 做绑定层无法表达的条件校验（供 router 在绑定后调用）。
// 目前只有一条：MC 核心必填 mcVersion，binary 不需要。
// 放在这里而不是 binding 标签上，是因为 binding 无法按另一字段的条件分支：
// `mcVersion` 若保留 `binding:"required"` 会把合法的 binary 请求一起拒掉。
// 响应码/文案与原先的绑定失败保持一致（400 INVALID_REQUEST），MC 路径行为不变。
func ValidateProvisionRequest(req ProvisionServerRequest) error {
	if IsBinaryCore(req.CoreType) {
		return nil
	}
	if strings.TrimSpace(req.MCVersion) == "" {
		return errors.New("缺少 mcVersion")
	}
	return nil
}

// requireMCVersion 校验 MC 核心路径必填的 mcVersion。
//
// 与 ValidateProvisionRequest 的分工：前者是 HTTP 入口的准入校验，本函数是服务层内部
// 各入口（同步/异步/重建）的最后一道防线——不经 HTTP 的调用方（如其它服务直接调
// ProvisionServerAsync）同样不该拿到「空版本去解析核心」的行为。
func requireMCVersion(req ProvisionServerRequest) error {
	if strings.TrimSpace(req.MCVersion) == "" {
		return fmt.Errorf("%s 缺少 mcVersion", req.CoreType)
	}
	return nil
}

// ProvisionServer 端到端搭建一个后端子服，返回创建的实例（STOPPED，可一键启动）。
// coreType 可选 Paper/SpongeVanilla/SpongeForge；代理核心必须走代理搭建入口。
func (p *ProvisionService) ProvisionServer(ctx context.Context, req ProvisionServerRequest) (*model.Instance, error) {
	if IsProxyCore(req.CoreType) {
		return nil, fmt.Errorf("代理核心请使用代理搭建入口: %s", req.CoreType)
	}
	if err := requireMCVersion(req); err != nil {
		return nil, err
	}
	core, err := p.core.ResolveBuild(ctx, req.CoreType, req.MCVersion, req.Build)
	if err != nil {
		return nil, err
	}

	// 创建实例：系统分配工作目录 + 结构化启动 + 绑定 JDK + 端口；daemon 启动不杀服。
	// Create 内部会派生 java 启动命令并把实例注册到 Worker（创建工作目录）。
	inst, err := p.createProvisionInstance(req, core)
	if err != nil {
		return nil, err
	}

	if err := p.provisionOnWorkerWithPolicy(ctx, inst, core, boolOr(req.OnlineMode, false), nil, "", installProbeRequested(req)); err != nil {
		// 实例已落库（STOPPED），返回实例与错误，便于用户重试或删除。
		return inst, fmt.Errorf("子服搭建失败: %w", err)
	}
	return inst, nil
}

// ProvisionServerAsync 一键搭建的异步入口：同步段只做核心解析 + 建实例 + 登记任务
// （立即返回，前端不再被慢下载拖到超时），下载/写配置/探针在 CP 后台 goroutine 执行——
// 用独立 context（不挂请求），前端断开不再连锁取消下载（真机事故：Paper CDN ~200KB/s、
// 47MB 需 4 分钟，同步链路被前端超时腰斩后留空壳实例且错误进黑洞）。
// 失败：任务终态含错误链 + 实例 statusReason 标注「搭建未完成」+ slog 落平台日志。
func (p *ProvisionService) ProvisionServerAsync(ctx context.Context, req ProvisionServerRequest, createdBy uint) (*model.Instance, string, error) {
	return p.ProvisionServerAsyncWithBaseURL(ctx, req, createdBy, "")
}

// ProvisionServerAsyncWithBaseURL 在请求可见的 CP 公共基址下异步搭建，并把该基址用于 Worker 拉取探针。
//
// coreType=binary在此分流到二进制搭建路径：两者只共享「同步段建实例 + 登记任务 +
// 后台取件 + 失败进 DAMAGED」的骨架，而核心解析、制品获取方式、实例默认属性均不同，
// 故各自成函数而非在同一函数里堆分支。
func (p *ProvisionService) ProvisionServerAsyncWithBaseURL(ctx context.Context, req ProvisionServerRequest, createdBy uint, probeBaseURL string) (*model.Instance, string, error) {
	if IsBinaryCore(req.CoreType) {
		return p.ProvisionBinaryAsync(ctx, req, createdBy, probeBaseURL)
	}
	if p.tasks == nil {
		inst, err := p.ProvisionServer(ctx, req)
		return inst, "", err
	}
	if IsProxyCore(req.CoreType) {
		return nil, "", fmt.Errorf("代理核心请使用代理搭建入口: %s", req.CoreType)
	}
	if err := requireMCVersion(req); err != nil {
		return nil, "", err
	}
	core, err := p.core.ResolveBuild(ctx, req.CoreType, req.MCVersion, req.Build)
	if err != nil {
		slog.Error("一键搭建失败：解析核心构建", "name", req.Name, "coreType", req.CoreType, "mcVersion", req.MCVersion, "error", err)
		return nil, "", err
	}
	inst, err := p.createProvisionInstance(req, core)
	if err != nil {
		slog.Error("一键搭建失败：创建实例", "name", req.Name, "error", err)
		return nil, "", err
	}

	// 显式指定探针版本时先钉到实例上（实例级覆盖，不改全局默认）：
	// 之后的任务与重建都按同一解析结果下发同一个 jar，避免「建服时一个版本、重启后另一个」。
	if installProbeRequested(req) && req.ProbeVersionID != 0 {
		if err := p.pinInstanceProbeVersion(inst.ID, req.ProbeVersionID); err != nil {
			return inst, "", err
		}
	}

	// 存搭建参数供损毁后「重建」复用：搭建任一阶段失败进 DAMAGED 时参数已在库，
	// 用户修好网络/环境点重建即复用重跑，无需重填。
	if specJSON, mErr := json.Marshal(req); mErr == nil {
		_ = p.db.Model(&model.Instance{}).Where("id = ?", inst.ID).Update("provision_spec", string(specJSON)).Error
	}
	// 全程「搭建中」标注：实例卡片/详情可见状态，配合启动闸阻止过早启动（真机复现：
	// 异步化后实例秒回 STOPPED 可点启动，但核心还在下载→点启动得 corrupt/缺 jar）。
	_ = p.db.Model(&model.Instance{}).Where("id = ?", inst.ID).
		Update("status_reason", "搭建中：正在下载核心（完成前请勿启动）").Error
	onlineMode := boolOr(req.OnlineMode, false)
	title := fmt.Sprintf("一键搭建 %s（%s %s）", inst.Name, req.CoreType, req.MCVersion)
	// 迁共享底座：CreateTask→后台 goroutine→阶段进度→终态，statusReason 副作用在 work 内自负。
	// InstanceID 关联使启动闸拦截「核心还在下载就点启动」（二轮）。
	taskID := p.tasks.RunAsync(RunSpec{
		NodeID: req.NodeID, InstanceID: inst.ID, Kind: model.TaskKindProvision, Title: title, CreatedBy: createdBy,
	}, func(ctx context.Context, stage func(int, string)) (string, error) {
		// 探针策略：默认安装；显式关闭时不准备版本，也不在结果里宣称已接入。
		installProbe := installProbeRequested(req)
		probeVersion := ""
		if installProbe {
			stage(5, "准备 ServerProbe 探针版本 …")
			ready, err := p.ensureProbeReadyForProvision(ctx, req.ProbeVersionID)
			if err != nil {
				markProvisionFailed(p.db, inst.ID, err)
				return "", err
			}
			probeVersion = ready.Version
		}
		if err := p.provisionOnWorkerWithPolicy(ctx, inst, core, onlineMode, stage, probeBaseURL, installProbe); err != nil {
			// 搭建任一阶段失败 → 损毁态：直写 DAMAGED＋原因，参数已存 ProvisionSpec 可重建。
			// statusReason 让实例卡片/详情可见「为什么不可用」，启动前一目了然（损毁态亦拦启动）。
			markProvisionFailed(p.db, inst.ID, err)
			return "", err
		}
		_ = p.db.Model(&model.Instance{}).Where("id = ?", inst.ID).Update("status_reason", "").Error
		slog.Info("一键搭建完成", "instance", inst.Name, "instanceId", inst.ID, "probeInstalled", installProbe, "probeVersion", probeVersion)
		return probeVersion, nil
	})
	if taskID == "" {
		err := errors.New("登记搭建任务失败")
		markProvisionFailed(p.db, inst.ID, err)
		return inst, "", err
	}
	return inst, taskID, nil
}

// InstanceRoleFor 返回实例角色（供重建端点按 server/proxy 分派阶段二）。
func (p *ProvisionService) InstanceRoleFor(id uint) (model.InstanceRole, error) {
	var inst model.Instance
	if err := p.db.Select("role").First(&inst, id).Error; err != nil {
		return "", err
	}
	return inst.Role, nil
}

// ErrProvisionInFlight 在重建或删除可能与目录写入冲突时返回，避免发出第二次覆盖操作。
var ErrProvisionInFlight = errors.New("实例正在搭建或重建，请等待任务结束后再操作")

var provisionTaskKinds = []string{model.TaskKindProvision, model.TaskKindBinaryProvision}

func activeProvisions(db *gorm.DB) *gorm.DB {
	return db.Model(&model.Task{}).Where("kind IN ? AND instance_id <> 0 AND state IN ?", provisionTaskKinds,
		[]model.TaskState{model.TaskStatePending, model.TaskStateRunning})
}

func ensureProvisionIdle(db *gorm.DB, id uint) error {
	var count int64
	if err := activeProvisions(db).Where("instance_id = ?", id).Count(&count).Error; err != nil {
		return fmt.Errorf("核对搭建任务失败: %w", err)
	}
	if count > 0 {
		return ErrProvisionInFlight
	}
	return nil
}

// RecoverInterruptedProvisions 仅在单控制面启动时调用。RunAsync 的执行体已消失，
// 只收回仍带搭建标记的记录，不覆盖落库完成的实例，也不自动重放文件写入。
func RecoverInterruptedProvisions(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Instance{}).
			Where("provision_spec <> '' AND ((status = ? AND status_reason LIKE ?) OR (status = ? AND status_reason LIKE ?))",
				model.InstanceStatusStopped, "搭建中：%", model.InstanceStatusDamaged, "重建中：%").
			Updates(map[string]any{"status": model.InstanceStatusDamaged, "status_reason": "搭建未完成：面板重启，请核对目录后再重建"}).Error; err != nil {
			return err
		}
		return activeProvisions(tx).Updates(map[string]any{"state": model.TaskStateFailed, "error": "INTERRUPTED"}).Error
	})
}

// RebuildInstance 重建损毁实例：复用已存搭建参数（ProvisionSpec）重跑搭建到既有工作目录，
// 无需重填。仅 DAMAGED 且有 ProvisionSpec 的实例可重建；成功→STOPPED，失败→仍 DAMAGED。
// 起后台任务（任务中心可见进度），返回任务 ID。
func (p *ProvisionService) RebuildInstance(ctx context.Context, instanceID uint, createdBy uint) (string, error) {
	return p.RebuildInstanceWithBaseURL(ctx, instanceID, createdBy, "")
}

// RebuildInstanceWithBaseURL 重建时沿用请求可见的 CP 公共基址，以便 Worker 拉取探针。
func (p *ProvisionService) RebuildInstanceWithBaseURL(ctx context.Context, instanceID uint, createdBy uint, probeBaseURL string) (string, error) {
	// 与删除串行到登记完成，后台的在途任务随后持有目录的使用权。
	release := p.instance.acquireInstanceOperation(instanceID)
	defer release()
	var inst model.Instance
	if err := p.db.First(&inst, instanceID).Error; err != nil {
		return "", err
	}
	if inst.Status != model.InstanceStatusDamaged {
		return "", fmt.Errorf("仅损毁（DAMAGED）实例可重建，当前状态 %s", inst.Status)
	}
	if strings.TrimSpace(inst.ProvisionSpec) == "" {
		return "", fmt.Errorf("实例无可复用的搭建参数，无法重建（请删除后重新创建）")
	}
	var req ProvisionServerRequest
	if err := json.Unmarshal([]byte(inst.ProvisionSpec), &req); err != nil {
		return "", fmt.Errorf("解析搭建参数失败: %w", err)
	}
	if p.tasks == nil {
		return "", fmt.Errorf("重建需任务中心底座")
	}
	if err := ensureProvisionIdle(p.db, inst.ID); err != nil {
		return "", err
	}
	// binary 实例走二进制重建：取件方式与 MC 核心完全不同，且不重解析核心版本。
	if IsBinaryCore(req.CoreType) {
		return p.rebuildBinaryInstance(ctx, &inst, req, createdBy, probeBaseURL)
	}
	core, err := p.core.ResolveBuild(ctx, req.CoreType, req.MCVersion, req.Build)
	if err != nil {
		return "", err
	}
	onlineMode := boolOr(req.OnlineMode, false)
	_ = p.db.Model(&model.Instance{}).Where("id = ?", inst.ID).
		Update("status_reason", "重建中：正在重新下载核心（完成前请勿启动）").Error
	title := fmt.Sprintf("重建 %s（%s %s）", inst.Name, req.CoreType, req.MCVersion)
	instCopy := inst
	taskID := p.tasks.RunAsync(RunSpec{
		NodeID: inst.NodeID, InstanceID: inst.ID, Kind: model.TaskKindProvision, Title: title, CreatedBy: createdBy,
	}, func(ctx context.Context, stage func(int, string)) (string, error) {
		if err := p.provisionOnWorkerWithPolicy(ctx, &instCopy, core, onlineMode, stage, probeBaseURL, installProbeRequested(req)); err != nil {
			// 重建仍失败：保持 DAMAGED，只更新原因（用户可再次重建）。
			_ = p.db.Model(&model.Instance{}).Where("id = ?", inst.ID).
				Update("status_reason", "重建未完成："+err.Error()).Error
			return "", err
		}
		// 成功：损毁 → STOPPED，清原因，可启动。
		_ = p.db.Model(&model.Instance{}).Where("id = ?", inst.ID).
			Updates(map[string]any{"status": model.InstanceStatusStopped, "status_reason": ""}).Error
		slog.Info("实例重建完成", "instance", inst.Name, "instanceId", inst.ID)
		return "", nil
	})
	if taskID == "" {
		err := errors.New("登记重建任务失败")
		markProvisionFailed(p.db, inst.ID, err)
		return "", err
	}
	return taskID, nil
}

// createProvisionInstance 同步段的「分配端口 + 结构化启动 + 建实例」（与旧同步路径共用）。
func (p *ProvisionService) createProvisionInstance(req ProvisionServerRequest, core *CoreInfo) (*model.Instance, error) {
	// 节点级端口分配互斥：从占用快照到实例落库（Create）全程持锁，防同节点并发
	// 建服/克隆/代理分配选中同一端口。
	releasePortAlloc := p.instance.lockNodePortAlloc()
	defer releasePortAlloc()
	// MC 服务端适用探针（Bukkit 插件），分配探针端口。
	ports, err := allocPortsForNode(p.db, req.NodeID, true)
	if err != nil {
		return nil, err
	}
	var node model.Node
	if err := p.db.First(&node, req.NodeID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("查找节点失败: %w", err)
	}
	spec, err := launchSpecForProvision(req, core, node.OS)
	if err != nil {
		return nil, err
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	return p.instance.Create(CreateInstanceRequest{
		NodeID: req.NodeID,
		Name:   req.Name,
		Type:   model.InstanceTypeMinecraftJava,
		Role:   model.InstanceRoleBackend,
		// 类别由本次搭建选的 coreType 决定：比事后按 type+role 推断准。
		Kind:        KindForCoreType(req.CoreType),
		ProcessType: model.ProcessTypeDaemon,
		JDKID:       req.JDKID,
		LaunchSpec:  string(specJSON),
		ServerPort:  ports.ServerPort,
		QueryPort:   ports.QueryPort,
		ProbePort:   ports.ProbePort,
		AutoRestart: true,
		GroupID:     req.GroupID,
	})
}

func launchSpecForProvision(req ProvisionServerRequest, core *CoreInfo, nodeOS string) (LaunchSpec, error) {
	spec := LaunchSpec{
		MemoryMb: req.MemoryMb, JvmArgs: req.JvmArgs,
		CoreJar: provisionCoreJar, CoreKind: coreKindOf(core),
	}
	if core != nil && core.Runtime != nil && core.Runtime.Distribution == "spongeforge" {
		if strings.TrimSpace(core.Runtime.LaunchJar) == "" {
			return LaunchSpec{}, fmt.Errorf("SpongeForge 缺少 Forge 启动 jar")
		}
		forgeVersion := strings.TrimSpace(core.Runtime.ForgeVersion)
		if forgeVersion == "" {
			return LaunchSpec{}, fmt.Errorf("SpongeForge 缺少 Forge 版本")
		}
		spec.CoreJar = core.Runtime.LaunchJar
		spec.JavaArgFiles = []string{"user_jvm_args.txt", forgeArgsFile(forgeVersion, nodeOS)}
	}
	return spec, nil
}

// coreKindOf 取已解析核心的类型名（CoreInfo.Type）；core 为空时返回空串，
// 由消费方按「未知」处理（日志规则推导会回退按 jar 名匹配）。
func coreKindOf(core *CoreInfo) string {
	if core == nil {
		return ""
	}
	return project(core.Type)
}

// backfillLaunchSpecCoreKind 把已解析出的核心类型补写进实例的 launch_spec。
//
// 为什么需要：一键搭建统一把核心落盘为 `server.jar`（见 provisionCoreJar），
// jar 名不再携带核心类型，故日志采集规则推导改读 launch_spec.coreKind。
// 本字段引入之前创建的实例没有它；重建会重新解析核心，正是补齐信息的天然时机——
// 否则重建后的代理仍按 bukkit 规则采集，即本项要修的生产缺陷静默复现。
//
// 只在缺失时写入，且只改 coreKind：launch_spec 的其余内容（内存/JVM 参数/argfile）
// 属于原始搭建决定，重建不重新推导，避免把运维调整过的启动规格覆盖掉。
// 返回错误由调用方按「不阻断重建」处理（规则退化为 jar 名匹配，与历史行为一致）。
func backfillLaunchSpecCoreKind(db *gorm.DB, inst *model.Instance, core *CoreInfo) error {
	kind := coreKindOf(core)
	if db == nil || inst == nil || kind == "" {
		return nil
	}
	spec, err := parseLaunchSpec(inst.LaunchSpec)
	// spec 为 nil 表示该实例没有结构化启动规格（自由文本 startCommand 的旧实例）：
	// 不写——凭空补一份只有 coreKind 的 spec 会让「无结构化启动」被误读成结构化启动。
	if err != nil || spec == nil || strings.TrimSpace(spec.CoreKind) != "" {
		return err
	}
	spec.CoreKind = kind
	raw, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	if err := db.Model(&model.Instance{}).Where("id = ?", inst.ID).
		Update("launch_spec", string(raw)).Error; err != nil {
		return err
	}
	inst.LaunchSpec = string(raw)
	return nil
}

func forgeArgsFile(forgeVersion, nodeOS string) string {
	name := "unix_args.txt"
	if strings.EqualFold(strings.TrimSpace(nodeOS), "windows") {
		name = "win_args.txt"
	}
	return "libraries/net/minecraftforge/forge/" + forgeVersion + "/" + name
}

// ProvisionBukkit 端到端搭建一个 Paper 后端子服，保留旧入口兼容。
func (p *ProvisionService) ProvisionBukkit(ctx context.Context, req ProvisionBukkitRequest) (*model.Instance, error) {
	return p.ProvisionServer(ctx, req)
}

// NodePorts 返回某节点的端口占用与分配范围（：系统分配端口的可视化）。
func (p *ProvisionService) NodePorts(nodeID uint) (*NodePortsResult, error) {
	var node model.Node
	if err := p.db.First(&node, nodeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNodeNotFound
		}
		return nil, fmt.Errorf("查找节点失败: %w", err)
	}
	usage, err := NodePortUsage(p.db, nodeID)
	if err != nil {
		return nil, err
	}
	return &NodePortsResult{NodeID: nodeID, Ranges: DefaultPortRanges(), Occupied: usage}, nil
}

const (
	stageCoreCached     = "核心缓存命中：已从节点缓存秒级复用，跳过远程下载"
	stageCoreDownloaded = "核心下载完成"
)

// provisionOnWorker 在 Worker 上下载/安装核心并写入 eula.txt / server.properties。
// stage 非 nil 时各阶段经任务中心上报（323）；nil = 旧同步路径不上报。
func (p *ProvisionService) provisionOnWorker(ctx context.Context, inst *model.Instance, core *CoreInfo, onlineMode bool, stageFn func(int, string)) error {
	return p.provisionOnWorkerWithBaseURL(ctx, inst, core, onlineMode, stageFn, "")
}

func (p *ProvisionService) provisionOnWorkerWithBaseURL(ctx context.Context, inst *model.Instance, core *CoreInfo, onlineMode bool, stageFn func(int, string), probeBaseURL string) error {
	return p.provisionOnWorkerWithPolicy(ctx, inst, core, onlineMode, stageFn, probeBaseURL, true)
}

// provisionOnWorkerWithPolicy 是带探针策略的完整实现；installProbe=false 时跳过探针阶段。
func (p *ProvisionService) provisionOnWorkerWithPolicy(ctx context.Context, inst *model.Instance, core *CoreInfo, onlineMode bool, stageFn func(int, string), probeBaseURL string, installProbe bool) error {
	stage := func(progress int, text string) {
		if stageFn != nil {
			stageFn(progress, text)
		}
	}
	var node model.Node
	if err := p.db.First(&node, inst.NodeID).Error; err != nil {
		return fmt.Errorf("查找节点失败: %w", err)
	}
	client, ok := p.pool.Get(node.UUID)
	if !ok {
		return fmt.Errorf("节点 %s 未连接", node.UUID)
	}

	if isSpongeForgeCore(core) {
		stage(10, "安装 Forge/SpongeForge（可能需要数分钟）…")
		if err := p.installSpongeForge(ctx, client, inst, core); err != nil {
			return err
		}
	} else {
		stage(10, fmt.Sprintf("下载核心 %s（源站较慢时可能需要数分钟；节点已缓存则秒完成）…", core.DownloadURL))
		cacheHit, err := p.downloadSingleCore(ctx, client, inst, core)
		if err != nil {
			return err
		}
		// stage 文案区分「缓存命中/下载中」：命中免远程下载，任务轨迹一眼可辨。
		if cacheHit {
			stage(60, stageCoreCached)
		} else {
			stage(60, stageCoreDownloaded)
		}
	}
	stage(70, "写入 eula.txt / server.properties …")

	cfgCtx, cancel2 := context.WithTimeout(ctx, 15*time.Second)
	defer cancel2()
	configs := []struct{ path, content string }{
		{"eula.txt", "eula=true\n"},
		{"server.properties", buildServerProperties(inst.ServerPort, inst.QueryPort, onlineMode)},
	}
	for _, c := range configs {
		resp, werr := client.Worker.WriteConfig(cfgCtx, &workerpb.WriteConfigRequest{
			InstanceUuid: inst.UUID,
			Path:         c.path,
			Content:      c.content,
		})
		if werr != nil {
			return fmt.Errorf("写入 %s 失败: %w", c.path, werr)
		}
		if !resp.Success {
			return fmt.Errorf("写入 %s 失败: %s", c.path, resp.Error)
		}
	}

	// 部署 ServerProbe 监控探针（409）：只下发 CP 本地 jar 下载引用；未选择已缓存版本时跳过。
	//
	// 语义分两种：
	//   - 默认（installProbe 未显式关闭）：探针是这个实例「能被管起来」的一部分，失败即失败。
	//     此前的做法是只告警继续，结果是「建服成功」但实例上没有探针、也永远接不进控制面，
	//     用户只能从别的页面发现缺件。现在把错误带回任务终态与实例 statusReason。
	//   - 显式 installProbe=false：用户要一台纯服，跳过并在结果里标注未安装。
	if installProbe {
		stage(85, "部署监控探针 …")
		if err := p.deployServerProbe(ctx, inst, &node, probeBaseURL); err != nil {
			return fmt.Errorf("部署 ServerProbe 探针失败: %w", err)
		}
	} else {
		slog.Info("按请求跳过 ServerProbe 探针安装", "instance", inst.UUID)
	}
	return nil
}

// deployServerProbe 为一个新建或重建的实例下发探针版本引用；Worker 负责从 CP 拉 jar。
//
// baseURL 为空时回退平台公共基址（与 DeployProbeForInstance / 二进制分发同口径）：
// 拼下载地址必须有一个 Worker 能回拉的绝对基址，空串只会得到「基址或参数无效」这种
// 无法指向下一步的报错。
func (p *ProvisionService) deployServerProbe(ctx context.Context, inst *model.Instance, node *model.Node, baseURL string) error {
	if p.artifacts == nil {
		return nil
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = p.platformPublicBaseURL()
	}
	version, _, err := p.artifacts.ResolveInstanceProbeVersion(inst.ID)
	if err != nil {
		return err
	}
	token, err := p.artifacts.IssueProbeDownloadToken(ProbeDownloadTokenScope{VersionID: version.ID, NodeUUID: node.UUID})
	if err != nil {
		return err
	}
	downloadURL, err := p.artifacts.BuildProbeDownloadURL(baseURL, version.ID, token)
	if err != nil {
		return fmt.Errorf("%w：请在平台设置中配置 platform.public_base_url（探针 jar 需由 Worker 从 CP 回拉）", err)
	}
	client, ok := p.pool.Get(node.UUID)
	if !ok {
		return fmt.Errorf("Worker %s 未连接", node.UUID)
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeDeployTimeout)
	defer cancel()
	// 托管身份与 config 成对下发（见 probe_managed_assembly.go 的说明）。
	identity := p.buildManagedIdentity(inst.UUID, node.WSPort)
	cfg := buildServerProbeConfig(inst.ProbePort, p.bridgeConfigBlock(inst.UUID, node.WSPort))
	if identity != "" {
		// 托管模式下连接目标来自身份文件，config 不再写 bridge 段（写了只是噪声）。
		cfg = buildManagedProbeConfig(inst.ProbePort)
	}
	slog.Info("下发探针配置", "instance", inst.UUID, "mode", describeManagedMode(inst.UUID, identity))
	resp, err := client.Worker.DeployServerProbe(probeCtx, buildDeployServerProbeDownloadRequest(
		inst.UUID, downloadURL, version.ExpectedSHA256, version.Version, cfg, identity,
	))
	if err != nil {
		return err
	}
	if !resp.Success {
		return errors.New(resp.Error)
	}
	return nil
}

// markProvisionFailed 把搭建失败收敛到实例状态：DAMAGED + 可读原因（参数已存，可重建）。
func markProvisionFailed(db *gorm.DB, instanceID uint, cause error) {
	if db == nil {
		return
	}
	_ = db.Model(&model.Instance{}).Where("id = ?", instanceID).
		Updates(map[string]any{"status": model.InstanceStatusDamaged, "status_reason": "搭建未完成：" + cause.Error()}).Error
}

// ensureProbeReadyForProvision 在建服任务里准备探针版本：有默认/指定版本时只复用缓存，
// 否则自动同步并缓存最新正式版。
//
// 语义：versionID 非零 = 用户显式选了版本（只校验并缓存它，不改默认）；
// 为零 = 跟随全局默认，没有默认时由 EnsureServerProbeReady 补齐（它不会覆盖已有默认）。
func (p *ProvisionService) ensureProbeReadyForProvision(ctx context.Context, versionID uint) (*ServerProbeBootstrapResult, error) {
	if p.artifacts == nil {
		return nil, errors.New("制品版本库服务未装配，无法安装 ServerProbe 探针（可关闭 installProbe 建纯服）")
	}
	if versionID == 0 {
		return p.artifacts.EnsureServerProbeReady(ctx, "")
	}
	// 显式版本：只保证它属于 ServerProbe 包并已写入 CAS，不改任何默认。
	pkg, _, err := p.artifacts.EnsureDefaultServerProbe()
	if err != nil {
		return nil, err
	}
	version, err := p.artifacts.cachedVersionInPackage(pkg.ID, versionID)
	if err != nil {
		// 尚未缓存（ErrArtifactVersionNotCached）时先下载校验，其余错误原样返回。
		if !errors.Is(err, ErrArtifactVersionNotCached) {
			return nil, err
		}
		version, err = p.artifacts.CacheVersion(ctx, versionID)
		if err != nil {
			return nil, err
		}
	}
	return &ServerProbeBootstrapResult{
		PackageID: pkg.ID,
		VersionID: version.ID, Version: version.Version, AssetName: version.AssetName,
		SHA256: normalizeSHA256(version.ExpectedSHA256), Reused: true,
		DefaultVersionID: pkg.DefaultVersionID,
	}, nil
}

// pinInstanceProbeVersion 把用户指定的版本钉到实例上（实例级覆盖，不改全局默认）。
func (p *ProvisionService) pinInstanceProbeVersion(instanceID, versionID uint) error {
	if err := p.artifacts.SetInstanceProbeVersion(instanceID, versionID); err != nil {
		return fmt.Errorf("应用实例探针版本失败: %w", err)
	}
	return nil
}

// downloadSingleCore 委托 Worker 下载核心，返回是否节点缓存命中（stage 文案用）。
// 组合缓存键成分（CoreType/MCVersion/Build）随请求下发：ResolveBuild 已把 latest/未指定构建
// 解析为具体构建，无 sha256 源（Sponge Maven 等）在 Worker 侧按组合键复用缓存。
func (p *ProvisionService) downloadSingleCore(ctx context.Context, client *cpgrpc.Client, inst *model.Instance, core *CoreInfo) (bool, error) {
	dlCtx, cancel := context.WithTimeout(ctx, 16*time.Minute)
	defer cancel()
	dl, err := client.Worker.DownloadCore(dlCtx, &workerpb.DownloadCoreRequest{
		InstanceUuid: inst.UUID,
		DestFilename: provisionCoreJar,
		DownloadUrl:  core.DownloadURL,
		Sha256:       core.SHA256,
		CoreType:     core.Type,
		McVersion:    core.MCVersion,
		Build:        int32(core.Build),
	})
	if err != nil {
		return false, fmt.Errorf("下载核心失败: %w", err)
	}
	if !dl.Success {
		return false, fmt.Errorf("下载核心失败: %s", dl.Error)
	}
	return dl.CacheHit, nil
}

func (p *ProvisionService) installSpongeForge(ctx context.Context, client *cpgrpc.Client, inst *model.Instance, core *CoreInfo) error {
	rt := core.Runtime
	if rt == nil || strings.TrimSpace(rt.ForgeInstallerURL) == "" {
		return fmt.Errorf("SpongeForge 缺少 Forge installer")
	}
	installCtx, cancel := context.WithTimeout(ctx, 25*time.Minute)
	defer cancel()
	resp, err := client.Worker.InstallForgeServer(installCtx, &workerpb.InstallForgeServerRequest{
		InstanceUuid:         inst.UUID,
		ForgeInstallerUrl:    rt.ForgeInstallerURL,
		SpongeforgeUrl:       core.DownloadURL,
		SpongeforgeSha256:    core.SHA256,
		SpongeforgeFilename:  stringOr(rt.ModFilename, "SpongeForge.jar"),
		LaunchJar:            rt.LaunchJar,
		ForgeInstallerSha256: "",
	})
	if err != nil {
		return fmt.Errorf("安装 SpongeForge 失败: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("安装 SpongeForge 失败: %s", resp.Error)
	}
	return nil
}

func isSpongeForgeCore(core *CoreInfo) bool {
	return core != nil && (project(core.Type) == "spongeforge" || (core.Runtime != nil && core.Runtime.Distribution == "spongeforge"))
}

// buildDeployServerProbeDownloadRequest 构造新版引用式探针下发；Worker 从 CP 本地 CAS 拉 jar。
//
// identityJSON 为空表示“本次不下发托管身份”（Worker 不会碰现有身份文件）。
func buildDeployServerProbeDownloadRequest(instanceUUID, downloadURL, sha256, version, configYAML, identityJSON string) *workerpb.DeployServerProbeRequest {
	return &workerpb.DeployServerProbeRequest{
		InstanceUuid: instanceUUID,
		DownloadUrl:  downloadURL,
		Sha256:       sha256,
		Version:      version,
		ConfigYaml:   configYAML,
		IdentityJson: identityJSON,
	}
}

func stringOr(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

// buildServerProbeConfig 生成实例的 ServerProbe config.yml：仅本机开启 /metrics 端点于分配的
// probe 端口，token 留空依赖本机 IP 白名单（探针与 Worker 同机，Worker 抓 localhost）。
// bridgeBlock 为插件桥配置段；为空时 config 不含 bridge 段（探针只跑 /metrics）。
func buildServerProbeConfig(probePort int, bridgeBlock string) string {
	var b strings.Builder
	b.WriteString("# 本文件由 JianManager 建服时自动生成：开启 ServerProbe /metrics 供 Worker 抓取。\n")
	b.WriteString("# 仅本机回环可访问；如需远程 Prometheus 抓取请改 host 并配置 token/allowed-ips。\n")
	b.WriteString("metrics:\n")
	b.WriteString("  enabled: true\n")
	b.WriteString("  host: \"127.0.0.1\"\n")
	fmt.Fprintf(&b, "  port: %d\n", probePort)
	b.WriteString("  token: \"\"\n")
	b.WriteString("  allowed-ips:\n")
	b.WriteString("    - \"127.0.0.1\"\n")
	// mcp 段**必须显式写**，不能依赖探针默认值。
	//
	// 探针侧 `DEFAULT_MCP_ENABLED = false`（ProbeConfig.kt），而 JM 经 MCP 代理的
	// `probe_tools` / `probe_diagnose` 两个工具全靠探针注册 `core.mcp` 这个桥动作。
	// 不写这一段时（真机踩到）：`mcp.enabled` 取默认 false → `McpBridgeService.bootstrap()`
	// 打印「托管模式下 MCP 未启用」后直接 return → 动作没注册、能力位没声明，
	// 于是控制面调任何一个诊断工具都回「本平台未实现治理执行」。
	// 表现是“桥连着、指标正常、但 42 个诊断工具全不可用”，极难定位。
	//
	// 注意：写 `enabled: true` 不会让托管实例开出本地端口——托管模式的传输方式是
	// 插件桥（见 McpBridgeService 的注释“传输方式才按模式决定”），`host/port` 仅独立模式生效。
	b.WriteString("\n")
	b.WriteString("# MCP 工具面：托管模式下经插件桥暴露（不监听本地端口），\n")
	b.WriteString("# 控制面的 probe_tools / probe_diagnose 依赖它。\n")
	b.WriteString("mcp:\n")
	b.WriteString("  enabled: true\n")
	b.WriteString("  host: \"127.0.0.1\"\n")
	b.WriteString("  port: 0\n")
	b.WriteString("  secret: \"\"\n")
	if bridgeBlock != "" {
		b.WriteString("\n")
		b.WriteString(bridgeBlock)
	}
	return b.String()
}

// bridgeConfigBlock 为实例签发插件桥 token 并生成探针 config.yml 的 bridge 段。
// bridge 服务未注入或签发失败时返回空串（探针不连反向 WS，监控 /metrics 不受影响、建服不阻断）。
func (p *ProvisionService) bridgeConfigBlock(instanceUUID string, wsPort int) string {
	if p.bridge == nil {
		return ""
	}
	token, err := p.bridge.IssueToken(instanceUUID)
	if err != nil {
		slog.Warn("签发插件桥 token 失败（探针将不连反向 WS，不阻断建服）", "instance", instanceUUID, "err", err)
		return ""
	}
	return p.bridge.BuildBridgeConfigBlock(pluginBridgeWSURL(wsPort), instanceUUID, token)
}

// buildServerProperties 生成基础 server.properties：分配的 server-port、按 onlineMode 设正版校验
// （代理转发场景传 false）与 query。RCON 已退役：治理改走 ServerProbe 探针，
// 不再开启 rcon，去除额外暴露面。
func buildServerProperties(serverPort, queryPort int, onlineMode bool) string {
	var b strings.Builder
	b.WriteString("# 由 JianManager 一键开服生成（046）\n")
	fmt.Fprintf(&b, "server-port=%d\n", serverPort)
	fmt.Fprintf(&b, "online-mode=%t\n", onlineMode)
	b.WriteString("enable-query=true\n")
	fmt.Fprintf(&b, "query.port=%d\n", queryPort)
	return b.String()
}
