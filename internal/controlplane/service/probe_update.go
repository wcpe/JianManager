package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 探针在线更新：把 CP 已缓存版本的下载引用经已有 gRPC
// DeployServerProbe 推到实例 plugins 目录。jar 是 JVM 已加载的 class 来源，热替换不生效，
// 故语义为「已就位，下次重启生效」；可选 restart=true 推送后重启使其立即生效。

const (
	// maxProbeUpdateTargets 单次批量更新目标数上限，与实例批量对齐。
	maxProbeUpdateTargets = 5000
	// probeUpdateConcurrency 批量更新的有界并发度。
	probeUpdateConcurrency = 16
	// maxProbeUpdateErrors 批量结果回传的失败明细上限。
	maxProbeUpdateErrors = 100
	// probeDeployTimeout 单实例 jar 下发的 gRPC 超时（jar 约 1MB，给足余量）。
	probeDeployTimeout = 30 * time.Second
)

// ErrProbeNotEmbedded 保留旧错误名以兼容调用方；现在表示 CP 没有可下发的制品版本库。
var ErrProbeNotEmbedded = errors.New("控制平面没有已缓存并选中的 ServerProbe 制品版本，无法推送更新")

// ErrProbeDeploymentUnconfirmed 表示已调用节点但未拿到可确认的部署回执。
var ErrProbeDeploymentUnconfirmed = errors.New("部署结果待核对，请先检查目标实例的制品和运行状态")

// ProbeUpdateService 探针在线更新服务。
// 复用 InstanceService 的 gRPC 客户端池与 DB，批量更新走同步路径以精确计数（镜像 InstanceBatchService）。
type ProbeUpdateService struct {
	db        *gorm.DB
	pool      *cpgrpc.ClientPool
	bridge    *PluginBridgeService
	artifacts *ArtifactVersionService
	// instanceSvc 供部署前补分配缺失的探针端口（补口）；nil 时缺端口实例拒绝部署并给出明确原因。
	instanceSvc *InstanceService

	// lastPushed 记录每实例「上次经本服务推送探针」的时间（CP 进程内内存态，重启清空）。
	mu         sync.RWMutex
	lastPushed map[string]time.Time // key: 实例 UUID
}

// NewProbeUpdateService 创建探针在线更新服务。
// bridge 用于推送时重新生成探针 config 的 bridge 段（实例级 token，与建服一致）；可为 nil
// （此时 config 不含 bridge 段，探针只跑 /metrics、不连反向 WS）。
func NewProbeUpdateService(db *gorm.DB, pool *cpgrpc.ClientPool, bridge *PluginBridgeService, artifacts ...*ArtifactVersionService) *ProbeUpdateService {
	var artifactSvc *ArtifactVersionService
	if len(artifacts) > 0 {
		artifactSvc = artifacts[0]
	}
	return &ProbeUpdateService{
		db:         db,
		pool:       pool,
		bridge:     bridge,
		artifacts:  artifactSvc,
		lastPushed: make(map[string]time.Time),
	}
}

// SetInstanceService 注入实例服务（补口）：部署前为导入/历史实例补分配缺失的探针端口。
// 在 main 装配阶段调用；不注入时缺端口实例在部署阶段得到明确错误而非写出 port: 0 的坏配置。
func (s *ProbeUpdateService) SetInstanceService(svc *InstanceService) {
	s.instanceSvc = svc
}

// ProbeUpdateStatus 某实例的探针更新状态（供详情页「更新探针」区展示）。
type ProbeUpdateStatus struct {
	InstanceID          uint               `json:"instanceId"`
	InstanceUUID        string             `json:"instanceUuid"`
	ProbeConnected      bool               `json:"probeConnected"`
	ConnectionUnknown   bool               `json:"connectionUnknown,omitempty"`
	RunningVersion      string             `json:"runningVersion,omitempty"`
	EmbeddedVersion     string             `json:"embeddedVersion"`
	EmbeddedFingerprint string             `json:"embeddedFingerprint"`
	EmbeddedAvailable   bool               `json:"embeddedAvailable"`
	LibrariesAvailable  bool               `json:"librariesAvailable"`
	LibrariesBytes      int                `json:"librariesBytes"`
	LibrariesShortSha   string             `json:"librariesShortSha"`
	VersionID           uint               `json:"versionId"`
	Version             string             `json:"version"`
	VersionSHA256       string             `json:"versionSha256"`
	VersionOrigin       ProbeVersionOrigin `json:"versionOrigin"`
	VersionError        string             `json:"versionError,omitempty"`
	LastPushedAt        *time.Time         `json:"lastPushedAt"`
}

// ProbeUpdateResult 单实例推送结果。
type ProbeUpdateResult struct {
	InstanceID uint `json:"instanceId"`
	Deployed   bool `json:"deployed"`
	Restarted  bool `json:"restarted"`
	// 写入完成不再同步查询桥状态，客户端单独刷新状态。
	ProbeConnected      *bool  `json:"probeConnected,omitempty"`
	EmbeddedVersion     string `json:"embeddedVersion"`
	EmbeddedFingerprint string `json:"embeddedFingerprint"`
	LibrariesAvailable  bool   `json:"librariesAvailable"`
	LibrariesBytes      int    `json:"librariesBytes"`
	LibrariesShortSha   string `json:"librariesShortSha"`
	VersionID           uint   `json:"versionId"`
	Version             string `json:"version"`
	Message             string `json:"message"`
}

// ProbeUpdateBatchFilter 批量更新目标筛选条件（复用实例批量的筛选语义）。
type ProbeUpdateBatchFilter = InstanceBatchFilter

// ProbeUpdateBatchRequest 批量更新请求。目标由 IDs 或 Filter 二选一指定。
type ProbeUpdateBatchRequest struct {
	IDs     []uint
	Filter  *ProbeUpdateBatchFilter
	Restart bool
}

// ProbeUpdateBatchError 批量更新单条失败明细。
type ProbeUpdateBatchError struct {
	InstanceID uint   `json:"instanceId"`
	Error      string `json:"error"`
}

// ProbeUpdateBatchExclusion 批量目标中「命中但不适用探针」的实例及可读原因。
//
// 与 Skipped 语义严格区分：
//   - Skipped：请求 ID 未命中（不存在或越权被剔除），保持存在性隐藏不泄露；
//   - Excluded：ID 命中且可见，但该实例不适用 ServerProbe（代理/Beacon/通用二进制），
//     给出明确原因而非静默丢弃，让调用方知道「谁被跳过、为什么」。
type ProbeUpdateBatchExclusion struct {
	InstanceID uint   `json:"instanceId"`
	Name       string `json:"name"`
	Reason     string `json:"reason"`
}

// ProbeUpdateBatchResult 批量更新结果计数。
type ProbeUpdateBatchResult struct {
	Requested int                         `json:"requested"`
	Succeeded int                         `json:"succeeded"`
	Failed    int                         `json:"failed"`
	Skipped   int                         `json:"skipped"`
	Excluded  []ProbeUpdateBatchExclusion `json:"excluded"`
	Errors    []ProbeUpdateBatchError     `json:"errors"`
}

// Status 返回某实例的探针更新状态。实例不存在返回 gorm.ErrRecordNotFound。
func (s *ProbeUpdateService) Status(instanceID uint) (*ProbeUpdateStatus, error) {
	var inst model.Instance
	if err := s.db.Preload("Node", func(db *gorm.DB) *gorm.DB { return db.Select("id", "uuid") }).First(&inst, instanceID).Error; err != nil {
		return nil, err
	}
	status := queryBridgeStatus(s.pool, &inst, inst.Node.UUID)
	result := &ProbeUpdateStatus{
		InstanceID:        inst.ID,
		InstanceUUID:      inst.UUID,
		ProbeConnected:    status.Connected,
		ConnectionUnknown: status.ConnectionUnknown,
		RunningVersion:    status.RunningVersion,
		LastPushedAt:      s.lastPushedAt(inst.UUID),
	}
	if s.artifacts == nil {
		result.VersionError = "制品版本库未配置"
		return result, nil
	}
	version, origin, err := s.artifacts.ResolveInstanceProbeVersion(inst.ID)
	if err != nil {
		result.VersionError = err.Error()
		return result, nil
	}
	result.VersionID = version.ID
	result.Version = version.Version
	result.VersionSHA256 = version.ExpectedSHA256
	result.VersionOrigin = origin
	result.EmbeddedVersion = version.Version
	result.EmbeddedFingerprint = version.ExpectedSHA256
	result.EmbeddedAvailable = true
	result.LibrariesAvailable = false
	result.LibrariesBytes = 0
	result.LibrariesShortSha = ""
	return result, nil
}

// Update 把已解析探针版本推到指定实例的 plugins 目录（下次重启生效）。
// restart=true 时推送成功后由调用方重启（本服务只标记 restarted 计划，实际重启委托 restartFn，
// 见 router 装配）。未选已缓存版本返回 ErrProbeNotEmbedded；节点未连/下发失败返回包装错误。
func (s *ProbeUpdateService) Update(instanceID uint) (*ProbeUpdateResult, error) {
	return s.UpdateWithBaseURL(instanceID, "")
}

// UpdateWithBaseURL 把解析后的版本引用下发给 Worker；Worker 从 CP 本地 CAS 拉 jar。
func (s *ProbeUpdateService) UpdateWithBaseURL(instanceID uint, baseURL string) (*ProbeUpdateResult, error) {
	var inst model.Instance
	if err := s.db.Preload("Node").First(&inst, instanceID).Error; err != nil {
		return nil, err
	}
	// 后端更新保持独立。Velocity 需显式选择支持托管的制品，批量更新也不纳入代理。
	if reason := probeInapplicableReason(&inst); reason != "" {
		return nil, errors.New(reason)
	}
	if s.artifacts != nil {
		version, _, err := s.artifacts.ResolveInstanceProbeVersion(inst.ID)
		if err != nil {
			return nil, err
		}
		if err := s.deployVersionTo(&inst, version, baseURL); err != nil {
			return nil, err
		}
		s.markPushed(inst.UUID)
		return &ProbeUpdateResult{
			InstanceID:          inst.ID,
			Deployed:            true,
			EmbeddedVersion:     version.Version,
			EmbeddedFingerprint: version.ExpectedSHA256,
			VersionID:           version.ID,
			Version:             version.Version,
			Message:             "探针 jar 已就位，下次重启生效",
		}, nil
	}
	return nil, ErrProbeNotEmbedded
}

// Batch 批量推送：解析目标 → 资源隔离收敛 → 有界并发同步推送 → 计数（镜像）。
// 未选已缓存版本时整体拒绝（ErrProbeNotEmbedded）。restart 由调用方在成功项上各自异步重启。
// 返回结果中 Succeeded 列表通过 onDeployed 回调暴露给调用方（用于 restart）。
func (s *ProbeUpdateService) Batch(req ProbeUpdateBatchRequest, scopeIDs []uint, scope bool, onDeployed func(inst *model.Instance)) (*ProbeUpdateBatchResult, error) {
	return s.BatchWithBaseURL(req, scopeIDs, scope, "", onDeployed)
}

// BatchWithBaseURL 按同一 CP 基址并发下发版本引用；每个 Worker 获得独立短期下载 token。
func (s *ProbeUpdateService) BatchWithBaseURL(req ProbeUpdateBatchRequest, scopeIDs []uint, scope bool, baseURL string, onDeployed func(inst *model.Instance)) (*ProbeUpdateBatchResult, error) {
	if s.artifacts == nil {
		return nil, ErrProbeNotEmbedded
	}
	instances, skipped, excluded, err := s.resolveTargets(req, scopeIDs, scope)
	if err != nil {
		return nil, err
	}
	if len(instances) > maxProbeUpdateTargets {
		return nil, fmt.Errorf("批量目标数 %d 超过上限 %d", len(instances), maxProbeUpdateTargets)
	}

	result := &ProbeUpdateBatchResult{
		Requested: len(instances),
		Skipped:   skipped,
		Excluded:  excluded,
		Errors:    []ProbeUpdateBatchError{},
	}
	if result.Excluded == nil {
		result.Excluded = []ProbeUpdateBatchExclusion{}
	}
	if len(instances) == 0 {
		return result, nil
	}

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, probeUpdateConcurrency)
	)
	for i := range instances {
		inst := instances[i]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()

			derr := s.deployTarget(&inst, baseURL)

			mu.Lock()
			if derr != nil {
				result.Failed++
				if len(result.Errors) < maxProbeUpdateErrors {
					result.Errors = append(result.Errors, ProbeUpdateBatchError{InstanceID: inst.ID, Error: derr.Error()})
				}
			} else {
				result.Succeeded++
				s.markPushed(inst.UUID)
				if onDeployed != nil {
					onDeployed(&inst)
				}
			}
			mu.Unlock()
		}()
	}
	wg.Wait()

	return result, nil
}

func (s *ProbeUpdateService) deployTarget(inst *model.Instance, baseURL string) error {
	if s.artifacts == nil {
		return ErrProbeNotEmbedded
	}
	version, _, err := s.artifacts.ResolveInstanceProbeVersion(inst.ID)
	if err != nil {
		return err
	}
	return s.deployVersionTo(inst, version, baseURL)
}

// resolveTargets 解析批量目标实例（预加载节点），按可访问实例集合收敛。
// 返回 (目标实例列表, skipped, excluded, err)：
//   - IDs 模式：先取回请求 IDs 中可见的实例，再显式分流——适用探针者进目标，不适用者进 excluded
//     并带可读原因（：不再静默计入 skipped）；未命中（不存在/越权）才计 skipped。
//   - Filter 模式：批量选择器，不适用实例在 SQL 侧直接排除且不逐条列名单（可能是数千条，
//     逐条回传无意义也无界）；被排除原因可由单实例 Update 或 IDs 模式获得。
func (s *ProbeUpdateService) resolveTargets(req ProbeUpdateBatchRequest, scopeIDs []uint, scope bool) ([]model.Instance, int, []ProbeUpdateBatchExclusion, error) {
	var instances []model.Instance

	if len(req.IDs) > 0 {
		q := applyInstanceBatchFilter(s.db.Model(&model.Instance{}).Preload("Node"), InstanceBatchFilter{}, scopeIDs, scope)
		if err := q.Where("instances.id IN ?", req.IDs).Find(&instances).Error; err != nil {
			return nil, 0, nil, fmt.Errorf("查询批量目标失败: %w", err)
		}
		targets := make([]model.Instance, 0, len(instances))
		excluded := make([]ProbeUpdateBatchExclusion, 0)
		for i := range instances {
			if reason := probeInapplicableReason(&instances[i]); reason != "" {
				excluded = append(excluded, ProbeUpdateBatchExclusion{
					InstanceID: instances[i].ID, Name: instances[i].Name, Reason: reason,
				})
				continue
			}
			targets = append(targets, instances[i])
		}
		skipped := len(req.IDs) - len(instances)
		if skipped < 0 {
			skipped = 0
		}
		return targets, skipped, excluded, nil
	}

	f := InstanceBatchFilter{}
	if req.Filter != nil {
		f = *req.Filter
	}
	q := applyInstanceBatchFilter(s.db.Model(&model.Instance{}).Preload("Node"), f, scopeIDs, scope)
	if err := applyProbeApplicableScope(q).Limit(maxProbeUpdateTargets + 1).Find(&instances).Error; err != nil {
		return nil, 0, nil, fmt.Errorf("查询批量目标失败: %w", err)
	}
	return instances, 0, nil, nil
}

// applyProbeApplicableScope 追加「探针适用实例」筛选：排除代理/Beacon 角色与非 MC Java 类型。
// 与 model.IsProbeApplicable 严格同口径（SQL 侧镜像：t == minecraft_java 且 role 非 proxy/beacon）：
//   - role 允许 NULL（历史/异常行）→ 视为适用（NULL 既不等于 proxy 也不等于 beacon），
//     修正此前 `role NOT IN (…)` 在 role IS NULL 时 SQL 三值逻辑恒为 NULL、把实例误排除的问题；
//   - type 用等值而非 `<> generic`，避免未来新增类型时 SQL 与 Go 判定漂移。
func applyProbeApplicableScope(q *gorm.DB) *gorm.DB {
	return q.Where("instances.type = ? AND (instances.role IS NULL OR instances.role NOT IN ?)",
		string(model.InstanceTypeMinecraftJava),
		[]string{string(model.InstanceRoleProxy), string(model.InstanceRoleBeacon)})
}

// probeInapplicableReason 返回实例不适用探针的可读原因；适用时返回空串。
// 判定与 model.IsProbeApplicable 一致（只看 role 即可兜底历史误记为 minecraft_java 的 beacon）。
func probeInapplicableReason(inst *model.Instance) string {
	if model.IsProbeApplicable(inst.Type, inst.Role) {
		return ""
	}
	switch inst.Role {
	case model.InstanceRoleProxy:
		return "代理实例不适用后端探针更新，Velocity 请单独指定托管探针版本"
	case model.InstanceRoleBeacon:
		return "Beacon 实例不适用 ServerProbe 探针（非 Minecraft Java 服务端），无需推送"
	default:
		return "通用二进制实例不适用 ServerProbe 探针（非 Minecraft Java 服务端），无需推送"
	}
}

// ApplicabilityReason 返回某实例不适用探针的可读原因；适用返回空串。
// 实例不存在返回 gorm.ErrRecordNotFound。供路由在产生任何副作用（落库/下发）之前先行拒绝——
// 例如 probe-version 设置：SetInstanceProbeVersion 会写库，必须先判定再落库，否则拒绝时库已被脏写。
func (s *ProbeUpdateService) ApplicabilityReason(instanceID uint) (string, error) {
	var inst model.Instance
	if err := s.db.First(&inst, instanceID).Error; err != nil {
		return "", err
	}
	return probeInapplicableReason(&inst), nil
}

// DeployVelocityVersion 仅供单实例选择已缓存的 Velocity 制品。必须拿到节点回执才记录目标版本。
func (s *ProbeUpdateService) DeployVelocityVersion(id, versionID uint, baseURL string) (*ProbeUpdateResult, error) {
	var inst model.Instance
	if err := s.db.Preload("Node").First(&inst, id).Error; err != nil {
		return nil, err
	}
	if versionID == 0 || inst.Type != model.InstanceTypeMinecraftJava || inst.Role != model.InstanceRoleProxy ||
		!slices.Contains(model.ParseTags(inst.Tags), "platform:velocity") {
		return nil, errors.New("需要带 platform:velocity 标签的 Java 代理和明确的制品版本")
	}
	if s.artifacts == nil {
		return nil, ErrProbeNotEmbedded
	}
	pkg, _, err := s.artifacts.EnsureDefaultServerProbe()
	if err != nil {
		return nil, err
	}
	version, err := s.artifacts.cachedVersionInPackage(pkg.ID, versionID)
	if err != nil {
		return nil, err
	}
	if err = s.sendProbe(&inst, version, baseURL, true); err != nil {
		return nil, err
	}
	result := s.db.Model(&model.Instance{}).Where("id = ? AND uuid = ? AND node_id = ? AND role = ? AND tags = ? AND probe_version_id = ?",
		inst.ID, inst.UUID, inst.NodeID, inst.Role, inst.Tags, inst.ProbeVersionID).Update("probe_version_id", versionID)
	if result.Error != nil || result.RowsAffected != 1 {
		return nil, ErrProbeDeploymentUnconfirmed
	}
	s.markPushed(inst.UUID)
	return &ProbeUpdateResult{InstanceID: inst.ID, Deployed: true, VersionID: versionID, Version: version.Version,
		EmbeddedVersion: version.Version, EmbeddedFingerprint: version.ExpectedSHA256, Message: "Velocity 探针已就位，下次重启生效"}, nil
}

// deployVersionTo 下发已缓存制品的 CP 本地 URL；不传 jar 字节或运行库压缩包。
// 部署前确保实例已分配探针端口（补口）：导入/历史实例 probe_port=0 时自动补口并
// 幂等重注册 Worker，避免写出 `port: 0` 的探针配置（探针绑到 OS 随机端口，监控永无数据）。
func (s *ProbeUpdateService) deployVersionTo(inst *model.Instance, version *model.ArtifactVersion, baseURL string) error {
	if inst.ProbePort <= 0 {
		if s.instanceSvc == nil {
			return fmt.Errorf("实例 %s 未分配探针端口（probe_port=0），无法安装探针：请升级面板后重试或联系管理员", inst.Name)
		}
		if _, err := s.instanceSvc.EnsureProbePort(inst); err != nil {
			return err
		}
		if inst.ProbePort <= 0 {
			return fmt.Errorf("实例 %s 探针端口补分配未生效，取消部署", inst.Name)
		}
	}
	return s.sendProbe(inst, version, baseURL, false)
}

func (s *ProbeUpdateService) sendProbe(inst *model.Instance, version *model.ArtifactVersion, baseURL string, velocity bool) error {
	client, err := s.workerForDeployment(inst)
	if err != nil {
		return err
	}
	token, err := s.artifacts.IssueProbeDownloadToken(ProbeDownloadTokenScope{VersionID: version.ID, NodeUUID: inst.Node.UUID})
	if err != nil {
		return err
	}
	downloadURL, err := s.artifacts.BuildProbeDownloadURL(baseURL, version.ID, token)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeDeployTimeout)
	defer cancel()
	// 在线更新同样要带托管身份：否则一台已托管的探针在“更新探针”后
	// 会因为身份没被重下发而继续用旧 credential——旧 token 到期/轮换后就再也连不上。
	identity := s.buildManagedIdentity(inst.UUID, inst.Node.WSPort)
	deploy := client.Worker.DeployServerProbe
	var cfg string
	switch {
	case velocity:
		if identity == "" || s.bridge == nil || s.bridge.jwtSecret == "" || inst.Node.WSPort < 1 || inst.Node.WSPort > 65535 {
			return errors.New("Velocity 探针必须使用有效的插件桥托管身份")
		}
		deploy = client.Worker.DeployVelocityProbe
	case identity != "":
		cfg = buildManagedProbeConfig(inst.ProbePort)
	default:
		cfg = buildServerProbeConfig(inst.ProbePort, s.bridgeBlock(inst.UUID, inst.Node.WSPort))
	}
	resp, err := deploy(ctx, buildDeployServerProbeDownloadRequest(
		inst.UUID, downloadURL, version.ExpectedSHA256, version.Version, cfg, identity,
	))
	if velocity && status.Code(err) == codes.Unimplemented {
		return errors.New("Worker 不支持 Velocity 托管探针，请先更新节点")
	}
	if err != nil || resp == nil {
		// 传输中断可能发生在节点完成替换之后，不能据此断定部署失败或继续重启。
		return ErrProbeDeploymentUnconfirmed
	}
	if !resp.Success {
		return fmt.Errorf("Worker 部署探针失败: %s", resp.Error)
	}
	return nil
}

func (s *ProbeUpdateService) workerForDeployment(inst *model.Instance) (*cpgrpc.Client, error) {
	if inst.Node.UUID == "" {
		return nil, fmt.Errorf("实例 %d 缺少关联节点", inst.ID)
	}
	// 节点离线快速失败（FIX，真机：探针/节点异常时点「更新探针」长时间转圈到超时）：
	// 节点不在线时连接池可能残留失活的反向隧道客户端（pool.Get 仍返回 ok），
	// DeployServerProbe 会阻塞到 probeDeployTimeout(30s) 才失败——前端看起来「一直 loading」。
	// 先按心跳态判定：节点非在线直接返回明确原因（HTTP 4xx），让前端秒回错误、不空转。
	// 置于 jar/pool 检查之前，确保离线态在任何 CP 构建（含未内嵌 jar 的开发环境）下均可命中。
	if inst.Node.Status != model.NodeStatusOnline {
		return nil, fmt.Errorf("节点 %s 当前离线，无法推送探针：请先让节点上线再重试", inst.Node.Name)
	}
	client, ok := s.pool.Get(inst.Node.UUID)
	if !ok {
		return nil, fmt.Errorf("Worker %s 未连接", inst.Node.UUID)
	}
	return client, nil
}

// buildManagedIdentity 为实例生成托管身份文件内容（与建服路径同一份实现）。
//
// 刻意复用同一份 managed_mode 与 bridge：两条下发链路（建服 / 在线更新）必须产出
// **同形**的身份，否则同一台机器在不同时机更新会有两种行为，极难排障。
// 返回空串 = 不下发身份（未启用 / 签发失败）。
func (s *ProbeUpdateService) buildManagedIdentity(instanceUUID string, wsPort int) string {
	if s.bridge == nil {
		return ""
	}
	token, err := s.bridge.IssueToken(instanceUUID)
	if err != nil {
		slog.Warn("更新探针时签发托管凭据失败（探针将保持独立模式）", "instance", instanceUUID, "err", err)
		return ""
	}
	txt, err := defaultManagedMode.BuildIdentityFile(pluginBridgeWSURL(wsPort), instanceUUID, token)
	if err != nil {
		slog.Warn("更新探针时生成托管身份失败（探针将保持独立模式）", "instance", instanceUUID, "err", err)
		return ""
	}
	return txt
}

// bridgeBlock 为实例签发插件桥 token 并生成探针 config.yml 的 bridge 段（与建服一致）。
// bridge 服务未注入或签发失败时返回空串（探针不连反向 WS，/metrics 不受影响）。
func (s *ProbeUpdateService) bridgeBlock(instanceUUID string, wsPort int) string {
	if s.bridge == nil {
		return ""
	}
	token, err := s.bridge.IssueToken(instanceUUID)
	if err != nil {
		slog.Warn("更新探针时签发插件桥 token 失败（探针将不连反向 WS）", "instance", instanceUUID, "err", err)
		return ""
	}
	return s.bridge.BuildBridgeConfigBlock(pluginBridgeWSURL(wsPort), instanceUUID, token)
}

func (s *ProbeUpdateService) markPushed(instanceUUID string) {
	s.mu.Lock()
	s.lastPushed[instanceUUID] = time.Now()
	s.mu.Unlock()
}

func (s *ProbeUpdateService) lastPushedAt(instanceUUID string) *time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if t, ok := s.lastPushed[instanceUUID]; ok {
		tt := t
		return &tt
	}
	return nil
}
