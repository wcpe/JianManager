package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const (
	agentDiagnosticsDefaultLimit = 50
	agentDiagnosticsMaxTargets   = 100
	agentDiagnosticsMaxLimit     = 100
	agentDiagnosticsMaxItems     = 20
	agentDiagnosticsMaxBytes     = 256 * 1024
)

var (
	// ErrAgentDiagnosticsInvalidRequest 表示诊断请求参数不满足固定契约。
	ErrAgentDiagnosticsInvalidRequest = errors.New("排查诊断请求参数非法")
	// ErrAgentDiagnosticsForbidden 表示主体或显式目标不在授权范围内。
	ErrAgentDiagnosticsForbidden = ErrAgentForbidden
)

// NodeHealthListRequest 是节点健康列表的有界筛选参数。
type NodeHealthListRequest struct {
	NodeIDs []uint `json:"nodeIds"`
	Status  string `json:"status"`
	Limit   int    `json:"limit"`
}

// InstanceHealthListRequest 是实例健康列表的有界筛选参数。
type InstanceHealthListRequest struct {
	InstanceIDs []uint `json:"instanceIds"`
	NodeIDs     []uint `json:"nodeIds"`
	Status      string `json:"status"`
	Limit       int    `json:"limit"`
}

// InstanceProblemSummaryRequest 是实例问题摘要的有界筛选参数。
type InstanceProblemSummaryRequest struct {
	InstanceID    uint   `json:"instanceId"`
	Window        string `json:"window"`
	IncludeTasks  bool   `json:"includeTasks"`
	IncludeAlerts bool   `json:"includeAlerts"`
	TaskLimit     int    `json:"taskLimit"`
	AlertLimit    int    `json:"alertLimit"`
}

// NodeHealth 是节点排查面允许返回的固定字段集合。
type NodeHealth struct {
	ID               uint       `json:"id"`
	Name             string     `json:"name"`
	Status           string     `json:"status"`
	HealthLevel      string     `json:"healthLevel"`
	ReasonCode       string     `json:"reasonCode"`
	Available        bool       `json:"available"`
	Maintenance      bool       `json:"maintenance"`
	LastHeartbeat    *time.Time `json:"lastHeartbeat"`
	RunningInstances int        `json:"runningInstances"`
}

// InstanceHealth 是实例排查面允许返回的固定字段集合。
type InstanceHealth struct {
	ID              uint       `json:"id"`
	Name            string     `json:"name"`
	NodeID          uint       `json:"nodeId"`
	Status          string     `json:"status"`
	HealthLevel     string     `json:"healthLevel"`
	ReasonCode      string     `json:"reasonCode"`
	Available       bool       `json:"available"`
	RecentHeartbeat *time.Time `json:"recentHeartbeat"`
	CrashCount      int        `json:"crashCount"`
	Operable        bool       `json:"operable"`
	Capabilities    []string   `json:"capabilities"`
}

// NodeHealthListResponse 是节点健康列表响应。
type NodeHealthListResponse struct {
	Available  bool         `json:"available"`
	ReasonCode string       `json:"reasonCode"`
	Nodes      []NodeHealth `json:"nodes"`
	Truncated  bool         `json:"truncated"`
}

// InstanceHealthListResponse 是实例健康列表响应。
type InstanceHealthListResponse struct {
	Available  bool             `json:"available"`
	ReasonCode string           `json:"reasonCode"`
	Instances  []InstanceHealth `json:"instances"`
	Truncated  bool             `json:"truncated"`
}

// DiagnosticProblem 是固定分类的问题摘要，不携带原始日志或底层错误正文。
type DiagnosticProblem struct {
	Kind       string `json:"kind"`
	ReasonCode string `json:"reasonCode"`
	Summary    string `json:"summary"`
}

// DiagnosticTaskSummary 是任务的脱敏摘要。
type DiagnosticTaskSummary struct {
	ID         uint            `json:"id"`
	State      model.TaskState `json:"state"`
	Kind       string          `json:"kind"`
	ReasonCode string          `json:"reasonCode"`
	UpdatedAt  time.Time       `json:"updatedAt"`
}

// DiagnosticAlertSummary 是未解决告警的脱敏摘要。
type DiagnosticAlertSummary struct {
	ID          uint      `json:"id"`
	Level       string    `json:"level"`
	TriggerType string    `json:"triggerType"`
	ReasonCode  string    `json:"reasonCode"`
	FiredAt     time.Time `json:"firedAt"`
}

// DiagnosticCrashTrend 是崩溃趋势的有界投影。
type DiagnosticCrashTrend struct {
	Days          int                   `json:"days"`
	Total         int                   `json:"total"`
	Points        []CrashTrendPoint     `json:"points"`
	ByRootCause   []CrashCauseCount     `json:"byRootCause"`
	TopSignatures []CrashSignatureCount `json:"topSignatures"`
}

// DiagnosticResourceSnapshot 是最近资源快照的数值投影。
type DiagnosticResourceSnapshot struct {
	ObservedAt time.Time `json:"observedAt"`
	CPUPercent *float64  `json:"cpuPercent"`
	RSSBytes   *uint64   `json:"rssBytes"`
}

// InstanceProblemSummary 是实例问题排查的固定摘要信封。
type InstanceProblemSummary struct {
	Available            bool                         `json:"available"`
	ReasonCode           string                       `json:"reasonCode"`
	Instance             InstanceHealth               `json:"instance"`
	Window               string                       `json:"window"`
	Problems             []DiagnosticProblem          `json:"problems"`
	CrashTrend           *DiagnosticCrashTrend        `json:"crashTrend,omitempty"`
	CrashTrendAvailable  bool                         `json:"crashTrendAvailable"`
	CrashTrendReasonCode string                       `json:"crashTrendReasonCode,omitempty"`
	TaskCounts           map[string]int               `json:"taskCounts"`
	AlertCount           int                          `json:"alertCount"`
	Tasks                []DiagnosticTaskSummary      `json:"tasks"`
	Alerts               []DiagnosticAlertSummary     `json:"alerts"`
	ResourceSnapshots    []DiagnosticResourceSnapshot `json:"resourceSnapshots"`
	EvidenceReasonCode   string                       `json:"evidenceReasonCode,omitempty"`
	Truncated            bool                         `json:"truncated"`
}

// AgentDiagnosticsService 聚合只读排查摘要，所有数据来自 Control Plane 快照，不触发 Worker RPC。
type AgentDiagnosticsService struct {
	db            *gorm.DB
	authz         *AuthzService
	observability *PlatformObservabilityService
	crash         *CrashSnapshotService
}

// NewAgentDiagnosticsService 创建排查摘要服务。
func NewAgentDiagnosticsService(db *gorm.DB, authz *AuthzService, observability *PlatformObservabilityService, crash *CrashSnapshotService) *AgentDiagnosticsService {
	return &AgentDiagnosticsService{db: db, authz: authz, observability: observability, crash: crash}
}

// NodeHealthListForPrincipal 返回调用主体可见的节点健康摘要。
func (s *AgentDiagnosticsService) NodeHealthListForPrincipal(p *AgentPrincipal, req NodeHealthListRequest) (*NodeHealthListResponse, error) {
	return s.NodeHealthListForPrincipalAt(p, req, time.Now().UTC())
}

// NodeHealthListForPrincipalAt 是可注入当前时刻的节点健康摘要查询。
func (s *AgentDiagnosticsService) NodeHealthListForPrincipalAt(p *AgentPrincipal, req NodeHealthListRequest, now time.Time) (*NodeHealthListResponse, error) {
	if err := validateNodeHealthRequest(req); err != nil {
		return nil, err
	}
	access, err := s.loadDiagnosticsAccess(p, false, false)
	if err != nil {
		return nil, err
	}
	if s.observability == nil {
		return nil, fmt.Errorf("%w: OBSERVABILITY_UNAVAILABLE", ErrAgentDiagnosticsForbidden)
	}
	wall, err := s.observability.HealthWallAt(now, "")
	if err != nil {
		return nil, fmt.Errorf("%w: OBSERVABILITY_UNAVAILABLE", ErrAgentDiagnosticsForbidden)
	}
	allowed, err := s.allowedNodeIDs(p, access, req.NodeIDs)
	if err != nil {
		return nil, err
	}
	set := idSet(allowed)
	items := make([]NodeHealth, 0, len(wall.Nodes))
	for _, node := range wall.Nodes {
		if _, ok := set[node.NodeID]; !ok {
			continue
		}
		if !matchNodeStatus(node, req.Status) {
			continue
		}
		items = append(items, nodeHealthFromWall(node))
	}
	limit := normalizeDiagnosticsLimit(req.Limit)
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	return &NodeHealthListResponse{Available: true, Nodes: items, Truncated: truncated}, nil
}

// InstanceHealthListForPrincipal 返回调用主体可见的实例健康摘要。
func (s *AgentDiagnosticsService) InstanceHealthListForPrincipal(p *AgentPrincipal, req InstanceHealthListRequest) (*InstanceHealthListResponse, error) {
	return s.InstanceHealthListForPrincipalAt(p, req, time.Now().UTC())
}

// InstanceHealthListForPrincipalAt 是可注入当前时刻的实例健康摘要查询。
func (s *AgentDiagnosticsService) InstanceHealthListForPrincipalAt(p *AgentPrincipal, req InstanceHealthListRequest, now time.Time) (*InstanceHealthListResponse, error) {
	if err := validateInstanceHealthRequest(req); err != nil {
		return nil, err
	}
	access, err := s.loadDiagnosticsAccess(p, false, false)
	if err != nil {
		return nil, err
	}
	ids, scoped, err := s.authz.AccessibleInstanceIDs(access)
	if err != nil {
		return nil, err
	}
	q := s.db.Model(&model.Instance{})
	if scoped {
		if len(ids) == 0 {
			return &InstanceHealthListResponse{Available: true, Instances: []InstanceHealth{}}, nil
		}
		q = q.Where("id IN ?", ids)
	}
	if len(req.InstanceIDs) > 0 {
		if !containsAll(ids, scoped, req.InstanceIDs) {
			return nil, ErrAgentDiagnosticsForbidden
		}
		q = q.Where("id IN ?", req.InstanceIDs)
	}
	if len(req.NodeIDs) > 0 {
		q = q.Where("node_id IN ?", req.NodeIDs)
	}
	var instances []model.Instance
	if err := q.Order("id ASC").Find(&instances).Error; err != nil {
		return nil, fmt.Errorf("查询实例健康失败: %w", err)
	}
	if len(instances) == 0 {
		return &InstanceHealthListResponse{Available: true, Instances: []InstanceHealth{}}, nil
	}
	nodeIDs := make([]uint, 0, len(instances))
	seen := make(map[uint]struct{}, len(instances))
	for _, inst := range instances {
		if _, ok := seen[inst.NodeID]; !ok {
			nodeIDs = append(nodeIDs, inst.NodeID)
			seen[inst.NodeID] = struct{}{}
		}
	}
	var nodes []model.Node
	if err := s.db.Where("id IN ?", nodeIDs).Find(&nodes).Error; err != nil {
		return nil, fmt.Errorf("查询实例节点健康失败: %w", err)
	}
	nodeMap := make(map[uint]model.Node, len(nodes))
	for _, node := range nodes {
		nodeMap[node.ID] = node
	}
	items := make([]InstanceHealth, 0, len(instances))
	for _, inst := range instances {
		item := instanceHealthFromModel(inst, nodeMap[inst.NodeID], now)
		if !matchInstanceStatus(item.Status, req.Status) {
			continue
		}
		items = append(items, item)
	}
	limit := normalizeDiagnosticsLimit(req.Limit)
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	return &InstanceHealthListResponse{Available: true, Instances: items, Truncated: truncated}, nil
}

// InstanceProblemSummaryForPrincipal 返回单实例固定问题摘要。
func (s *AgentDiagnosticsService) InstanceProblemSummaryForPrincipal(p *AgentPrincipal, req InstanceProblemSummaryRequest) (*InstanceProblemSummary, error) {
	return s.InstanceProblemSummaryForPrincipalAt(p, req, time.Now().UTC())
}

// InstanceProblemSummaryForPrincipalAt 是可注入当前时刻的问题摘要查询。
func (s *AgentDiagnosticsService) InstanceProblemSummaryForPrincipalAt(p *AgentPrincipal, req InstanceProblemSummaryRequest, now time.Time) (*InstanceProblemSummary, error) {
	if err := validateProblemRequest(req); err != nil {
		return nil, err
	}
	access, err := s.loadDiagnosticsAccess(p, req.IncludeTasks, req.IncludeAlerts)
	if err != nil {
		return nil, err
	}
	ids, scoped, err := s.authz.AccessibleInstanceIDs(access)
	if err != nil {
		return nil, err
	}
	if scoped && !containsUint(ids, req.InstanceID) {
		return nil, ErrAgentDiagnosticsForbidden
	}
	var inst model.Instance
	if err := s.db.First(&inst, req.InstanceID).Error; err != nil {
		return nil, ErrAgentDiagnosticsForbidden
	}
	if !scoped && !access.IsPlatformAdmin {
		ok, err := s.authz.CanAccessInstance(access, req.InstanceID)
		if err != nil || !ok {
			return nil, ErrAgentDiagnosticsForbidden
		}
	}
	var node model.Node
	if err := s.db.First(&node, inst.NodeID).Error; err != nil {
		return nil, fmt.Errorf("查询实例节点健康失败: %w", err)
	}
	out := &InstanceProblemSummary{
		Available:         true,
		Window:            req.Window,
		Instance:          instanceHealthFromModel(inst, node, now),
		Problems:          []DiagnosticProblem{},
		TaskCounts:        map[string]int{},
		Tasks:             []DiagnosticTaskSummary{},
		Alerts:            []DiagnosticAlertSummary{},
		ResourceSnapshots: []DiagnosticResourceSnapshot{},
	}
	if out.Instance.ReasonCode != "" {
		out.Problems = append(out.Problems, DiagnosticProblem{Kind: "runtime", ReasonCode: out.Instance.ReasonCode, Summary: fixedProblemSummary(out.Instance.ReasonCode)})
	}
	if node.Maintenance {
		out.Problems = append(out.Problems, DiagnosticProblem{Kind: "resource", ReasonCode: "NODE_MAINTENANCE", Summary: "节点处于维护状态"})
	}
	if node.Status == model.NodeStatusOnline && resourceFreshnessAt(node, now) == ResourceFreshnessFresh && (node.CPUUsage >= 0.9 || node.DiskUsage >= 0.9 || (node.MemoryMB > 0 && float64(node.MemoryUsedMB)/float64(node.MemoryMB) >= 0.9)) {
		out.Problems = append(out.Problems, DiagnosticProblem{Kind: "resource", ReasonCode: "NODE_RESOURCE_HIGH", Summary: "节点资源水位较高"})
	}
	if s.crash != nil {
		trend, trendErr := s.crash.TrendByInstance(inst.ID, windowDays(req.Window))
		if trendErr == nil && trend != nil {
			out.CrashTrendAvailable = true
			out.CrashTrend = &DiagnosticCrashTrend{Days: trend.Days, Total: trend.Total, Points: trend.Points, ByRootCause: trend.ByRootCause, TopSignatures: trend.TopSignatures}
			if trend.Total > 0 {
				out.Problems = append(out.Problems, DiagnosticProblem{Kind: "runtime", ReasonCode: "INSTANCE_CRASH_HISTORY", Summary: "窗口内存在崩溃记录"})
			}
		} else {
			out.CrashTrendReasonCode = "CRASH_TREND_UNAVAILABLE"
		}
	} else {
		out.CrashTrendReasonCode = "CRASH_TREND_UNAVAILABLE"
	}
	if req.IncludeTasks {
		if err := s.fillTaskSummary(out, inst.ID, req.TaskLimit, now.Add(-windowDuration(req.Window))); err != nil {
			return nil, err
		}
	}
	if req.IncludeAlerts {
		if err := s.fillAlertSummary(out, inst.ID, req.AlertLimit, now.Add(-windowDuration(req.Window))); err != nil {
			return nil, err
		}
	}
	if err := s.fillResourceSnapshots(out, inst.UUID, now.Add(-windowDuration(req.Window))); err != nil {
		return nil, err
	}
	if len(out.ResourceSnapshots) == 0 {
		out.EvidenceReasonCode = "RESOURCE_SNAPSHOT_UNAVAILABLE"
	}
	trimDiagnosticsSummary(out)
	return out, nil
}

func (s *AgentDiagnosticsService) loadDiagnosticsAccess(p *AgentPrincipal, tasks, alerts bool) (*UserAccess, error) {
	if p == nil || p.SubjectUserID() == 0 || s == nil || s.db == nil || s.authz == nil {
		return nil, ErrAgentDiagnosticsForbidden
	}
	if p.PolicyVersion != AgentPolicyVersionV2 || !containsStr(p.Capabilities, AgentCapabilityObservabilityRead) {
		return nil, ErrAgentDiagnosticsForbidden
	}
	access, err := s.authz.LoadUserAccess(p.SubjectUserID())
	if err != nil || access == nil || !access.CanWithCapability(AgentCapabilityObservabilityRead) {
		return nil, ErrAgentDiagnosticsForbidden
	}
	// 联查取本次调用的能力与用户当前权限的交集，管理员身份也不能扩大令牌授权。
	canInclude := func(capability string) bool {
		return containsStr(p.Capabilities, capability) && access.CanWithCapability(capability)
	}
	if (tasks && !canInclude(AgentCapabilityTaskRead)) || (alerts && !canInclude(AgentCapabilityAlertRead)) {
		return nil, ErrAgentDiagnosticsForbidden
	}
	if p.TokenID == 0 && p.ScopedInstanceIDs == nil && p.ScopedNodeIDs == nil {
		return access, nil
	}
	nodeInheritance := p.PolicyVersion == AgentPolicyVersionV2 && len(p.ScopedNodeIDs) > 0 && !p.NodeScopeNoInstanceInheritance
	if len(p.ScopedInstanceIDs) > 0 || !nodeInheritance {
		access.TokenScopedInstanceIDs = idSet(p.ScopedInstanceIDs)
	}
	if len(p.ScopedNodeIDs) > 0 && !p.NodeScopeNoInstanceInheritance {
		access.TokenScopedNodeIDs = idSet(p.ScopedNodeIDs)
	}
	return access, nil
}

func (s *AgentDiagnosticsService) allowedNodeIDs(p *AgentPrincipal, access *UserAccess, explicit []uint) ([]uint, error) {
	if !access.IsPlatformAdmin && !access.CanWithCapability(AgentCapabilityObservabilityRead) {
		return nil, ErrAgentDiagnosticsForbidden
	}
	var ids []uint
	if err := s.db.Model(&model.Node{}).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	if p.TokenID != 0 || p.ScopedNodeIDs != nil {
		ids = intersectUintIDs(ids, p.ScopedNodeIDs)
	}
	if len(explicit) > 0 && !containsAll(ids, true, explicit) {
		return nil, ErrAgentDiagnosticsForbidden
	}
	if len(explicit) > 0 {
		ids = explicit
	}
	return ids, nil
}

func (s *AgentDiagnosticsService) fillTaskSummary(out *InstanceProblemSummary, instanceID uint, limit int, since time.Time) error {
	var rows []model.Task
	if err := s.db.Where("instance_id = ? AND updated_at >= ? AND state IN ?", instanceID, since, []model.TaskState{model.TaskStateRunning, model.TaskStateFailed}).Order("updated_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return fmt.Errorf("查询任务摘要失败: %w", err)
	}
	var counts []struct {
		State string
		Count int
	}
	if err := s.db.Model(&model.Task{}).Select("state, COUNT(*) AS count").Where("instance_id = ? AND updated_at >= ? AND state IN ?", instanceID, since, []model.TaskState{model.TaskStateRunning, model.TaskStateFailed}).Group("state").Scan(&counts).Error; err != nil {
		return fmt.Errorf("统计任务摘要失败: %w", err)
	}
	for _, row := range counts {
		out.TaskCounts[row.State] = row.Count
	}
	for _, row := range rows {
		code := "TASK_RUNNING"
		if row.State == model.TaskStateFailed {
			code = "TASK_FAILED"
			out.Problems = append(out.Problems, DiagnosticProblem{Kind: "task", ReasonCode: code, Summary: "存在失败任务"})
		}
		out.Tasks = append(out.Tasks, DiagnosticTaskSummary{ID: row.ID, State: row.State, Kind: row.Kind, ReasonCode: code, UpdatedAt: row.UpdatedAt})
	}
	return nil
}

func (s *AgentDiagnosticsService) fillAlertSummary(out *InstanceProblemSummary, instanceID uint, limit int, since time.Time) error {
	var rows []model.AlertEvent
	if err := s.db.Where("target_id = ? AND resolved = ? AND fired_at >= ?", instanceID, false, since).Order("fired_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return fmt.Errorf("查询告警摘要失败: %w", err)
	}
	out.AlertCount = len(rows)
	for _, row := range rows {
		code := "ALERT_ACTIVE"
		out.Alerts = append(out.Alerts, DiagnosticAlertSummary{ID: row.ID, Level: row.Level, TriggerType: row.TriggerType, ReasonCode: code, FiredAt: row.FiredAt})
	}
	if len(rows) > 0 {
		out.Problems = append(out.Problems, DiagnosticProblem{Kind: "alert", ReasonCode: "ALERT_ACTIVE", Summary: "存在未解决告警"})
	}
	return nil
}

func (s *AgentDiagnosticsService) fillResourceSnapshots(out *InstanceProblemSummary, instanceUUID string, since time.Time) error {
	if instanceUUID == "" {
		return nil
	}
	var rows []model.ProcessMetricSnapshot
	if err := s.db.Where("instance_uuid = ? AND sampled_at >= ?", instanceUUID, since).Order("sampled_at DESC, id DESC").Limit(3).Find(&rows).Error; err != nil {
		return fmt.Errorf("查询资源快照失败: %w", err)
	}
	for _, row := range rows {
		item := DiagnosticResourceSnapshot{ObservedAt: row.SampledAt}
		if row.CPUAvailable {
			v := row.CPUPercent
			item.CPUPercent = &v
		}
		if row.RSSAvailable {
			v := row.RSSBytes
			item.RSSBytes = &v
		}
		out.ResourceSnapshots = append(out.ResourceSnapshots, item)
	}
	return nil
}

func nodeHealthFromWall(node HealthWallNode) NodeHealth {
	available := node.Freshness == "fresh"
	reason := ""
	if node.Freshness == "offline" {
		reason = "NODE_OFFLINE"
	} else if node.Freshness == "stale" {
		reason = "NODE_HEARTBEAT_STALE"
	} else if node.Freshness == "unavailable" {
		reason = "NODE_HEARTBEAT_MISSING"
	} else if node.Level == HealthLevelDegraded {
		reason = "NODE_DEGRADED"
	}
	return NodeHealth{
		ID: node.NodeID, Name: node.Name, Status: node.Freshness, HealthLevel: node.Level,
		ReasonCode: reason, Available: available, Maintenance: node.Maintenance, RunningInstances: node.Running,
	}
}

func instanceHealthFromModel(inst model.Instance, node model.Node, now time.Time) InstanceHealth {
	freshness := resourceFreshnessAt(node, now)
	level, reason, available := HealthLevelHealthy, "", freshness == ResourceFreshnessFresh
	if freshness == ResourceFreshnessOffline {
		level, reason = HealthLevelOffline, "NODE_OFFLINE"
	} else if freshness == ResourceFreshnessStale {
		level, reason = HealthLevelStale, "NODE_HEARTBEAT_STALE"
	} else if freshness == ResourceFreshnessUnavailable {
		level, reason = "unknown", "NODE_HEARTBEAT_MISSING"
	}
	if reason == "" {
		switch inst.Status {
		case model.InstanceStatusRunning:
		case model.InstanceStatusStopped:
			level, reason, available = HealthLevelOffline, "INSTANCE_STOPPED", false
		case model.InstanceStatusCrashed:
			level, reason = HealthLevelDegraded, "INSTANCE_CRASHED"
		case model.InstanceStatusDamaged:
			level, reason, available = HealthLevelDegraded, "INSTANCE_DAMAGED", false
		default:
			level, reason = HealthLevelDegraded, "INSTANCE_TRANSITIONING"
		}
	}
	caps := []string{}
	AttachCapabilities(&inst)
	if inst.Capabilities != nil {
		for _, cap := range inst.Capabilities.Capabilities {
			caps = append(caps, string(cap))
		}
		sort.Strings(caps)
	}
	operable := inst.Status != model.InstanceStatusDamaged && node.Status != model.NodeStatusOffline
	return InstanceHealth{ID: inst.ID, Name: inst.Name, NodeID: inst.NodeID, Status: string(inst.Status), HealthLevel: level, ReasonCode: reason, Available: available, RecentHeartbeat: node.LastHeartbeat, CrashCount: inst.CrashCount, Operable: operable, Capabilities: caps}
}

func matchNodeStatus(node HealthWallNode, status string) bool {
	switch status {
	case "all", "":
		return true
	case "online":
		return node.Freshness == "fresh"
	case "offline":
		return node.Freshness == "offline" || node.Freshness == "stale"
	case "maintenance":
		return node.Maintenance
	case "unknown":
		return node.Freshness == "unavailable"
	default:
		return false
	}
}

func matchInstanceStatus(status, filter string) bool {
	if filter == "" || filter == "all" {
		return true
	}
	return strings.EqualFold(status, filter)
}

func validateNodeHealthRequest(req NodeHealthListRequest) error {
	if err := validateIDs(req.NodeIDs, agentDiagnosticsMaxTargets); err != nil {
		return err
	}
	if req.Status != "" {
		valid := map[string]bool{"all": true, "online": true, "offline": true, "maintenance": true, "unknown": true}
		if !valid[req.Status] {
			return fmt.Errorf("%w: status", ErrAgentDiagnosticsInvalidRequest)
		}
	}
	return validateLimit(req.Limit)
}

func validateInstanceHealthRequest(req InstanceHealthListRequest) error {
	if err := validateIDs(req.InstanceIDs, agentDiagnosticsMaxTargets); err != nil {
		return err
	}
	if err := validateIDs(req.NodeIDs, agentDiagnosticsMaxTargets); err != nil {
		return err
	}
	valid := map[string]bool{"all": true, "running": true, "stopped": true, "starting": true, "stopping": true, "crashed": true, "damaged": true, "unknown": true}
	if req.Status != "" && !valid[req.Status] {
		return fmt.Errorf("%w: status", ErrAgentDiagnosticsInvalidRequest)
	}
	return validateLimit(req.Limit)
}

func validateProblemRequest(req InstanceProblemSummaryRequest) error {
	if req.InstanceID == 0 {
		return fmt.Errorf("%w: instanceId", ErrAgentDiagnosticsInvalidRequest)
	}
	if req.Window == "" {
		req.Window = "24h"
	}
	if _, ok := map[string]bool{"1h": true, "6h": true, "24h": true, "7d": true}[req.Window]; !ok {
		return fmt.Errorf("%w: window", ErrAgentDiagnosticsInvalidRequest)
	}
	if err := validateSmallLimit(req.TaskLimit); err != nil {
		return err
	}
	return validateSmallLimit(req.AlertLimit)
}

func validateIDs(ids []uint, max int) error {
	if len(ids) > max {
		return fmt.Errorf("%w: targets", ErrAgentDiagnosticsInvalidRequest)
	}
	seen := map[uint]struct{}{}
	for _, id := range ids {
		if id == 0 {
			return fmt.Errorf("%w: id", ErrAgentDiagnosticsInvalidRequest)
		}
		if _, ok := seen[id]; ok {
			return fmt.Errorf("%w: duplicate id", ErrAgentDiagnosticsInvalidRequest)
		}
		seen[id] = struct{}{}
	}
	return nil
}

func validateLimit(limit int) error {
	if limit < 0 || limit > agentDiagnosticsMaxLimit {
		return fmt.Errorf("%w: limit", ErrAgentDiagnosticsInvalidRequest)
	}
	return nil
}
func validateSmallLimit(limit int) error {
	if limit < 0 || limit > agentDiagnosticsMaxItems {
		return fmt.Errorf("%w: limit", ErrAgentDiagnosticsInvalidRequest)
	}
	return nil
}
func normalizeDiagnosticsLimit(limit int) int {
	if limit <= 0 {
		return agentDiagnosticsDefaultLimit
	}
	if limit > agentDiagnosticsMaxLimit {
		return agentDiagnosticsMaxLimit
	}
	return limit
}
func normalizeSmallLimit(limit int) int {
	if limit <= 0 {
		return 10
	}
	if limit > agentDiagnosticsMaxItems {
		return agentDiagnosticsMaxItems
	}
	return limit
}
func windowDuration(window string) time.Duration {
	switch window {
	case "1h":
		return time.Hour
	case "6h":
		return 6 * time.Hour
	case "7d":
		return 7 * 24 * time.Hour
	default:
		return 24 * time.Hour
	}
}
func windowDays(window string) int {
	switch window {
	case "1h":
		return 1
	case "6h":
		return 1
	case "7d":
		return 7
	default:
		return 1
	}
}
func containsAll(allowed []uint, scoped bool, targets []uint) bool {
	if !scoped {
		return true
	}
	set := idSet(allowed)
	for _, id := range targets {
		if _, ok := set[id]; !ok {
			return false
		}
	}
	return true
}
func fixedProblemSummary(code string) string {
	switch code {
	case "INSTANCE_CRASHED":
		return "实例当前处于崩溃状态"
	case "INSTANCE_DAMAGED":
		return "实例处于损毁状态"
	case "INSTANCE_STOPPED":
		return "实例当前未运行"
	case "NODE_OFFLINE":
		return "所属节点离线"
	case "NODE_HEARTBEAT_STALE":
		return "所属节点心跳陈旧"
	default:
		return "实例健康状态需要关注"
	}
}
func sanitizeSummary(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	if len(value) > 512 {
		value = value[:512]
	}
	return value
}

func trimDiagnosticsSummary(out *InstanceProblemSummary) {
	// 多类问题汇总后可能超出条数上限，先按原顺序截断，再检查整个响应的字节预算。
	if len(out.Problems) > agentDiagnosticsMaxItems {
		out.Problems = out.Problems[:agentDiagnosticsMaxItems]
		out.Truncated = true
	}
	for {
		b, err := json.Marshal(out)
		if err != nil || len(b) <= agentDiagnosticsMaxBytes {
			return
		}
		out.Truncated = true
		switch {
		case len(out.Problems) > 0:
			out.Problems = out.Problems[:len(out.Problems)-1]
		case len(out.Tasks) > 0:
			out.Tasks = out.Tasks[:len(out.Tasks)-1]
		case len(out.Alerts) > 0:
			out.Alerts = out.Alerts[:len(out.Alerts)-1]
		case len(out.ResourceSnapshots) > 0:
			out.ResourceSnapshots = out.ResourceSnapshots[:len(out.ResourceSnapshots)-1]
		default:
			return
		}
	}
}

func _agentDiagnosticsKeepSanitizer(value string) string { return sanitizeSummary(value) }

// idSet 将 ID 列表收敛为成员集合；空列表返回空集合而非 nil 语义的全量。
func idSet(ids []uint) map[uint]struct{} {
	set := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		if id != 0 {
			set[id] = struct{}{}
		}
	}
	return set
}
