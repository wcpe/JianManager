package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 业务批量命令执行引擎（执行语义流式进度）。
//
// 设计要点：
//   - **复用 InstanceBatchService 的分片有界并发模型**（信号量 + WaitGroup），但业务命令
//     必须经 BusinessService.DispatchWrite 走插件通道——业务语义只有插件知道，JM 只转发信封。
//   - **部分失败不整体失败**：HTTP 200，逐实例结果在 results 里表达。
//   - **同步与流式共用同一份执行逻辑**：执行协程按批推 `progress`，最终结果既是 done 帧也是
//     同步响应的 body，两条路径不可能给出不一致的数字。

const (
	// BusinessBatchConcurrency 单批并发默认值（§6.1）。
	BusinessBatchConcurrency = 20
	// BusinessBatchInstanceTimeout 单实例超时默认值，**独立于**单实例命令的 5s（§6.1）。
	BusinessBatchInstanceTimeout = 30 * time.Second
	// BusinessBatchIdempotencyWindow 幂等窗口（§6.3：24 小时）。
	BusinessBatchIdempotencyWindow = 24 * time.Hour
	// BusinessBatchProgressBatch 每完成多少个实例推送一次 progress 帧（§3）。
	BusinessBatchProgressBatch = 20
	// businessBatchMaxTargets 单次批量目标数上限，防止单请求打爆 CP。
	businessBatchMaxTargets = 5000
)

// 逐实例结果状态（InstanceResult.status 枚举）。
//
// 五个状态必须严格区分——它们对操作者的含义完全不同：
// 离线是「没下发」，超时是「下发了但不知道结果」，skipped 是「前置校验就没过」。
const (
	// BusinessInstanceSuccess 探针回执成功。
	BusinessInstanceSuccess = "success"
	// BusinessInstanceFailed 探针回执失败（含错误码）。
	BusinessInstanceFailed = "failed"
	// BusinessInstanceOffline 目标离线/探针未连（**未下发**）。
	BusinessInstanceOffline = "offline"
	// BusinessInstanceTimeout 下发后超时未回执。
	BusinessInstanceTimeout = "timeout"
	// BusinessInstanceSkipped 前置校验失败或目标已不可达。
	BusinessInstanceSkipped = "skipped"
)

// BusinessInstanceResult 单实例执行结果（对应 InstanceResult schema）。
type BusinessInstanceResult struct {
	InstanceID uint            `json:"instanceId"`
	Status     string          `json:"status"`
	Output     json.RawMessage `json:"output,omitempty"`
	Error      string          `json:"error,omitempty"`
	DurationMs int64           `json:"durationMs"`
}

// BusinessBatchRequest 已校验的批量执行请求（服务层入参）。
type BusinessBatchRequest struct {
	// Target 目标选择。带确认令牌时可省略；若提供则必须与令牌一致。
	Target BusinessTarget
	// TargetProvided 标记调用方是否显式传了 target——显式传空目标与「未传」语义不同:
	// 前者必须与票据逐字段一致(空目标永远不一致),后者才可省略沿用票据。
	TargetProvided bool
	// ConfirmToken 预览返回的确认令牌。
	ConfirmToken string
	// Domain / Action 业务信封。
	Domain string
	Action string
	// Payload 不透明载荷（CP 不解析业务内容）。
	Payload json.RawMessage
	// RequestID 必填幂等键。
	RequestID string
	// Reason critical 动作必填。
	Reason string
	// IssuerKey 调用者身份键（令牌归属校验 + 幂等键作用域）。
	IssuerKey string
	// Operator / OperatorID 操作者身份（注入插件 payload 供下游追责）。
	Operator   string
	OperatorID uint
}

// BusinessBatchResponse 批量执行响应（对应 BatchExecuteResponse schema）。
type BusinessBatchResponse struct {
	RequestID string `json:"requestId"`
	Total     int    `json:"total"`
	Succeeded int    `json:"succeeded"`
	Failed    int    `json:"failed"`
	Offline   int    `json:"offline"`
	// Timeout / Skipped 也在计数里体现（契约未列，但逐实例状态已含这两种，缺了会让
	// total ≠ succeeded + failed + offline 而无法对账）。
	Timeout int                      `json:"timeout"`
	Skipped int                      `json:"skipped"`
	Results []BusinessInstanceResult `json:"results"`
	// IdempotentReplay 标记本次响应是幂等重放（§8 IDEMPOTENT_REPLAY），便于调用方区分。
	IdempotentReplay bool `json:"idempotentReplay,omitempty"`
	// Action 与 Risk 携带服务端核验的审计信息，不属于 HTTP 响应契约。
	Action        BusinessAction         `json:"-"`
	Risk          BusinessRiskAssessment `json:"-"`
	InstancesHash string                 `json:"-"`
}

// BusinessBatchProgress 流式进度帧（§3）。
type BusinessBatchProgress struct {
	Done      int `json:"done"`
	Total     int `json:"total"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Offline   int `json:"offline"`
	Timeout   int `json:"timeout,omitempty"`
	Skipped   int `json:"skipped,omitempty"`
}

// BusinessBatchPreview 预览结果（服务层内部表示，路由层负责组装响应体）。
type BusinessBatchPreview struct {
	Resolved     *BusinessResolvedTarget
	Risk         BusinessRiskAssessment
	ConfirmToken string
	ExpiresAt    time.Time
}

// idempotencyRecord 是一次批量执行的幂等快照。
//
// 只存在内存（§6.3「内存 + 可选持久化」）：进程重启后在途记录丢失，调用方凭 requestId 重试
// 会被当成新请求重新执行——这是规格接受的取舍（结果本身不落库，不持有业务数据）。
type idempotencyRecord struct {
	digest    string
	binding   businessBatchBinding
	finished  chan struct{}
	response  *BusinessBatchResponse
	createdAt time.Time // validationErr 非空表示首次执行在确认/风险校验阶段失败:此时 response 为 nil,
	// 重放方按同一错误失败而不是拿到 nil 响应。
	validationErr error
}

// businessBatchBinding 描述重新核验后可执行的快照，防止幂等重传返回已失去权限或另一次预览的结果。
type businessBatchBinding struct {
	instancesHash string
}

// businessBatchActionPlan 保留每台实际目标的通道选择；最高风险只用于确认。
type businessBatchActionPlan struct {
	maxAction BusinessAction
	perTarget map[uint]BusinessAction
	risksHash string
}

// BusinessBatchService 业务批量命令服务。
type BusinessBatchService struct {
	db       *gorm.DB
	biz      *BusinessService
	resolver *BusinessTargetResolver
	signer   *BusinessConfirmTokenSigner

	concurrency     int
	instanceTimeout time.Duration
	progressEvery   int
	now             func() time.Time

	idemMu sync.Mutex
	idem   map[string]*idempotencyRecord
}

// NewBusinessBatchService 创建业务批量命令服务。
//
// signer 为 nil 时，high/critical 风险无法签发令牌——服务仍可用（低风险路径），
// 但高风险预览会返回明确的错误而不是签出一个不受保护的令牌。
func NewBusinessBatchService(db *gorm.DB, biz *BusinessService, signer *BusinessConfirmTokenSigner) *BusinessBatchService {
	return &BusinessBatchService{
		db:              db,
		biz:             biz,
		resolver:        NewBusinessTargetResolver(db),
		signer:          signer,
		concurrency:     BusinessBatchConcurrency,
		instanceTimeout: BusinessBatchInstanceTimeout,
		progressEvery:   BusinessBatchProgressBatch,
		now:             time.Now,
		idem:            make(map[string]*idempotencyRecord),
	}
}

// SetConcurrency 覆盖单批并发度（测试/运维调参用）。
func (s *BusinessBatchService) SetConcurrency(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.concurrency = n
}

// SetInstanceTimeout 覆盖单实例超时。
func (s *BusinessBatchService) SetInstanceTimeout(d time.Duration) {
	if s == nil || d <= 0 {
		return
	}
	s.instanceTimeout = d
}

// SetProgressBatch 覆盖 progress 帧的批次粒度。
func (s *BusinessBatchService) SetProgressBatch(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.progressEvery = n
}

// SetClock 覆盖时钟（测试用）。
func (s *BusinessBatchService) SetClock(now func() time.Time) {
	if s == nil || now == nil {
		return
	}
	s.now = now
}

// Resolver 暴露目标解析器（预览与执行共用同一实例，保证口径一致）。
func (s *BusinessBatchService) Resolver() *BusinessTargetResolver {
	if s == nil {
		return nil
	}
	return s.resolver
}

// Signer 暴露令牌签名器（路由层构造处理器时取用；nil 表示未配置密钥）。
func (s *BusinessBatchService) Signer() *BusinessConfirmTokenSigner {
	if s == nil {
		return nil
	}
	return s.signer
}

// Preview 解析目标并评估风险，签发 confirmToken（§3.1 / §7.1）。
//
// 无副作用、可重复调用。目标解析为空返回 ErrBusinessTargetEmpty。
func (s *BusinessBatchService) Preview(target BusinessTarget, domain, action, issuerKey string, scope BusinessTargetScope) (*BusinessBatchPreview, error) {
	if s == nil {
		return nil, fmt.Errorf("业务批量服务未初始化")
	}
	domain, action = strings.TrimSpace(domain), strings.TrimSpace(action)
	if domain == "" || action == "" {
		return nil, fmt.Errorf("%w: 批量预览需要 domain 和 action，请升级客户端后重新预览", ErrInvalidBusinessCommand)
	}
	resolved, err := s.resolver.ResolveScoped(target, scope)
	if err != nil {
		return nil, err
	}
	if resolved.Count() == 0 {
		return nil, ErrBusinessTargetEmpty
	}
	plan, risk, err := s.assessBatchAction(resolved, domain, action)
	if err != nil {
		return nil, err
	}
	preview := &BusinessBatchPreview{Resolved: resolved, Risk: risk}

	// 低风险不签发令牌（前端不展示确认步骤，凭空给一个令牌只会诱导误用）。
	if !risk.RequiresConfirmation {
		return preview, nil
	}
	if s.signer == nil {
		return nil, fmt.Errorf("高风险批量预览需要确认令牌签名器，但未配置签名密钥")
	}
	token, expiresAt, err := s.signer.Issue(issuerKey, target, resolved.Hash(), plan.maxAction, plan.risksHash, risk.Level)
	if err != nil {
		return nil, err
	}
	preview.ConfirmToken = token
	preview.ExpiresAt = expiresAt
	return preview, nil
}

// assessBatchAction 先校验范围内每台目标，再计算确认风险；任一目标未登记即拒绝整批。
func (s *BusinessBatchService) assessBatchAction(resolved *BusinessResolvedTarget, domain, action string) (businessBatchActionPlan, BusinessRiskAssessment, error) {
	if s.biz == nil {
		return businessBatchActionPlan{}, BusinessRiskAssessment{}, ErrBusinessActionForbidden
	}
	plan := businessBatchActionPlan{perTarget: make(map[uint]BusinessAction, resolved.Count())}
	fingerprint := sha256.New()
	// 目标解析器保证 ID 升序，指纹绑定每个实例的风险，即使最高档未变也能检测变化。
	for _, id := range resolved.InstanceIDs {
		resolvedAction, err := s.biz.ResolveAction(id, domain, action)
		if err != nil {
			return businessBatchActionPlan{}, BusinessRiskAssessment{}, err
		}
		rank := businessActionRiskRank(resolvedAction.Risk)
		if rank == 0 {
			return businessBatchActionPlan{}, BusinessRiskAssessment{}, ErrBusinessActionForbidden
		}
		plan.perTarget[id] = resolvedAction
		if rank > businessActionRiskRank(plan.maxAction.Risk) {
			plan.maxAction = resolvedAction
		}
		_, _ = fingerprint.Write([]byte(strconv.FormatUint(uint64(id), 10) + ":" + resolvedAction.Risk + ";"))
	}
	plan.risksHash = hex.EncodeToString(fingerprint.Sum(nil))
	msgScope, err := s.resolver.ClassifyScope(resolved, DefaultBusinessScopeLevels)
	if err != nil {
		return businessBatchActionPlan{}, BusinessRiskAssessment{}, err
	}
	risk := AssessBusinessRisk(BusinessRiskInput{Target: resolved, Scope: msgScope, ActionRisk: plan.maxAction.Risk})
	return plan, risk, nil
}

// Execute 同步执行批量命令，返回完整结果集（§7.2）。
//
// progress 为 nil 时不同步推送进度（同步模式）。
func (s *BusinessBatchService) Execute(ctx context.Context, req BusinessBatchRequest, scope BusinessTargetScope) (*BusinessBatchResponse, error) {
	return s.ExecuteWithProgress(ctx, req, scope, nil)
}

// ExecuteWithProgress 执行批量命令，可选在每批完成时回调进度。
//
// 回调在**执行协程内同步调用**，因此实现必须是非阻塞的（流式处理器用有界 channel 投递）；
// 回调返回值被忽略，避免让「客户端写失败」反向影响执行（§5：断开 ≠ 取消）。
func (s *BusinessBatchService) ExecuteWithProgress(
	ctx context.Context,
	req BusinessBatchRequest,
	scope BusinessTargetScope,
	progress func(BusinessBatchProgress),
) (*BusinessBatchResponse, error) {
	if s == nil {
		return nil, fmt.Errorf("业务批量服务未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.RequestID == "" {
		return nil, fmt.Errorf("%w: requestId 必填", ErrInvalidBusinessCommand)
	}
	req.Domain, req.Action = strings.TrimSpace(req.Domain), strings.TrimSpace(req.Action)
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Domain == "" || req.Action == "" {
		return nil, ErrInvalidBusinessCommand
	}
	// 批量写动作要把操作者/幂等上下文注入 payload，因此 payload 必须是 JSON 对象（或空）。
	// 提前拒绝，避免把「载荷形态不对」拖到逐实例阶段变成 100 条 failed。
	if err := validateBatchPayload(req.Payload); err != nil {
		return nil, err
	}

	// ── ① 令牌验签 + 归属 + 时效（此步不比对目标 hash）───────────────────
	target, claims, err := s.authenticateConfirmation(req, req.Target)
	if err != nil {
		return nil, err
	}

	// 目标解析与授权属于重放也必须通过的门槛:缓存里的结果可能包含不再可见的实例。
	// 但确认条件与风险评估只对「真正执行」生效——重放只是取回首次结果,并不产生新的风险,
	// 用当前状态重校验会让风险漂移后的同号重试永远取不到已完成的执行结果,幂等设计落空。
	resolved, err := s.resolveExecutionTarget(target, claims, scope)
	if err != nil {
		return nil, err
	}
	// 绑定只含实例集指纹:风险快照会随实例上下线漂移,而幂等重放并不重新执行,
	// 漂移不该阻断同号重试取回首执结果。
	binding := businessBatchBinding{instancesHash: resolved.Hash()}
	digest := businessBatchRequestDigest(target, req)
	record, owner, err := s.beginIdempotent(req.IssuerKey, req.RequestID, digest, binding)
	if err != nil {
		return nil, err
	}
	if !owner {
		select {
		case <-record.finished:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if record.response == nil {
			// 首次执行在确认/风险校验阶段即失败并已放弃登记:重放方按同一错误失败,
			// 语义与「自己首次发起」一致。
			return nil, record.validationErr
		}
		replay := *record.response
		replay.IdempotentReplay = true
		if progress != nil {
			progress(progressOf(&replay))
		}
		return &replay, nil
	}

	// 只有真正执行的一方才校验确认条件、风险评估与可信信封。
	risk, plan, err := s.validateExecution(req, resolved, claims)
	if err != nil {
		s.abortIdempotent(req.IssuerKey, req.RequestID, record, err)
		return nil, err
	}

	resp := s.run(ctx, resolved, req, plan.perTarget, progress)
	resp.Action = plan.maxAction
	resp.Risk = risk
	resp.InstancesHash = binding.instancesHash
	s.finishIdempotent(record, resp)
	logBusinessBatchSummary(resp, risk.Level)
	return resp, nil
}

// resolveExecutionTarget 解析并校验目标本身:授权可见性、票据目标一致、非空与上限。
// 这层校验对派发与幂等重放一体适用——重放缓存里的结果可能包含不再可见的实例。
func (s *BusinessBatchService) resolveExecutionTarget(
	target BusinessTarget, claims *BusinessConfirmClaims, scope BusinessTargetScope,
) (*BusinessResolvedTarget, error) {
	resolved, err := s.resolver.ResolveScoped(target, scope)
	if err != nil {
		return nil, err
	}
	if claims != nil && (resolved.Count() == 0 || resolved.Hash() != claims.InstancesHash) {
		return nil, ErrBusinessTargetChanged
	}
	if resolved.Count() == 0 {
		return nil, ErrBusinessTargetEmpty
	}
	if resolved.Count() > businessBatchMaxTargets {
		return nil, fmt.Errorf("批量目标数 %d 超过上限 %d", resolved.Count(), businessBatchMaxTargets)
	}
	return resolved, nil
}

// validateExecution 校验只在真正执行时生效的部分:动作策略风险评估、确认票据风险一致、
// 确认/原因要求与可信信封。幂等重放不走这里——已完成的执行结果不因当前风险漂移而不可及。
func (s *BusinessBatchService) validateExecution(
	req BusinessBatchRequest, resolved *BusinessResolvedTarget, claims *BusinessConfirmClaims,
) (BusinessRiskAssessment, businessBatchActionPlan, error) {
	plan, risk, err := s.assessBatchAction(resolved, req.Domain, req.Action)
	if err != nil {
		return BusinessRiskAssessment{}, businessBatchActionPlan{}, err
	}
	if claims != nil && (claims.ActionRisk != plan.maxAction.Risk || claims.ActionRisksHash != plan.risksHash || claims.RiskLevel != risk.Level) {
		return BusinessRiskAssessment{}, businessBatchActionPlan{}, ErrBusinessTokenInvalid
	}
	if claims == nil && risk.RequiresConfirmation {
		return BusinessRiskAssessment{}, businessBatchActionPlan{}, ErrBusinessConfirmationRequired
	}
	if risk.RequiresReason && req.Reason == "" {
		return BusinessRiskAssessment{}, businessBatchActionPlan{}, ErrBusinessReasonRequired
	}
	// 先验证每台可运行写目标的可信信封；任一冲突时整批不认领幂等、不派发。
	payload := businessBatchWritePayload(string(req.Payload))
	for _, inst := range resolved.Instances {
		if inst.Status == model.InstanceStatusRunning && plan.perTarget[inst.ID].Risk != BusinessActionRiskRead {
			if _, err := injectWriteContext(payload, req.writeContext(inst.Node.UUID)); err != nil {
				return BusinessRiskAssessment{}, businessBatchActionPlan{}, ErrInvalidBusinessCommand
			}
		}
	}
	return risk, plan, nil
}

// authenticateConfirmation 验签并检查归属、时效和动作；实例集与风险在重新解析后比对。
func (s *BusinessBatchService) authenticateConfirmation(req BusinessBatchRequest, bodyTarget BusinessTarget) (BusinessTarget, *BusinessConfirmClaims, error) {
	if req.ConfirmToken == "" {
		return bodyTarget, nil, nil
	}
	if s.signer == nil || req.IssuerKey == "" {
		return BusinessTarget{}, nil, ErrBusinessTokenInvalid
	}
	claims, err := s.signer.Verify(req.ConfirmToken, BusinessConfirmExpectation{IssuerKey: req.IssuerKey, Domain: req.Domain, Action: req.Action})
	if err != nil {
		return BusinessTarget{}, nil, err
	}
	// 显式提供的目标(哪怕是空选择)必须与票据内目标一致;未提供时沿用票据目标。
	if req.TargetProvided && !sameBusinessTarget(bodyTarget, claims.Target) {
		return BusinessTarget{}, nil, ErrBusinessTargetChanged
	}
	return claims.Target, claims, nil
}

// sameBusinessTarget 比较目标选择，不因 ID 排序或重复传参而误判。
func sameBusinessTarget(a, b BusinessTarget) bool {
	return a.IncludeDescendants == b.IncludeDescendants &&
		slices.Equal(canonicalInstanceIDs(a.GroupIDs), canonicalInstanceIDs(b.GroupIDs)) &&
		slices.Equal(canonicalInstanceIDs(a.InstanceIDs), canonicalInstanceIDs(b.InstanceIDs)) &&
		reflect.DeepEqual(a.Filters, b.Filters)
}

// validateBatchPayload 校验批量载荷形态：空载荷或 JSON 对象均可，其余拒绝。
func validateBatchPayload(payload json.RawMessage) error {
	trimmed := strings.TrimSpace(string(payload))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if !json.Valid([]byte(trimmed)) {
		return fmt.Errorf("%w: payload 不是合法 JSON", ErrInvalidBusinessCommand)
	}
	if !strings.HasPrefix(trimmed, "{") {
		return fmt.Errorf("%w: 批量业务命令的 payload 必须是 JSON 对象", ErrInvalidBusinessCommand)
	}
	return nil
}

// run 是执行主体：分片有界并发下发，逐实例收敛结果。
func (s *BusinessBatchService) run(
	ctx context.Context,
	resolved *BusinessResolvedTarget,
	req BusinessBatchRequest,
	actions map[uint]BusinessAction,
	progress func(BusinessBatchProgress),
) *BusinessBatchResponse {
	total := resolved.Count()
	resp := &BusinessBatchResponse{
		RequestID: req.RequestID,
		Total:     total,
		Results:   make([]BusinessInstanceResult, total),
	}

	// 原始载荷沿用同一信封；写通道逐目标补受信上下文。
	payload := string(req.Payload)

	conc := s.concurrency
	if conc <= 0 {
		conc = BusinessBatchConcurrency
	}
	sem := make(chan struct{}, conc)
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	done := 0
	var frames chan BusinessBatchProgress
	var framesDone chan struct{}
	if progress != nil {
		// 容量覆盖本批全部中间帧，持锁登记顺序时不会等待回调。
		frames = make(chan BusinessBatchProgress, total/s.progressEveryOr())
		framesDone = make(chan struct{})
		go func() {
			defer close(framesDone)
			for frame := range frames {
				progress(frame)
			}
		}()
	}
	finishProgress := func() {
		if frames != nil {
			close(frames)
			<-framesDone
			progress(progressOf(resp))
		}
	}
	for i := range resolved.Instances {
		inst := resolved.Instances[i]
		// 拿 token 之前检查取消：客户端「取消」不该继续抢占新实例（已下发的照旧完成）。
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			// 未派发的实例统一记 skipped；需与并发进度快照共用同一把锁。
			mu.Lock()
			for j := i; j < total; j++ {
				resp.Results[j] = BusinessInstanceResult{
					InstanceID: resolved.Instances[j].ID,
					Status:     BusinessInstanceSkipped,
					Error:      "调用已取消，未下发",
				}
			}
			mu.Unlock()
			wg.Wait()
			s.aggregate(resp)
			finishProgress()
			return resp
		}

		wg.Add(1)
		go func(idx int, target model.Instance) {
			defer wg.Done()
			defer func() { <-sem }()

			result := s.runOne(ctx, target, req, actions[target.ID], payload)
			mu.Lock()
			resp.Results[idx] = result
			done++
			// 快照入队顺序与完成顺序一致，回调由单一的锁外消费协程触发。
			if frames != nil && done%s.progressEveryOr() == 0 && done < total {
				frames <- progressOf(resp)
			}
			mu.Unlock()
		}(i, inst)
	}
	wg.Wait()

	s.aggregate(resp)
	finishProgress()
	return resp
}

// progressEveryOr 返回进度批次粒度（零值兜底，避免除零）。
func (s *BusinessBatchService) progressEveryOr() int {
	if s.progressEvery <= 0 {
		return BusinessBatchProgressBatch
	}
	return s.progressEvery
}

// runOne 对单实例下发业务命令并归类结果。
//
// 分类规则（§6.2）：
//   - 实例非 RUNNING        → offline（未下发）
//   - 节点未连入连接池      → offline（未下发）
//   - 下发超时或结果未知    → timeout（待确认）
//   - 明确无法执行          → failed
//   - 回执成功              → success
func (s *BusinessBatchService) runOne(ctx context.Context, inst model.Instance, req BusinessBatchRequest, action BusinessAction, payload string) BusinessInstanceResult {
	started := s.now()
	out := BusinessInstanceResult{InstanceID: inst.ID}

	// 离线判定优先于一切：未下发的实例不该算「失败」，否则运营会误以为服务端拒绝。
	if inst.Status != model.InstanceStatusRunning {
		out.Status = BusinessInstanceOffline
		out.Error = fmt.Sprintf("实例未运行（当前状态 %s）", inst.Status)
		out.DurationMs = s.now().Sub(started).Milliseconds()
		return out
	}
	if s.biz == nil {
		out.Status = BusinessInstanceSkipped
		out.Error = "业务通道未初始化"
		out.DurationMs = s.now().Sub(started).Milliseconds()
		return out
	}

	// 单实例超时用独立 context：超时只影响这一台，不牵连同批其他实例。
	cctx, cancel := context.WithTimeout(ctx, s.instanceTimeout)
	defer cancel()

	type outcome struct {
		res *BusinessResult
		err error
	}
	// 每台目标的服务端动作风险独立选择派发通道，批次确认风险不参与选择。
	ch := make(chan outcome, 1)
	go func() {
		var (
			res *BusinessResult
			err error
		)
		switch action.Risk {
		case BusinessActionRiskRead:
			res, err = s.biz.Dispatch(inst.ID, action.Domain, action.Action, payload)
		case BusinessActionRiskWrite, BusinessActionRiskDestructive:
			res, err = s.biz.dispatchBatchWrite(inst.ID, action.Domain, action.Action, businessBatchWritePayload(payload), req.writeContext(inst.Node.UUID))
		default:
			err = ErrBusinessActionForbidden
		}
		ch <- outcome{res: res, err: err}
	}()

	select {
	case <-cctx.Done():
		out.Status = BusinessInstanceTimeout
		out.Error = fmt.Sprintf("下发后 %s 内未收到回执", s.instanceTimeout)
		out.DurationMs = s.now().Sub(started).Milliseconds()
		return out
	case got := <-ch:
		out.DurationMs = s.now().Sub(started).Milliseconds()
		if got.err != nil {
			// 硬错误（实例不存在 / payload 非法）按 failed 计：确实是本实例执行不了。
			out.Status = BusinessInstanceFailed
			out.Error = got.err.Error()
			return out
		}
		available, outcome := got.res.AuditOutcome()
		switch {
		case available:
			out.Status = BusinessInstanceSuccess
			out.Output = got.res.Output
		case outcome == BusinessOutcomeUnavailable:
			out.Status = BusinessInstanceOffline
			out.Error = got.res.Error
		case outcome == BusinessOutcomeUnknown:
			// 宿主或传输未能证明动作失败，沿用 timeout 状态表示结果待确认。
			out.Status = BusinessInstanceTimeout
			out.Error = "业务动作结果未知，请核实后再决定是否重试"
		case outcome == BusinessOutcomeFailed:
			out.Status = BusinessInstanceFailed
			out.Error = got.res.Error
		default:
			out.Status = BusinessInstanceFailed
			out.Error = "业务动作执行失败"
		}
		return out
	}
}

// businessOfflineReasons 是 BusinessService 降级文案中代表「未下发」的几种。
//
// 用文案匹配而非错误码是本项目既有现实（BusinessResult 只有 Error 字符串，
// 「降级即默认」就是这样表达的）。集中在一处便于将来引入结构化原因后统一替换。
var businessOfflineReasons = map[string]struct{}{
	"节点未连接": {},
	"节点不存在": {},
}

// isBusinessOfflineReason 判断降级原因是否属于「目标不可达（未下发）」。
func isBusinessOfflineReason(reason string) bool {
	_, ok := businessOfflineReasons[reason]
	return ok
}

// aggregate 汇总各状态计数（results 已按 target 顺序填好）。
func (s *BusinessBatchService) aggregate(resp *BusinessBatchResponse) {
	resp.Succeeded, resp.Failed, resp.Offline, resp.Timeout, resp.Skipped = 0, 0, 0, 0, 0
	for _, r := range resp.Results {
		switch r.Status {
		case BusinessInstanceSuccess:
			resp.Succeeded++
		case BusinessInstanceFailed:
			resp.Failed++
		case BusinessInstanceOffline:
			resp.Offline++
		case BusinessInstanceTimeout:
			resp.Timeout++
		case BusinessInstanceSkipped:
			resp.Skipped++
		}
	}
}

// progressOf 由当前结果集构造进度帧（调用方须保证 results 在锁内读取或已全部写完）。
func progressOf(resp *BusinessBatchResponse) BusinessBatchProgress {
	p := BusinessBatchProgress{Total: resp.Total}
	for _, r := range resp.Results {
		// 空状态表示该槽位尚未完成（并发填充中），不计入 done。
		if r.Status == "" {
			continue
		}
		p.Done++
		switch r.Status {
		case BusinessInstanceSuccess:
			p.Succeeded++
		case BusinessInstanceFailed:
			p.Failed++
		case BusinessInstanceOffline:
			p.Offline++
		case BusinessInstanceTimeout:
			p.Timeout++
		case BusinessInstanceSkipped:
			p.Skipped++
		}
	}
	return p
}

// businessBatchWritePayload 将旧客户端写请求中的 null 视为空信封；读请求仍透传。
func businessBatchWritePayload(payload string) string {
	if strings.TrimSpace(payload) == "null" {
		return ""
	}
	return payload
}

// writeContext 在预检和实际派发使用相同的可信写信封。
func (req BusinessBatchRequest) writeContext(nodeUUID string) WriteContext {
	return WriteContext{
		TaskID: req.RequestID, Operator: req.Operator, OperatorID: req.OperatorID,
		NodeID: nodeUUID, Reason: req.Reason,
	}
}

// businessBatchRequestDigest 计算「这组请求参数」的指纹，用于幂等冲突检测。
//
// 覆盖目标集合 + 业务信封 + payload + reason：任一变化都说明「同一个 requestId 被用在了
// 不同的事情上」，必须拒绝而不是静默返回旧结果——那样调用方会以为新请求已生效。
func businessBatchRequestDigest(target BusinessTarget, req BusinessBatchRequest) string {
	canonical := struct {
		GroupIDs           []uint               `json:"groupIds"`
		IncludeDescendants bool                 `json:"includeDescendants"`
		InstanceIDs        []uint               `json:"instanceIds"`
		Filters            *BusinessBatchFilter `json:"filters"`
		Domain             string               `json:"domain"`
		Action             string               `json:"action"`
		Payload            json.RawMessage      `json:"payload"`
		Reason             string               `json:"reason"`
	}{
		GroupIDs:           canonicalInstanceIDs(target.GroupIDs),
		IncludeDescendants: target.IncludeDescendants,
		InstanceIDs:        canonicalInstanceIDs(target.InstanceIDs),
		Filters:            target.Filters,
		Domain:             req.Domain,
		Action:             req.Action,
		Payload:            req.Payload,
		Reason:             req.Reason,
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		// 序列化失败不该让请求通过幂等闸：用随机值使每次都被视为新请求（宁可重复执行也不误回放）。
		return fmt.Sprintf("marshal-error:%d", time.Now().UnixNano())
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// idempotencyKey 构造幂等键：调用者身份 + requestId。
//
// 加上身份前缀是刻意的：不同调用方偶然生成同一个 requestId 时，
// 后者不该拿到前者的结果（那是跨租户信息泄漏）。
func idempotencyKey(issuerKey, requestID string) string {
	return issuerKey + "\x00" + requestID
}

// beginIdempotent 在完成当前授权后认领记录，同一操作仅由先到的调用派发。
func (s *BusinessBatchService) beginIdempotent(issuerKey, requestID, digest string, binding businessBatchBinding) (*idempotencyRecord, bool, error) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	s.evictExpiredLocked()

	key := idempotencyKey(issuerKey, requestID)
	rec, ok := s.idem[key]
	if !ok {
		rec = &idempotencyRecord{digest: digest, binding: binding, finished: make(chan struct{})}
		s.idem[key] = rec
		return rec, true, nil
	}
	if rec.digest != digest {
		return nil, false, ErrBusinessIdempotencyKeyReused
	}
	if rec.binding.instancesHash != binding.instancesHash {
		return nil, false, ErrBusinessTargetChanged
	}
	if rec.binding != binding {
		return nil, false, ErrBusinessTokenInvalid
	}
	return rec, false, nil
}

// finishIdempotent 发布首次执行结果，唤醒等待重放的调用。
func (s *BusinessBatchService) finishIdempotent(rec *idempotencyRecord, resp *BusinessBatchResponse) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	rec.response = resp
	rec.createdAt = s.now()
	close(rec.finished)
}

// abortIdempotent 放弃首次登记:确认/风险校验失败的执行不产生结果。
// 唤醒可能已存在的同号等待方(按同一校验错误失败),并删除记录——
// 校验取决于当前状态,后续同号重试应重新评估而非被本次失败永久占住键位。
func (s *BusinessBatchService) abortIdempotent(issuerKey, requestID string, rec *idempotencyRecord, cause error) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	key := idempotencyKey(issuerKey, requestID)
	if cur, ok := s.idem[key]; ok && cur == rec {
		delete(s.idem, key)
	}
	rec.validationErr = cause
	close(rec.finished)
}

// evictExpiredLocked 清理超出幂等窗口的记录（调用方须持锁）。
func (s *BusinessBatchService) evictExpiredLocked() {
	cutoff := s.now().Add(-BusinessBatchIdempotencyWindow)
	for key, rec := range s.idem {
		if rec.response != nil && rec.createdAt.Before(cutoff) {
			delete(s.idem, key)
		}
	}
}

// IdempotencyWindowSize 返回当前内存中的幂等记录数（诊断/测试）。
func (s *BusinessBatchService) IdempotencyWindowSize() int {
	if s == nil {
		return 0
	}
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	return len(s.idem)
}

// BusinessBatchErrorCode 把服务层错误映射为契约错误码与 HTTP 状态码（§8）。
//
// 集中一处映射，避免路由与流式分支各自维护一套（那是最容易漂移的地方）。
func BusinessBatchErrorCode(err error) (code string, status int) {
	switch {
	case err == nil:
		return "", 200
	case errors.Is(err, ErrBusinessTargetEmpty):
		return "TARGET_EMPTY", 400
	case errors.Is(err, ErrBusinessTargetUnspecified):
		return "TARGET_EMPTY", 400
	case errors.Is(err, ErrBusinessTargetChanged):
		return "TARGET_CHANGED", 409
	case errors.Is(err, ErrBusinessTokenExpired):
		return "TOKEN_EXPIRED", 409
	case errors.Is(err, ErrBusinessTokenInvalid):
		return "TOKEN_EXPIRED", 409
	case errors.Is(err, ErrBusinessTokenMismatch):
		return "TOKEN_MISMATCH", 403
	case errors.Is(err, ErrBusinessActionForbidden):
		return "BUSINESS_ACTION_FORBIDDEN", 403
	case errors.Is(err, ErrBusinessConfirmationRequired):
		return "CONFIRMATION_REQUIRED", 409
	case errors.Is(err, ErrBusinessReasonRequired):
		return "REASON_REQUIRED", 400
	case errors.Is(err, ErrBusinessIdempotencyKeyReused):
		return "IDEMPOTENCY_KEY_REUSED", 409
	case errors.Is(err, ErrInvalidBusinessCommand):
		return "INVALID_REQUEST", 400
	}
	return "INTERNAL_ERROR", 500
}

// logBusinessBatchSummary 记录批量执行摘要（通道维度，不含业务 payload/output）。
func logBusinessBatchSummary(resp *BusinessBatchResponse, risk string) {
	if resp == nil {
		return
	}
	slog.Info("业务批量执行完成",
		"requestId", resp.RequestID,
		"risk", risk,
		"total", resp.Total,
		"succeeded", resp.Succeeded,
		"failed", resp.Failed,
		"offline", resp.Offline,
		"timeout", resp.Timeout,
		"skipped", resp.Skipped,
	)
}
