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

// proxyMotd 是平台生成代理配置时写入的默认 motd。
const proxyMotd = "JianManager Proxy"

// ProxyService 搭建代理实例并把 proxy↔backend 注册关系落到代理实际配置。
// 同时实现 RegistrationSyncer：注册关系变更后重写代理 servers/priorities/forced-host 与下发 Velocity secret。
type ProxyService struct {
	db       *gorm.DB
	pool     *cpgrpc.ClientPool
	instance *InstanceService
	core     *CoreService
	reg      *RegistrationService
	// tasks 非 nil 时启用代理供给异步任务，避免 HTTP 请求取消中断慢下载。
	tasks *TaskService
}

// NewProxyService 创建代理服务。
func NewProxyService(db *gorm.DB, pool *cpgrpc.ClientPool, instance *InstanceService, core *CoreService, reg *RegistrationService) *ProxyService {
	return &ProxyService{db: db, pool: pool, instance: instance, core: core, reg: reg}
}

// SetTaskService 注入任务中心；非 nil 后代理供给走后台任务。
func (p *ProxyService) SetTaskService(tasks *TaskService) { p.tasks = tasks }

// ProvisionProxyRequest 向导式创建代理实例请求。
type ProvisionProxyRequest struct {
	NodeID    uint     `json:"nodeId" binding:"required"`
	Name      string   `json:"name" binding:"required,min=1,max=128"`
	ProxyType string   `json:"proxyType" binding:"required"` // velocity|waterfall|bungeecord
	Version   string   `json:"version"`                      // velocity/waterfall 的版本；bungeecord 忽略
	Build     int      `json:"build"`
	JDKID     uint     `json:"jdkId"`
	MemoryMb  int      `json:"memoryMb"`
	JvmArgs   []string `json:"jvmArgs"`
	GroupID   uint     `json:"groupId"`
	// OnlineMode 代理是否向 Mojang 校验正版（缺省 true=正版网络；离线模式群组服传 false）。
	OnlineMode *bool `json:"onlineMode"`
	// BackendRegistrations 可选：创建时即注册的后端。
	BackendRegistrations []CreateRegistrationRequest `json:"backendRegistrations"`
}

// ProvisionProxyResult 代理搭建结果。
type ProvisionProxyResult struct {
	Instance         *model.Instance    `json:"instance"`
	TaskID           string             `json:"taskId"`
	ForwardingSecret string             `json:"forwardingSecret,omitempty"` // 仅 Velocity，返回一次供用户留存
	Registrations    []RegistrationView `json:"registrations"`
	Warnings         []string           `json:"warnings,omitempty"`
}

// ProvisionProxy 端到端同步搭建代理，保留给既有调用方与未接线任务中心的兼容路径。
func (p *ProxyService) ProvisionProxy(ctx context.Context, req ProvisionProxyRequest) (*ProvisionProxyResult, error) {
	result, core, err := p.prepareProxy(ctx, req)
	if err != nil {
		return result, err
	}
	if err := p.finishProxy(ctx, req, result, core, false); err != nil {
		return result, err
	}
	return result, nil
}

// ProvisionProxyAsync 同步创建实例并登记任务，下载/配置/注册在独立后台 context 中执行。
// 失败时复用实例删除编排清理 Worker 注册、工作目录、数据库实例与注册关系。
func (p *ProxyService) ProvisionProxyAsync(ctx context.Context, req ProvisionProxyRequest, createdBy uint) (*ProvisionProxyResult, error) {
	if p.tasks == nil {
		return p.ProvisionProxy(ctx, req)
	}
	result, core, err := p.prepareProxy(ctx, req)
	if err != nil {
		if result != nil && result.Instance != nil {
			if cleanupErr := p.instance.Delete(result.Instance.ID); cleanupErr != nil {
				return result, fmt.Errorf("%w；失败补偿清理失败: %v", err, cleanupErr)
			}
		}
		return nil, err
	}
	// 代理搭建必须在后台任务启动前完成「实例即时注册」（幂等）：重连重推只在节点重连时
	// 快照推送，若只依赖它，新建实例直到下次重连前一直「未注册」，核心下载必失败
	// （304/306/308/310/312 五次同因）。此处此时实例行已提交、任务尚未启动，无锁竞争。
	var resyncNode model.Node
	if p.db != nil && p.instance != nil && p.db.First(&resyncNode, req.NodeID).Error == nil {
		p.instance.ResyncNode(resyncNode.UUID)
	}
	// 存搭建参数供损毁后「重建」复用：与 server 一致，失败进 DAMAGED 后参数已在库。
	if specJSON, mErr := json.Marshal(req); mErr == nil {
		_ = p.db.Model(&model.Instance{}).Where("id = ?", result.Instance.ID).Update("provision_spec", string(specJSON)).Error
	}
	provisionReason := "搭建中：正在供给代理核心与配置（完成前请勿启动）"
	result.Instance.StatusReason = provisionReason
	p.setProvisionReason(result.Instance.ID, provisionReason)
	backgroundInstance := *result.Instance
	secret := result.ForwardingSecret
	title := fmt.Sprintf("一键搭建代理 %s（%s %s）", backgroundInstance.Name, req.ProxyType, req.Version)
	result.TaskID = p.tasks.RunAsync(RunSpec{
		NodeID: req.NodeID, InstanceID: backgroundInstance.ID, Kind: model.TaskKindProvision, Title: title, CreatedBy: createdBy,
	}, func(ctx context.Context, stage func(int, string)) (string, error) {
		return p.runProxyProvision(ctx, req, &backgroundInstance, secret, core, stage)
	})
	if result.TaskID != "" {
		return result, nil
	}
	cleanupErr := p.instance.Delete(result.Instance.ID)
	if cleanupErr != nil {
		return result, fmt.Errorf("登记代理供给任务失败，且补偿清理失败: %w", cleanupErr)
	}
	return nil, fmt.Errorf("登记代理供给任务失败")
}

func (p *ProxyService) prepareProxy(ctx context.Context, req ProvisionProxyRequest) (*ProvisionProxyResult, *CoreInfo, error) {
	if !IsProxyCore(req.ProxyType) {
		return nil, nil, fmt.Errorf("不支持的代理类型: %s", req.ProxyType)
	}
	core, err := p.core.ResolveBuild(ctx, req.ProxyType, req.Version, req.Build)
	if err != nil {
		return nil, nil, err
	}
	inst, secret, err := p.createProxyInstance(req, core)
	if err != nil {
		return inst2result(inst, secret), nil, err
	}
	return inst2result(inst, secret), core, nil
}

// launchSpecForProxy 组装代理实例的结构化启动规格。
//
// 代理与后端子服共用「核心统一落盘为 server.jar」的约定（provisionCoreJar），
// 代价是 jar 文件名不再携带核心类型；故这里把已解析出的代理核心类型显式写进 CoreKind，
// 供日志采集规则推导使用——否则平台自己搭建/重建的代理恒得 bukkit 规则，
// BungeeCord 的 `proxy.log.0`（工作目录根）永远采不到，即本项要修的生产缺陷静默复现。
func launchSpecForProxy(req ProvisionProxyRequest, core *CoreInfo) LaunchSpec {
	return LaunchSpec{
		MemoryMb: req.MemoryMb, JvmArgs: req.JvmArgs,
		CoreJar: provisionCoreJar, CoreKind: coreKindOf(core), OmitNogui: true,
	}
}

func (p *ProxyService) createProxyInstance(req ProvisionProxyRequest, core *CoreInfo) (*model.Instance, string, error) {
	// 节点级端口分配互斥：从占用快照到实例落库（Create）全程持锁，防同节点并发
	// 建服/克隆/代理分配选中同一端口。
	releasePortAlloc := p.instance.lockNodePortAlloc()
	defer releasePortAlloc()
	// 代理端无法加载 Bukkit 探针插件，不分配探针端口（ProbePort 恒 0）。
	ports, err := allocPortsForNode(p.db, req.NodeID, false)
	if err != nil {
		return nil, "", err
	}
	secret := ""
	if IsVelocityCore(req.ProxyType) {
		secret = genForwardingSecret()
	}
	specJSON, err := json.Marshal(launchSpecForProxy(req, core))
	if err != nil {
		return nil, secret, err
	}
	inst, err := p.instance.Create(CreateInstanceRequest{
		NodeID: req.NodeID, Name: req.Name, Type: model.InstanceTypeMinecraftJava, Role: model.InstanceRoleProxy,
		// 代理恒为 proxy 类别：与它跑的是 Velocity 还是 BungeeCord 无关。
		Kind:        model.InstanceKindProxy,
		ProcessType: model.ProcessTypeDaemon, JDKID: req.JDKID, LaunchSpec: string(specJSON),
		ServerPort: ports.ServerPort, AutoRestart: true, GroupID: req.GroupID,
	})
	if err != nil {
		return nil, secret, err
	}
	if err := p.persistProxySettings(inst, boolOr(req.OnlineMode, true), secret); err != nil {
		return inst, secret, err
	}
	return inst, secret, nil
}

func (p *ProxyService) persistProxySettings(inst *model.Instance, onlineMode bool, secret string) error {
	updates := map[string]any{"proxy_online_mode": onlineMode}
	if secret != "" {
		updates["forwarding_secret"] = secret
	}
	if err := p.db.Model(inst).Updates(updates).Error; err != nil {
		return fmt.Errorf("保存代理设置失败: %w", err)
	}
	inst.ProxyOnlineMode = onlineMode
	inst.ForwardingSecret = secret
	return nil
}

func (p *ProxyService) finishProxy(ctx context.Context, req ProvisionProxyRequest, result *ProvisionProxyResult, core *CoreInfo, failOnConfigError bool) error {
	if err := p.provisionProxyOnWorker(ctx, result.Instance, core); err != nil {
		return fmt.Errorf("代理搭建失败: %w", err)
	}
	for _, registration := range req.BackendRegistrations {
		view, err := p.reg.Create(result.Instance.ID, registration)
		if view != nil {
			result.Registrations = append(result.Registrations, *view)
		}
		if err != nil {
			result.Warnings = append(result.Warnings, err.Error())
		}
	}
	warnings, err := p.syncProxyDetailed(result.Instance.ID)
	result.Warnings = append(result.Warnings, warnings...)
	if err == nil {
		return nil
	}
	result.Warnings = append(result.Warnings, err.Error())
	if failOnConfigError {
		return fmt.Errorf("生成代理配置失败: %w", err)
	}
	return nil
}

func (p *ProxyService) runProxyProvision(ctx context.Context, req ProvisionProxyRequest, inst *model.Instance, secret string, core *CoreInfo, stage func(int, string)) (string, error) {
	backgroundResult := inst2result(inst, secret)
	stage(10, "下载代理核心（源站较慢时可能需要数分钟）…")
	if err := p.finishProxy(ctx, req, backgroundResult, core, true); err != nil {
		stage(90, "供给失败，标记损毁态待重建…")
		return "", p.markProxyDamaged(inst, err)
	}
	stage(95, "代理核心、配置与后端注册已就绪")
	p.setProvisionReason(inst.ID, "")
	slog.Info("代理一键供给完成", "instance", inst.Name, "instanceId", inst.ID)
	return "", nil
}

// RebuildProxy 重建损毁代理实例：复用已存 ProvisionSpec + forwarding_secret 重跑代理搭建到既有
// 工作目录，无需重填。仅 DAMAGED 且有 ProvisionSpec 的代理可重建；成功→STOPPED、失败→仍 DAMAGED。
func (p *ProxyService) RebuildProxy(ctx context.Context, instanceID uint, createdBy uint) (string, error) {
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
	var req ProvisionProxyRequest
	if err := json.Unmarshal([]byte(inst.ProvisionSpec), &req); err != nil {
		return "", fmt.Errorf("解析搭建参数失败: %w", err)
	}
	if p.tasks == nil {
		return "", fmt.Errorf("重建需任务中心底座")
	}
	if err := ensureProvisionIdle(p.db, inst.ID); err != nil {
		return "", err
	}
	core, err := p.core.ResolveBuild(ctx, req.ProxyType, req.Version, req.Build)
	if err != nil {
		return "", err
	}
	secret := inst.ForwardingSecret // 复用已存 secret，避免与后端注册配置的 secret 失配
	// 重建重新解析了核心，顺带为「本字段引入之前创建的实例」补上核心类型：
	// 否则重建后的代理仍按 bukkit 规则采集。补写失败不阻断重建（回退 jar 名匹配）。
	if backfillErr := backfillLaunchSpecCoreKind(p.db, &inst, core); backfillErr != nil {
		slog.Warn("重建时补写核心类型失败（日志采集规则将回退按 jar 名匹配）",
			"instance", inst.Name, "instanceId", inst.ID, "error", backfillErr)
	}
	p.setProvisionReason(inst.ID, "重建中：正在重新供给代理核心与配置（完成前请勿启动）")
	title := fmt.Sprintf("重建代理 %s（%s %s）", inst.Name, req.ProxyType, req.Version)
	backgroundInstance := inst
	taskID := p.tasks.RunAsync(RunSpec{
		NodeID: inst.NodeID, InstanceID: inst.ID, Kind: model.TaskKindProvision, Title: title, CreatedBy: createdBy,
	}, func(ctx context.Context, stage func(int, string)) (string, error) {
		return p.runProxyRebuild(ctx, req, &backgroundInstance, secret, core, stage)
	})
	if taskID == "" {
		err := fmt.Errorf("登记重建任务失败")
		markProvisionFailed(p.db, inst.ID, err)
		return "", err
	}
	return taskID, nil
}

// runProxyRebuild 重跑代理搭建（finishProxy）到既有实例：成功→损毁转 STOPPED 清原因，失败→保持 DAMAGED。
func (p *ProxyService) runProxyRebuild(ctx context.Context, req ProvisionProxyRequest, inst *model.Instance, secret string, core *CoreInfo, stage func(int, string)) (string, error) {
	stage(10, "重建：下载代理核心与配置…")
	if err := p.finishProxy(ctx, req, inst2result(inst, secret), core, true); err != nil {
		_ = p.db.Model(&model.Instance{}).Where("id = ?", inst.ID).Update("status_reason", "重建未完成："+err.Error()).Error
		return "", err // 保持 DAMAGED
	}
	_ = p.db.Model(&model.Instance{}).Where("id = ?", inst.ID).
		Updates(map[string]any{"status": model.InstanceStatusStopped, "status_reason": ""}).Error
	slog.Info("代理重建完成", "instance", inst.Name, "instanceId", inst.ID)
	return "", nil
}

// markProxyDamaged 代理搭建/重建失败 → 损毁态：不再删除实例，改标 DAMAGED 保留原始搭建参数
// （ProvisionSpec）与 forwarding_secret 供「重建」复用；失败原因写 statusReason。
// （此前是删实例做失败补偿；改为可重建，与 server 搭建失败语义对齐；旧「待清理」文案无其他逻辑依赖。）
func (p *ProxyService) markProxyDamaged(inst *model.Instance, cause error) error {
	if err := p.db.Model(&model.Instance{}).Where("id = ?", inst.ID).
		Updates(map[string]any{"status": model.InstanceStatusDamaged, "status_reason": "搭建未完成：" + cause.Error()}).Error; err != nil {
		return fmt.Errorf("%w；标记损毁态失败: %v", cause, err)
	}
	return cause
}

func (p *ProxyService) persistProvisionReason(instanceID uint, reason string) error {
	return p.db.Model(&model.Instance{}).Where("id = ?", instanceID).Update("status_reason", reason).Error
}

func (p *ProxyService) setProvisionReason(instanceID uint, reason string) {
	if err := p.persistProvisionReason(instanceID, reason); err != nil {
		slog.Warn("更新代理供给原因失败", "instanceId", instanceID, "error", err)
	}
}

func inst2result(inst *model.Instance, secret string) *ProvisionProxyResult {
	r := &ProvisionProxyResult{Instance: inst}
	if secret != "" {
		r.ForwardingSecret = secret
	}
	return r
}

// SyncProxy 实现 RegistrationSyncer：把注册关系落到代理实际配置并下发 secret。
// 仅在代理配置写入失败（代理离线）时返回错误；后端下发问题作为 warning 记日志，不阻断注册。
func (p *ProxyService) SyncProxy(proxyID uint) error {
	warnings, err := p.syncProxyDetailed(proxyID)
	for _, w := range warnings {
		slog.Warn("代理配置同步告警", "proxyId", proxyID, "warning", w)
	}
	return err
}

// Resync 手动重推（代理/后端离线恢复后），返回 secret 一致性与告警。
func (p *ProxyService) Resync(proxyID uint) (consistent bool, warnings []string, err error) {
	warnings, err = p.syncProxyDetailed(proxyID)
	consistent = true
	for _, w := range warnings {
		if containsSecretInconsistency(w) {
			consistent = false
		}
	}
	return consistent, warnings, err
}

// syncProxyDetailed 重写代理配置（servers/try/forced-hosts）并向各后端下发转发配置，返回告警列表。
func (p *ProxyService) syncProxyDetailed(proxyID uint) ([]string, error) {
	var proxy model.Instance
	if err := p.db.First(&proxy, proxyID).Error; err != nil {
		return nil, fmt.Errorf("代理实例不存在: %w", err)
	}
	if proxy.Role != model.InstanceRoleProxy {
		return nil, ErrNotAProxy
	}

	// Imported proxies keep their own forwarding policy and route files.
	// A missing locally generated secret cannot be used to infer BungeeCord.
	if proxy.ImportedProxyKind != "" || proxy.WorkDirInPlace {
		return nil, errors.New("外部代理仅保存注册关系。请在发布工作台核对代理路由和后端转发配置，未自动写入文件")
	}
	proxyClient, err := p.clientForInstance(&proxy)
	if err != nil {
		return nil, fmt.Errorf("代理 %s 不可达，无法写配置: %w", proxy.Name, err)
	}

	var regs []model.ServerRegistration
	p.db.Where("proxy_id = ? AND enabled = ?", proxyID, true).Order("priority asc, id asc").Find(&regs)

	var warnings []string
	entries := make([]proxyServerEntry, 0, len(regs))
	for _, r := range regs {
		var backend model.Instance
		if err := p.db.First(&backend, r.BackendID).Error; err != nil {
			warnings = append(warnings, fmt.Sprintf("注册 %s 的后端(id=%d)不存在，已跳过", r.Alias, r.BackendID))
			continue
		}
		addr, aerr := p.backendAddress(&proxy, &backend)
		if aerr != nil {
			warnings = append(warnings, aerr.Error())
			continue
		}
		entries = append(entries, proxyServerEntry{Alias: r.Alias, Address: addr, ForcedHost: r.ForcedHost, Restricted: r.Restricted})
	}

	isVelocity := proxy.ForwardingSecret != ""

	// 代理自身未分配监听端口时**必须拒绝写配置**，不能把 0 写进监听地址。
	//
	// 为什么这条保护是必需的：导入进来的代理实例 server_port 常常是 0（代理没有
	// server.properties，端口探测探不到）。一旦照 0 生成配置，BungeeCord 会写成
	// `host: "0.0.0.0:0"`、Velocity 写成 `bind = "0.0.0.0:0"`，代理随即绑定到随机端口，
	// **玩家入口直接消失**且日志里只有一行 `Listening on 0.0.0.0:0`，极难定位。
	//
	// 该缺陷真实发生过：bungee-main 的 server_port 长期为 0，一次后端注册触发的
	// SyncProxy 就把 config.yml 改写成 0，生产入口中断。此处与 backendAddress 里
	// 对后端端口的同口径保护对齐——宁可让同步失败并显式报错，也不静默写坏入口。
	if proxy.ServerPort <= 0 {
		return warnings, fmt.Errorf("代理 %s 未分配监听端口（server_port=%d），拒绝写出会让入口失效的配置", proxy.Name, proxy.ServerPort)
	}

	// 写代理配置（critical）。online-mode 取持久化选择，避免每次同步把它重置。
	if isVelocity {
		velocityContent, verr := buildVelocityToml(proxy.ServerPort, proxyMotd, proxy.ProxyOnlineMode, entries)
		if verr != nil {
			return warnings, verr
		}
		if err := p.writeConfig(proxyClient, proxy.UUID, "velocity.toml", velocityContent); err != nil {
			return warnings, fmt.Errorf("写 velocity.toml 失败: %w", err)
		}
		// 确保 forwarding.secret 文件存在（provision 已写，这里幂等补写）。
		if err := p.writeConfig(proxyClient, proxy.UUID, "forwarding.secret", proxy.ForwardingSecret); err != nil {
			warnings = append(warnings, fmt.Sprintf("写 forwarding.secret 失败: %v", err))
		}
	} else {
		content, berr := buildBungeeConfig(proxy.ServerPort, proxyMotd, proxy.ProxyOnlineMode, entries)
		if berr != nil {
			return warnings, berr
		}
		if err := p.writeConfig(proxyClient, proxy.UUID, "config.yml", content); err != nil {
			return warnings, fmt.Errorf("写 config.yml 失败: %w", err)
		}
	}

	// 向各后端下发转发配置（best-effort）。
	for _, r := range regs {
		var backend model.Instance
		if err := p.db.First(&backend, r.BackendID).Error; err != nil {
			continue
		}
		if w := p.distributeToBackend(&proxy, &backend, isVelocity); w != "" {
			warnings = append(warnings, w)
		}
	}

	// Velocity 跨代理 secret 一致性校验。
	if isVelocity {
		seen := map[uint]bool{}
		for _, r := range regs {
			if seen[r.BackendID] {
				continue
			}
			seen[r.BackendID] = true
			if w := p.checkSecretConsistency(r.BackendID); w != "" {
				warnings = append(warnings, w)
			}
		}
	}
	return warnings, nil
}

// distributeToBackend 把转发配置下发到一个后端（Velocity secret / Bungee 开关）。返回告警（空表示成功）。
func (p *ProxyService) distributeToBackend(proxy, backend *model.Instance, isVelocity bool) string {
	client, err := p.clientForInstance(backend)
	if err != nil {
		return fmt.Sprintf("后端 %s 离线，转发配置未下发（恢复后请对代理 resync）", backend.Name)
	}
	if isVelocity {
		existing := p.readConfig(client, backend.UUID, "config/paper-global.yml")
		merged, merr := mergeVelocitySecretIntoPaperGlobal(existing, proxy.ForwardingSecret)
		if merr != nil {
			return fmt.Sprintf("后端 %s 合并 paper-global.yml 失败: %v", backend.Name, merr)
		}
		if err := p.writeConfig(client, backend.UUID, "config/paper-global.yml", merged); err != nil {
			return fmt.Sprintf("后端 %s 写 paper-global.yml 失败: %v", backend.Name, err)
		}
		return ""
	}
	// BungeeCord/Waterfall：spigot.yml settings.bungeecord=true + paper-global proxies.bungee-cord.online-mode=false
	spig := p.readConfig(client, backend.UUID, "spigot.yml")
	mSpig, serr := mergeBungeeIntoSpigot(spig)
	if serr != nil {
		return fmt.Sprintf("后端 %s 合并 spigot.yml 失败: %v", backend.Name, serr)
	}
	if err := p.writeConfig(client, backend.UUID, "spigot.yml", mSpig); err != nil {
		return fmt.Sprintf("后端 %s 写 spigot.yml 失败: %v", backend.Name, err)
	}
	pg := p.readConfig(client, backend.UUID, "config/paper-global.yml")
	mPg, perr := mergeBungeeIntoPaperGlobal(pg)
	if perr != nil {
		return fmt.Sprintf("后端 %s 合并 paper-global.yml 失败: %v", backend.Name, perr)
	}
	if err := p.writeConfig(client, backend.UUID, "config/paper-global.yml", mPg); err != nil {
		return fmt.Sprintf("后端 %s 写 paper-global.yml 失败: %v", backend.Name, err)
	}
	return ""
}

// checkSecretConsistency 校验某后端注册进的所有 Velocity 代理 secret 是否一致。
func (p *ProxyService) checkSecretConsistency(backendID uint) string {
	var regs []model.ServerRegistration
	p.db.Where("backend_id = ?", backendID).Find(&regs)
	secrets := map[string]bool{}
	for _, r := range regs {
		var proxy model.Instance
		if err := p.db.First(&proxy, r.ProxyID).Error; err != nil {
			continue
		}
		if proxy.ForwardingSecret != "" {
			secrets[proxy.ForwardingSecret] = true
		}
	}
	if len(secrets) > 1 {
		var backend model.Instance
		p.db.First(&backend, backendID)
		return fmt.Sprintf("secret 不一致：后端 %s 注册进多个 Velocity 代理且 forwarding secret 不同，modern 转发要求一致", backend.Name)
	}
	return ""
}

// provisionProxyOnWorker 在 Worker 上下载代理核心，并（Velocity）写 forwarding.secret 文件。
func (p *ProxyService) provisionProxyOnWorker(ctx context.Context, inst *model.Instance, core *CoreInfo) error {
	client, err := p.clientForInstance(inst)
	if err != nil {
		return err
	}
	dlCtx, cancel := context.WithTimeout(ctx, 16*time.Minute)
	defer cancel()
	// 组合缓存键成分随请求下发：velocity/waterfall 有 sha256 走 sha 键，
	// BungeeCord latest 无构建号在 Worker 侧不参与组合键（不冻结 latest 语义）。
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
		return fmt.Errorf("下载核心失败: %w", err)
	}
	if !dl.Success {
		return fmt.Errorf("下载核心失败: %s", dl.Error)
	}
	if inst.ForwardingSecret != "" {
		if err := p.writeConfig(client, inst.UUID, "forwarding.secret", inst.ForwardingSecret); err != nil {
			return fmt.Errorf("写 forwarding.secret 失败: %w", err)
		}
	}
	return nil
}

// backendAddress 解析后端在代理视角下的地址（host:port）。同节点用 127.0.0.1，跨节点用后端节点 host。
func (p *ProxyService) backendAddress(proxy, backend *model.Instance) (string, error) {
	if backend.ServerPort == 0 {
		return "", fmt.Errorf("后端 %s 未分配监听端口", backend.Name)
	}
	host := "127.0.0.1"
	if backend.NodeID != proxy.NodeID {
		var node model.Node
		if err := p.db.First(&node, backend.NodeID).Error; err != nil {
			return "", fmt.Errorf("查找后端 %s 的节点失败: %w", backend.Name, err)
		}
		host = node.Host
	}
	return fmt.Sprintf("%s:%d", host, backend.ServerPort), nil
}

func (p *ProxyService) clientForInstance(inst *model.Instance) (*cpgrpc.Client, error) {
	var node model.Node
	if err := p.db.First(&node, inst.NodeID).Error; err != nil {
		return nil, fmt.Errorf("查找节点失败: %w", err)
	}
	client, ok := p.pool.Get(node.UUID)
	if !ok {
		return nil, fmt.Errorf("节点 %s 未连接", node.UUID)
	}
	return client, nil
}

func (p *ProxyService) readConfig(client *cpgrpc.Client, uuid, path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.Worker.ReadConfig(ctx, &workerpb.ReadConfigRequest{InstanceUuid: uuid, Path: path})
	if err != nil || resp == nil {
		return "" // 文件不存在视为空，后续 merge 生成最小档
	}
	return resp.Content
}

func (p *ProxyService) writeConfig(client *cpgrpc.Client, uuid, path, content string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := client.Worker.WriteConfig(ctx, &workerpb.WriteConfigRequest{InstanceUuid: uuid, Path: path, Content: content})
	if err != nil {
		return err
	}
	if resp != nil && !resp.Success {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

func containsSecretInconsistency(w string) bool {
	return len(w) >= 6 && w[:6] == "secret"
}
