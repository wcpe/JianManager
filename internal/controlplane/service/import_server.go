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

// ErrImportRejected 导入被拒（Worker 守卫拒绝路径 / jar 不在候选内等业务性拒绝），
// 路由映射 422（不存在路径等按 spec 归 4xx）。
var ErrImportRejected = errors.New("导入被拒绝")

// ErrImportPending 搬迁期间不能删除实例，避免搬迁成功后只留下孤立目录。
var ErrImportPending = errors.New("实例正在导入中，请等待目录搬迁完成")

// ErrImportNotReady 目录尚未接管时不能改写实例规格或释放预留端口。
var ErrImportNotReady = errors.New("导入目录尚未就绪，请核对导入任务")

const importPendingReason = "导入中：正在搬迁目录（完成前请勿启动）"

func importReady(inst *model.Instance) error {
	switch inst.ImportState {
	case "":
		return nil
	case model.ImportStatePending:
		return &PreflightError{Reason: ErrImportPending.Error()}
	default:
		return &PreflightError{Reason: "导入未完成，请在任务中心检查搬迁结果并核对目录后再导入"}
	}
}

// RecoverInterruptedImports 在面板启动、开放 Worker 重连前调用。失去搬迁结果时不能重放、
// 创建或清理目标目录。旧版本未存 import_state，按当时写入的两种明确标记保护已有记录。
func RecoverInterruptedImports(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Instance{}).
			Where("import_state = ? OR (COALESCE(import_state, '') = '' AND status_reason = ?)", model.ImportStatePending, importPendingReason).
			Updates(map[string]any{"import_state": model.ImportStateFailed, "status_reason": "导入未完成：面板重启，请先核对原目录与目标目录"}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Instance{}).
			Where("COALESCE(import_state, '') = '' AND status_reason LIKE ?", "导入未完成：%").
			UpdateColumn("import_state", model.ImportStateFailed).Error; err != nil {
			return err
		}
		return tx.Model(&model.Task{}).
			Where("kind = ? AND state IN ?", model.TaskKindImport, []model.TaskState{model.TaskStatePending, model.TaskStateRunning}).
			Updates(map[string]any{"state": model.TaskStateFailed, "error": "INTERRUPTED"}).Error
	})
}

// ImportServerService 导入现有服务器：
// 探测（代理 Worker InspectServerDir）→ 就地接管 / 搬迁托管区 → 登记实例
// （结构化启动同 provision 路径）+ 探到的内嵌 JDK 登记进 node_jdks（managed=false）。
type ImportServerService struct {
	db       *gorm.DB
	pool     *cpgrpc.ClientPool
	instance *InstanceService
	// tasks 任务中心：migrate 搬迁经任务异步；nil 时回退同步（旧行为/测试）。
	tasks *TaskService
	// probe 是探针下发器（建服/导入共用）。nil 时导入不碰探针文件，
	// 保持“目录里已有一套手工放好的探针”的旧行为。
	probe probeDeployer
}

// probeDeployer 是“向实例下发探针（jar + config + 托管身份）”的能力接口。
//
// 抽成接口而不是直接依赖 *ProvisionService：导入服务只需要这一个动作，
// 而 ProvisionService 带着一大堆建服依赖（core/artifact/binary…），
// 把整坨注进来会让导入路径在测试里根本拉不起来。
//
// 实现方：*ProvisionService（见 SetProbeDeployer 的装配）。
type probeDeployer interface {
	// DeployProbeForInstance 为已存在的实例下发探针；返回是否真的下发了（false=none 无可用制品/未启用）。
	DeployProbeForInstance(inst *model.Instance, node *model.Node, baseURL string) error
}

// SetProbeDeployer 注入探针下发器（main 接线）：非 nil 后导入与收养都会顺带下发探针。
func (s *ImportServerService) SetProbeDeployer(d probeDeployer) { s.probe = d }

// NewImportServerService 创建导入服务。
func NewImportServerService(db *gorm.DB, pool *cpgrpc.ClientPool, instance *InstanceService) *ImportServerService {
	return &ImportServerService{db: db, pool: pool, instance: instance}
}

// SetTaskService 注入任务中心（main 接线）：非 nil 后 migrate 搬迁走后台任务。
func (s *ImportServerService) SetTaskService(t *TaskService) { s.tasks = t }

// ImportInspectRequest 探测请求（POST /instances/import/inspect）。
type ImportInspectRequest struct {
	NodeID uint   `json:"nodeId" binding:"required"`
	Path   string `json:"path" binding:"required"`
}

// ImportJarCandidate 一个核心 jar 候选（对齐 workerpb.ImportJarCandidate）。
type ImportJarCandidate struct {
	LauncherDigest string `json:"launcherDigest,omitempty"`
	MinimumJava    int    `json:"minimumJava,omitempty"`
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	MainClassHint  string `json:"mainClassHint,omitempty"`
}

// ImportJdkCandidate 一个内嵌 JDK 候选（对齐 workerpb.ImportJdkCandidate）。
type ImportJdkCandidate struct {
	Path         string `json:"path"`
	Vendor       string `json:"vendor"`
	Version      string `json:"version"`
	MajorVersion int    `json:"majorVersion"`
	Arch         string `json:"arch"`
}

// ImportInspectResult 探测结果。
type ImportInspectResult struct {
	ProxyKind        string               `json:"proxyKind,omitempty"`
	DetectedPlatform string               `json:"detectedPlatform,omitempty"`
	Ambiguous        bool                 `json:"ambiguous,omitempty"`
	ActiveListener   bool                 `json:"activeListener,omitempty"`
	RequiresLauncher bool                 `json:"requiresLauncher,omitempty"`
	Jars             []ImportJarCandidate `json:"jars"`
	Jdks             []ImportJdkCandidate `json:"jdks"`
	ServerPort       int                  `json:"serverPort"`
	EulaAccepted     bool                 `json:"eulaAccepted"`
	PropsFound       bool                 `json:"propsFound"`
}

// ImportServerRequest 导入请求（POST /instances/import）。
type ImportServerRequest struct {
	ExpectedLauncher string `json:"expectedLauncher,omitempty"`
	ExpectedPlatform string `json:"expectedPlatform,omitempty"`
	GroupID          uint   `json:"groupId,omitempty"`
	ExpectedProxy    string `json:"expectedProxy,omitempty"`
	ExpectedPort     int    `json:"expectedPort,omitempty"`
	NodeID           uint   `json:"nodeId" binding:"required"`
	Path             string `json:"path" binding:"required"`
	Mode             string `json:"mode" binding:"required,oneof=in_place migrate"`
	Name             string `json:"name" binding:"required,min=1,max=128"`
	JarPath          string `json:"jarPath" binding:"required"`
	// JDKID 绑定的既有节点 JDK（0=不绑定）。
	JDKID uint `json:"jdkId"`
	// RegisterJdkPaths 勾选登记的内嵌 JDK 路径（必须命中探测候选，登记为 managed=false）。
	RegisterJdkPaths []string `json:"registerJdkPaths"`
	MemoryMb         int      `json:"memoryMb"`
	// OnlineMode 预留字段（spec §3.2 请求形状）：导入不改写 server.properties，
	// 正版校验以原目录文件为准，当前不生效。
	OnlineMode *bool `json:"onlineMode"`
}

// Inspect 代理 Worker 探测某目录（守卫在 Worker 侧强制执行）。
func (s *ImportServerService) Inspect(ctx context.Context, nodeID uint, path string) (*ImportInspectResult, error) {
	client, err := s.workerClient(nodeID)
	if err != nil {
		return nil, err
	}
	inspectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := client.Worker.InspectServerDir(inspectCtx, &workerpb.InspectServerDirRequest{Path: path})
	if err != nil {
		return nil, fmt.Errorf("Worker InspectServerDir RPC 失败: %w", err)
	}
	if !resp.Success {
		return nil, fmt.Errorf("%w: %s", ErrImportRejected, resp.Error)
	}
	return mapInspectResult(resp), nil
}

// Import 导入一个现成服务器目录为受管实例。流程（spec §3.2）：
//  1. 服务端重新探测（守卫强制 + 端口/JDK 候选取服务端真源，不信任前端复述）；
//  2. 校验节点和探测端口，登记实例并为搬迁预留目标路径（就地模式直接接管）；
//  3. 搬迁模式调 ImportServerDir，待节点确认完成后再注册实例和发布拓扑；
//  4. registerJdkPaths 逐个登记 node_jdks（managed=false，外部登记语义）。
func (s *ImportServerService) Import(ctx context.Context, req ImportServerRequest) (*model.Instance, string, error) {
	if req.Mode != "in_place" && req.Mode != "migrate" {
		return nil, "", ErrImportRejected
	}
	client, err := s.workerClient(req.NodeID)
	if err != nil {
		return nil, "", err
	}

	inspectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	resp, err := client.Worker.InspectServerDir(inspectCtx, &workerpb.InspectServerDirRequest{Path: req.Path})
	cancel()
	if err != nil {
		return nil, "", fmt.Errorf("Worker InspectServerDir RPC 失败: %w", err)
	}
	if !resp.Success {
		return nil, "", fmt.Errorf("%w: %s", ErrImportRejected, resp.Error)
	}
	inspect := mapInspectResult(resp)
	if req.ExpectedPlatform != "" && req.ExpectedPlatform != inspect.DetectedPlatform || inspect.Ambiguous || inspect.RequiresLauncher || inspect.ActiveListener && (req.Mode != "in_place" || inspect.ProxyKind != "") ||
		req.ExpectedProxy != inspect.ProxyKind || req.ExpectedPort != 0 && req.ExpectedPort != inspect.ServerPort ||
		inspect.ProxyKind != "" && (req.ExpectedPort == 0 || inspect.PropsFound || !validProxyKind(inspect.ProxyKind)) {
		return nil, "", ErrImportRejected
	}

	// 所选核心 jar 必须在探测候选内：防任意相对路径注入结构化启动命令。
	if !jarInCandidates(inspect.Jars, req.JarPath) {
		return nil, "", fmt.Errorf("%w: 所选 jar 不在探测候选内: %s", ErrImportRejected, req.JarPath)
	}

	if !safeLaunchRelPath(req.JarPath) {
		return nil, "", ErrImportRejected
	}
	native := inspect.DetectedPlatform == "bedrock"
	typ, kind := model.InstanceTypeMinecraftJava, inspect.kind()
	if native {
		if req.MemoryMb < 1 || req.Mode != "in_place" || req.ExpectedPlatform != "bedrock" || req.ExpectedPort != inspect.ServerPort || inspect.ActiveListener || inspect.ProxyKind != "" || req.JDKID != 0 || len(req.RegisterJdkPaths) > 0 || req.JarPath != "bedrock_server" || !validSum(req.ExpectedLauncher) || !strings.HasPrefix(req.Name, "test-") || !s.instance.deployment.permits("test") {
			return nil, "", ErrImportRejected
		}
		typ, kind = model.InstanceTypeGeneric, model.InstanceKindBinary
	}
	spec := LaunchSpec{MemoryMb: req.MemoryMb, CoreJar: req.JarPath, CoreKind: inspect.DetectedPlatform, OmitNogui: inspect.ProxyKind != ""}
	for _, candidate := range inspect.Jars {
		if candidate.Path != req.JarPath {
			continue
		}
		if candidate.LauncherDigest != req.ExpectedLauncher {
			return nil, "", ErrImportRejected
		}
		if native {
			spec.LauncherDigest = candidate.LauncherDigest
		} else if candidate.LauncherDigest != "" {
			if (inspect.DetectedPlatform != "forge" && inspect.DetectedPlatform != "neoforge") || !validSum(candidate.LauncherDigest) || req.JDKID == 0 || !safeLaunchRelPath(req.JarPath) {
				return nil, "", ErrImportRejected
			}
			spec.JavaArgFiles = []string{req.JarPath}
			spec.LauncherDigest = candidate.LauncherDigest
		}
		if candidate.Path == req.JarPath && candidate.MinimumJava > 0 && req.JDKID != 0 {
			var jdk model.NodeJDK
			if err := s.db.WithContext(ctx).Select("major_version").Where("id=? AND node_id=?", req.JDKID, req.NodeID).Take(&jdk).Error; err != nil || jdk.MajorVersion < candidate.MinimumJava {
				return nil, "", fmt.Errorf("%w: Java %d+", ErrImportRejected, candidate.MinimumJava)
			}
		}
	}

	specJSON, err := json.Marshal(spec)
	if err != nil {
		return nil, "", err
	}
	inPlace := req.Mode == "in_place"

	// ── 就地接管：O(1) 无拷贝，同步建实例即完成（工作目录=原目录绝对路径，托管区外例外）。
	if inPlace {
		inst, err := s.instance.CreateManual(CreateInstanceRequest{
			GroupID: req.GroupID, Kind: kind, importProxyKind: inspect.ProxyKind,
			NodeID: req.NodeID, Name: req.Name, Type: typ,
			Role: inspect.role(), ProcessType: model.ProcessTypeDaemon, JDKID: req.JDKID,
			LaunchSpec: string(specJSON), ServerPort: inspect.ServerPort, AutoRestart: !native,
			importWorkDir: strings.TrimSpace(req.Path), importInPlace: true,
		})
		if err != nil {
			return nil, "", err
		}
		s.registerJdkPaths(req.NodeID, inspect.Jdks, req.RegisterJdkPaths)
		// 就地导入的目录里「本来就在跑」是常态（运维用 tmux/systemd 起的服），
		// 而导入后实例记的是 STOPPED——面板写停止、玩家却能进，是一眼就看得出的分裂。
		// 故导入后立即尝试一次“不重启”的收养：只把现有进程登记为运行态。
		// 目录本来就停着 → ErrAdoptInPlaceNoRuntime，属正常结果（保持 STOPPED），不算失败。
		s.adoptInPlaceAfterImport(inst)
		return inst, "", nil
	}

	// 同步、异步路径都先通过手工建服的节点与端口校验，预留后再移动文件。
	rel := allocWorkDirRel(req.Name)
	slug := rel[strings.LastIndex(rel, "/")+1:]
	inst, err := s.createImportedInstance(req, specJSON, inspect, rel)
	if err != nil {
		return nil, "", err
	}
	nodeID, path := req.NodeID, req.Path
	jdks, regJdks := inspect.Jdks, req.RegisterJdkPaths
	move := func(ctx context.Context, stage func(int, string)) (string, error) {
		// 即便 RPC 超时或执行体异常，也不把未确认的目录交给实例管理。
		finished := false
		defer func() {
			if !finished {
				s.failMigration(inst.ID)
			}
		}()
		cli, err := s.workerClient(nodeID)
		if err != nil {
			return "", err
		}
		if err := s.migrateOnWorker(ctx, cli, path, slug, stage); err != nil {
			return "", err
		}
		if err := s.finishMigration(inst.ID); err != nil {
			return "", err
		}
		finished = true
		s.registerJdkPaths(nodeID, jdks, regJdks)
		return "", nil
	}
	if s.tasks == nil {
		if _, err := move(ctx, nil); err != nil {
			return nil, "", err
		}
		ready, err := s.instance.GetByID(inst.ID)
		return ready, "", err
	}
	taskID := s.tasks.RunAsync(RunSpec{
		NodeID: nodeID, InstanceID: inst.ID, Kind: model.TaskKindImport,
		Title: fmt.Sprintf("导入服务器 %s", inst.Name),
	}, move)
	if taskID == "" {
		s.failMigration(inst.ID)
		return nil, "", errors.New("导入任务登记失败，原目录未移动")
	}
	return inst, taskID, nil
}

func (s *ImportServerService) failMigration(id uint) {
	if err := s.db.Model(&model.Instance{}).Where("id = ? AND import_state = ?", id, model.ImportStatePending).
		Updates(map[string]any{"import_state": model.ImportStateFailed, "status_reason": "导入未完成：请查看任务详情并核对目录，移除实例时将保留目录"}).Error; err != nil {
		slog.Error("记录搬迁失败状态失败", "instanceId", id, "error", err)
	}
}

func (s *ImportServerService) finishMigration(id uint) error {
	release := s.instance.acquireInstanceOperation(id)
	defer release()
	inst, err := s.instance.GetByID(id)
	if err != nil {
		return err
	}
	result := s.db.Model(inst).Where("import_state = ?", model.ImportStatePending).
		Updates(map[string]any{"import_state": "", "status_reason": ""})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("导入状态已改变，请核对目标目录")
	}
	// 与普通创建一致，Worker 临时离线可由重连或下次启动重试。
	if err := s.instance.registerOnWorkerLocked(inst); err != nil {
		slog.Warn("目录已搬迁，实例注册将在重连或启动时重试", "instanceId", id, "error", err)
	}
	s.instance.pushTopologyAsync(beaconPushEventCreate, inst)
	return nil
}

// createImportedInstance 建导入实例（结构化启动同 provision，backend 角色可注册代理/可克隆）。
func (s *ImportServerService) createImportedInstance(req ImportServerRequest, specJSON []byte, inspect *ImportInspectResult, relWorkDir string) (*model.Instance, error) {
	return s.instance.CreateManual(CreateInstanceRequest{
		GroupID: req.GroupID, Kind: inspect.kind(), importProxyKind: inspect.ProxyKind,
		NodeID: req.NodeID, Name: req.Name, Type: model.InstanceTypeMinecraftJava,
		Role: inspect.role(), ProcessType: model.ProcessTypeDaemon, JDKID: req.JDKID,
		LaunchSpec: string(specJSON), ServerPort: inspect.ServerPort, AutoRestart: true,
		importWorkDir: relWorkDir, importPending: true,
	})
}

// migrateOnWorker 委托 Worker 搬迁原目录到托管区 slug（stage 非 nil 上报阶段）。
func (s *ImportServerService) migrateOnWorker(ctx context.Context, client *cpgrpc.Client, path, slug string, stage func(int, string)) error {
	if stage != nil {
		stage(20, "搬迁目录到托管区…")
	}
	moveCtx, cancelMove := context.WithTimeout(ctx, 30*time.Minute)
	defer cancelMove()
	mv, err := client.Worker.ImportServerDir(moveCtx, &workerpb.ImportServerDirRequest{
		Path: path, Mode: "migrate", TargetSlug: slug,
	})
	if err != nil {
		return fmt.Errorf("Worker ImportServerDir RPC 失败: %w", err)
	}
	if !mv.Success {
		return fmt.Errorf("%w: %s", ErrImportRejected, mv.Error)
	}
	return nil
}

// registerJdkPaths 把勾选的内嵌 JDK 登记进 node_jdks（managed=false：外部登记语义，
// 平台永不删其文件）。仅接受命中探测候选的路径（元数据取服务端探测真源）；
// 已登记（同节点同路径）跳过；单条失败仅告警不阻断导入（实例已建成）。
func (s *ImportServerService) registerJdkPaths(nodeID uint, candidates []ImportJdkCandidate, paths []string) {
	for _, p := range paths {
		var cand *ImportJdkCandidate
		for i := range candidates {
			if candidates[i].Path == p {
				cand = &candidates[i]
				break
			}
		}
		if cand == nil {
			slog.Warn("导入：登记 JDK 路径不在探测候选内，跳过", "nodeId", nodeID, "path", p)
			continue
		}
		var existing model.NodeJDK
		err := s.db.Where("node_id = ? AND path = ?", nodeID, cand.Path).First(&existing).Error
		if err == nil {
			continue // 已登记，不重复
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			slog.Warn("导入：查询既有 JDK 登记失败，跳过", "nodeId", nodeID, "path", p, "error", err)
			continue
		}
		if err := s.db.Create(&model.NodeJDK{
			NodeID:       nodeID,
			Vendor:       cand.Vendor,
			MajorVersion: cand.MajorVersion,
			Version:      cand.Version,
			Arch:         cand.Arch,
			Path:         cand.Path,
			Managed:      false,
		}).Error; err != nil {
			slog.Warn("导入：登记内嵌 JDK 失败（不阻断导入）", "nodeId", nodeID, "path", p, "error", err)
		}
	}
}

func (s *ImportServerService) workerClient(nodeID uint) (*cpgrpc.Client, error) {
	var node model.Node
	if err := s.db.First(&node, nodeID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNodeNotFound
		}
		return nil, fmt.Errorf("查找节点失败: %w", err)
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return nil, ErrNodeOffline
	}
	return client, nil
}

func jarInCandidates(jars []ImportJarCandidate, path string) bool {
	for _, j := range jars {
		if j.Path == path {
			return true
		}
	}
	return false
}

func validProxyKind(v string) bool { return v == "velocity" || v == "bungeecord" || v == "waterfall" }
func (r *ImportInspectResult) role() model.InstanceRole {
	if r.ProxyKind != "" {
		return model.InstanceRoleProxy
	}
	return model.InstanceRoleBackend
}
func (r *ImportInspectResult) kind() model.InstanceKind {
	if r.ProxyKind != "" {
		return model.InstanceKindProxy
	}
	return model.InstanceKindPlugin
}
func mapInspectResult(resp *workerpb.InspectServerDirResponse) *ImportInspectResult {
	out := &ImportInspectResult{
		ProxyKind: resp.ProxyKind, DetectedPlatform: resp.DetectedPlatform, Ambiguous: resp.Ambiguous, ActiveListener: resp.ActiveListener, RequiresLauncher: resp.RequiresLauncher,
		Jars:         make([]ImportJarCandidate, 0, len(resp.Jars)),
		Jdks:         make([]ImportJdkCandidate, 0, len(resp.Jdks)),
		ServerPort:   int(resp.ServerPort),
		EulaAccepted: resp.EulaAccepted,
		PropsFound:   resp.PropsFound,
	}
	for _, j := range resp.Jars {
		out.Jars = append(out.Jars, ImportJarCandidate{LauncherDigest: j.LauncherDigest, MinimumJava: int(j.MinimumJava), Path: j.Path, Size: j.Size, MainClassHint: j.MainClassHint})
	}
	for _, j := range resp.Jdks {
		out.Jdks = append(out.Jdks, ImportJdkCandidate{
			Path: j.Path, Vendor: j.Vendor, Version: j.Version, MajorVersion: int(j.MajorVersion), Arch: j.Arch,
		})
	}
	return out
}
