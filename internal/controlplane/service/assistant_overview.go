package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 助手概览类只读查询。
//
// 概览的权限真源是用户 RBAC，AgentPrincipal 只额外提供调用凭证的资源 scope。
// Agent Token、OAuth 和助手都通过 principal 的 ActAsUserID 解析同一个调用者主体，
// 不能因为凭证类型不同而绕过用户权限或把 Agent 当成平台管理员。

// AssistantOverviewService 概览类只读查询。
type AssistantOverviewService struct {
	db    *gorm.DB
	authz *AuthzService
}

// NewAssistantOverviewService 创建服务。
func NewAssistantOverviewService(db *gorm.DB, authz *AuthzService) *AssistantOverviewService {
	return &AssistantOverviewService{db: db, authz: authz}
}

// assistantClusterOverview 集群概览（只聚合，不含逐台明细）。
type assistantClusterOverview struct {
	NodeCount            int `json:"nodeCount"`
	OnlineNodeCount      int `json:"onlineNodeCount"`
	InstanceCount        int `json:"instanceCount"`
	RunningInstanceCount int `json:"runningInstanceCount"`
	CrashedInstanceCount int `json:"crashedInstanceCount"`
	StoppedInstanceCount int `json:"stoppedInstanceCount"`
	// Scoped 是否按权限或凭证 scope 收敛过。
	// 必须回给模型，否则它会把「只看得到一部分」误当成「集群只有这么大」。
	Scoped bool `json:"scoped"`
	// 仅系统总览对外返回这份分布，与上方计数共用同一批查询结果。
	instanceStates map[string]int
}

// AssistantSystemOverview 系统总览，只返回有界聚合值，不含逐台明细、日志或秘密。
type AssistantSystemOverview struct {
	NodeCount            int            `json:"nodeCount"`
	OnlineNodeCount      int            `json:"onlineNodeCount"`
	InstanceCount        int            `json:"instanceCount"`
	RunningInstanceCount int            `json:"runningInstanceCount"`
	CrashedInstanceCount int            `json:"crashedInstanceCount"`
	StoppedInstanceCount int            `json:"stoppedInstanceCount"`
	InstanceStates       map[string]int `json:"instanceStates"`
	AlertCount           int            `json:"alertCount"`
	TaskCount            int            `json:"taskCount"`
	TaskStateCounts      map[string]int `json:"taskStates"`
	Scoped               bool           `json:"scoped"`
}

var errOverviewQuery = errors.New("概览查询失败")

type overviewAccess struct {
	access      *UserAccess
	instanceIDs []uint          // 普通用户有实例读取权且所属组可见的实例
	token       *AgentPrincipal // 仅持久化令牌额外收窄范围
}

func (oa *overviewAccess) scoped() bool {
	return oa.token != nil || !oa.access.IsPlatformAdmin
}

// 用户令牌的两个范围取交集，不能复用它们表达自动化令牌的并集语义。
// 在读取目标时按实例当前归属计算并集，随后仍受用户自身的可见实例限制。
func (s *AssistantOverviewService) visibleInstances(oa *overviewAccess) *gorm.DB {
	q := s.db.Model(&model.Instance{})
	if !oa.access.IsPlatformAdmin {
		q = q.Where("id IN ?", oa.instanceIDs)
	}
	if p := oa.token; p != nil {
		ids := compactNonZero(p.ScopedInstanceIDs)
		if PrincipalHasNodeScope(p) {
			q = q.Where("(id IN ? OR node_id IN ?)", ids, compactNonZero(p.ScopedNodeIDs))
		} else {
			q = q.Where("id IN ?", ids)
		}
	}
	return q
}

// 实例权限不反向授予节点级任务或告警。
func (s *AssistantOverviewService) visibleNodes(oa *overviewAccess) *gorm.DB {
	q := s.db.Model(&model.Node{})
	if !oa.access.HasNode("node.read") && !oa.access.HasNode("node.manage") {
		return q.Where("1 = 0")
	}
	if oa.token != nil {
		q = q.Where("id IN ?", compactNonZero(oa.token.ScopedNodeIDs))
	}
	return q
}

// ClusterOverview 保留旧的用户 ID 调用方式，供已有助手服务调用者兼容。
func (s *AssistantOverviewService) ClusterOverview(owner uint) (*assistantClusterOverview, error) {
	oa, err := s.loadOverviewAccessForUser(owner)
	if err != nil {
		return nil, err
	}
	return s.clusterOverview(oa)
}

// ClusterOverviewForPrincipal 按统一 AgentPrincipal 主体查询概览。
func (s *AssistantOverviewService) ClusterOverviewForPrincipal(p *AgentPrincipal) (*assistantClusterOverview, error) {
	oa, err := s.loadOverviewAccessForPrincipal(p)
	if err != nil {
		return nil, err
	}
	return s.clusterOverview(oa)
}

func (s *AssistantOverviewService) clusterOverview(oa *overviewAccess) (*assistantClusterOverview, error) {
	if err := requireOverviewPermission(oa, "instance.read"); err != nil {
		return nil, err
	}
	out := &assistantClusterOverview{Scoped: oa.scoped(), instanceStates: make(map[string]int)}
	var rows []struct {
		Status model.InstanceStatus
		Count  int
	}
	if err := s.visibleInstances(oa).Select("status, COUNT(*) AS count").Group("status").Scan(&rows).Error; err != nil {
		return nil, errOverviewQuery
	}
	for _, row := range rows {
		// 历史或未识别的状态合到同一桶，不把存储中的自由文本变成返回键。
		switch row.Status {
		case model.InstanceStatusStopped, model.InstanceStatusStarting, model.InstanceStatusRunning,
			model.InstanceStatusStopping, model.InstanceStatusCrashed, model.InstanceStatusDamaged:
		default:
			row.Status = "UNKNOWN"
		}
		out.instanceStates[string(row.Status)] += row.Count
		out.InstanceCount += row.Count
	}
	out.RunningInstanceCount = out.instanceStates[string(model.InstanceStatusRunning)]
	out.CrashedInstanceCount = out.instanceStates[string(model.InstanceStatusCrashed)]
	out.StoppedInstanceCount = out.instanceStates[string(model.InstanceStatusStopped)]

	// 可见实例所在节点只参与聚合；另计令牌显式获准的节点，包括空节点。
	nodes := s.db.Model(&model.Node{})
	if out.Scoped {
		hosts := s.visibleInstances(oa).Select("node_id")
		if oa.token == nil {
			nodes = nodes.Where("id IN (?)", hosts)
		} else {
			nodes = nodes.Where("(id IN (?) OR id IN (?))", hosts, s.visibleNodes(oa).Select("id"))
		}
	}
	var count, online int64
	if err := nodes.Session(&gorm.Session{}).Count(&count).Error; err != nil {
		return nil, errOverviewQuery
	}
	if err := nodes.Where("status = ?", model.NodeStatusOnline).Count(&online).Error; err != nil {
		return nil, errOverviewQuery
	}
	out.NodeCount, out.OnlineNodeCount = int(count), int(online)
	return out, nil
}

// AssistantTaskBrief 任务摘要（不回详情正文）。
type AssistantTaskBrief struct {
	ID        uint   `json:"id"`
	TaskID    string `json:"taskId,omitempty"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	Title     string `json:"title"`
	Progress  int    `json:"progress"`
	CreatedAt string `json:"createdAt"`
}

// 任务原始标题可能含用户参数；只有明确登记的类型才能生成对应的固定摘要。
var overviewTaskTitles = map[string]string{
	model.TaskKindJDKInstall:       "安装 JDK",
	model.TaskKindPkgInstall:       "安装全局包",
	model.TaskKindRuntimeInstall:   "安装运行时",
	model.TaskKindProvision:        "搭建实例",
	model.TaskKindBinaryProvision:  "搭建二进制实例",
	model.TaskKindImport:           "导入实例",
	model.TaskKindClone:            "克隆实例",
	model.TaskKindBackupCreate:     "创建备份",
	model.TaskKindApprovalExecute:  "执行已批准操作",
	model.TaskKindBackupRestore:    "恢复备份",
	model.TaskKindArtifactMigrate:  "迁移制品",
	model.TaskKindBinaryUpgrade:    "变更二进制版本",
	model.TaskKindSnapshotCreate:   "创建实例快照",
	model.TaskKindSnapshotRollback: "回滚实例快照",
}

func overviewTaskState(state model.TaskState) string {
	switch state {
	case model.TaskStatePending, model.TaskStateRunning, model.TaskStateSucceeded, model.TaskStateFailed, model.TaskStateCanceled:
		return string(state)
	default:
		return "unknown"
	}
}

// ListTasks 保留旧的用户 ID 调用方式，供已有助手服务调用者兼容。
func (s *AssistantOverviewService) ListTasks(owner uint, limit int, state string) ([]AssistantTaskBrief, error) {
	oa, err := s.loadOverviewAccessForUser(owner)
	if err != nil {
		return nil, err
	}
	return s.listTasks(oa, limit, state)
}

// ListTasksForPrincipal 按统一 AgentPrincipal 主体列出有界任务摘要。
func (s *AssistantOverviewService) ListTasksForPrincipal(p *AgentPrincipal, limit int, state string) ([]AssistantTaskBrief, error) {
	oa, err := s.loadOverviewAccessForPrincipal(p)
	if err != nil {
		return nil, err
	}
	return s.listTasks(oa, limit, state)
}

func (s *AssistantOverviewService) listTasks(oa *overviewAccess, limit int, state string) ([]AssistantTaskBrief, error) {
	if err := requireOverviewPermission(oa, "task.read"); err != nil {
		return nil, err
	}
	q := s.taskQuery(oa).Select("id, task_id, kind, state, progress, created_at")
	if state != "" {
		q = q.Where("state = ?", state)
	}
	var tasks []model.Task
	if err := q.Order("created_at DESC, id DESC").Limit(clampBriefLimit(limit)).Find(&tasks).Error; err != nil {
		return nil, errOverviewQuery
	}
	out := make([]AssistantTaskBrief, 0, len(tasks))
	for _, task := range tasks {
		brief := AssistantTaskBrief{
			ID: task.ID, State: overviewTaskState(task.State), Progress: max(0, min(task.Progress, 100)),
			Kind: "unknown", Title: "运维任务", CreatedAt: task.CreatedAt.Format(time.RFC3339),
		}
		if title, ok := overviewTaskTitles[task.Kind]; ok {
			brief.Kind, brief.Title = task.Kind, title
		}
		// 仅使用平台生成的标准任务标识；历史异常值仍可按数字主键定位。
		if id, err := uuid.Parse(task.TaskID); err == nil && id.String() == task.TaskID {
			brief.TaskID = task.TaskID
		}
		out = append(out, brief)
	}
	return out, nil
}

func (s *AssistantOverviewService) taskQuery(oa *overviewAccess) *gorm.DB {
	q := s.db.Model(&model.Task{})
	if !oa.scoped() {
		return q
	}
	if !oa.access.IsPlatformAdmin {
		q = q.Where("created_by = ?", oa.access.UserID)
	}
	// 实例任务即使同时记录了节点，也只能按实例授权；节点范围仅匹配纯节点任务。
	targets := s.db.Where("instance_id IN (?)", s.visibleInstances(oa).Select("id")).
		Or("instance_id = 0 AND node_id IN (?)", s.visibleNodes(oa).Select("id"))
	if oa.token == nil {
		// 仅用户本人可查看自己发起且没有资源归属的任务，持久化令牌没有全局范围。
		targets = targets.Or("instance_id = 0 AND node_id = 0")
	}
	return q.Where(targets)
}

// AssistantAlertBrief 告警摘要（不回通知通道凭证）。
type AssistantAlertBrief struct {
	ID    uint   `json:"id"`
	Level string `json:"level"`
	Rule  string `json:"rule"`
	// TargetType 仅返回 node / instance，无法确认目标类型时返回 unknown。
	TargetType string `json:"targetType"`
	TargetID   string `json:"targetId"`
	Message    string `json:"message"`
	CreatedAt  string `json:"createdAt"`
}

// ListAlerts 保留旧的用户 ID 调用方式，供已有助手服务调用者兼容。
func (s *AssistantOverviewService) ListAlerts(owner uint, limit int, level string) ([]AssistantAlertBrief, error) {
	oa, err := s.loadOverviewAccessForUser(owner)
	if err != nil {
		return nil, err
	}
	return s.listAlerts(oa, limit, level)
}

// ListAlertsForPrincipal 按统一 AgentPrincipal 主体列出有界告警摘要。
func (s *AssistantOverviewService) ListAlertsForPrincipal(p *AgentPrincipal, limit int, level string) ([]AssistantAlertBrief, error) {
	oa, err := s.loadOverviewAccessForPrincipal(p)
	if err != nil {
		return nil, err
	}
	return s.listAlerts(oa, limit, level)
}

func (s *AssistantOverviewService) listAlerts(oa *overviewAccess, limit int, level string) ([]AssistantAlertBrief, error) {
	if err := requireOverviewPermission(oa, "alert.read"); err != nil {
		return nil, err
	}
	q := s.alertQuery(oa).Select("alert_events.id, alert_events.rule_id, alert_events.target_id, alert_events.level, alert_events.fired_at, rules.target_type")
	if level != "" {
		q = q.Where("alert_events.level = ?", level)
	}
	var events []struct {
		ID, RuleID, TargetID uint
		Level, TargetType    string
		FiredAt              time.Time
	}
	if err := q.Order("alert_events.fired_at DESC, alert_events.id DESC").Limit(clampBriefLimit(limit)).Find(&events).Error; err != nil {
		return nil, errOverviewQuery
	}
	out := make([]AssistantAlertBrief, 0, len(events))
	for _, e := range events {
		switch e.Level {
		case model.AlertLevelInfo, model.AlertLevelWarn, model.AlertLevelCritical:
		default:
			e.Level = "unknown"
		}
		if e.TargetType != "instance" && e.TargetType != "node" {
			e.TargetType = "unknown"
		}
		out = append(out, AssistantAlertBrief{
			ID:         e.ID,
			Level:      e.Level,
			Rule:       fmt.Sprintf("rule:%d", e.RuleID),
			TargetType: e.TargetType,
			TargetID:   fmt.Sprintf("%d", e.TargetID),
			Message:    "未解决告警",
			CreatedAt:  e.FiredAt.Format(time.RFC3339),
		})
	}
	return out, nil
}

func (s *AssistantOverviewService) alertQuery(oa *overviewAccess) *gorm.DB {
	q := s.db.Model(&model.AlertEvent{}).
		Joins("LEFT JOIN alert_rules AS rules ON rules.id = alert_events.rule_id AND rules.deleted_at IS NULL").
		Where("alert_events.resolved = ?", false)
	if !oa.scoped() {
		return q
	}
	// 目标是数字主键，不能用节点名称或其他文本标识匹配；规则缺失时也不能猜测目标类型。
	return q.Where("((rules.target_type = ? AND alert_events.target_id IN (?)) OR (rules.target_type = ? AND alert_events.target_id IN (?)))",
		"instance", s.visibleInstances(oa).Select("id"), "node", s.visibleNodes(oa).Select("id"))
}

// SystemOverview 保留旧的用户 ID 调用方式，供已有助手服务调用者兼容。
func (s *AssistantOverviewService) SystemOverview(owner uint) (*AssistantSystemOverview, error) {
	oa, err := s.loadOverviewAccessForUser(owner)
	if err != nil {
		return nil, err
	}
	return s.systemOverview(oa)
}

// SystemOverviewForPrincipal 返回节点、实例、任务和未解决告警的有界聚合。
func (s *AssistantOverviewService) SystemOverviewForPrincipal(p *AgentPrincipal) (*AssistantSystemOverview, error) {
	oa, err := s.loadOverviewAccessForPrincipal(p)
	if err != nil {
		return nil, err
	}
	return s.systemOverview(oa)
}

func (s *AssistantOverviewService) systemOverview(oa *overviewAccess) (*AssistantSystemOverview, error) {
	if err := requireOverviewPermission(oa, "task.read"); err != nil {
		return nil, err
	}
	if err := requireOverviewPermission(oa, "alert.read"); err != nil {
		return nil, err
	}
	cluster, err := s.clusterOverview(oa)
	if err != nil {
		return nil, err
	}
	var alertCount int64
	if err := s.alertQuery(oa).Count(&alertCount).Error; err != nil {
		return nil, errOverviewQuery
	}

	var taskRows []struct {
		State model.TaskState
		Count int
	}
	if err := s.taskQuery(oa).Select("state, COUNT(*) AS count").Group("state").Scan(&taskRows).Error; err != nil {
		return nil, errOverviewQuery
	}
	taskCount := 0
	taskStates := make(map[string]int)
	for _, row := range taskRows {
		taskStates[overviewTaskState(row.State)] += row.Count
		taskCount += row.Count
	}

	return &AssistantSystemOverview{
		NodeCount:            cluster.NodeCount,
		OnlineNodeCount:      cluster.OnlineNodeCount,
		InstanceCount:        cluster.InstanceCount,
		RunningInstanceCount: cluster.RunningInstanceCount,
		CrashedInstanceCount: cluster.CrashedInstanceCount,
		StoppedInstanceCount: cluster.StoppedInstanceCount,
		InstanceStates:       cluster.instanceStates,
		AlertCount:           int(alertCount),
		TaskCount:            taskCount,
		TaskStateCounts:      taskStates,
		Scoped:               cluster.Scoped,
	}, nil
}

// requireOverviewPermission 让聚合结果的权限与面板语义一致。
// 平台管理员仍可读全部；普通用户必须明确持有对应 RBAC 节点，不能用 instance.read 代替任务或告警读取。
func requireOverviewPermission(oa *overviewAccess, node string) error {
	if oa == nil || oa.access == nil {
		return fmt.Errorf("%w: 无有效权限上下文", ErrAssistantForbidden)
	}
	if oa.access.IsPlatformAdmin || oa.access.HasNode(node) {
		return nil
	}
	return fmt.Errorf("%w: 缺少 %s", ErrAssistantForbidden, node)
}

func (s *AssistantOverviewService) loadOverviewAccessForUser(owner uint) (*overviewAccess, error) {
	if owner == 0 || s.authz == nil {
		return nil, ErrAssistantForbidden
	}
	access, err := s.authz.LoadUserAccess(owner)
	if errors.Is(err, ErrUserNotFound) || errors.Is(err, ErrUserDisabled) {
		return nil, ErrAssistantForbidden
	}
	if err != nil {
		return nil, errOverviewQuery
	}
	if access == nil {
		return nil, ErrAssistantForbidden
	}
	oa := &overviewAccess{access: access}
	// 组归属本身不授予实例读取权；缺少该权限时仍可独立读取已获准的节点级数据。
	if !access.IsPlatformAdmin && access.HasNode("instance.read") {
		oa.instanceIDs, _, err = s.authz.AccessibleInstanceIDs(access)
		if err != nil {
			return nil, errOverviewQuery
		}
	}
	return oa, nil
}

func (s *AssistantOverviewService) loadOverviewAccessForPrincipal(p *AgentPrincipal) (*overviewAccess, error) {
	oa, err := s.loadOverviewAccessForUser(p.SubjectUserID())
	if err != nil {
		return nil, err
	}
	// 委托凭证按当前用户权限查询；持久化令牌即使范围为空也不得回退为全量。
	if p.TokenID != 0 {
		oa.token = p
	}
	return oa, nil
}

// clampBriefLimit 夹住摘要条数上限。
func clampBriefLimit(limit int) int {
	if limit <= 0 {
		return 10
	}
	if limit > 50 {
		return 50
	}
	return limit
}
