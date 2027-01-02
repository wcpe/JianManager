package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 平台级审批服务。
//
// 三条不变量，改动前请先读 spec §2：
//  1. **批准仅人类 JWT**：Agent Token 在**服务层**永久不可批准——判据是调用方身份，
//     不是「有没有 approval.decide 权限节点」。隐藏工具列表挡不住直接打 HTTP。
//  2. **幂等由数据库部分唯一索引保证**，不是应用层「先查再插」（后者并发下双双插入）。
//  3. **只有 pending 可决策**；CAS + RowsAffected 判定，不依赖进程内锁。

// 审批相关错误（HTTP 层据此映射状态码）。
var (
	// ErrApprovalNotFound 票据不存在**或不属于查看者**。
	// 越权与不存在共用同一错误：分开回 403/404 等于给出「这个 id 存在吗」的探测接口。
	ErrApprovalNotFound = errors.New("审批票据不存在")
	// ErrApprovalNotPending 票据当前状态不允许该决策（已决策/已撤回/已过期等）。
	ErrApprovalNotPending = errors.New("该审批已不是待审批状态")
	// ErrApprovalAgentCannotDecide **Agent 身份永久不可批准/驳回**。
	ErrApprovalAgentCannotDecide = errors.New("Agent 身份不可批准或驳回审批")
	// ErrApprovalSelfDecision **申请人不可批准/驳回自己提交的审批**。
	// 判据是申请人归属（含助手委托链的委托用户），不是权限节点：
	// 持 approval.decide 的人若能批自己的票，审批就退化成「自己给自己签字」。
	ErrApprovalSelfDecision = errors.New("申请人不可批准或驳回自己提交的审批")
	// ErrApprovalExpired 已超过 24 小时。
	ErrApprovalExpired = errors.New("该审批已过期")
	// ErrApprovalTargetDrift 执行前目标漂移（资源版本与证据快照不符）。
	ErrApprovalTargetDrift = errors.New("目标已漂移，审批不再适用")
	// ErrApprovalPayloadTampered 冻结参数与哈希不符。
	ErrApprovalPayloadTampered = errors.New("审批参数已被篡改")
	// ErrApprovalNotRegistered 该 action 未登记审批策略（失败关闭）。
	ErrApprovalNotRegistered = errors.New("该操作未登记审批策略")
)

// ApprovalTTL 审批有效期（spec §2 冻结：24 小时，与聊天确认的 10 分钟刻意区分）。
const ApprovalTTL = 24 * time.Hour

// ApprovalService 审批票据服务。
type ApprovalService struct {
	reviewDelivery func(*model.ApprovalTicket, uint) bool
	// Terminal decisions never dispatch a delivery. Reconcile after commit, with a periodic retry.
	reconcileDelivery func(uint) error
	// 启动时装配，默认没有任何可自审的拓扑计划。
	topologyReview *TopologyReleaseService
	db             *gorm.DB
	// now 便于测试替换时钟（过期判定与 TTL 都依赖它）。
	now func() time.Time
	// settings 平台设置读取器（approval.ticket_ttl 覆盖）；nil 时用 ApprovalTTL 常量默认。
	settings SettingsReader

	// 到期巡检的启停（与 artifact_reconcile 同构）。
	loopMu  sync.Mutex
	stopCh  chan struct{}
	running bool
}

// NewApprovalService 创建审批服务。
func NewApprovalService(db *gorm.DB) *ApprovalService {
	return &ApprovalService{db: db, now: time.Now}
}

func (s *ApprovalService) notifyDelivery(id uint) {
	if s.reconcileDelivery != nil {
		if err := s.reconcileDelivery(id); err != nil {
			slog.Warn("交付审批终态待重新对账", "ticketId", id)
		}
	}
}

// SetSettingsReader 注入平台设置读取器（approval.ticket_ttl）。
// 读取点在新出票时，落库即时生效、只影响新出票；已出票的 expires_at 不变。
func (s *ApprovalService) SetSettingsReader(r SettingsReader) { s.settings = r }

// ticketTTL 取当前生效的审批票据有效期；未注入/值非法回落 ApprovalTTL 常量。
func (s *ApprovalService) ticketTTL() time.Duration {
	if s.settings == nil {
		return ApprovalTTL
	}
	d, err := time.ParseDuration(strings.TrimSpace(s.settings.EffectiveValue(SettingKeyApprovalTicketTTL)))
	if err != nil || d <= 0 {
		return ApprovalTTL
	}
	return d
}

// ── 申请 ────────────────────────────────────────────────────────────────

// SubmitApprovalParams 提交审批申请的入参。
type SubmitApprovalParams struct {
	ApplicantUserID uint
	// ApplicantKind human / agent。
	ApplicantKind string
	// TokenID Agent 调用时记录是哪把 Token（人类为空）。
	TokenID string
	// RequireApplicant 是否强制要求 ApplicantUserID 非 0。
	//
	// 助手委托链必须为 true（那里一定代表某个真实用户）；真实 Agent Token 链为 false
	// （归属可能查不到，原设计允许“申请人未知”照常落票）。
	RequireApplicant bool
	// Action 按 action 粒度（如 mcp.instance_stop）。
	Action string
	// TargetType / TargetID 由**服务端**解析后传入，客户端不得自报归属。
	TargetType string
	TargetID   string
	// Payload 冻结参数原文（调用方已规范化）。
	Payload map[string]any
	// Evidence 申请时的资源快照。
	Evidence map[string]any
	// Reason 理由（必填）。
	Reason string
}

// SubmitApproval 提交一张审批票据；待审期间仅同一主体重复提交可取回原票据。
func (s *ApprovalService) SubmitApproval(p SubmitApprovalParams) (*model.ApprovalTicket, bool, error) {
	if strings.TrimSpace(p.Reason) == "" {
		// 没有理由的审批请求等于让批准人凭空判断，直接拒收。
		return nil, false, fmt.Errorf("%w: 审批理由不能为空", ErrAssistantInvalid)
	}
	if p.Action == "" {
		return nil, false, fmt.Errorf("%w: 缺少 action", ErrAssistantInvalid)
	}
	// 申请人缺失时的语义：**人类/助手委托场景必须有人，Agent Token 场景允许未知**。
	//
	// 【为何不能一刀切拒绝 0】Agent Token 归属查不到（Token 已被删、或调用方没给
	// deps.Agent）时会得到 0；原设计是「照常落票，申请人显示未知」——这比因为
	// 一个归属查询失败就把高危申请全部挡回去安全得多。
	//
	// 真正必须拦住的是**助手委托**那条链：那里一定代表某个真实用户，若得到 0
	// 则是 principal 派生出了 bug（这正是本次修复的缺陷），必须 fail-fast。
	// 判据不能用 ApplicantKind：两条链都标 agent（助手委托也是“代为执行”）。
	if p.ApplicantUserID == 0 && p.RequireApplicant {
		return nil, false, fmt.Errorf("%w: 申请人不能为空（无法确定审批归属）", ErrAssistantInvalid)
	}
	if p.ApplicantKind == "" {
		p.ApplicantKind = model.ApprovalApplicantHuman
	}
	hash, err := hashApprovalPayload(p.Payload)
	if err != nil {
		return nil, false, fmt.Errorf("序列化参数失败: %w", err)
	}
	frozen, err := json.Marshal(p.Payload)
	if err != nil {
		return nil, false, fmt.Errorf("冻结参数失败: %w", err)
	}
	evidence, err := json.Marshal(p.Evidence)
	if err != nil {
		return nil, false, fmt.Errorf("序列化证据失败: %w", err)
	}

	now := s.now()
	ticket := &model.ApprovalTicket{
		ApplicantUserID: p.ApplicantUserID,
		ApplicantKind:   p.ApplicantKind,
		TokenID:         p.TokenID,
		Action:          p.Action,
		TargetType:      p.TargetType,
		TargetID:        p.TargetID,
		PayloadHash:     hash,
		PayloadFrozen:   string(frozen),
		Evidence:        string(evidence),
		Reason:          truncateRunes(p.Reason, 512),
		Status:          model.ApprovalStatusPending,
		ExpiresAt:       now.Add(s.ticketTTL()),
	}

	// 幂等：靠部分唯一索引 `ux_approval_tickets_pending`。
	// 先查再插在并发下会双双插入，幂等当场破功——与 assistant_runs 幂等键同一个坑。
	err = s.db.Create(ticket).Error
	if err == nil {
		return ticket, true, nil
	}
	if !isUniqueViolation(err) {
		return nil, false, fmt.Errorf("提交审批失败: %w", err)
	}

	// 唯一索引只区分申请用户，不能据此认定是同一把令牌或同一申请渠道。
	// 仅能确认主体的重试才复用原票；冲突时不披露已有票号或数据库约束。
	if p.ApplicantUserID != 0 || strings.TrimSpace(p.TokenID) != "" {
		var existing model.ApprovalTicket
		lookupErr := s.db.Where("applicant_user_id = ? AND applicant_kind = ? AND token_id = ?",
			p.ApplicantUserID, p.ApplicantKind, p.TokenID).
			Where("action = ? AND target_type = ? AND target_id = ? AND payload_hash = ? AND status = ?",
				p.Action, p.TargetType, p.TargetID, hash, model.ApprovalStatusPending).
			First(&existing).Error
		if lookupErr == nil && existing.TokenID == p.TokenID && existing.ApplicantKind == p.ApplicantKind {
			// 巡检前的过期票仍占用待审唯一索引，不能提示申请人继续等待或撤回。
			if s.isExpired(&existing) {
				if err := s.expireTicket(existing.ID); err != nil {
					return nil, false, errors.New("更新审批状态失败")
				}
				return nil, false, ErrApprovalExpired
			}
			return &existing, false, nil
		}
	}
	return nil, false, errors.New("提交审批失败，请稍后重试")
}

// hashApprovalPayload 参数规范化后的 SHA-256（键排序，保证同内容同哈希）。
//
// 必须与「执行前重算」用**同一个函数**，否则「批准后参数没变」这件事无法证明。
func hashApprovalPayload(payload map[string]any) (string, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	keys := make([]string, 0, len(payload))
	for k := range payload {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	norm := make([]any, 0, len(keys)*2)
	for _, k := range keys {
		norm = append(norm, k, payload[k])
	}
	raw, err := json.Marshal(norm)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ── 申请人自查（对齐 Beacon 语义）──────────────────────────────────────

// ApprovalListFilter 查询过滤。
type ApprovalListFilter struct {
	// ApplicantUserID 非空时只查该申请人的票（own.list）。
	ApplicantUserID *uint
	// TokenID 非空时只查该 Token 提交的票（Agent 自查，spec §8.4）。
	//
	// 为何不只用 ApplicantUserID：一个用户可能持多把 Agent Token，按用户限域会让他
	// 从 Token A 看到 Token B 的票（含冻结参数与目标）。按 Token 限域比按用户更窄，
	// 显式区分「同一人的两把钥匙」。
	TokenID *string
	Status  string
	Action  string
	Limit   int
	Offset  int
}

// ListApprovals 列表查询（调用方负责传入正确的范围）。
func (s *ApprovalService) ListApprovals(f ApprovalListFilter) ([]model.ApprovalTicket, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	q := s.db.Model(&model.ApprovalTicket{})
	if f.ApplicantUserID != nil {
		q = q.Where("applicant_user_id = ?", *f.ApplicantUserID)
	}
	if f.TokenID != nil {
		q = q.Where("token_id = ?", *f.TokenID)
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Action != "" {
		q = q.Where("action = ?", f.Action)
	}
	var out []model.ApprovalTicket
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Offset(f.Offset).Find(&out).Error; err != nil {
		return nil, err
	}
	// 惰性过期：读到的 pending 若已超期，**回写状态**再返回——
	// 只显示过期而不回写，会让列表「看着待审但点不动」。
	for i := range out {
		if out[i].Status == model.ApprovalStatusPending && s.isExpired(&out[i]) {
			if err := s.expireTicket(out[i].ID); err == nil {
				out[i].Status = model.ApprovalStatusExpired
			}
		}
	}
	return out, nil
}

// MarkResultConsumed 记录执行结果被申请人取走的时刻（审计用）。
//
// 只在首次取走时写入（条件带 result_consumed_at IS NULL），因此重复轮询不会
// 反复刷新时间戳——那会让「什么时候第一次拿到」这个事实失真。
// 返回值刻意不用：记录取走时刻是旁路信息，不该让它影响结果能否返回。
func (s *ApprovalService) MarkResultConsumed(ticketID uint) error {
	return s.db.Model(&model.ApprovalTicket{}).
		Where("id = ? AND result_consumed_at IS NULL", ticketID).
		Update("result_consumed_at", s.now()).Error
}

// SaveResultIfAbsent 在结果缺失时补写 result_json（幂等：已有结果则不覆盖）。
//
// 【为什么需要这个后门】历史遗留票据在执行结果落库能力上线前就已 succeeded，
// result_json 为空。这类票的表现为「批准了却拿不到」，只能在读取时按同一份
// 冻结参数重建一次凭据。重建产物与执行时产出等价，可以回写——否则每次轮询
// 都会重新签发一张新票，把「一次性凭据」变成可无限刷新的东西。
//
// 【为什么带 result_json 为空的 CAS】并发轮询（Agent 重试、双副本）可能同时
// 重建。条件写保证只有第一个写入者生效，后写者命中 0 行并读回已存在的结果，
// 从而不会出现「同一张票返回两份不同凭据、只有一份能被消费」的错乱。
//
// 返回 true 表示本次写入生效（调用方是重建者），false 表示已有结果未覆盖。
func (s *ApprovalService) SaveResultIfAbsent(ticketID uint, resultJSON string) (bool, error) {
	if strings.TrimSpace(resultJSON) == "" {
		return false, nil
	}
	res := s.db.Model(&model.ApprovalTicket{}).
		Where("id = ? AND (result_json IS NULL OR result_json = '')", ticketID).
		Update("result_json", resultJSON)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// GetApproval 单张详情；applicantID 非空时校验归属（越权与不存在共用 not found）。
func (s *ApprovalService) GetApproval(id uint, applicantID *uint) (*model.ApprovalTicket, error) {
	var t model.ApprovalTicket
	if err := s.db.First(&t, id).Error; err != nil {
		return nil, ErrApprovalNotFound
	}
	if applicantID != nil && t.ApplicantUserID != *applicantID {
		// 不区分「不存在」与「不是你的」——不给探测接口。
		return nil, ErrApprovalNotFound
	}
	if t.Status == model.ApprovalStatusPending && s.isExpired(&t) {
		if err := s.expireTicket(t.ID); err == nil {
			t.Status = model.ApprovalStatusExpired
		}
	}
	return &t, nil
}

// Withdraw 申请人撤回（**仅 pending**）。
func (s *ApprovalService) Withdraw(id uint, applicantID uint) (*model.ApprovalTicket, error) {
	var t model.ApprovalTicket
	if err := s.db.First(&t, id).Error; err != nil {
		return nil, ErrApprovalNotFound
	}
	if t.ApplicantUserID != applicantID {
		return nil, ErrApprovalNotFound
	}
	if t.Status == model.ApprovalStatusExpired {
		return nil, ErrApprovalExpired
	}
	if t.Status != model.ApprovalStatusPending {
		return nil, fmt.Errorf("%w: 当前状态 %s", ErrApprovalNotPending, t.Status)
	}
	now := s.now()
	if !t.ExpiresAt.IsZero() && now.After(t.ExpiresAt) {
		if err := s.expireTicket(id); err != nil {
			return nil, err
		}
		return nil, ErrApprovalExpired
	}
	// 决策、过期与撤回只允许一方推进待审票。归属和有效期在更新时一并核对。
	res := s.db.Model(&model.ApprovalTicket{}).
		Where("id = ? AND applicant_user_id = ? AND status = ?", id, applicantID, model.ApprovalStatusPending).
		Where("expires_at >= ? OR expires_at = ?", now, time.Time{}).
		Updates(map[string]any{
			"status":     model.ApprovalStatusWithdrawn,
			"decided_at": now,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrApprovalNotPending
	}
	s.notifyDelivery(id)
	return s.GetApproval(id, &applicantID)
}

// ── 人类决策 ────────────────────────────────────────────────────────────

// DecideApprovalParams 决策入参。
type DecideApprovalParams struct {
	TicketID uint
	// ActorUserID 决策人。
	ActorUserID uint
	// ActorIsAgent 调用方是否 Agent 身份。**为 true 时一律拒绝**（spec §2 第 5 条）。
	ActorIsAgent bool
	// 集群拓扑审批只允许人类会话。
	ActorIsUserToken bool
	// ActorCanSelfDecide 决策人是否被允许批准自己提交的票（平台管理员为 true）。
	//
	// 审批约束的是自动化/Agent 代办（MCP、Agent Token）；平台管理员在后台的
	// 人工操作代表真人本人，因此**允许**批准自己的票。非管理员（哪怕持
	// approval.decide 节点）仍不得自批——避免「自己给自己签字」绕过复核。
	ActorCanSelfDecide bool
	// Approve true=批准，false=驳回。
	Approve bool
	// Note 驳回理由（可选）。
	Note string
}

// Decide 人类批准/驳回。
func (s *ApprovalService) Decide(ctx context.Context, p DecideApprovalParams) (*model.ApprovalTicket, error) {
	// 最重要的一道：Agent **永久**不可决策。
	// 放在最前面而不是藏在某个权限判断里——即使 Token 拥有 approval.decide 节点，
	// 也必须在这里被拒。判据是身份，不是权限。
	if p.ActorIsAgent {
		return nil, ErrApprovalAgentCannotDecide
	}

	var t model.ApprovalTicket
	if err := s.db.First(&t, p.TicketID).Error; err != nil {
		return nil, ErrApprovalNotFound
	}
	// 拓扑默认独立复核，单人维护仍要求平台管理员登录并逐单作出决定。
	topologyAction := t.Action == model.TopologyApplyAction || t.Action == model.TopologyRollbackAction
	if (topologyAction || t.Action == safeReleaseAction || t.Action == deliveryApprovalAction) && (p.ActorIsUserToken || p.ActorUserID == 0) {
		return nil, ErrApprovalAgentCannotDecide
	}
	if p.ActorUserID != 0 && p.ActorUserID == t.ApplicantUserID {
		if t.Action == safeReleaseAction || (t.Action == deliveryApprovalAction && !s.CanReviewOwnDelivery(&t, p.ActorUserID)) || !p.ActorCanSelfDecide || (topologyAction && (!p.Approve || !s.topologyReview.canReviewOwn(&t))) {
			return nil, ErrApprovalSelfDecision
		}
	}
	if t.Status != model.ApprovalStatusPending {
		if t.Status == model.ApprovalStatusExpired || s.isExpired(&t) {
			return nil, ErrApprovalExpired
		}
		return nil, fmt.Errorf("%w: 当前状态 %s", ErrApprovalNotPending, t.Status)
	}
	if s.isExpired(&t) {
		_ = s.expireTicket(t.ID)
		return nil, ErrApprovalExpired
	}

	// 批准和驳回都会关闭待审票。异人决策也必须在写入前核对整批目标权限。
	if t.Action == deliveryApprovalAction && t.ApplicantUserID != p.ActorUserID && (s.reviewDelivery == nil || !s.reviewDelivery(&t, p.ActorUserID)) {
		return nil, ErrApprovalNotFound
	}
	next := model.ApprovalStatusRejected
	if p.Approve {
		// 批准后进入 executing，由执行器认领。
		next = model.ApprovalStatusExecuting
	}
	now := s.now()

	q := s.db.WithContext(ctx).Model(&model.ApprovalTicket{}).Where("id = ? AND status = ?", p.TicketID, model.ApprovalStatusPending)
	if t.Action == deliveryApprovalAction {
		q = q.Where("action=? AND applicant_user_id=? AND applicant_kind=? AND target_type=? AND target_id=? AND payload_hash=? AND payload_frozen=? AND consumed_at IS NULL AND expires_at >= ?", t.Action, t.ApplicantUserID, t.ApplicantKind, t.TargetType, t.TargetID, t.PayloadHash, t.PayloadFrozen, now)
	}
	res := q.Updates(map[string]any{
		"status":             next,
		"decided_by_user_id": p.ActorUserID,
		"decided_at":         now,
	})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		// 并发：别人已经决策过了。CAS 生效，只允许一次。
		return nil, ErrApprovalNotPending
	}
	if !p.Approve {
		s.notifyDelivery(p.TicketID)
	}
	return s.GetApproval(p.TicketID, nil)
}

// ── 执行器支撑─────────────────────────────────────────────────

// ClaimForExecution 认领票据并写 in_flight 回执（**同一事务**）。
//
// 与的 approveAndRun 三步同构：CAS 消费 → 写回执 → 提交后才执行。
func (s *ApprovalService) ClaimForExecution(ctx context.Context, ticketID uint) (uint, error) {
	var receiptID uint
	now := s.now()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// CAS 必须带 `consumed_at IS NULL`，否则这个「认领」不是原子操作。
		//
		// 为什么缺了它就失效：`Updates` 每次都写入新的 `now`（`s.now = time.Now`，
		// 两次调用必然不同），SQLite/MySQL 都会把这行算作「有变化」→ `RowsAffected`
		// 恒为 1。于是两个并发执行器都能认领成功，各自写一条 in_flight 回执、各执行一次
		// adapter——审批的「执行且仅执行一次」在最需要它的场景（并发重试）失效。
		// 加上 `consumed_at IS NULL` 之后，第二个认领者命中 0 行，得到 ErrApprovalNotPending。
		res := tx.Model(&model.ApprovalTicket{}).
			Where("id = ? AND status = ? AND consumed_at IS NULL", ticketID, model.ApprovalStatusExecuting).
			Updates(map[string]any{"consumed_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// 不是在 executing 状态，或已被别的执行器认领（consumed_at 非空）。
			return ErrApprovalNotPending
		}
		rec := &model.ApprovalReceipt{
			TicketID:  ticketID,
			Outcome:   model.ApprovalReceiptInFlight,
			StartedAt: now,
		}
		if err := tx.Create(rec).Error; err != nil {
			return err
		}
		receiptID = rec.ID
		return nil
	})
	return receiptID, err
}

// FinishExecution 收尾：写回执结果 + 票据终态。
func (s *ApprovalService) FinishExecution(ticketID, receiptID uint, execErr error) error {
	now := s.now()
	outcome := model.ApprovalReceiptOK
	code := ""
	msg := ""
	status := model.ApprovalStatusSucceeded
	if execErr != nil {
		outcome = model.ApprovalReceiptFailed
		code = "EXEC_FAILED"
		msg = truncateRunes(execErr.Error(), 500)
		status = model.ApprovalStatusFailed
		// 超时/连接类错误：可能已产生副作用，标 unverified 且**不自动重试**。
		if errors.Is(execErr, context.DeadlineExceeded) {
			outcome = model.ApprovalReceiptUnverified
			code = "TOOL_TIMEOUT"
		}
	}
	if err := s.db.Model(&model.ApprovalReceipt{}).Where("id = ?", receiptID).
		Updates(map[string]any{
			"outcome": outcome, "error_code": code,
			"error_message": msg, "finished_at": now,
		}).Error; err != nil {
		return err
	}
	updates := map[string]any{"status": status}
	if msg != "" {
		updates["failure_reason"] = msg
	}
	// 【为何带 status=executing 的 CAS】本方法与 MarkExecutionPanicked、
	// 启动时的 RecoverExecuting（executing → failed）可能针对同一张票并发执行。
	// 没有 CAS 时，后写者会把先写者的终态覆盖：典型是 panic 已经被标成 failed、
	// 执行体的 defer 再调本方法把票改成 succeeded——**一张 panic 过的票显示成功的**，
	// 而动作实际只做了一半。这与本文件开头「不变量 3：CAS + RowsAffected 判定」
	// 的要求也不一致。
	// 回执写入保持无条件（它是 append-only 的执行记录，该次执行确实发生过）。
	res := s.db.Model(&model.ApprovalTicket{}).
		Where("id = ? AND status = ?", ticketID, model.ApprovalStatusExecuting).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		// 票已不归本次执行管（已被标失败/已被重启收口）。以库内为准，不覆盖。
		slog.Warn("审批：执行收尾时票据已不在 executing，跳过状态覆盖", "ticketId", ticketID)
	}
	if execErr != nil {
		s.notifyDelivery(ticketID)
	}
	return nil
}

// ExpireStale 巡检兜底：把超期未决策的 pending 置 expired（幂等）。
func (s *ApprovalService) ExpireStale() (int64, error) {
	now := s.now()
	res := s.db.Model(&model.ApprovalTicket{}).
		Where("status = ? AND expires_at < ?", model.ApprovalStatusPending, now).
		Updates(map[string]any{"status": model.ApprovalStatusExpired, "decided_at": now})
	if res.Error == nil {
		s.notifyDelivery(0)
	}
	return res.RowsAffected, res.Error
}

// StartExpiryLoop 启动到期巡检。
//
// 为什么需要它：读取时的惰性判定只覆盖「有人看」的票。
// 一张没人看的过期票会一直留在待审列表里，让批准人以为还有待办。
// 巡检负责把它们收口，与读取路径互为补充（两条都不够，缺一条就有残留）。
func (s *ApprovalService) StartExpiryLoop() {
	s.loopMu.Lock()
	if s.running {
		s.loopMu.Unlock()
		return
	}
	s.running = true
	s.stopCh = make(chan struct{})
	stop := s.stopCh
	s.loopMu.Unlock()

	go func() {
		// 5 分钟一次：许可期是 24 小时，巡检频率不必更高；
		// 但也不能更低——否则「昨天就该过期的票」会在列表里多躺一天。
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if n, err := s.ExpireStale(); err != nil {
					slog.Warn("审批到期巡检失败", "error", err)
				} else if n > 0 {
					slog.Info("审批到期巡检已收口过期票据", "count", n)
				}
			}
		}
	}()
	slog.Info("审批到期巡检已启动")
}

// Stop 停止到期巡检。
func (s *ApprovalService) Stop() {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	if !s.running {
		return
	}
	s.running = false
	close(s.stopCh)
}

// RecoverInterruptedExecutions 启动时收口上次进程遗留的执行中状态。
//
// 【为何必须有】审批票的执行态是“已认领、未收尾”：
// 批准时置 `executing`（approval.go 的 Decide）→ 执行器 CAS 认领写 `in_flight` 回执
// → adapter 跑完后 `finish` 写终态。若进程在这两步之间挂掉（部署重启、崩溃、
// 或 router 里那个 10 分钟异步 goroutine 被 SIGKILL），票据会**永久停在 executing**：
//   - `ExpireStale` 只扫 pending，永远碰不到它；
//   - 重试被 CAS 拒（consumed_at 已写）；
//   - `ApprovalTerminalStatuses()` 不含 executing，所以它既不终态也不可再决策。
//
// 运维只能回答“谁批准了”，回答不了“到底执行了没有”——而那正是审批中心的核心承诺。
//
// 处理方向取**保守的一侧**：回执标 `unverified` + `PROCESS_RESTART`，票据置 `failed`。
// 不把回执标成 failed：动作可能已经真的生效了，标 failed 会诱使人重试 → 重复执行；
// `unverified` 的语义正是“可能已生效，去核对”，与助手侧 `RecoverInFlightReceipts` 逐条对称。
// 票据则必须离开 executing（否则占着状态机不动），failed 是冻结状态集里最贴近的一个。
//
// 返回（收口的票数, 标未知的回执数）。幂等：已终态的不会被再选。
func (s *ApprovalService) RecoverInterruptedExecutions() (int64, int64, error) {
	now := s.now()

	// ① 回执：in_flight → unverified（带原因，不默默变成 failed）。
	receipts := s.db.Model(&model.ApprovalReceipt{}).
		Where("outcome = ?", model.ApprovalReceiptInFlight).
		Updates(map[string]any{
			"outcome":       model.ApprovalReceiptUnverified,
			"error_code":    "PROCESS_RESTART",
			"error_message": "进程重启时该审批仍在执行中，结果未知；动作可能已生效，不要直接重试",
			"finished_at":   now,
		})
	if receipts.Error != nil {
		return 0, 0, fmt.Errorf("收口执行中回执失败: %w", receipts.Error)
	}

	// ② 票据：executing → failed，并把原因写到 failure_reason。
	//
	// 用 failed 而不是新造一个状态：状态机是 spec §2 冻结的，不得增删；
	// 而“执行已经不再进行”这个事实与 failed 最接近。
	// 与回执的 unverified 并存：回执说“未知”，票据说“本轮不再推进”——
	// 两者语义不同，恰好一起表达“动作可能生效了，但要人去看”。
	tickets := s.db.Model(&model.ApprovalTicket{}).
		Where("status = ?", model.ApprovalStatusExecuting).
		Updates(map[string]any{
			"status":         model.ApprovalStatusFailed,
			"failure_reason": "PROCESS_RESTART: 进程重启时该审批仍在执行中，结果未知（可能已生效），请人工核对目标状态",
		})
	if tickets.Error != nil {
		return 0, receipts.RowsAffected, fmt.Errorf("收口执行中票据失败: %w", tickets.Error)
	}

	if tickets.RowsAffected > 0 || receipts.RowsAffected > 0 {
		slog.Warn("审批：已收口上次进程遗留的执行中状态",
			"tickets", tickets.RowsAffected, "receipts", receipts.RowsAffected,
			"note", "标为未知而非失败：动作可能已生效，需人工核对")
	}
	return tickets.RowsAffected, receipts.RowsAffected, nil
}

// MarkExecutionPanicked 执行体 panic 时的收口：把票从 executing 推到 failed。
//
// 【为何需要单独一个方法】panic 发生在 adapter/领域 service 里，那里不知道票据状态机，
// 也不应依赖它；而 router 层只持有 ticketID。这里集中做「把票从一个会永久卡住的状态
// 推出去」这一件事，并保留 panic 原因供事后排障。
//
// 幂等：只对 executing 生效；已被 finish 正常收口的不会被覆盖。
func (s *ApprovalService) MarkExecutionPanicked(ticketID uint, panicValue string) error {
	defer s.notifyDelivery(ticketID)
	reason := truncateRunes("EXECUTION_PANIC: 执行中发生 panic（"+panicValue+"）；动作可能已部分生效，请人工核对", 500)
	return s.db.Model(&model.ApprovalTicket{}).
		Where("id = ? AND status = ?", ticketID, model.ApprovalStatusExecuting).
		Updates(map[string]any{
			"status":         model.ApprovalStatusFailed,
			"failure_reason": reason,
		}).Error
}

// isExpired 是否已超期（纯判定，不回写）。
func (s *ApprovalService) isExpired(t *model.ApprovalTicket) bool {
	return !t.ExpiresAt.IsZero() && s.now().After(t.ExpiresAt)
}

// expireTicket 把单张 pending 回写为 expired（CAS）。
func (s *ApprovalService) expireTicket(id uint) error {
	defer s.notifyDelivery(id)
	return s.db.Model(&model.ApprovalTicket{}).
		Where("id = ? AND status = ?", id, model.ApprovalStatusPending).
		Updates(map[string]any{
			"status": model.ApprovalStatusExpired, "decided_at": s.now(),
		}).Error
}

// CanReviewOwnDelivery 的结果只用于展示；Decide 和交付执行时分别重新核对。
func (s *ApprovalService) CanReviewOwnDelivery(t *model.ApprovalTicket, uid uint) bool {
	return s.reviewDelivery != nil && uid != 0 && t != nil && t.Action == deliveryApprovalAction && t.ApplicantKind == model.ApprovalApplicantHuman && t.ApplicantUserID == uid && t.Status == model.ApprovalStatusPending && !s.isExpired(t) && s.reviewDelivery(t, uid)
}
