package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 克隆相关错误。
var (
	ErrSourceNotBackend = errors.New("源实例不是 backend 子服")
	ErrSourceRunning    = errors.New("源实例正在运行，请先停止再复制")
)

// defaultCloneExcludes 是复制工作目录时默认排除的运行态文件。
var defaultCloneExcludes = []string{
	"session.lock",
	"*.pid",
	"logs",
	"crash-reports",
	"cache",
	"usercache.json",
	"libraries/.cache",
	// 邮件队列只属于源实例。按文件名同时排除嵌套备份中的库、锁和跟踪文件。
	"plugins/AllinMailBox/h2",
	"mail_queue.*.db*",
}

// quickCloneIncludes 快速复制的 include 集：核心 jar + plugins/ + 根配置（顶层段匹配，不含 world/logs/cache）。
// eula.txt 必须显式包含（不在 *.yml/*.properties 通配内）：漏掉则克隆服首启被 Paper 以自生成的 eula=false 拒启。
var quickCloneIncludes = []string{"*.jar", "plugins", "server.properties", "eula.txt", "*.yml", "*.yaml", "*.properties"}

// cloneFilters 据复制模式派生 worker 的 include/exclude。
// quick=核心+插件+根配置；advanced/默认=用户 include（空=全部）+ 用户 exclude ∪ 运行态垃圾（始终排）。
func cloneFilters(req CloneInstanceRequest) (include, exclude []string) {
	if req.Mode == "quick" {
		return quickCloneIncludes, defaultCloneExcludes
	}
	exclude = append(append([]string{}, req.Exclude...), defaultCloneExcludes...)
	return req.Include, exclude
}

// CloneService 一键复制 backend 子服为独立新实例。
type CloneService struct {
	db       *gorm.DB
	pool     *cpgrpc.ClientPool
	instance *InstanceService
	reg      *RegistrationService
	// tasks 任务中心：拷贝工作目录经任务异步；nil 时回退同步（旧行为/测试）。
	tasks *TaskService
}

// NewCloneService 创建克隆服务。
func NewCloneService(db *gorm.DB, pool *cpgrpc.ClientPool, instance *InstanceService, reg *RegistrationService) *CloneService {
	return &CloneService{db: db, pool: pool, instance: instance, reg: reg}
}

// SetTaskService 注入任务中心（main 接线）：非 nil 后拷贝阶段走后台任务。
func (s *CloneService) SetTaskService(t *TaskService) { s.tasks = t }

// CloneInstanceRequest 复制请求。
type CloneInstanceRequest struct {
	Name               string `json:"name" binding:"required,min=1,max=128"`
	Motd               string `json:"motd"`
	LevelName          string `json:"levelName"`
	RegisterToProxyIDs []uint `json:"registerToProxyIds"`
	DryRun             bool   `json:"dryRun"`
	// Mode 复制模式：quick=核心 jar+插件+根配置；advanced=按 Include/Exclude；空=advanced（向后兼容）。
	Mode    string   `json:"mode"`
	Include []string `json:"include"` // 高级复制 include 顶层项（plugins、*.jar…）；空=全部
	Exclude []string `json:"exclude"` // 高级复制额外 exclude（与运行态垃圾合并）
}

// CloneAllocation 复制为新实例分配的资源（RCON 已退役）。
type CloneAllocation struct {
	WorkDir    string `json:"workDir"`
	ServerPort int    `json:"serverPort"`
	QueryPort  int    `json:"queryPort"`
}

// CloneResult 复制结果（dryRun 时 Instance 为空）。
type CloneResult struct {
	Instance      *model.Instance    `json:"instance,omitempty"`
	Allocated     CloneAllocation    `json:"allocated"`
	Excluded      []string           `json:"excluded"`
	Registrations []RegistrationView `json:"registrations,omitempty"`
	Warnings      []string           `json:"warnings,omitempty"`
	DryRun        bool               `json:"dryRun"`
	// TaskID 拷贝工作目录的后台任务 id（异步模式非空；同步回退/dryRun 为空）。
	TaskID string `json:"taskId,omitempty"`
}

// Clone 复制源 backend 子服。dryRun=true 仅预检（分配预览 + 冲突告警）不落盘。
func (s *CloneService) Clone(ctx context.Context, srcID uint, req CloneInstanceRequest) (*CloneResult, error) {
	var src model.Instance
	if err := s.db.First(&src, srcID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInstanceNotFound
		}
		return nil, fmt.Errorf("查询源实例失败: %w", err)
	}
	if src.Role != model.InstanceRoleBackend || src.Type != model.InstanceTypeMinecraftJava {
		return nil, ErrSourceNotBackend
	}
	if err := importReady(&src); err != nil {
		return nil, err
	}
	if src.Status != model.InstanceStatusStopped && src.Status != model.InstanceStatusCrashed {
		return nil, ErrSourceRunning
	}

	// 节点级端口分配互斥段：从占用快照到实例落库（Create）全程持锁，防同节点并发
	// 建服/克隆/代理分配选中同一端口。锁内段独立成方法并以 defer 释放（而非手动
	// 多点释放）：即使中途 panic 也不会永久占用进程级互斥。dst 为 nil 表示 dryRun
	//（不落库，锁只护分配本身）；错误时 result 的 Instance 同样为 nil（Create 失败
	// 或未执行），路由层按「实例已建则回报」的既有分支处理，行为不变。
	cloneInclude, cloneExclude := cloneFilters(req)
	// envVars/groupID 仅在锁内段构造实例时使用，此处不消费。
	warnings, ports, _, _, dst, err := s.cloneAllocAndCreate(&src, req)
	result := &CloneResult{
		Allocated: CloneAllocation{ServerPort: ports.ServerPort, QueryPort: ports.QueryPort},
		Excluded:  cloneExclude,
		Warnings:  warnings,
		DryRun:    req.DryRun,
	}
	if req.DryRun {
		// 预览工作目录（实际由 Create 分配，shortid 不同；此处仅示意）。
		result.Allocated.WorkDir = allocWorkDirRel(req.Name)
		return result, nil
	}
	if err != nil {
		return result, err
	}
	result.Instance = dst
	result.Allocated.WorkDir = dst.WorkDir

	// 长段（拷贝工作目录 + 配置修正 + 代理注册）异步化：大目录拷贝可数分钟，
	// 同步会阻塞 HTTP 请求。有任务中心即秒回 {instance, taskId}，拷贝在 CP 后台推进；
	// 失败标注 dst statusReason「克隆未完成」，成功清空。无任务中心（测试）回退同步。
	if s.tasks == nil {
		if err := s.finishCloneWork(ctx, &src, dst, req, cloneInclude, cloneExclude, result, nil); err != nil {
			return result, err
		}
		return result, nil
	}
	_ = s.db.Model(&model.Instance{}).Where("id = ?", dst.ID).
		Update("status_reason", "克隆中：正在复制工作目录（完成前请勿启动）").Error
	result.TaskID = s.tasks.RunAsync(RunSpec{
		NodeID: dst.NodeID, InstanceID: dst.ID, Kind: model.TaskKindClone,
		Title: fmt.Sprintf("克隆实例 %s", dst.Name), CreatedBy: 0,
	}, func(ctx context.Context, stage func(int, string)) (string, error) {
		if err := s.finishCloneWork(ctx, &src, dst, req, cloneInclude, cloneExclude, &CloneResult{}, stage); err != nil {
			_ = s.db.Model(&model.Instance{}).Where("id = ?", dst.ID).
				Update("status_reason", "克隆未完成："+err.Error()).Error
			return "", err
		}
		_ = s.db.Model(&model.Instance{}).Where("id = ?", dst.ID).Update("status_reason", "").Error
		return "", nil
	})
	return result, nil
}

// cloneAllocAndCreate 克隆的「分配端口 → 建实例」段，全程持节点级端口分配互斥
// （InstanceService.nodePortAllocMu）：occupiedPortsForNode 是无事务快照，须覆盖
// 快照到端口落库的全程才能防同节点跨实例并发分配选中同一端口。
// 以 defer 释放锁：即使中途 panic 也不会永久占用进程级互斥。
// dst 为 nil 表示 dryRun（不落库，锁只护分配本身）或 Create 失败。
func (s *CloneService) cloneAllocAndCreate(src *model.Instance, req CloneInstanceRequest) (
	warnings []string, ports AllocatedPorts, envVars map[string]string, groupID uint, dst *model.Instance, err error,
) {
	releasePortAlloc := s.instance.lockNodePortAlloc()
	defer releasePortAlloc()

	// 克隆源限 MC Java 后端（clone.go 上游校验 Role=backend/Type=minecraft_java），适用探针。
	ports, err = allocPortsForNode(s.db, src.NodeID, true)
	if err != nil {
		return nil, ports, nil, 0, nil, err
	}

	// 名称冲突预检：仅告警，不阻断（实例名非唯一约束）。
	var nameDup int64
	s.db.Model(&model.Instance{}).Where("name = ?", req.Name).Count(&nameDup)
	if nameDup > 0 {
		warnings = append(warnings, fmt.Sprintf("已存在同名实例「%s」，复制仍会创建独立新实例", req.Name))
	}

	if req.DryRun {
		// dryRun 不落库：锁只护分配本身，返回即释放。
		return warnings, ports, nil, 0, nil, nil
	}

	// 复制源的环境变量与所属组。
	envVars = make(map[string]string)
	if strings.TrimSpace(src.EnvVars) != "" {
		if err := json.Unmarshal([]byte(src.EnvVars), &envVars); err != nil {
			return warnings, ports, nil, 0, nil, fmt.Errorf("解析源实例环境变量失败: %w", err)
		}
	}
	var gi model.GroupInstance
	if err := s.db.Where("instance_id = ?", src.ID).First(&gi).Error; err == nil {
		groupID = gi.GroupID
	}

	// 创建独立新实例（系统分配新目录；同款结构化启动/JDK；新端口）。RCON 已退役，治理走探针。
	dst, err = s.instance.Create(CreateInstanceRequest{
		NodeID: src.NodeID,
		Name:   req.Name,
		Type:   src.Type,
		Role:   model.InstanceRoleBackend,
		// 克隆沿用源实例的类别：克隆的是同一份服务端程序，类别必然相同。
		Kind:             src.KindOrInfer(),
		ProcessType:      src.ProcessType,
		StartCommand:     src.StartCommand,
		JDKID:            src.JDKID,
		JavaMajorVersion: src.JavaMajorVersion,
		LaunchSpec:       src.LaunchSpec,
		EnvVars:          envVars,
		AutoRestart:      src.AutoRestart,
		GroupID:          groupID,
		ServerPort:       ports.ServerPort,
		QueryPort:        ports.QueryPort,
	})
	// 端口已随实例落库（或落库失败须重新分配），分配互斥到 defer 释放为止。
	return warnings, ports, envVars, groupID, dst, err
}

// finishCloneWork 克隆的长段：复制工作目录（排除运行态文件）→ 配置修正 → 可选代理注册。
// stage 非 nil 时上报阶段（异步任务模式）；warnings 收进 result（同步模式回给前端，异步模式弃）。
func (s *CloneService) finishCloneWork(ctx context.Context, src, dst *model.Instance, req CloneInstanceRequest, include, exclude []string, result *CloneResult, stage func(int, string)) error {
	if stage != nil {
		stage(20, "复制工作目录…")
	}
	if err := s.cloneWorkDirOnWorker(ctx, src, dst, include, exclude); err != nil {
		return fmt.Errorf("复制工作目录失败: %w", err)
	}
	if stage != nil {
		stage(80, "配置修正与代理注册…")
	}
	// 配置修正：新端口/rcon 密码/可选 motd、level-name；保留 forwarding secret（随目录复制）。
	if w := s.fixupConfig(ctx, dst, req); w != "" {
		result.Warnings = append(result.Warnings, w)
	}
	// 可选注册进所选代理（触发写代理配置 + 下发 secret）。
	for _, proxyID := range req.RegisterToProxyIDs {
		view, rerr := s.reg.Create(proxyID, CreateRegistrationRequest{BackendID: dst.ID})
		if view != nil {
			result.Registrations = append(result.Registrations, *view)
		}
		if rerr != nil {
			result.Warnings = append(result.Warnings, rerr.Error())
		}
	}
	return nil
}

// cloneWorkDirOnWorker 确保源/目标在 Worker 注册后，调用 CloneWorkDir 本机复制。
func (s *CloneService) cloneWorkDirOnWorker(ctx context.Context, src, dst *model.Instance, include, exclude []string) error {
	if err := s.instance.EnsureRegistered(src); err != nil {
		return fmt.Errorf("源实例注册到 Worker 失败: %w", err)
	}
	if err := s.instance.EnsureRegistered(dst); err != nil {
		return fmt.Errorf("目标实例注册到 Worker 失败: %w", err)
	}

	var node model.Node
	if err := s.db.First(&node, src.NodeID).Error; err != nil {
		return fmt.Errorf("查找节点失败: %w", err)
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return fmt.Errorf("节点 %s 未连接", node.UUID)
	}

	cloneCtx, cancel := context.WithTimeout(ctx, 16*time.Minute)
	defer cancel()
	resp, err := client.Worker.CloneWorkDir(cloneCtx, &workerpb.CloneWorkDirRequest{
		SrcInstanceUuid: src.UUID,
		DstInstanceUuid: dst.UUID,
		Include:         include,
		Exclude:         exclude,
	})
	if err != nil {
		return err
	}
	if !resp.Success {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

// fixupConfig 修正目标 server.properties（端口/motd/level-name）。返回告警（空表示成功）。RCON 已退役。
func (s *CloneService) fixupConfig(ctx context.Context, dst *model.Instance, req CloneInstanceRequest) string {
	var node model.Node
	if err := s.db.First(&node, dst.NodeID).Error; err != nil {
		return fmt.Sprintf("查找节点失败: %v", err)
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return "节点未连接，server.properties 未修正"
	}

	rCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	existing := ""
	if resp, err := client.Worker.ReadConfig(rCtx, &workerpb.ReadConfigRequest{InstanceUuid: dst.UUID, Path: "server.properties"}); err == nil && resp != nil {
		existing = resp.Content
	}

	// RCON 已退役：不再写 rcon.port/rcon.password；治理走探针。
	kv := map[string]string{
		"server-port": fmt.Sprintf("%d", dst.ServerPort),
		"query.port":  fmt.Sprintf("%d", dst.QueryPort),
	}
	if strings.TrimSpace(req.Motd) != "" {
		kv["motd"] = req.Motd
	}
	if strings.TrimSpace(req.LevelName) != "" {
		kv["level-name"] = req.LevelName
	}

	var content string
	if strings.TrimSpace(existing) == "" {
		// 源无 server.properties：生成基础档（代理就绪 online-mode=false）再叠加 motd/level-name。
		content = patchProperties(buildServerProperties(dst.ServerPort, dst.QueryPort, false), kv)
	} else {
		content = patchProperties(existing, kv)
	}

	wCtx, cancel2 := context.WithTimeout(ctx, 10*time.Second)
	defer cancel2()
	resp, err := client.Worker.WriteConfig(wCtx, &workerpb.WriteConfigRequest{InstanceUuid: dst.UUID, Path: "server.properties", Content: content})
	if err != nil {
		return fmt.Sprintf("写 server.properties 失败: %v", err)
	}
	if resp != nil && !resp.Success {
		return fmt.Sprintf("写 server.properties 失败: %s", resp.Error)
	}
	return ""
}

// patchProperties 在 .properties 文本中就地修改给定键的值，保留其它行与注释；缺失键追加到末尾（按键名排序，稳定输出）。
func patchProperties(content string, kv map[string]string) string {
	lines := strings.Split(content, "\n")
	seen := map[string]bool{}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "!") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		if v, ok := kv[key]; ok {
			lines[i] = key + "=" + v
			seen[key] = true
		}
	}
	missing := make([]string, 0)
	for k := range kv {
		if !seen[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	for _, k := range missing {
		lines = append(lines, k+"="+kv[k])
	}
	return strings.Join(lines, "\n")
}
