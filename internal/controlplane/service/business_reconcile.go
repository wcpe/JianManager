package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 业务对账协调接口。
//
// 核心原则（规格 §2）：
//
//	**JM 只做摆渡，不做差异计算。**
//
// 差异计算属于业务台。控制面先收敛目标范围，再逐目标核验服务端策略明确为 READ，
// 然后并发下发并逐实例透传插件 output。不预设业务动作、不解析快照、不落库；
// 幂等重放例外地在有界窗口内保留快照。已登记的写动作也不能通过对账绕过写权限和二次确认。

const (
	// BusinessReconcileConcurrency 单次对账并发默认值（规格 §5：默认 20，避免打爆 Worker）。
	BusinessReconcileConcurrency = 20
	// BusinessReconcileInstanceTimeout 单实例对账超时，**比批量命令的 30s 宽松**（规格 §5：
	// 快照可能慢）。超时只影响该台实例，不牵连同批其他实例。
	BusinessReconcileInstanceTimeout = 60 * time.Second
	// BusinessReconcileIdempotencyWindow 幂等窗口（与批量命令一致：24 小时）。
	BusinessReconcileIdempotencyWindow = 24 * time.Hour
	// businessReconcileMaxTargets 单次对账目标数上限。
	// 与批量命令同量级：对账的响应体更大，但仍需一个硬上限防止单请求打爆 CP。
	businessReconcileMaxTargets = businessBatchMaxTargets
	// businessReconcileIdempotencyMaxRecords 内存中保留的幂等记录条数上限。
	//
	// 【为什么必须设上限】规格 §5 要求「不缓存、不在内存里堆积快照」，而幂等重放
	// （§4「建议保留」）**天然要求**把上次的快照留在内存里——两条要求直接冲突。
	// 折中是给幂等记录一个硬的条数上限：既保留「超时重试能拿回同一批快照」的能力，
	// 又保证最坏情况下的内存占用是常数而非随调用量线性增长。
	//
	// 容量紧张时只淘汰最早完成的记录；若全在途，新请求须稍后重试。
	businessReconcileIdempotencyMaxRecords = 128
)

// ErrBusinessReconcileWriteAction 表示服务端已登记该动作，但其风险级别不适用于只读对账。
var ErrBusinessReconcileWriteAction = errors.New("对账通道只接受服务端策略明确为只读的动作")

// ErrBusinessReconcileBusy 表示幂等窗口已满且没有可淘汰的完成项。
var ErrBusinessReconcileBusy = errors.New("对账并发容量暂满，请稍后重试")

// BusinessReconcileRequest 已校验的对账请求（服务层入参）。
//
// 与 BusinessBatchRequest 刻意分开：对账没有 confirmToken / reason / actionRisk，
// 少一层「字段在语义上不适用」的解读成本。
type BusinessReconcileRequest struct {
	// Target 目标选择（复用的目标解析）。
	Target BusinessTarget
	// Domain / Action 业务信封。Action 由调用方指定，JM 不预设。
	Domain string
	Action string
	// Payload 不透明载荷（原样下发，不做写上下文注入）。
	Payload json.RawMessage
	// RequestID 必填幂等键。
	RequestID string
	// IssuerKey 调用者身份键（幂等键作用域，防跨调用方读到彼此的快照）。
	IssuerKey string
}

// BusinessReconcileResult 单实例对账结果（对应 ReconcileResponse.results 项）。
//
// 与 BusinessInstanceResult 的差异：这里用 success 布尔而非五态 status。
// 为什么不在契约上加第二个枚举：对账的结果只有「拿到快照」和「没拿到」两种，
// 调用方据此决定要不要重试；细分「离线/超时/失败」的动机是运营处置，
// 而那部分信息已经在 error 文本里给足了。
type BusinessReconcileResult struct {
	InstanceID uint `json:"instanceId"`
	Success    bool `json:"success"`
	// Output 插件返回的原始快照，**JM 不解析**（json.RawMessage 原样搬运）。
	Output json.RawMessage `json:"output,omitempty"`
	// Error 失败原因（INSTANCE_OFFLINE / INSTANCE_TIMEOUT / 探针降级文案等）。
	Error      string `json:"error,omitempty"`
	DurationMs int64  `json:"durationMs"`
}

// BusinessReconcileResponse 对账响应（对应 ReconcileResponse schema）。
//
// 只有 requestId + results 两个字段，与契约严格一致——规格不要求汇总计数，
// 加上去会让调用方误以为 JM 对结果有「语义」，而它只是搬运工。
type BusinessReconcileResponse struct {
	RequestID string `json:"requestId"`
	// Results 逐实例结果，顺序与解析后的目标实例顺序（ID 升序）一致。
	Results []BusinessReconcileResult `json:"results"`
	// IdempotentReplay 标记本次响应是幂等重放（非契约字段，omitempty 不污染正常响应）。
	IdempotentReplay bool `json:"idempotentReplay,omitempty"`
}

// SuccessfulCount 返回成功实例数（路由层流式 done 帧用；不作为契约字段）。
func (r *BusinessReconcileResponse) SuccessfulCount() int {
	if r == nil {
		return 0
	}
	n := 0
	for _, item := range r.Results {
		if item.Success {
			n++
		}
	}
	return n
}

// reconcileIdempotencyRecord 是一次对账的幂等快照。
//
// 【为什么对账也要幂等】规格 §4 表里对账的幂等一栏是「建议保留」。保留的理由是
// 调用方超时重试时能拿到同一批快照，避免「第一次成功第二次部分失败」让业务台
// 以为数据不一致。记录存在内存，进程重启即失（与批量命令同一取舍）。
type reconcileIdempotencyRecord struct {
	digest   string
	ready    chan struct{}
	response *BusinessReconcileResponse

	// 已发给调用方的回执可先超时；底层派发返回前仍须保留认领。
	activeDispatches int
	completedAt      time.Time
}

// canEvict 仅在持有幂等锁时读取。结果已可读不等于底层派发已结束。
func (r *reconcileIdempotencyRecord) canEvict() bool {
	return r.response != nil && r.activeDispatches == 0
}

// BusinessReconcileService 业务对账服务。
//
// 【为什么不复用一个 *BusinessBatchService 实例】它对写语义有硬编码假设：
// 执行前必须过 confirmToken 与风险分级、payload 必须是对象、非 READ 动作要注入写上下文。
// 这些在对账场景下全是错的。因此本服务**复用它的组件**（目标解析器、BusinessService
// 通道、错误映射的口径），而不是复用它的流程。
type BusinessReconcileService struct {
	db       *gorm.DB
	biz      *BusinessService
	resolver *BusinessTargetResolver

	concurrency     int
	instanceTimeout time.Duration
	now             func() time.Time

	// dispatch 下发一次只读业务命令（默认为 biz.DispatchWithTimeout）。
	//
	// 抽成字段不只是为了测试：对账的单实例超时（60s）必须真正传到 gRPC 层，
	// 否则会被 BusinessService 内部的 8s 单命令超时先掐断，规格 §5 的 60s 形同虚设。
	dispatch func(instanceID uint, domain, action, payloadJSON string, timeout time.Duration) (*BusinessResult, error)

	// idemMax 幂等记录条数上限（见 businessReconcileIdempotencyMaxRecords）。
	idemMax int
	idemMu  sync.Mutex
	idem    map[string]*reconcileIdempotencyRecord
}

// NewBusinessReconcileService 创建业务对账服务。
func NewBusinessReconcileService(db *gorm.DB, biz *BusinessService) *BusinessReconcileService {
	s := &BusinessReconcileService{
		db:              db,
		biz:             biz,
		resolver:        NewBusinessTargetResolver(db),
		concurrency:     BusinessReconcileConcurrency,
		instanceTimeout: BusinessReconcileInstanceTimeout,
		now:             time.Now,
		idemMax:         businessReconcileIdempotencyMaxRecords,
		idem:            make(map[string]*reconcileIdempotencyRecord),
	}
	if biz != nil {
		s.dispatch = biz.DispatchWithTimeout
	}
	return s
}

// SetConcurrency 覆盖并发度（测试/运维调参用）。
func (s *BusinessReconcileService) SetConcurrency(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.concurrency = n
}

// SetInstanceTimeout 覆盖单实例超时（默认 60s，独立于批量命令的 30s）。
func (s *BusinessReconcileService) SetInstanceTimeout(d time.Duration) {
	if s == nil || d <= 0 {
		return
	}
	s.instanceTimeout = d
}

// SetClock 覆盖时钟（测试用）。
func (s *BusinessReconcileService) SetClock(now func() time.Time) {
	if s == nil || now == nil {
		return
	}
	s.now = now
}

// SetIdempotencyMaxRecords 覆盖幂等记录条数上限，不追溯缩减已占用的配额。
func (s *BusinessReconcileService) SetIdempotencyMaxRecords(n int) {
	if s == nil || n <= 0 {
		return
	}
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	if len(s.idem) <= n {
		s.idemMax = n
	}
}

// Resolver 暴露目标解析器（与批量命令同一实例口径）。
func (s *BusinessReconcileService) Resolver() *BusinessTargetResolver {
	if s == nil {
		return nil
	}
	return s.resolver
}

// Reconcile 同步执行对账，返回逐实例原始快照。
//
// progress 为 nil 时不同步推送（同步模式）；非 nil 时每完成一个实例回调一次，
// 供流式处理器逐实例下发（规格 §5「流式返回」）。
//
// 【回调的并发约定】回调在**各实例的工作协程内**调用（并发度 = 服务并发度），
// 因此实现必须同时满足两条：
//   - 线程安全（不同实例的回调可能同时发生，顺序也不保证）；
//   - 非阻塞（每次回调占住一个并发槽位，慢回调会直接拖慢对账本身）。
//
// 流式处理器用「带缓冲 channel + 非阻塞投递」满足这两条（见 router 层）。
func (s *BusinessReconcileService) Reconcile(
	ctx context.Context,
	req BusinessReconcileRequest,
	scope BusinessTargetScope,
	progress func(BusinessReconcileResult),
) (*BusinessReconcileResponse, error) {
	if s == nil {
		return nil, fmt.Errorf("业务对账服务未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// ① 参数校验（最便宜的拒法放最前）。
	if strings.TrimSpace(req.RequestID) == "" {
		return nil, fmt.Errorf("%w: requestId 必填", ErrInvalidBusinessCommand)
	}
	if strings.TrimSpace(req.Domain) == "" || strings.TrimSpace(req.Action) == "" {
		return nil, ErrInvalidBusinessCommand
	}

	// 幂等重放也是一次快照读取，必须按本次调用者范围及策略重新校验。
	resolved, err := s.prepareTarget(req.Target, scope)
	if err != nil {
		return nil, err
	}
	action, err := s.guardReadOnlyAction(resolved, req.Domain, req.Action)
	if err != nil {
		return nil, err
	}
	req.Domain, req.Action = action.Domain, action.Action

	// 只有通过前置检查才能占用或读取幂等记录；目标变化时不能回放旧快照。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	digest := businessReconcileRequestDigest(req, resolved.Hash())
	record, owner, err := s.beginIdempotent(req.IssuerKey, req.RequestID, digest)
	if err != nil {
		return nil, err
	}
	if !owner {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-record.ready:
			// 关闭 ready 发布不可修改的快照；等待者不参与派发或写回。
			replay := cloneReconcileResponse(record.response)
			replay.IdempotentReplay = true
			if progress != nil {
				for _, item := range replay.Results {
					progress(item)
				}
			}
			return replay, nil
		}
	}

	resp := s.run(ctx, resolved, req, record, progress)
	s.finishIdempotent(record, resp)
	logBusinessReconcileSummary(resp)
	return resp, nil
}

// prepareTarget 解析目标并做规模上限判定。
func (s *BusinessReconcileService) prepareTarget(target BusinessTarget, scope BusinessTargetScope) (*BusinessResolvedTarget, error) {
	resolved, err := s.resolver.ResolveScoped(target, scope)
	if err != nil {
		return nil, err
	}
	if resolved.Count() == 0 {
		return nil, ErrBusinessTargetEmpty
	}
	if resolved.Count() > businessReconcileMaxTargets {
		return nil, fmt.Errorf("对账目标数 %d 超过上限 %d", resolved.Count(), businessReconcileMaxTargets)
	}
	return resolved, nil
}

// guardReadOnlyAction 在派发前校验全部范围内目标。动作策略按实例登记，
// 同名动作不能借用其他实例的分类，实例状态和探针连接也不参与授权。
func (s *BusinessReconcileService) guardReadOnlyAction(resolved *BusinessResolvedTarget, domain, action string) (BusinessAction, error) {
	if s.biz == nil {
		return BusinessAction{}, ErrBusinessActionForbidden
	}
	var canonical BusinessAction
	var hasWrite bool
	for _, inst := range resolved.Instances {
		decision, err := s.biz.ResolveAction(inst.ID, domain, action)
		if err != nil {
			return BusinessAction{}, err
		}
		switch decision.Risk {
		case BusinessActionRiskRead:
			canonical = decision
		case BusinessActionRiskWrite, BusinessActionRiskDestructive:
			// 仍检查其余目标：策略缺失优先报未授权，不能受排序影响。
			hasWrite = true
		default:
			return BusinessAction{}, ErrBusinessActionForbidden
		}
	}
	if hasWrite {
		return BusinessAction{}, ErrBusinessReconcileWriteAction
	}
	return canonical, nil
}

// run 是执行主体：有界并发下发，逐实例收敛结果。
//
// 与批量命令 run 的差异：
//   - 结果只有 success 布尔（不是五态），因为调用方只需要知道「有没有拿到快照」；
//   - 每完成一个实例就回调一次 progress（对账要逐实例流式，不是按批）；
//   - 不做汇总计数（契约不含）。
func (s *BusinessReconcileService) run(
	ctx context.Context,
	resolved *BusinessResolvedTarget,
	req BusinessReconcileRequest,
	record *reconcileIdempotencyRecord,
	progress func(BusinessReconcileResult),
) *BusinessReconcileResponse {
	total := resolved.Count()
	resp := &BusinessReconcileResponse{
		RequestID: req.RequestID,
		Results:   make([]BusinessReconcileResult, total),
	}
	payload := strings.TrimSpace(string(req.Payload))

	conc := s.concurrency
	if conc <= 0 {
		conc = BusinessReconcileConcurrency
	}
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup

	for i := range resolved.Instances {
		inst := resolved.Instances[i]
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			// 已取消：未派发的实例填明确错误，保证 results 长度与目标一致。
			for j := i; j < total; j++ {
				resp.Results[j] = BusinessReconcileResult{
					InstanceID: resolved.Instances[j].ID,
					Error:      "调用已取消，未下发",
				}
				if progress != nil {
					progress(resp.Results[j])
				}
			}
			wg.Wait()
			return resp
		}

		wg.Add(1)
		go func(idx int, target model.Instance) {
			defer wg.Done()
			defer func() { <-sem }()
			result := s.runOne(ctx, target, req, payload, record)
			resp.Results[idx] = result
			// 逐实例回调：对账的流式语义是「拿到一个推一个」，不是按批。
			if progress != nil {
				progress(result)
			}
		}(i, inst)
	}
	wg.Wait()
	return resp
}

// runOne 对单实例下发读动作并归类结果。
//
// 分类规则（与批量命令的 offline 口径一致，保证运营看到的是同一套词）：
//   - 实例非 RUNNING              → 明确错误（未下发）；
//   - 节点未连 / 探针未连         → 明确错误（未下发）；
//   - 超过单实例超时              → INSTANCE_TIMEOUT；
//   - 探针回执失败                → 回执里的原始原因；
//   - 回执成功                    → output 原样透传（json.RawMessage，不解析）。
func (s *BusinessReconcileService) runOne(
	ctx context.Context, inst model.Instance, req BusinessReconcileRequest, payload string, record *reconcileIdempotencyRecord,
) BusinessReconcileResult {
	started := s.now()
	out := BusinessReconcileResult{InstanceID: inst.ID}
	elapsed := func() int64 { return s.now().Sub(started).Milliseconds() }

	if inst.Status != model.InstanceStatusRunning {
		out.Error = fmt.Sprintf("INSTANCE_OFFLINE: 实例未运行（当前状态 %s）", inst.Status)
		out.DurationMs = elapsed()
		return out
	}
	if s.biz == nil || s.dispatch == nil {
		out.Error = "业务通道未初始化"
		out.DurationMs = elapsed()
		return out
	}

	// 单实例超时用独立 context：超时只影响这一台，不牵连同批其他实例（规格 §7 验收 4）。
	cctx, cancel := context.WithTimeout(ctx, s.instanceTimeout)
	defer cancel()

	type outcome struct {
		res *BusinessResult
		err error
	}
	ch := make(chan outcome, 1)
	s.updateActiveDispatches(record, 1)
	go func() {
		// 只读动作走纯透传（不注入写上下文）——对账是读，注入 operator/taskId
		// 会污染插件侧流水，且写上下文是「高危写」的审计约定。
		//
		// 超时同样传给业务层：否则它内部的 8s 单命令超时会先掐断，
		// 使这里配的 60s 成为不可达的上限。
		res, err := s.dispatch(inst.ID, req.Domain, req.Action, payload, s.instanceTimeout)
		s.updateActiveDispatches(record, -1)
		ch <- outcome{res: res, err: err}
	}()

	select {
	case <-cctx.Done():
		out.Error = fmt.Sprintf("INSTANCE_TIMEOUT: 下发后 %s 内未收到回执", s.instanceTimeout)
		out.DurationMs = elapsed()
		return out
	case got := <-ch:
		out.DurationMs = elapsed()
		if got.err != nil {
			out.Error = got.err.Error()
			return out
		}
		switch {
		case got.res == nil:
			out.Error = "无业务响应"
		case got.res.Available:
			out.Success = true
			// 原样搬运：不 unmarshal、不校验结构、不做任何差异计算。
			out.Output = got.res.Output
		case isBusinessOfflineReason(got.res.Error):
			// 节点未连 / 探针未连：语义上是「没下发」，与 offline 同一口径。
			out.Error = "INSTANCE_OFFLINE: " + got.res.Error
		default:
			out.Error = got.res.Error
		}
		return out
	}
}

// businessReconcileRequestDigest 计算对账请求参数指纹（幂等冲突检测）。
//
// 除原始选择器和业务信封外，还绑定当前范围内的实际目标集合。
// 同一选择器可能因范围或分组变更而命中不同目标，此时不能拿旧快照对账。
func businessReconcileRequestDigest(req BusinessReconcileRequest, targetHash string) string {
	canonical := struct {
		GroupIDs           []uint               `json:"groupIds"`
		IncludeDescendants bool                 `json:"includeDescendants"`
		InstanceIDs        []uint               `json:"instanceIds"`
		Filters            *BusinessBatchFilter `json:"filters"`
		TargetHash         string               `json:"targetHash"`
		Domain             string               `json:"domain"`
		Action             string               `json:"action"`
		Payload            json.RawMessage      `json:"payload"`
	}{
		GroupIDs:           canonicalInstanceIDs(req.Target.GroupIDs),
		IncludeDescendants: req.Target.IncludeDescendants,
		InstanceIDs:        canonicalInstanceIDs(req.Target.InstanceIDs),
		Filters:            req.Target.Filters,
		TargetHash:         targetHash,
		Domain:             req.Domain,
		Action:             req.Action,
		Payload:            req.Payload,
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		// 序列化失败不该让请求通过幂等闸：用随机值使每次都被视为新请求
		// （宁可重复拉一次快照，也不误回放上一次的快照）。
		return fmt.Sprintf("marshal-error:%d", time.Now().UnixNano())
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// beginIdempotent 原子认领幂等键；已认领的同指纹请求只能等待结果。
func (s *BusinessReconcileService) beginIdempotent(issuerKey, requestID, digest string) (*reconcileIdempotencyRecord, bool, error) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	s.evictExpiredLocked()

	key := idempotencyKey(issuerKey, requestID)
	if rec, ok := s.idem[key]; ok {
		if rec.digest != digest {
			return nil, false, ErrBusinessIdempotencyKeyReused
		}
		return rec, false, nil
	}
	if len(s.idem) >= s.idemMax && !s.evictOldestCompletedLocked() {
		return nil, false, ErrBusinessReconcileBusy
	}
	rec := &reconcileIdempotencyRecord{digest: digest, ready: make(chan struct{})}
	s.idem[key] = rec
	return rec, true, nil
}

// cloneReconcileResponse 复制回放快照，不解析不透明的输出，也不与其他调用方共享可变字节。
func cloneReconcileResponse(resp *BusinessReconcileResponse) *BusinessReconcileResponse {
	copy := *resp
	copy.Results = slices.Clone(resp.Results)
	for i := range copy.Results {
		copy.Results[i].Output = slices.Clone(copy.Results[i].Output)
	}
	return &copy
}

// finishIdempotent 只由认领者发布一次；回放读取不写回记录。
func (s *BusinessReconcileService) finishIdempotent(rec *reconcileIdempotencyRecord, resp *BusinessReconcileResponse) {
	cache := cloneReconcileResponse(resp)
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	rec.response = cache
	if rec.canEvict() {
		rec.completedAt = s.now()
	}
	close(rec.ready)
}

// updateActiveDispatches 跟踪本地派发的生命周期；在回执先超时时仍保护认领。
func (s *BusinessReconcileService) updateActiveDispatches(rec *reconcileIdempotencyRecord, delta int) {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	rec.activeDispatches += delta
	if rec.canEvict() {
		rec.completedAt = s.now()
	}
}

// evictExpiredLocked 只清理已经完全结束的超窗记录（调用方须持锁）。
func (s *BusinessReconcileService) evictExpiredLocked() {
	cutoff := s.now().Add(-BusinessReconcileIdempotencyWindow)
	for key, rec := range s.idem {
		if rec.canEvict() && rec.completedAt.Before(cutoff) {
			delete(s.idem, key)
		}
	}
}

// evictOldestCompletedLocked 只为新请求淘汰一条完成项，绝不淘汰在途（调用方须持锁）。
func (s *BusinessReconcileService) evictOldestCompletedLocked() bool {
	var oldestKey string
	var oldestAt time.Time
	for key, rec := range s.idem {
		if rec.canEvict() && (oldestKey == "" || rec.completedAt.Before(oldestAt)) {
			oldestKey, oldestAt = key, rec.completedAt
		}
	}
	if oldestKey == "" {
		return false
	}
	delete(s.idem, oldestKey)
	return true
}

// IdempotencyWindowSize 返回当前内存中的对账幂等记录数（诊断/测试）。
func (s *BusinessReconcileService) IdempotencyWindowSize() int {
	if s == nil {
		return 0
	}
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	return len(s.idem)
}

// BusinessReconcileErrorCode 把对账错误映射为契约错误码与 HTTP 状态码。
//
// 区分无可信策略与本通道不支持已登记的写动作，其余沿用批量错误口径。
func BusinessReconcileErrorCode(err error) (code string, status int) {
	switch {
	case err == nil:
		return "", 200
	case errors.Is(err, ErrBusinessActionForbidden):
		return "BUSINESS_ACTION_FORBIDDEN", 403
	case errors.Is(err, ErrBusinessReconcileWriteAction):
		return "ACTION_UNSUPPORTED", 422
	case errors.Is(err, ErrBusinessReconcileBusy):
		return "BUSINESS_RECONCILE_BUSY", 503
	}
	return BusinessBatchErrorCode(err)
}

// logBusinessReconcileSummary 记录对账摘要（通道维度，**不含 payload/output**）。
func logBusinessReconcileSummary(resp *BusinessReconcileResponse) {
	if resp == nil {
		return
	}
	slog.Info("业务对账完成",
		"requestId", resp.RequestID,
		"total", len(resp.Results),
		"succeeded", resp.SuccessfulCount(),
	)
}
