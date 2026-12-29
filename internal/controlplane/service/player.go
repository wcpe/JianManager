package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 玩家管理相关错误。
var (
	ErrNoReachableBackend  = errors.New("没有可达的后端子服")
	ErrInvalidBanScope     = errors.New("不支持的封禁范围")
	ErrBanNotFound         = errors.New("封禁记录不存在")
	ErrPlayerActionPending = errors.New("该玩家已有封禁或解封操作正在执行")
)

// 探针治理指令 action（与探针侧 BridgePlayerGovernor 约定一致）。
const (
	pluginActionKick            = "kick"
	pluginActionBan             = "ban"
	pluginActionUnban           = "unban"
	pluginActionWhitelistAdd    = "whitelist_add"
	pluginActionWhitelistRemove = "whitelist_remove"
	pluginActionList            = "list"           // 在线玩家列表
	pluginActionWhitelistList   = "whitelist_list" // 白名单列表
)

// pluginExecTimeout 单次治理指令的 gRPC 调用超时（含 Worker 等探针回执的时间）。
// 须大于 Worker 侧 pluginCommandTimeout(5s)，留出网络与排队余量。
const pluginExecTimeout = 8 * time.Second

// PlayerService 玩家管理服务（治理能力迁移到探针）。
//
// 在线玩家、踢/封/解封、白名单均经各后端子服的 ServerProbe 探针实现（退役 RCON）：
// CP 经 Worker 的 SendPluginCommand(wait=true) 下发治理指令，探针执行平台 API 后同步回执。
// BC 跨服感知通过聚合「群组内各后端探针的 list」并标注玩家所在子服实现；封禁记录入库留档
// （model.BanRecord）。实时在线列表另由 PlayerEventService 的事件名册提供。
type PlayerService struct {
	db                 *gorm.DB
	pool               *cpgrpc.ClientPool
	business           *BusinessService
	instances          *InstanceService
	pendingBans        sync.Map // 仅登记待完成的玩家，跨节点派发期间不持锁。
	rosterCapabilities sync.Map // 实例 UUID → *rosterCapabilityEntry
}

// NewPlayerService 创建玩家管理服务。
// business 可选。未注入时保留旧的插件治理通道，便于离线单测与旧节点平滑升级。
func NewPlayerService(db *gorm.DB, pool *cpgrpc.ClientPool, business ...*BusinessService) *PlayerService {
	var biz *BusinessService
	if len(business) > 0 {
		biz = business[0]
	}
	return &PlayerService{db: db, pool: pool, business: biz}
}

// SetInstanceService 注入实时指标服务，用于在 Folia 不开放玩家名册动作时
// 仍以探针指标判断连接状态，避免把“能力不适用”误报成“探针不可达”。
func (s *PlayerService) SetInstanceService(instances *InstanceService) { s.instances = instances }

// OnlinePlayer 一个在线玩家及其所在子服（跨服感知）。
type OnlinePlayer struct {
	Name         string `json:"name"`
	InstanceID   uint   `json:"instanceId"`
	InstanceName string `json:"instanceName"`
}

// BackendStatus 将后端可达性、可用的在线总人数和名单完整性分开报告。
type BackendStatus struct {
	InstanceID       uint   `json:"instanceId"`
	InstanceName     string `json:"instanceName"`
	Available        bool   `json:"available"`
	Error            string `json:"error,omitempty"`
	OnlineCount      *int32 `json:"onlineCount,omitempty"`
	RosterIncomplete bool   `json:"rosterIncomplete,omitempty"`
}

// OnlinePlayersResult 在线玩家聚合结果。
type OnlinePlayersResult struct {
	Players  []OnlinePlayer  `json:"players"`
	Backends []BackendStatus `json:"backends"`
}

// PlayerActionResult 踢/封/解封在多后端上的执行汇总。
type PlayerActionResult struct {
	Player          string             `json:"player"`
	Action          string             `json:"action"`
	Total           int                `json:"total"`
	Succeeded       int                `json:"succeeded"`
	Failed          int                `json:"failed"`
	Results         []PlayerActionItem `json:"results"`
	ScopeIncomplete bool               `json:"scopeIncomplete,omitempty"` // 解封范围中仍有未触达的后端
	UnknownTargets  bool               `json:"unknownTargets,omitempty"`  // 缺少可核对的封禁目标
	AlreadyUnbanned bool               `json:"alreadyUnbanned,omitempty"` // 同一记录已解除，不重复派发
	RecheckRequired bool               `json:"recheckRequired,omitempty"` // 部分目标需重新核对，只提示跳过，不返回其他记录
}

// PlayerActionItem 单后端上的动作结果。
type PlayerActionItem struct {
	InstanceID     uint   `json:"instanceId"`
	InstanceName   string `json:"instanceName"`
	OK             bool   `json:"ok"`
	OutcomeUnknown bool   `json:"outcomeUnknown,omitempty"`
	Output         string `json:"output,omitempty"`
	Error          string `json:"error,omitempty"`
}

// PlayerActionScope 踢/封/解封的作用范围。
// 三者互斥，按 InstanceID > NetworkID > 全部（scopeIDs）优先级解析目标后端集合。
type PlayerActionScope struct {
	// RecordUUID 绑定台账操作。Native 显式执行原生解封，不能与记录号混用。
	RecordUUID string
	Native     bool
	// InstanceID 仅作用于单个后端子服。
	InstanceID uint
	// NetworkID 作用于一个群组内的全部后端子服。
	NetworkID uint
	// Reason 封禁原因（仅 ban 使用）。
	Reason string
}

// OnlinePlayers 聚合 scopeIDs 限定的全部后端子服的在线玩家（BC 跨服感知）。
// scopeIDs 为 nil 表示不收敛（平台管理员，全部后端）；非 nil 时仅统计交集内的实例。
func (s *PlayerService) OnlinePlayers(scopeIDs []uint, scoped bool) (*OnlinePlayersResult, error) {
	backends, err := s.reachableBackends(scopeIDs, scoped)
	if err != nil {
		return nil, err
	}

	result := &OnlinePlayersResult{Players: []OnlinePlayer{}, Backends: []BackendStatus{}}
	for _, b := range backends {
		// ServerProbe 当前以 JBIS serverops.players 作为在线名册真源。
		// 旧的 root list action 在新探针上只保留兼容壳，会返回「未实现治理执行」，
		// 这会把已连入的探针误报成不可达。业务桥成功时优先使用它，旧节点再回退 root action。
		if names, backend := s.serverOpsPlayers(&b); backend != nil {
			result.Backends = append(result.Backends, *backend)
			for _, name := range names {
				result.Players = append(result.Players, OnlinePlayer{Name: name, InstanceID: b.ID, InstanceName: b.Name})
			}
			continue
		}
		out, available, execErr, _ := s.execPluginCommand(&b, pluginActionList, "", nil)
		st := BackendStatus{InstanceID: b.ID, InstanceName: b.Name, Available: available}
		if !available {
			st.Error = execErr
			result.Backends = append(result.Backends, st)
			continue
		}
		result.Backends = append(result.Backends, st)
		for _, name := range parsePlayerList(out) {
			result.Players = append(result.Players, OnlinePlayer{
				Name:         name,
				InstanceID:   b.ID,
				InstanceName: b.Name,
			})
		}
	}

	sort.Slice(result.Players, func(i, j int) bool {
		if result.Players[i].Name == result.Players[j].Name {
			return result.Players[i].InstanceName < result.Players[j].InstanceName
		}
		return strings.ToLower(result.Players[i].Name) < strings.ToLower(result.Players[j].Name)
	})
	return result, nil
}

// Kick 踢出玩家：向目标后端集合的探针下发 kick 指令。
func (s *PlayerService) Kick(player string, scope PlayerActionScope, scopeIDs []uint, scoped bool) (*PlayerActionResult, error) {
	player = strings.TrimSpace(player)
	if player == "" {
		return nil, fmt.Errorf("玩家名不能为空")
	}
	targets, err := s.resolveTargets(scope, scopeIDs, scoped)
	if err != nil {
		return nil, err
	}
	return s.fanout(player, pluginActionKick, scope.Reason, targets), nil
}

// Ban 封禁玩家：向目标后端集合的探针下发 ban 指令，并写入封禁记录。
// operatorID 用于审计与解封追溯。
func (s *PlayerService) Ban(player string, scope PlayerActionScope, operatorID uint, scopeIDs []uint, scoped bool) (*PlayerActionResult, error) {
	player = strings.TrimSpace(player)
	if player == "" {
		return nil, fmt.Errorf("玩家名不能为空")
	}
	key := strings.ToLower(player)
	if _, pending := s.pendingBans.LoadOrStore(key, struct{}{}); pending {
		return nil, ErrPlayerActionPending
	}
	defer s.pendingBans.Delete(key)
	targets, err := s.resolveTargets(scope, scopeIDs, scoped)
	if err != nil {
		return nil, err
	}
	res := s.fanout(player, pluginActionBan, scope.Reason, targets)

	// 发起封禁即留档，但只有成功回执能证明某台服实际执行了封禁。
	// fanout 按派发顺序收集结果，直接保留本次派发的 UUID，避免重新读取已变动的成员关系。
	confirmed := make([]string, 0, res.Succeeded)
	// 新记录明确写入空数组，迁移后为 NULL 的旧单服记录才使用 scope_id 恢复。
	uncertain := make([]string, 0, res.Failed)
	for i, item := range res.Results {
		if item.OK {
			confirmed = append(confirmed, targets[i].UUID)
		} else if item.OutcomeUnknown {
			uncertain = append(uncertain, targets[i].UUID)
		}
	}
	if err := s.recordBan(player, scope, operatorID, confirmed, uncertain...); err != nil {
		// 记录失败不回滚已下发的封禁命令，仅告警（命令已对在线后端生效）。
		return res, fmt.Errorf("封禁已下发但记录入库失败: %w", err)
	}
	return res, nil
}

// Unban 逐目标记录解封进度，只有整条记录的全部原目标确认解除后才关闭。
func (s *PlayerService) Unban(player string, scope PlayerActionScope, scopeIDs []uint, scoped bool) (*PlayerActionResult, error) {
	player = strings.TrimSpace(player)
	if player == "" {
		return nil, fmt.Errorf("玩家名不能为空")
	}
	if (scope.InstanceID != 0 && scope.NetworkID != 0) || (scope.Native && scope.RecordUUID != "") {
		return nil, ErrInvalidBanScope
	}
	key := strings.ToLower(player)
	if _, pending := s.pendingBans.LoadOrStore(key, struct{}{}); pending {
		return nil, ErrPlayerActionPending
	}
	defer s.pendingBans.Delete(key)
	var bans []model.BanRecord
	if !scope.Native {
		var err error
		bans, err = s.unbanRecords(player, scope, scopeIDs, scoped)
		if err != nil {
			return nil, err
		}
		if scope.RecordUUID != "" {
			ban := bans[0]
			if !ban.Active {
				return &PlayerActionResult{Player: player, Action: pluginActionUnban, AlreadyUnbanned: true, Results: []PlayerActionItem{}}, nil
			}
			switch ban.Scope {
			case model.BanScopeInstance:
				if ban.ScopeID == 0 {
					return nil, ErrInvalidBanScope
				}
				scope.InstanceID = ban.ScopeID
			case model.BanScopeNetwork:
				if ban.ScopeID == 0 {
					return nil, ErrInvalidBanScope
				}
				scope.NetworkID = ban.ScopeID
			case model.BanScopeGlobal:
			default:
				return nil, ErrInvalidBanScope
			}
		}
	}
	targets, err := s.resolveTargets(scope, scopeIDs, scoped)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, ErrNoReachableBackend
	}
	if scope.Native {
		return s.fanout(player, pluginActionUnban, "", targets), nil
	}
	plan := planUnban(bans, targets)
	if scope.RecordUUID != "" && len(plan.targets) > 0 {
		if err := s.protectNewerBans(player, bans[0].ID, &plan); err != nil {
			return nil, fmt.Errorf("核对解封目标失败: %w", err)
		}
	}
	res := s.fanout(player, pluginActionUnban, "", plan.targets)
	res.ScopeIncomplete = plan.incomplete
	res.UnknownTargets = plan.unknown
	res.RecheckRequired = plan.recheck
	if res.Succeeded > 0 {
		if err := plan.saveReceipts(s.db, res.Results); err != nil {
			return res, fmt.Errorf("解封已下发但更新记录失败: %w", err)
		}
	}
	return res, nil
}

type unbanPlan struct {
	targets    []model.Instance
	progress   []unbanProgress
	incomplete bool
	unknown    bool
	recheck    bool
}

type unbanProgress struct {
	id      uint
	done    []string
	pending []string
}

// 原生 pardon 只认玩家名，不能识别它对应哪条封禁。旧记录尚未收到解封回执时，
// 必须保护后来对同一目标生效或可能生效的封禁，已解除的目标则不再拦截。
// 仅用跨范围的结果排除待下发目标，不把其他记录的范围、数量或内容返回给调用者。
func (s *PlayerService) protectNewerBans(player string, recordID uint, plan *unbanPlan) error {
	q := s.db.Model(&model.BanRecord{}).Where("id > ? AND active = ?", recordID, true)
	// SQLite 的 lower 只支持 ASCII。自定义玩家名包含非 ASCII 时按批做 Unicode 核对。
	if !strings.ContainsFunc(player, func(r rune) bool { return r > 127 }) {
		q = q.Where("LOWER(player_name) = ?", strings.ToLower(player))
	}
	var batch []model.BanRecord
	err := q.Select("id", "player_name", "scope", "scope_id", "target_uuids", "uncertain_target_uuids", "unbanned_target_uuids").FindInBatches(&batch, 128, func(_ *gorm.DB, _ int) error {
		for _, newer := range batch {
			if !strings.EqualFold(player, newer.PlayerName) {
				continue
			}
			blocked := planUnban([]model.BanRecord{newer}, plan.targets).targets
			if len(blocked) == 0 {
				continue
			}
			skip := make(map[string]bool, len(blocked))
			for _, target := range blocked {
				skip[target.UUID] = true
			}
			plan.targets = slices.DeleteFunc(plan.targets, func(target model.Instance) bool { return skip[target.UUID] })
			plan.incomplete, plan.recheck = true, true
		}
		return nil
	}).Error
	return err
}

// saveReceipts 只更新派发前选定的记录。保存进度时不重新查询当前群组，也不跨远程调用持有事务。
func (plan unbanPlan) saveReceipts(db *gorm.DB, results []PlayerActionItem) error {
	succeeded := make(map[string]bool)
	for i, item := range results {
		if item.OK {
			succeeded[plan.targets[i].UUID] = true
		}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, progress := range plan.progress {
			done := progress.done
			for _, id := range progress.pending {
				if succeeded[id] {
					done = append(done, id)
				}
			}
			if len(done) == len(progress.done) {
				continue
			}
			record := model.BanRecord{UnbannedTargetUUIDs: done, Active: true}
			if len(done) == len(progress.done)+len(progress.pending) {
				now := time.Now()
				record.Active = false
				record.UnbannedAt = &now
			}
			if err := tx.Model(&model.BanRecord{}).Where("id = ? AND active = ?", progress.id, true).
				Select("unbanned_target_uuids", "active", "unbanned_at").Updates(&record).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// unbanRecords 对已解除记录也执行玩家名、范围、可见性核对，避免通过重试查询不可见记录。
func (s *PlayerService) unbanRecords(player string, scope PlayerActionScope, scopeIDs []uint, scoped bool) ([]model.BanRecord, error) {
	q := s.db.Model(&model.BanRecord{}).Where("player_name = ?", player)
	if scoped {
		q = s.scopeBanQuery(q, scopeIDs)
	}
	if scope.RecordUUID != "" {
		q = q.Where("uuid = ?", scope.RecordUUID)
	} else {
		// 保留服务层按范围处理现有台账，空集不再隐式回退到原生指令。
		q = q.Where("active = ?", true)
	}
	switch {
	case scope.InstanceID > 0:
		q = q.Where("scope = ? AND scope_id = ?", model.BanScopeInstance, scope.InstanceID)
	case scope.NetworkID > 0:
		q = q.Where("scope = ? AND scope_id = ?", model.BanScopeNetwork, scope.NetworkID)
	}
	var bans []model.BanRecord
	if err := q.Select("id", "scope", "scope_id", "active", "target_uuids", "uncertain_target_uuids", "unbanned_target_uuids").Find(&bans).Error; err != nil {
		return nil, fmt.Errorf("查询解封范围失败: %w", err)
	}
	if len(bans) == 0 {
		return nil, ErrBanNotFound
	}
	return bans, nil
}

// planUnban 只向原成功或结果未知的目标与当前可操作实例的交集派发。
func planUnban(bans []model.BanRecord, targets []model.Instance) unbanPlan {
	byID := make(map[uint]string, len(targets))
	available := make(map[string]bool, len(targets))
	for _, target := range targets {
		byID[target.ID] = target.UUID
		available[target.UUID] = true
	}
	var plan unbanPlan
	selected := make(map[string]bool)
	for _, ban := range bans {
		original := append(ban.TargetUUIDs, ban.UncertainTargetUUIDs...)
		if ban.UncertainTargetUUIDs == nil && len(original) == 0 && ban.Scope == model.BanScopeInstance {
			// 旧单服可能没有快照或仅保存空数组。旧群组和全局记录无法从现状推断原名单。
			original = []string{byID[ban.ScopeID]}
		}
		if len(original) == 0 {
			plan.incomplete, plan.unknown = true, true
			continue
		}
		done := make(map[string]bool, len(ban.UnbannedTargetUUIDs))
		for _, id := range ban.UnbannedTargetUUIDs {
			done[id] = true
		}
		progress := unbanProgress{id: ban.ID, done: ban.UnbannedTargetUUIDs}
		for _, id := range original {
			if done[id] {
				continue
			}
			progress.pending = append(progress.pending, id)
			if id == "" || !available[id] {
				plan.incomplete = true
				continue
			}
			selected[id] = true
		}
		plan.progress = append(plan.progress, progress)
	}
	for _, target := range targets {
		if selected[target.UUID] {
			plan.targets = append(plan.targets, target)
		}
	}
	return plan
}

// WhitelistResult 白名单查询结果。
type WhitelistResult struct {
	UnresolvedCount int      `json:"unresolvedCount,omitempty"`
	ReadOnly        bool     `json:"readOnly,omitempty"`
	InstanceID      uint     `json:"instanceId"`
	Available       bool     `json:"available"`
	Players         []string `json:"players"`
	Error           string   `json:"error,omitempty"`
}

// Whitelist 查询单个后端子服的白名单（探针 whitelist_list）。
func (s *PlayerService) Whitelist(instanceID uint) (*WhitelistResult, error) {
	b, err := s.backendByID(instanceID)
	if err != nil {
		return nil, err
	}
	if result := s.serverOpsWhitelist(b); result != nil {
		return result, nil
	}
	out, available, execErr, _ := s.execPluginCommand(b, pluginActionWhitelistList, "", nil)
	res := &WhitelistResult{InstanceID: instanceID, Available: available, Players: []string{}}
	if !available {
		res.Error = execErr
		return res, nil
	}
	res.Players = parseWhitelist(out)
	return res, nil
}

// serverOpsPlayers 只在业务桥未提供结果时返回空状态，交由旧通道回退。
func (s *PlayerService) serverOpsPlayers(inst *model.Instance) ([]string, *BackendStatus) {
	names, status, fallback := s.queryPlayers(inst)
	if fallback != "" {
		return s.playersFromMetrics(inst, fallback)
	}
	return names, status
}

// queryPlayers 只读本次 serverops.players 的结果。仅在线列表可按原因降级到指标，
// 事件名册不能用旧指标或没有姓名的零人数快照覆盖已收到的增量。
func (s *PlayerService) queryPlayers(inst *model.Instance) ([]string, *BackendStatus, string) {
	if s.business == nil {
		return nil, nil, ""
	}
	if s.rosterCapabilitiesFor(inst).playersMissing {
		return nil, nil, "探针未提供在线名单且实时指标不可用"
	}
	res, err := s.business.Dispatch(inst.ID, "serverops", "players", "{}")
	if err != nil || res == nil {
		return nil, nil, ""
	}
	if !res.Available {
		if !strings.Contains(strings.ToUpper(res.Error), "UNSUPPORTED") {
			return nil, nil, ""
		}
		return nil, nil, res.Error
	}
	backend := &BackendStatus{InstanceID: inst.ID, InstanceName: inst.Name}
	players, total, err := parseServerOpsPlayers(res.Output)
	if err != nil {
		backend.Error = "业务回执无法解析"
		return nil, backend, ""
	}
	backend.Available = true
	backend.OnlineCount = total
	backend.RosterIncomplete = total != nil && int(*total) != len(players)
	return players, backend, ""
}

func (s *PlayerService) playersFromMetrics(inst *model.Instance, unavailable string) ([]string, *BackendStatus) {
	backend := &BackendStatus{InstanceID: inst.ID, InstanceName: inst.Name, Error: unavailable}
	if s.instances == nil {
		return nil, backend
	}
	metrics, err := s.instances.GetMetrics(inst.ID)
	if err != nil || metrics == nil || !metrics.ProbeAvailable {
		return nil, backend
	}
	// 指标中的姓名可能只是抽样，不能用样本数替代在线总数。只有显式报告的零才表示无人在线。
	backend.Available = true
	backend.Error = ""
	if metrics.PlayersAvailable && metrics.OnlinePlayers >= 0 {
		backend.OnlineCount = &metrics.OnlinePlayers
	}
	var names []string
	if metrics.PlayerNamesAvailable {
		names = metrics.PlayerNames
	}
	knownEmpty := backend.OnlineCount != nil && *backend.OnlineCount == 0 && len(names) == 0
	backend.RosterIncomplete = !knownEmpty && (!metrics.PlayersAvailable || !metrics.PlayerNamesAvailable || metrics.PlayerNamesPartial ||
		(backend.OnlineCount != nil && int(*backend.OnlineCount) != len(names)))
	if backend.RosterIncomplete {
		backend.Error = "探针在线，玩家名单不完整"
	}
	return names, backend
}

// serverOpsWhitelist 读取当前探针提供的 serverops.whitelist。业务桥不可用时
// 交给旧的 whitelist_list action 回退，兼容尚未升级的探针。
func (s *PlayerService) serverOpsWhitelist(inst *model.Instance) *WhitelistResult {
	if s.business == nil {
		return nil
	}
	result := &WhitelistResult{InstanceID: inst.ID, Players: []string{}}
	caps := s.rosterCapabilitiesFor(inst)
	if caps.whitelistMissing {
		result.Error = "UNSUPPORTED: 当前探针未提供白名单查询能力"
		return result
	}
	res, err := s.business.Dispatch(inst.ID, "serverops", "whitelist", "{}")
	if err != nil || res == nil {
		return nil
	}
	if !res.Available {
		if !caps.whitelistDeclared && !strings.Contains(strings.ToUpper(res.Error), "UNSUPPORTED") {
			return nil
		}
		result.Error = fallbackMsg(res.Error)
		return result
	}
	players, readOnly, unresolved, err := parseServerOpsWhitelist(res.Output)
	if err != nil {
		result.Error = "业务回执无法解析"
		return result
	}
	result.Available = true
	result.Players = players
	result.ReadOnly = readOnly
	result.UnresolvedCount = unresolved
	return result
}

var ErrWhitelistReadOnly = errors.New("当前探针的白名单仅支持读取")

// WhitelistAction 对单个后端子服的白名单增/删（探针 whitelist_add|whitelist_remove）。
func (s *PlayerService) WhitelistAction(instanceID uint, action, player string) (*PlayerActionItem, error) {
	var pluginAction string
	switch action {
	case "add":
		pluginAction = pluginActionWhitelistAdd
	case "remove":
		pluginAction = pluginActionWhitelistRemove
	default:
		return nil, fmt.Errorf("不支持的白名单操作: %s", action)
	}
	player = strings.TrimSpace(player)
	if player == "" {
		return nil, fmt.Errorf("玩家名不能为空")
	}
	b, err := s.backendByID(instanceID)
	if err != nil {
		return nil, err
	}
	// 旧页面可能还保留了写按钮。下发前重新核对治理能力，旧探针未提供此接口时仍走原指令。
	if current := s.serverOpsWhitelist(b); current != nil {
		if current.ReadOnly {
			return nil, ErrWhitelistReadOnly
		}
		if !current.Available {
			return &PlayerActionItem{InstanceID: b.ID, InstanceName: b.Name, Error: current.Error}, nil
		}
	}
	out, available, execErr, _ := s.execPluginCommand(b, pluginAction, player, nil)
	item := &PlayerActionItem{InstanceID: b.ID, InstanceName: b.Name, OK: available, Output: out}
	if !available {
		item.Error = execErr
	}
	return item, nil
}

// BanFilter 封禁记录查询过滤。
//
// ScopeIDs/Scoped 是「调用者可见实例集合」，用于把台账收敛到调用者有权限的范围：
// global 记录人人可见（它的作用对象本来就是全体可达后端），instance 记录只对可见实例可见，
// network 记录先展开为其成员实例再与可见集合求交。
type BanFilter struct {
	PlayerName *string
	ActiveOnly bool
	Limit      int
	// ScopeIDs 调用者可访问的实例 ID 集合；Scoped=false（平台管理员）时不收敛。
	ScopeIDs []uint
	Scoped   bool
}

// ListBans 查询封禁记录（可查询验收）。
//
// 可见性口径与 Unban 的台账更新保持一致：调用者看不到的实例上的封禁，不得通过列表泄露。
func (s *PlayerService) ListBans(filter BanFilter) ([]model.BanRecord, error) {
	var bans []model.BanRecord
	q := s.db.Model(&model.BanRecord{}).Preload("Operator")
	if filter.PlayerName != nil && *filter.PlayerName != "" {
		q = q.Where("player_name LIKE ?", "%"+*filter.PlayerName+"%")
	}
	if filter.ActiveOnly {
		q = q.Where("active = ?", true)
	}
	if filter.Scoped {
		q = s.scopeBanQuery(q, filter.ScopeIDs)
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if err := q.Order("created_at DESC").Limit(limit).Find(&bans).Error; err != nil {
		return nil, fmt.Errorf("查询封禁记录失败: %w", err)
	}
	return bans, nil
}

// scopeBanQuery 把封禁台账收敛到可见实例范围。
//
// 三种 scope 的可见判据：
//   - global：本身不指向具体实例，对任何能看见台账的人可见；
//   - instance：ScopeID 必须在可见实例集合内；
//   - network：群组可见性按「至少包含一个可见实例」判——组内一个实例都看不到时，
//     这条记录对调用者不可观测，也就不应列出。
func (s *PlayerService) scopeBanQuery(q *gorm.DB, scopeIDs []uint) *gorm.DB {
	if len(scopeIDs) == 0 {
		return q.Where("scope = ?", model.BanScopeGlobal)
	}
	// 归属查询失败时让整次核对失败，避免误判为无记录并派发到整个范围。
	networks := s.db.Model(&model.NetworkMember{}).Select("network_id").Where("instance_id IN ?", scopeIDs)
	return q.Where("(scope = ? OR (scope = ? AND scope_id IN ?) OR (scope = ? AND scope_id IN (?)))",
		model.BanScopeGlobal, model.BanScopeInstance, scopeIDs, model.BanScopeNetwork, networks)
}

// recordBan 按范围写入封禁记录。
func (s *PlayerService) recordBan(player string, scope PlayerActionScope, operatorID uint, targets []string, uncertain ...string) error {
	rec := &model.BanRecord{
		PlayerName:           player,
		TargetUUIDs:          targets,
		UncertainTargetUUIDs: uncertain,
		Reason:               strings.TrimSpace(scope.Reason),
		OperatorID:           operatorID,
		Active:               true,
	}
	switch {
	case scope.InstanceID > 0:
		rec.Scope = model.BanScopeInstance
		rec.ScopeID = scope.InstanceID
	case scope.NetworkID > 0:
		rec.Scope = model.BanScopeNetwork
		rec.ScopeID = scope.NetworkID
	default:
		rec.Scope = model.BanScopeGlobal
	}
	if err := s.db.Create(rec).Error; err != nil {
		return fmt.Errorf("写入封禁记录失败: %w", err)
	}
	return nil
}

// resolveTargets 按 scope 解析目标后端集合，并与权限可见集合求交。
func (s *PlayerService) resolveTargets(scope PlayerActionScope, scopeIDs []uint, scoped bool) ([]model.Instance, error) {
	switch {
	case scope.InstanceID > 0:
		b, err := s.backendByID(scope.InstanceID)
		if err != nil {
			return nil, err
		}
		if scoped && !containsUint(scopeIDs, b.ID) {
			return nil, ErrNoReachableBackend
		}
		return []model.Instance{*b}, nil
	case scope.NetworkID > 0:
		return s.networkBackends(scope.NetworkID, scopeIDs, scoped)
	default:
		return s.reachableBackends(scopeIDs, scoped)
	}
}

// reachableBackends 返回全部 role=backend 且运行中的实例，按权限集合收敛。
// 仅运行中的实例 RCON 才监听；非运行的直接排除，避免无谓连接超时。
func (s *PlayerService) reachableBackends(scopeIDs []uint, scoped bool) ([]model.Instance, error) {
	q := s.db.Model(&model.Instance{}).
		Where("role = ? AND status = ?", model.InstanceRoleBackend, model.InstanceStatusRunning)
	if scoped {
		if len(scopeIDs) == 0 {
			return []model.Instance{}, nil
		}
		q = q.Where("id IN ?", scopeIDs)
	}
	var insts []model.Instance
	if err := q.Order("name asc").Find(&insts).Error; err != nil {
		return nil, fmt.Errorf("查询后端子服失败: %w", err)
	}
	return insts, nil
}

// networkBackends 返回一个群组内 role=backend 且运行中的实例，按权限集合收敛。
func (s *PlayerService) networkBackends(networkID uint, scopeIDs []uint, scoped bool) ([]model.Instance, error) {
	var memberIDs []uint
	if err := s.db.Model(&model.NetworkMember{}).
		Where("network_id = ?", networkID).
		Pluck("instance_id", &memberIDs).Error; err != nil {
		return nil, fmt.Errorf("查询群组成员失败: %w", err)
	}
	if len(memberIDs) == 0 {
		return []model.Instance{}, nil
	}
	q := s.db.Model(&model.Instance{}).
		Where("role = ? AND status = ? AND id IN ?", model.InstanceRoleBackend, model.InstanceStatusRunning, memberIDs)
	if scoped {
		if len(scopeIDs) == 0 {
			return []model.Instance{}, nil
		}
		q = q.Where("id IN ?", scopeIDs)
	}
	var insts []model.Instance
	if err := q.Order("name asc").Find(&insts).Error; err != nil {
		return nil, fmt.Errorf("查询群组后端失败: %w", err)
	}
	return insts, nil
}

// backendByID 按 ID 取后端实例（不限制状态，供白名单查询等使用）。
func (s *PlayerService) backendByID(instanceID uint) (*model.Instance, error) {
	var inst model.Instance
	if err := s.db.First(&inst, instanceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInstanceNotFound
		}
		return nil, fmt.Errorf("查询实例失败: %w", err)
	}
	return &inst, nil
}

// fanout 向目标后端集合逐一下发同一治理 action（探针），汇总结果（单点失败不中断）。
func (s *PlayerService) fanout(player, action, reason string, targets []model.Instance) *PlayerActionResult {
	res := &PlayerActionResult{Player: player, Action: action, Total: len(targets), Results: []PlayerActionItem{}}
	for i := range targets {
		t := targets[i]
		out, available, execErr, uncertain := s.execPluginCommand(&t, action, player, &reason)
		item := PlayerActionItem{InstanceID: t.ID, InstanceName: t.Name, OK: available, Output: out, OutcomeUnknown: uncertain}
		if available {
			res.Succeeded++
		} else {
			item.Error = execErr
			res.Failed++
		}
		res.Results = append(res.Results, item)
	}
	return res
}

// execPluginCommand 经 Worker 的 SendPluginCommand(wait=true) 在指定实例的探针上执行一条治理/查询指令。
// target 为目标玩家名（list/whitelist_list 时为空），reason 仅 kick/ban 用（nil 表示不带）。
// 结果未知与明确失败都不可用，但只有前者需要保留目标等待后续解封核对。
func (s *PlayerService) execPluginCommand(inst *model.Instance, action, target string, reason *string) (output string, available bool, errMsg string, uncertain bool) {
	var node model.Node
	if err := s.db.First(&node, inst.NodeID).Error; err != nil {
		return "", false, "节点不存在", false
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return "", false, "节点未连接", false
	}

	cmd := &workerpb.PluginCommand{
		Action:    action,
		Target:    target,
		RequestId: uuid.NewString(),
	}
	if reason != nil {
		cmd.Reason = strings.TrimSpace(*reason)
	}

	ctx, cancel := context.WithTimeout(context.Background(), pluginExecTimeout)
	defer cancel()

	resp, err := client.Worker.SendPluginCommand(ctx, &workerpb.SendPluginCommandRequest{
		InstanceUuid: inst.UUID,
		Command:      cmd,
		Wait:         true,
	})
	if err != nil || resp == nil {
		return "", false, "探针指令调用失败", true
	}
	if !resp.Success {
		// 仅在节点确认写出前就已拒绝时排除该目标。写出后断线也可能返回相同错误文本。
		if resp.Outcome == "not_sent" {
			return "", false, fallbackMsg(resp.Error), false
		}
		// 旧节点没有结果分类，传输中断也可能发生在实际执行之后。
		// Bukkit 主线程等待超时会先回失败，已排队的动作仍可能在之后执行。
		unknown := resp.Outcome != "receipt" || strings.Contains(resp.Error, "超时") || strings.Contains(strings.ToLower(resp.Error), "timeout")
		return "", false, fallbackMsg(resp.Error), unknown
	}
	return resp.Output, true, "", false
}

// fallbackMsg 兜底错误文案。
func fallbackMsg(s string) string {
	if strings.TrimSpace(s) == "" {
		return "探针不可用"
	}
	return s
}

// containsUint 判断切片是否含某 ID。
func containsUint(ids []uint, id uint) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// parsePlayerList 从 vanilla `list` 输出解析在线玩家名。
// 典型格式："There are 2 of a max of 20 players online: alice, bob"。
// 兼容无玩家、含颜色代码、玩家名带前缀（如 "alice (uuid)"）的常见变体。
func parsePlayerList(raw string) []string {
	cleaned := cleanColors(raw)
	idx := strings.LastIndex(cleaned, ":")
	if idx < 0 {
		return []string{}
	}
	listPart := strings.TrimSpace(cleaned[idx+1:])
	if listPart == "" {
		return []string{}
	}
	players := []string{}
	for _, p := range strings.Split(listPart, ",") {
		name := strings.TrimSpace(p)
		// 去掉可能附带的 "(uuid)" 等括注，仅取首段为玩家名。
		if sp := strings.IndexByte(name, ' '); sp > 0 {
			name = name[:sp]
		}
		if name != "" {
			players = append(players, name)
		}
	}
	return players
}

// parseServerOpsPlayers 解析 serverops.players 的结构化回执。
// 业务插件允许在玩家对象上附带世界、权限、血量等字段，平台玩家页只取 name。
func parseServerOpsPlayers(raw json.RawMessage) ([]string, *int32, error) {
	var payload struct {
		Total   *int32 `json:"total"`
		Players []struct {
			Name string `json:"name"`
		} `json:"players"`
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil, errors.New("玩家名册回执为空")
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, err
	}
	if payload.Players == nil || (payload.Total != nil && *payload.Total < 0) {
		return nil, nil, errors.New("玩家名册缺少列表或人数无效")
	}
	names := make([]string, 0, len(payload.Players))
	for _, player := range payload.Players {
		if name := strings.TrimSpace(player.Name); name != "" {
			names = append(names, name)
		}
	}
	return names, payload.Total, nil
}

// parseServerOpsWhitelist 解析 serverops.whitelist 的结构化回执。
func parseServerOpsWhitelist(raw json.RawMessage) ([]string, bool, int, error) {
	var payload struct {
		Players         []string `json:"players"`
		ReadOnly        bool     `json:"readOnly"`
		UnresolvedCount int      `json:"unresolvedCount"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false, 0, err
	}
	if payload.Players == nil || payload.UnresolvedCount < 0 {
		return nil, false, 0, errors.New("白名单回执缺少玩家列表或人数无效")
	}
	names := make([]string, 0, len(payload.Players))
	for _, player := range payload.Players {
		if name := strings.TrimSpace(player); name != "" {
			names = append(names, name)
		} else {
			payload.UnresolvedCount++
		}
	}
	return names, payload.ReadOnly, payload.UnresolvedCount, nil
}

// parseWhitelist 从 `whitelist list` 输出解析白名单玩家名。
// 典型格式："There are 2 whitelisted players: alice, bob"。
func parseWhitelist(raw string) []string {
	cleaned := cleanColors(raw)
	idx := strings.LastIndex(cleaned, ":")
	if idx < 0 {
		return []string{}
	}
	listPart := strings.TrimSpace(cleaned[idx+1:])
	if listPart == "" {
		return []string{}
	}
	players := []string{}
	for _, p := range strings.Split(listPart, ",") {
		name := strings.TrimSpace(p)
		if name != "" {
			players = append(players, name)
		}
	}
	return players
}

// cleanColors 去除 Minecraft 颜色代码（§x）。
// 复制自 metrics 包的同名私有逻辑，避免为单一字符串处理跨包暴露内部函数。
func cleanColors(s string) string {
	if !strings.ContainsRune(s, '§') {
		return s
	}
	var b strings.Builder
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		if runes[i] == '§' && i+1 < len(runes) {
			i++ // 跳过颜色码字符
			continue
		}
		b.WriteRune(runes[i])
	}
	return b.String()
}
