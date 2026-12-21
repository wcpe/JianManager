package service

import (
	"fmt"
	"sort"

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

type overviewAccess struct {
	access        *UserAccess
	nodeIDs       []uint
	nodeScope     bool
	instanceScope bool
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
	if oa == nil || oa.access == nil {
		return nil, fmt.Errorf("%w: 无有效权限上下文", ErrAssistantForbidden)
	}
	ids, scoped, err := s.authz.AccessibleInstanceIDs(oa.access)
	if err != nil {
		return nil, err
	}
	scoped = scoped || oa.instanceScope || oa.nodeScope || !oa.access.IsPlatformAdmin
	out := &assistantClusterOverview{Scoped: scoped}

	if !scoped {
		var nodeCount, onlineNodeCount int64
		if err := s.db.Model(&model.Node{}).Count(&nodeCount).Error; err != nil {
			return nil, err
		}
		if err := s.db.Model(&model.Node{}).Where("status = ?", model.NodeStatusOnline).Count(&onlineNodeCount).Error; err != nil {
			return nil, err
		}
		out.NodeCount = int(nodeCount)
		out.OnlineNodeCount = int(onlineNodeCount)
		states, total, err := s.countInstanceStates(nil, false)
		if err != nil {
			return nil, err
		}
		applyClusterInstanceCounts(out, states, total)
		return out, nil
	}

	states, total, err := s.countInstanceStates(ids, true)
	if err != nil {
		return nil, err
	}
	applyClusterInstanceCounts(out, states, total)

	// 节点数按「可访问实例所在的节点」去重统计；节点只读 scope 即使没有实例，
	// 也只统计该 scope 中真实存在的节点，不借节点 scope 反向放大实例权限。
	nodeIDs := make([]uint, 0)
	if len(ids) > 0 {
		if err := s.db.Model(&model.Instance{}).Where("id IN ?", ids).Distinct().Pluck("node_id", &nodeIDs).Error; err != nil {
			return nil, err
		}
	} else if oa.nodeScope {
		nodeIDs = append(nodeIDs, oa.nodeIDs...)
	}
	if len(nodeIDs) > 0 {
		var count, online int64
		q := s.db.Model(&model.Node{}).Where("id IN ?", nodeIDs)
		if err := q.Count(&count).Error; err != nil {
			return nil, err
		}
		if err := q.Where("status = ?", model.NodeStatusOnline).Count(&online).Error; err != nil {
			return nil, err
		}
		out.NodeCount = int(count)
		out.OnlineNodeCount = int(online)
	}
	return out, nil
}

func (s *AssistantOverviewService) countInstanceStates(ids []uint, scoped bool) (map[string]int, int, error) {
	states := make(map[string]int)
	if scoped && len(ids) == 0 {
		return states, 0, nil
	}
	q := s.db.Model(&model.Instance{}).Select("status, COUNT(*) AS count")
	if scoped {
		q = q.Where("id IN ?", ids)
	}
	var rows []struct {
		Status string
		Count  int64
	}
	if err := q.Group("status").Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	total := 0
	for _, row := range rows {
		states[row.Status] = int(row.Count)
		total += int(row.Count)
	}
	return states, total, nil
}

func applyClusterInstanceCounts(out *assistantClusterOverview, states map[string]int, total int) {
	out.InstanceCount = total
	out.RunningInstanceCount = states[string(model.InstanceStatusRunning)]
	out.CrashedInstanceCount = states[string(model.InstanceStatusCrashed)]
	out.StoppedInstanceCount = states[string(model.InstanceStatusStopped)]
}

// AssistantTaskBrief 任务摘要（不回详情正文）。
type AssistantTaskBrief struct {
	ID       uint   `json:"id"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Title    string `json:"title"`
	Progress int    `json:"progress"`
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
	q, err := s.taskQuery(oa)
	if err != nil {
		return nil, err
	}
	if state != "" {
		q = q.Where("state = ?", state)
	}
	var tasks []model.Task
	if err := q.Order("created_at DESC, id DESC").Limit(clampBriefLimit(limit)).Find(&tasks).Error; err != nil {
		return nil, fmt.Errorf("查询任务列表失败: %w", err)
	}
	out := make([]AssistantTaskBrief, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, AssistantTaskBrief{
			ID: t.ID, Kind: t.Kind, State: string(t.State), Title: t.Title, Progress: t.Progress,
		})
	}
	return out, nil
}

func (s *AssistantOverviewService) taskQuery(oa *overviewAccess) (*gorm.DB, error) {
	if oa == nil || oa.access == nil {
		return nil, fmt.Errorf("%w: 无有效权限上下文", ErrAssistantForbidden)
	}
	q := s.db.Model(&model.Task{})
	if !oa.access.IsPlatformAdmin {
		q = q.Where("created_by = ?", oa.access.UserID)
	}
	if !oa.instanceScope && !oa.nodeScope {
		return q, nil
	}
	ids, _, err := s.authz.AccessibleInstanceIDs(oa.access)
	if err != nil {
		return nil, err
	}
	conditions := make([]string, 0, 2)
	args := make([]any, 0, 4)
	if len(ids) > 0 {
		conditions = append(conditions, "instance_id IN ?")
		args = append(args, ids)
	}
	if oa.nodeScope && len(oa.nodeIDs) > 0 {
		conditions = append(conditions, "node_id IN ?")
		args = append(args, oa.nodeIDs)
	}
	if len(conditions) == 0 {
		return q.Where("1 = 0"), nil
	}
	return q.Where("("+joinOr(conditions)+")", args...), nil
}

// AssistantAlertBrief 告警摘要（不回通知通道凭证）。
type AssistantAlertBrief struct {
	ID    uint   `json:"id"`
	Level string `json:"level"`
	Rule  string `json:"rule"`
	// TargetType 目标类型：node / instance。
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
	q, err := s.alertQuery(oa, level)
	if err != nil {
		return nil, err
	}
	var events []model.AlertEvent
	if err := q.Order("alert_events.fired_at DESC").Limit(clampBriefLimit(limit)).Find(&events).Error; err != nil {
		return nil, err
	}
	out := make([]AssistantAlertBrief, 0, len(events))
	for _, e := range events {
		targetType := ""
		ruleName := ""
		if e.Rule.ID != 0 {
			targetType = e.Rule.TargetType
			ruleName = e.Rule.Name
		}
		out = append(out, AssistantAlertBrief{
			ID:         e.ID,
			Level:      e.Level,
			Rule:       ruleName,
			TargetType: targetType,
			TargetID:   fmt.Sprintf("%d", e.TargetID),
			Message:    truncateRunes(e.Message, 200),
			CreatedAt:  e.FiredAt.Format("2006-01-02T15:04:05Z07:00"),
		})
	}
	return out, nil
}

func (s *AssistantOverviewService) alertQuery(oa *overviewAccess, level string) (*gorm.DB, error) {
	if oa == nil || oa.access == nil {
		return nil, fmt.Errorf("%w: 无有效权限上下文", ErrAssistantForbidden)
	}
	q := s.db.Model(&model.AlertEvent{}).Preload("Rule").Where("resolved = ?", false)
	if level != "" {
		q = q.Where("level = ?", level)
	}

	// 只有完全未收敛的平台管理员才读取全局告警；其它主体都必须在 SQL
	// 谓词中同时满足用户 RBAC 与 principal 资源 scope。
	if oa.access.IsPlatformAdmin && !oa.instanceScope && !oa.nodeScope {
		return q, nil
	}
	ids, _, err := s.authz.AccessibleInstanceIDs(oa.access)
	if err != nil {
		return nil, err
	}
	nodeKeys, err := s.visibleNodeKeys(oa)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 && len(nodeKeys) == 0 {
		return q.Joins("JOIN alert_rules AS rules ON rules.id = alert_events.rule_id").Where("1 = 0"), nil
	}
	condition := ""
	args := make([]any, 0, 4)
	if len(ids) > 0 {
		condition = "(rules.target_type = ? AND alert_events.target_id IN ?)"
		args = append(args, "instance", ids)
	}
	if len(nodeKeys) > 0 {
		if condition != "" {
			condition += " OR "
		}
		condition += "(rules.target_type = ? AND CAST(alert_events.target_id AS TEXT) IN ?)"
		args = append(args, "node", nodeKeys)
	}
	return q.Joins("JOIN alert_rules AS rules ON rules.id = alert_events.rule_id").Where(condition, args...), nil
}

func (s *AssistantOverviewService) visibleNodeKeys(oa *overviewAccess) ([]string, error) {
	if !oa.nodeScope {
		if oa.access.IsPlatformAdmin {
			return nil, nil
		}
		if !oa.access.HasNode("node.read") && !oa.access.HasNode("node.manage") {
			return nil, nil
		}
		var ids []uint
		if err := s.db.Model(&model.Node{}).Pluck("id", &ids).Error; err != nil {
			return nil, err
		}
		return s.nodeKeysByIDs(ids)
	}
	if len(oa.nodeIDs) == 0 {
		return []string{}, nil
	}
	if !oa.access.IsPlatformAdmin && !oa.access.HasNode("node.read") && !oa.access.HasNode("node.manage") {
		return []string{}, nil
	}
	return s.nodeKeysByIDs(oa.nodeIDs)
}

func (s *AssistantOverviewService) nodeKeysByIDs(ids []uint) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	var nodes []model.Node
	if err := s.db.Model(&model.Node{}).Where("id IN ?", ids).Find(&nodes).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(nodes)*3)
	keys := make([]string, 0, len(nodes)*3)
	for _, n := range nodes {
		for _, key := range []string{fmt.Sprintf("%d", n.ID), n.UUID, n.Name} {
			if key == "" {
				continue
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys, nil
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
	ids, scoped, err := s.authz.AccessibleInstanceIDs(oa.access)
	if err != nil {
		return nil, err
	}
	states, _, err := s.countInstanceStates(ids, scoped || oa.instanceScope || oa.nodeScope || !oa.access.IsPlatformAdmin)
	if err != nil {
		return nil, err
	}

	alertQ, err := s.alertQuery(oa, "")
	if err != nil {
		return nil, err
	}
	var alertCount int64
	if err := alertQ.Session(&gorm.Session{}).Count(&alertCount).Error; err != nil {
		return nil, fmt.Errorf("统计告警失败: %w", err)
	}

	taskQ, err := s.taskQuery(oa)
	if err != nil {
		return nil, err
	}
	var taskCount int64
	if err := taskQ.Session(&gorm.Session{}).Count(&taskCount).Error; err != nil {
		return nil, fmt.Errorf("统计任务失败: %w", err)
	}
	var taskRows []struct {
		State string
		Count int64
	}
	if err := taskQ.Select("state, COUNT(*) AS count").Group("state").Scan(&taskRows).Error; err != nil {
		return nil, fmt.Errorf("统计任务状态失败: %w", err)
	}
	taskStates := make(map[string]int, len(taskRows))
	for _, row := range taskRows {
		taskStates[row.State] = int(row.Count)
	}

	return &AssistantSystemOverview{
		NodeCount:            cluster.NodeCount,
		OnlineNodeCount:      cluster.OnlineNodeCount,
		InstanceCount:        cluster.InstanceCount,
		RunningInstanceCount: cluster.RunningInstanceCount,
		CrashedInstanceCount: cluster.CrashedInstanceCount,
		StoppedInstanceCount: cluster.StoppedInstanceCount,
		InstanceStates:       states,
		AlertCount:           int(alertCount),
		TaskCount:            int(taskCount),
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

// loadAccess 装载用户权限；装不出来就拒绝（绝不凭猜测放行）。
func (s *AssistantOverviewService) loadAccess(owner uint) (*UserAccess, error) {
	if owner == 0 || s.authz == nil {
		return nil, fmt.Errorf("%w: 无有效权限上下文", ErrAssistantForbidden)
	}
	access, err := s.authz.LoadUserAccess(owner)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrAssistantForbidden, err)
	}
	if access == nil {
		return nil, fmt.Errorf("%w: 无有效权限上下文", ErrAssistantForbidden)
	}
	return access, nil
}

func (s *AssistantOverviewService) loadOverviewAccessForUser(owner uint) (*overviewAccess, error) {
	access, err := s.loadAccess(owner)
	if err != nil {
		return nil, err
	}
	return &overviewAccess{access: access}, nil
}

func (s *AssistantOverviewService) loadOverviewAccessForPrincipal(p *AgentPrincipal) (*overviewAccess, error) {
	if p == nil {
		return nil, fmt.Errorf("%w: 无有效权限上下文", ErrAssistantForbidden)
	}
	owner := p.SubjectUserID()
	access, err := s.loadAccess(owner)
	if err != nil {
		return nil, err
	}
	oa := &overviewAccess{access: access}
	// 只有持久化 Agent Token 的 scope 才是额外收窄条件；OAuth/助手的
	// Scoped*IDs 是由用户 RBAC 派生的执行 scope，不能再次把任务或告警错误收窄。
	// Agent Token 的 scope 即使为空也必须被视为「无资源」，不能回退成管理员全量。
	oa.instanceScope = p.TokenID != 0
	oa.nodeScope = p.TokenID != 0
	if oa.instanceScope {
		// V2 Token 只声明节点 scope 时，沿用既有节点→实例继承语义；
		// V1 或完全没有资源 scope 必须显式置空实例集合，避免管理员全量回退。
		nodeInheritsInstances := p.PolicyVersion == AgentPolicyVersionV2 && len(p.ScopedNodeIDs) > 0
		if len(p.ScopedInstanceIDs) > 0 || !nodeInheritsInstances {
			access.TokenScopedInstanceIDs = idSet(p.ScopedInstanceIDs)
		}
	}
	if oa.nodeScope {
		if access.IsPlatformAdmin || access.HasNode("node.read") || access.HasNode("node.manage") {
			oa.nodeIDs = compactOverviewIDs(p.ScopedNodeIDs)
		}
		// 委托身份的节点 scope 只用于节点资源；Agent Token 保持原有节点继承实例语义。
		if !p.NodeScopeNoInstanceInheritance && len(p.ScopedNodeIDs) > 0 {
			access.TokenScopedNodeIDs = idSet(p.ScopedNodeIDs)
		}
	}
	return oa, nil
}

func idSet(ids []uint) map[uint]struct{} {
	set := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		if id != 0 {
			set[id] = struct{}{}
		}
	}
	return set
}

func compactOverviewIDs(ids []uint) []uint {
	seen := make(map[uint]struct{}, len(ids))
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func joinOr(parts []string) string {
	if len(parts) == 0 {
		return "1 = 0"
	}
	out := parts[0]
	for _, part := range parts[1:] {
		out += " OR " + part
	}
	return out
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
