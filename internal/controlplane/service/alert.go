package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

var (
	ErrAlertRuleNotFound  = errors.New("告警规则不存在")
	ErrAlertEventNotFound = errors.New("告警事件不存在")
)

// AlertService 告警服务。
type AlertService struct {
	db *gorm.DB
}

// NewAlertService 创建告警服务。
func NewAlertService(db *gorm.DB) *AlertService {
	return &AlertService{db: db}
}

// CreateRuleRequest 创建告警规则请求（扩展）。
type CreateRuleRequest struct {
	Name        string `json:"name" binding:"required"`
	TriggerType string `json:"triggerType"`
	Level       string `json:"level"`
	TargetType  string `json:"targetType" binding:"required"`
	TargetID    *uint  `json:"targetId"`

	// metric 触发
	Metric      string  `json:"metric"`
	Operator    string  `json:"operator"`
	Threshold   float64 `json:"threshold"`
	DurationSec int     `json:"durationSec"`

	// 动态基线 / 饱和度触发
	BaselineMethod    string  `json:"baselineMethod"`
	BaselineWindowSec int     `json:"baselineWindowSec"`
	Sensitivity       float64 `json:"sensitivity"`
	MinDelta          float64 `json:"minDelta"`
	Direction         string  `json:"direction"`
	Scope             string  `json:"scope"`

	// 非指标触发
	Keyword    string `json:"keyword"`
	EventMatch string `json:"eventMatch"`

	// 聚合 / 静默 / 路由
	ChannelIDs     []uint `json:"channelIds"`
	DedupWindowSec int    `json:"dedupWindowSec"`
	SilenceStart   string `json:"silenceStart"`
	SilenceEnd     string `json:"silenceEnd"`
	NotifyRecover  *bool  `json:"notifyRecover"`

	// 兼容
	NotifyType   string `json:"notifyType"`
	NotifyTarget string `json:"notifyTarget"`
}

// validTriggerTypes / validLevels 合法枚举集。
var validTriggerTypes = map[string]bool{
	model.AlertTriggerMetric: true, model.AlertTriggerInstanceCrash: true,
	model.AlertTriggerNodeOffline: true, model.AlertTriggerLogKeyword: true,
	model.AlertTriggerPlayerEvent: true, model.AlertTriggerBackupFailed: true,
	model.AlertTriggerBaseline: true, model.AlertTriggerSaturation: true,
	model.AlertTriggerQuotaExceeded: true,
}

// 动态基线/饱和度字段合法枚举。
var validBaselineMethods = map[string]bool{
	"": true, model.BaselineMethodEWMA: true, model.BaselineMethodROC: true,
	model.BaselineMethodMoM: true, model.BaselineMethodYoY: true,
}
var validBaselineDirections = map[string]bool{
	"": true, model.BaselineDirectionUp: true, model.BaselineDirectionDown: true, model.BaselineDirectionBoth: true,
}
var validRuleScopes = map[string]bool{"": true, "node": true, "instance": true}
var validLevels = map[string]bool{
	model.AlertLevelInfo: true, model.AlertLevelWarn: true, model.AlertLevelCritical: true,
}
var validTargetTypes = map[string]bool{
	"node": true, "instance": true,
}
var validPlayerEventMatches = map[string]bool{
	"": true, "join": true, "quit": true, "chat": true, "cross_server": true,
}

// normalizeRuleTypeAndLevel 填充兼容默认值，并校验触发类型/级别枚举。
func normalizeRuleTypeAndLevel(triggerType, level string) (string, string, error) {
	if triggerType == "" {
		triggerType = model.AlertTriggerMetric
	}
	if !validTriggerTypes[triggerType] {
		return "", "", fmt.Errorf("非法触发类型: %s", triggerType)
	}
	if level == "" {
		level = model.AlertLevelWarn
	}
	if !validLevels[level] {
		return "", "", fmt.Errorf("非法告警级别: %s", level)
	}
	return triggerType, level, nil
}

// expectedTargetTypeForTrigger 返回触发类型要求的目标类型；空串表示 targetType 均可
// （baseline/saturation 的维度由 Scope 决定，node/instance 都合法）。
func expectedTargetTypeForTrigger(triggerType string) string {
	switch triggerType {
	case model.AlertTriggerNodeOffline:
		// 离线判定只在节点维度（心跳来自 Worker），故强制 node。
		return "node"
	case model.AlertTriggerMetric:
		// metric 触发在 node 与 instance 两个维度都有评估器
		// （evaluateNodeMetricRule / evaluateInstanceMetricRule，后者由补齐），
		// 故两种目标都合法——此前只放行 node，导致实例级 metric 规则建不出来，
		// 连带的实例维度容量趋势告警不可达（Notify 按 target_type="instance" 查规则）。
		return ""
	case model.AlertTriggerBaseline, model.AlertTriggerSaturation, model.AlertTriggerQuotaExceeded:
		return ""
	default:
		return "instance"
	}
}

// scopeForRule 解析规则评估维度：显式 Scope 优先，否则按 TargetType 推导。
func scopeForRule(scope, targetType string) string {
	if scope == "node" || scope == "instance" {
		return scope
	}
	if targetType == "instance" {
		return "instance"
	}
	return "node"
}

// validateBaselineFields 校验基线/饱和度扩展字段。
func validateBaselineFields(triggerType, method, direction, scope string) error {
	if !validBaselineMethods[method] {
		return fmt.Errorf("非法基线方法: %s", method)
	}
	if !validBaselineDirections[direction] {
		return fmt.Errorf("非法偏离方向: %s", direction)
	}
	if !validRuleScopes[scope] {
		return fmt.Errorf("非法评估维度: %s", scope)
	}
	return nil
}

// normalizeBaselineFields 为基线规则补默认值（方法 ewma / 方向 both / 窗口 3600s / 灵敏度 3）。
func normalizeBaselineFields(triggerType, method string, window int, sensitivity float64, direction string) (string, int, float64, string) {
	if triggerType == model.AlertTriggerBaseline {
		if method == "" {
			method = model.BaselineMethodEWMA
		}
		if direction == "" {
			direction = model.BaselineDirectionBoth
		}
	}
	if window <= 0 {
		window = baselineDefaultWindowSec
	}
	if sensitivity <= 0 {
		sensitivity = 3
	}
	return method, window, sensitivity, direction
}

// validateSilenceTime 校验 HH:MM 静默时间，空串表示未设置。
func validateSilenceTime(value string) error {
	if value == "" {
		return nil
	}
	if _, ok := parseHHMM(value); !ok {
		return fmt.Errorf("非法静默时间: %s", value)
	}
	return nil
}

// validateSaturationThreshold 校验饱和度阈值落在 (0,100]。threshold 缺省 0 会使
// `pct >= 0` 恒真（告警风暴），故饱和度规则必须显式给出合法阈值。其余触发类型不约束。
func validateSaturationThreshold(triggerType string, threshold float64) error {
	if triggerType != model.AlertTriggerSaturation {
		return nil
	}
	if threshold <= 0 || threshold > 100 {
		return fmt.Errorf("饱和度阈值必须落在 (0,100]，当前 %g", threshold)
	}
	return nil
}

// validateRuleFields 校验规则字段之间的语义约束。
func validateRuleFields(triggerType, targetType, keyword, eventMatch, silenceStart, silenceEnd string, durationSec, dedupWindowSec int) error {
	if !validTargetTypes[targetType] {
		return fmt.Errorf("非法目标类型: %s", targetType)
	}
	if want := expectedTargetTypeForTrigger(triggerType); want != "" && targetType != want {
		return fmt.Errorf("触发类型 %s 必须使用 %s 目标", triggerType, want)
	}
	if durationSec < 0 {
		return fmt.Errorf("持续时间不能为负")
	}
	if dedupWindowSec < 0 {
		return fmt.Errorf("去抖窗口不能为负")
	}
	if err := validateSilenceTime(silenceStart); err != nil {
		return err
	}
	if err := validateSilenceTime(silenceEnd); err != nil {
		return err
	}
	if triggerType == model.AlertTriggerLogKeyword && keyword == "" {
		return fmt.Errorf("日志关键字不能为空")
	}
	if triggerType == model.AlertTriggerPlayerEvent && !validPlayerEventMatches[eventMatch] {
		return fmt.Errorf("非法玩家事件类型: %s", eventMatch)
	}
	return nil
}

// validateChannelIDs 校验规则引用的通道均存在，避免路由保存悬空引用。
func (s *AlertService) validateChannelIDs(ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	seen := map[uint]struct{}{}
	unique := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			return fmt.Errorf("通知通道不存在: %d", id)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	var count int64
	if err := s.db.Model(&model.AlertChannel{}).Where("id IN ?", unique).Count(&count).Error; err != nil {
		return err
	}
	if int(count) != len(unique) {
		return fmt.Errorf("通知通道不存在")
	}
	return nil
}

// CreateRule 创建告警规则。校验触发类型/级别合法，按类型填默认值。
func (s *AlertService) CreateRule(req CreateRuleRequest) (*model.AlertRule, error) {
	triggerType, level, err := normalizeRuleTypeAndLevel(req.TriggerType, req.Level)
	if err != nil {
		return nil, err
	}
	if err := validateRuleFields(triggerType, req.TargetType, req.Keyword, req.EventMatch, req.SilenceStart, req.SilenceEnd, req.DurationSec, req.DedupWindowSec); err != nil {
		return nil, err
	}
	if err := validateBaselineFields(triggerType, req.BaselineMethod, req.Direction, req.Scope); err != nil {
		return nil, err
	}
	if err := validateSaturationThreshold(triggerType, req.Threshold); err != nil {
		return nil, err
	}
	if err := s.validateChannelIDs(req.ChannelIDs); err != nil {
		return nil, err
	}
	if err := validateLegacyWebhook(req.NotifyType, req.NotifyTarget); err != nil {
		return nil, err
	}

	notifyRecover := true
	if req.NotifyRecover != nil {
		notifyRecover = *req.NotifyRecover
	}

	baselineMethod, baselineWindow, sensitivity, direction := normalizeBaselineFields(triggerType, req.BaselineMethod, req.BaselineWindowSec, req.Sensitivity, req.Direction)

	// baseline 规则不使用静态阈值（基线自算），忽略并清零 threshold，避免误配。
	threshold := req.Threshold
	if triggerType == model.AlertTriggerBaseline {
		threshold = 0
	}

	channelIDs := ""
	if len(req.ChannelIDs) > 0 {
		raw, err := json.Marshal(req.ChannelIDs)
		if err != nil {
			return nil, fmt.Errorf("序列化告警通道失败: %w", err)
		}
		channelIDs = string(raw)
	}

	rule := &model.AlertRule{
		Name:              req.Name,
		TriggerType:       triggerType,
		Level:             level,
		TargetType:        req.TargetType,
		TargetID:          req.TargetID,
		Metric:            req.Metric,
		Operator:          req.Operator,
		Threshold:         threshold,
		DurationSec:       req.DurationSec,
		BaselineMethod:    baselineMethod,
		BaselineWindowSec: baselineWindow,
		Sensitivity:       sensitivity,
		MinDelta:          req.MinDelta,
		Direction:         direction,
		Scope:             scopeForRule(req.Scope, req.TargetType),
		Keyword:           req.Keyword,
		EventMatch:        req.EventMatch,
		ChannelIDs:        channelIDs,
		DedupWindowSec:    req.DedupWindowSec,
		SilenceStart:      req.SilenceStart,
		SilenceEnd:        req.SilenceEnd,
		NotifyRecover:     notifyRecover,
		NotifyType:        req.NotifyType,
		NotifyTarget:      req.NotifyTarget,
		Enabled:           true,
	}
	if err := s.db.Create(rule).Error; err != nil {
		return nil, fmt.Errorf("创建告警规则失败: %w", err)
	}
	return rule, nil
}

// ListRules 返回告警规则列表。
func (s *AlertService) ListRules() ([]model.AlertRule, error) {
	var rules []model.AlertRule
	if err := s.db.Order("id DESC").Find(&rules).Error; err != nil {
		return nil, err
	}
	for i := range rules {
		rules[i].NotifyTarget = ""
	}
	return rules, nil
}

// validateLegacyWebhook 收紧兼容直发通道：URL 常含 token，只允许环境变量引用。
func validateLegacyWebhook(notifyType, notifyTarget string) error {
	if notifyType == "" && notifyTarget == "" {
		return nil
	}
	if notifyType != model.ChannelTypeWebhook || !envRefPattern.MatchString(notifyTarget) {
		return errors.New("webhook 目标必须以 ${ENV_VAR} 形式引用环境变量")
	}
	return nil
}

// UpdateRuleRequest 更新告警规则的可变字段（指针=可选更新）。
type UpdateRuleRequest struct {
	Enabled        *bool    `json:"enabled"`
	Threshold      *float64 `json:"threshold"`
	Level          *string  `json:"level"`
	ChannelIDs     *[]uint  `json:"channelIds"`
	DedupWindowSec *int     `json:"dedupWindowSec"`
	SilenceStart   *string  `json:"silenceStart"`
	SilenceEnd     *string  `json:"silenceEnd"`
	NotifyRecover  *bool    `json:"notifyRecover"`
	Keyword        *string  `json:"keyword"`
	EventMatch     *string  `json:"eventMatch"`

	// 动态基线 / 饱和度可调字段。
	BaselineMethod    *string  `json:"baselineMethod"`
	BaselineWindowSec *int     `json:"baselineWindowSec"`
	Sensitivity       *float64 `json:"sensitivity"`
	MinDelta          *float64 `json:"minDelta"`
	Direction         *string  `json:"direction"`
	Scope             *string  `json:"scope"`
}

// UpdateRule 更新告警规则。
func (s *AlertService) UpdateRule(id uint, req UpdateRuleRequest) (*model.AlertRule, error) {
	var current model.AlertRule
	if err := s.db.First(&current, id).Error; err != nil {
		return nil, ErrAlertRuleNotFound
	}

	level := current.Level
	if level == "" {
		level = model.AlertLevelWarn
	}
	if req.Level != nil {
		level = *req.Level
	}
	if !validLevels[level] {
		return nil, fmt.Errorf("非法告警级别: %s", level)
	}

	dedup := current.DedupWindowSec
	if req.DedupWindowSec != nil {
		dedup = *req.DedupWindowSec
	}
	keyword := current.Keyword
	if req.Keyword != nil {
		keyword = *req.Keyword
	}
	eventMatch := current.EventMatch
	if req.EventMatch != nil {
		eventMatch = *req.EventMatch
	}
	silenceStart := current.SilenceStart
	if req.SilenceStart != nil {
		silenceStart = *req.SilenceStart
	}
	silenceEnd := current.SilenceEnd
	if req.SilenceEnd != nil {
		silenceEnd = *req.SilenceEnd
	}
	if err := validateRuleFields(ruleTriggerType(&current), current.TargetType, keyword, eventMatch, silenceStart, silenceEnd, current.DurationSec, dedup); err != nil {
		return nil, err
	}
	// 饱和度阈值必须合法（缺省 0 会恒真）；baseline 忽略阈值。
	triggerType := ruleTriggerType(&current)
	effectiveThreshold := current.Threshold
	if req.Threshold != nil {
		effectiveThreshold = *req.Threshold
	}
	if err := validateSaturationThreshold(triggerType, effectiveThreshold); err != nil {
		return nil, err
	}
	// 合并并校验基线/饱和度字段。
	baselineMethod := current.BaselineMethod
	if req.BaselineMethod != nil {
		baselineMethod = *req.BaselineMethod
	}
	direction := current.Direction
	if req.Direction != nil {
		direction = *req.Direction
	}
	scope := current.Scope
	if req.Scope != nil {
		scope = *req.Scope
	}
	if err := validateBaselineFields(ruleTriggerType(&current), baselineMethod, direction, scope); err != nil {
		return nil, err
	}
	if req.ChannelIDs != nil {
		if err := s.validateChannelIDs(*req.ChannelIDs); err != nil {
			return nil, err
		}
	}

	updates := map[string]interface{}{}
	if req.Enabled != nil {
		updates["enabled"] = *req.Enabled
	}
	if req.Threshold != nil && triggerType != model.AlertTriggerBaseline {
		updates["threshold"] = *req.Threshold
	}
	if req.Level != nil {
		updates["level"] = *req.Level
	}
	if req.ChannelIDs != nil {
		raw, err := json.Marshal(*req.ChannelIDs)
		if err != nil {
			return nil, fmt.Errorf("序列化告警通道失败: %w", err)
		}
		updates["channel_ids"] = string(raw)
	}
	if req.DedupWindowSec != nil {
		updates["dedup_window_sec"] = *req.DedupWindowSec
	}
	if req.SilenceStart != nil {
		updates["silence_start"] = *req.SilenceStart
	}
	if req.SilenceEnd != nil {
		updates["silence_end"] = *req.SilenceEnd
	}
	if req.NotifyRecover != nil {
		updates["notify_recover"] = *req.NotifyRecover
	}
	if req.Keyword != nil {
		updates["keyword"] = *req.Keyword
	}
	if req.EventMatch != nil {
		updates["event_match"] = *req.EventMatch
	}
	// 扩展字段。
	if req.BaselineMethod != nil {
		updates["baseline_method"] = *req.BaselineMethod
	}
	if req.BaselineWindowSec != nil {
		updates["baseline_window_sec"] = *req.BaselineWindowSec
	}
	if req.Sensitivity != nil {
		updates["sensitivity"] = *req.Sensitivity
	}
	if req.MinDelta != nil {
		updates["min_delta"] = *req.MinDelta
	}
	if req.Direction != nil {
		updates["direction"] = *req.Direction
	}
	if req.Scope != nil {
		updates["scope"] = *req.Scope
	}
	if len(updates) > 0 {
		if err := s.db.Model(&current).Updates(updates).Error; err != nil {
			return nil, err
		}
	}
	var rule model.AlertRule
	if err := s.db.First(&rule, id).Error; err != nil {
		return nil, ErrAlertRuleNotFound
	}
	return &rule, nil
}

// DeleteRule 删除告警规则。
func (s *AlertService) DeleteRule(id uint) error {
	return s.db.Delete(&model.AlertRule{}, id).Error
}

// EventFilter 告警事件列表筛选条件（：关键字 / 时间范围 / 分页）。
type EventFilter struct {
	Access       *UserAccess
	Viewer       uint
	RuleID       *uint
	Resolved     *bool
	Acknowledged *bool
	Level        string
	TriggerType  string
	Keyword      string     // 模糊匹配 message
	From         *time.Time // fired_at 下界（含）
	To           *time.Time // fired_at 上界（含）
	Page         int        // 页码，从 1 起
	PageSize     int        // 每页条数，<=0 取默认 50
}

// AlertEventView 告警事件列表项：在 model.AlertEvent 之上补一个实例名（仅当规则维度是实例）。
//
// 【为什么要判定 rule.TargetType】事件的 TargetID 是「规则目标 id」，含义随规则维度而变：
// instance 维度才是实例 id，node 维度是节点 id。不判定就会把节点 id 当成实例 id 去查名。
//
// 【可见性说明——有意为之的取舍，决策记录】本端点没有 scope 收敛，加 instanceName 会把实例名
// 交给每个能读告警事件的人。我们显式接受：改造前前端为了显示实例名直接拉**全量实例列表**
// （千级约 1MB + 30 秒兜底轮询），对调用者暴露的实例清单更完整。将来若补 scope 收敛，同步复查此处。
type AlertEventView struct {
	model.AlertEvent
	InstanceName string `json:"instanceName,omitempty"`
}

// ListEvents 返回告警事件分页列表（多维筛选关键字/时间范围/分页）。
// 预加载规则名；为 instance 维度的事件回填实例名；返回当前页与命中总数。
func (s *AlertService) ListEvents(f EventFilter) ([]AlertEventView, int64, error) {
	page := f.Page
	if page < 1 {
		page = 1
	}
	pageSize := f.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	q := s.db.Model(&model.AlertEvent{})
	if f.Access != nil {
		q = scopedAlerts(s.db, f.Access)
	}
	if f.RuleID != nil {
		q = q.Where("rule_id = ?", *f.RuleID)
	}
	if f.Resolved != nil {
		q = q.Where("resolved = ?", *f.Resolved)
	}
	if f.Acknowledged != nil {
		q = q.Where("acknowledged = ?", *f.Acknowledged)
	}
	if f.Level != "" {
		q = q.Where("level = ?", f.Level)
	}
	if f.TriggerType != "" {
		q = q.Where("trigger_type = ?", f.TriggerType)
	}
	if f.Keyword != "" {
		q = q.Where("message LIKE ?", "%"+f.Keyword+"%")
	}
	if f.From != nil {
		q = q.Where("fired_at >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("fired_at <= ?", *f.To)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var events []model.AlertEvent
	if err := q.Preload("Rule").Order("fired_at DESC").
		Limit(pageSize).Offset((page - 1) * pageSize).Find(&events).Error; err != nil {
		return nil, 0, err
	}
	if err := s.applyAlertReads(f.Viewer, events); err != nil {
		return nil, 0, err
	}
	views := make([]AlertEventView, len(events))
	for i := range events {
		views[i] = AlertEventView{AlertEvent: events[i]}
	}

	// 一次主键 IN 查询回填实例名，避免按行查（N+1）。**必须先用 rule.TargetType 判定**：
	// 事件的 TargetID 语义随规则维度而变，node 维度的值不是实例 id。
	ids := make([]uint, 0, len(events))
	seen := make(map[uint]struct{}, len(events))
	for i := range events {
		if events[i].Rule.TargetType != "instance" || events[i].TargetID == 0 {
			continue
		}
		if _, ok := seen[events[i].TargetID]; ok {
			continue
		}
		seen[events[i].TargetID] = struct{}{}
		ids = append(ids, events[i].TargetID)
	}
	if len(ids) > 0 {
		// 实例是软删除：已删实例查不到名字 → 留空，由前端回退显示 #id。
		// 刻意不用 Unscoped()，那会把已删实例的存在也暴露出去。
		var insts []model.Instance
		s.db.Select("id", "name").Where("id IN ?", ids).Find(&insts)
		nameByID := make(map[uint]string, len(insts))
		for _, in := range insts {
			nameByID[in.ID] = in.Name
		}
		for i := range views {
			if views[i].Rule.TargetType == "instance" {
				views[i].InstanceName = nameByID[views[i].TargetID]
			}
		}
	}

	return views, total, nil
}

// alertLevelRank 级别严重度排序权重：critical 在前，便于「那一刻仍在燃烧」的列表
// 把最该先看的排前面（与告警中心的视觉约定一致）。
func alertLevelRank(level string) int {
	switch level {
	case model.AlertLevelCritical:
		return 0
	case model.AlertLevelWarn:
		return 1
	default: // info 及未知级别排最后
		return 2
	}
}

// ListBurningAlertsAt 返回「at 时刻仍在燃烧」的告警事件：
// `fired_at <= at AND (resolved = false OR resolved_at > at)`。
//
// 与 ListEvents 的语义差别：后者回答「现在哪些还没恢复」（运维当前视角），
// 本函数回答「历史那一刻哪些正在烧」（趋势图点击回溯视角）。
// 恢复是原地 update（resolved=true, resolved_at=now），所以「当时仍在烧」必须
// 靠 resolved_at 与 at 的比较还原，不能只看 resolved 标志——那会把「当时烧着、
// 后来才恢复」的事件漏掉，而它们恰恰是定位问题时最该看到的。
//
// 排序：严重度（critical 在前）优先，同级按 fired_at 倒序（最新触发的在前）。
// 实例名回填沿用 ListEvents 的同一模式（rule.TargetType=instance 时按 TargetID 批量查名）。
func (s *AlertService) ListBurningAlertsAt(at time.Time) ([]AlertEventView, error) {
	at = at.UTC()
	query := s.db.Model(&model.AlertEvent{}).Preload("Rule")
	sqlite := s.db.Dialector.Name() == "sqlite"
	if sqlite {
		// SQLite 存的是带偏移的本地时间文本，日期与 UTC 最多相差一天。先用日期前缀
		// 保留 fired_at 索引范围，排除早已恢复的记录，再按绝对秒筛选，避免整批加载历史事件。
		if upper := at.AddDate(0, 0, 2); upper.Year() <= 9999 {
			query = query.Where("fired_at < ?", upper.Format(time.DateOnly))
		}
		// 日期函数对小数秒可能进位，且无法识别驱动可读的旧式 Go 时间文本。
		// 粗筛两侧各留一秒，解析失败的候选也交给 Go 精确比较。
		query = query.Where("resolved = ? OR resolved_at >= ?", false, at.AddDate(0, 0, -1).Format(time.DateOnly)).
			Where("COALESCE(unixepoch(fired_at) <= ?, 1)", at.Unix()+1).
			Where("resolved = ? OR COALESCE(unixepoch(resolved_at) >= ?, 1)", false, at.Unix()-1)
	} else {
		query = query.Where("fired_at <= ? AND (resolved = ? OR resolved_at > ?)", at, false, at).
			Order("fired_at DESC")
	}
	var events []model.AlertEvent
	if err := query.Find(&events).Error; err != nil {
		return nil, err
	}

	views := make([]AlertEventView, 0, len(events))
	for i := range events {
		e := &events[i]
		if sqlite && (e.FiredAt.After(at) || e.Resolved && (e.ResolvedAt == nil || !e.ResolvedAt.After(at))) {
			continue
		}
		views = append(views, AlertEventView{AlertEvent: *e})
	}

	// SQLite 混合偏移下的文本顺序不代表触发先后，同级按真实时间倒序。其他库保留查询顺序。
	sort.SliceStable(views, func(i, j int) bool {
		a, b := &views[i], &views[j]
		if x, y := alertLevelRank(a.Level), alertLevelRank(b.Level); x != y {
			return x < y
		}
		return sqlite && a.FiredAt.After(b.FiredAt)
	})

	// 实例名回填：与 ListEvents 同构（一次 IN 查询消 N+1；已删实例留空由前端回退 #id）。
	ids := make([]uint, 0, len(views))
	seen := make(map[uint]struct{}, len(views))
	for i := range views {
		if views[i].Rule.TargetType != "instance" || views[i].TargetID == 0 {
			continue
		}
		if _, ok := seen[views[i].TargetID]; ok {
			continue
		}
		seen[views[i].TargetID] = struct{}{}
		ids = append(ids, views[i].TargetID)
	}
	if len(ids) > 0 {
		var insts []model.Instance
		s.db.Select("id", "name").Where("id IN ?", ids).Find(&insts)
		nameByID := make(map[uint]string, len(insts))
		for _, in := range insts {
			nameByID[in.ID] = in.Name
		}
		for i := range views {
			if views[i].Rule.TargetType == "instance" {
				views[i].InstanceName = nameByID[views[i].TargetID]
			}
		}
	}
	return views, nil
}

// Acknowledge 确认/认领一条告警事件。记录确认人与时间，并置为已读。
func (s *AlertService) Acknowledge(eventID uint, userID uint, access ...*UserAccess) (*model.AlertEvent, error) {
	now := time.Now()
	result := scopedAlerts(s.db, access...).Where("id = ?", eventID).Updates(map[string]interface{}{
		"acknowledged":    true,
		"acknowledged_by": userID,
		"acknowledged_at": now,
	})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrAlertEventNotFound
	}
	var event model.AlertEvent
	if err := s.db.Preload("Rule").First(&event, eventID).Error; err != nil {
		return nil, ErrAlertEventNotFound
	}
	event.Read = true
	return &event, nil
}

// MarkRead 标记一条或全部告警事件为已读（站内已读）。eventID 为 0 时标记全部未读。
func (s *AlertService) MarkRead(eventID uint) error {
	q := s.db.Model(&model.AlertEvent{}).Where("read = ?", false)
	if eventID != 0 {
		q = q.Where("id = ?", eventID)
	}
	return q.Update("read", true).Error
}

// UnreadCount 返回未读告警数（站内角标）。
func (s *AlertService) UnreadCount() (int64, error) {
	var n int64
	err := s.db.Model(&model.AlertEvent{}).Where("read = ?", false).Count(&n).Error
	return n, err
}
