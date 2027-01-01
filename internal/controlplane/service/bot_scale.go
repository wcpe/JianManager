package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// Bot 规模化查询/聚合/批量操作。
// 万级 Bot 下不全量序列化：列表分页、摘要走 DB 聚合，批量经 gRPC 按节点分片并发委托。

const (
	// defaultBotPageSize 列表默认每页条数。
	defaultBotPageSize = 20
	// maxBotPageSize 列表每页条数上限。
	maxBotPageSize = 100
	// maxBatchTargets 单次批量操作目标数上限，避免单请求过载。
	maxBatchTargets = 5000
	// batchConcurrency 批量委托的有界并发度。
	batchConcurrency = 16
	// maxBatchErrors 批量结果回传的失败明细上限。
	maxBatchErrors = 100
)

// BotFilter Bot 查询筛选条件，列表/摘要/批量目标解析共用。
type BotFilter struct {
	InstanceID      *uint
	StressSessionID *uint
	NodeID          *uint
	Status          *model.BotStatus
	Behavior        *string
	Keyword         string // 匹配 name 或 uuid
	// Kind 按 Bot 种类筛选（temporary / persistent）；空表示不限。
	Kind *model.BotKind
	// CreatedBefore 只匹配创建时间早于该时刻的 Bot；零值表示不限。
	// 用于「清理 N 小时前的压测残留」这类时间窗清理。
	CreatedBefore time.Time
}

// BotFilterIn 批量请求体中的筛选 DTO（JSON 可绑定），经 ToFilter 转为内部 BotFilter。
type BotFilterIn struct {
	Kind       *model.BotKind `json:"kind"`
	InstanceID *uint          `json:"instanceId"`
	NodeID     *uint          `json:"nodeId"`
	Status     *string        `json:"status"`
	Behavior   *string        `json:"behavior"`
	Keyword    string         `json:"q"`
}

// ToFilter 将请求 DTO 转为内部筛选条件。
func (in BotFilterIn) ToFilter() BotFilter {
	f := BotFilter{
		Kind:       in.Kind,
		InstanceID: in.InstanceID,
		NodeID:     in.NodeID,
		Behavior:   in.Behavior,
		Keyword:    in.Keyword,
	}
	if in.Status != nil {
		s := model.BotStatus(*in.Status)
		f.Status = &s
	}
	return f
}

// BotListQuery 分页列表查询参数。
type BotListQuery struct {
	Filter   BotFilter
	Page     int
	PageSize int
}

// BotListItem Bot 列表项：在 model.Bot 之上补一个实例名。
//
// 【为什么用服务层视图而不是给 model.Bot 加字段】model 是 AutoMigrate 的真源，
// 加一个非持久化字段会被一并映射成列。
//
// 【可见性说明——有意为之的取舍，决策记录】instanceName 会把实例名直接暴露给能读 Bot 列表的人，
// 而本列表当前没有按组收敛 scope。我们**显式接受**这一扩大，理由：改造前前端为了在列表里显示
// 实例名，是直接拉取**全量实例列表**（`GET /instances`，千级约 1MB 且带 30s 兜底轮询），
// 那等于把全部实例清单交给每一个能打开本页的人——现在暴露的反而更少、更窄。
// 若将来为本列表补上 scope 收敛，应同步复查此处。
type BotListItem struct {
	model.Bot
	InstanceName string `json:"instanceName,omitempty"`
}

// BotListResult 分页列表结果。
type BotListResult struct {
	Items    []BotListItem `json:"items"`
	Total    int64         `json:"total"`
	Page     int           `json:"page"`
	PageSize int           `json:"pageSize"`
}

// BotSummaryGroup 分组聚合的单组计数。
type BotSummaryGroup struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Total  int64  `json:"total"`
	Online int64  `json:"online"`
}

// BotSummary Bot 计数聚合结果，不含逐条 Bot。
type BotSummary struct {
	Total    int64             `json:"total"`
	ByStatus map[string]int64  `json:"byStatus"`
	GroupBy  string            `json:"groupBy,omitempty"`
	Groups   []BotSummaryGroup `json:"groups,omitempty"`
}

// BotBatchAction 批量操作动作。
type BotBatchAction string

const (
	BotBatchSetBehavior BotBatchAction = "set-behavior"
	BotBatchStart       BotBatchAction = "start"
	BotBatchStop        BotBatchAction = "stop"
	BotBatchDelete      BotBatchAction = "delete"
)

// BotBatchRequest 批量操作请求。目标由 IDs 或 Filter 二选一指定。
type BotBatchRequest struct {
	programID string // 仅由独立 Bot 自动化执行器传递。
	Action    BotBatchAction
	IDs       []uint
	Filter    *BotFilter
	Behavior  string
	Target    *string // nil 保留每个 Bot 自己的目标，空字符串显式清空。
	// AllowFleetOwned 表示这次批量操作由 **Fleet 场景自己**发起（如压测会话 Stop），
	// 允许处理 load_batch_id / stress_session_id 归属的 Bot。
	//
	// 由运营手动触发的批量 stop/delete 一律为 false：那些是「越权动别人的 Bot」，
	// Worker 会明确拒绝，此时账本也不能先改（见 Batch 里的排除逻辑）。
	// 字段不对外序列化，仅服务内部调用点可设置。
	AllowFleetOwned bool `json:"-"`
}

// BotBatchError 批量操作单条失败明细。
type BotBatchError struct {
	BotID     uint   `json:"botId"`
	ErrorCode string `json:"errorCode,omitempty"`
	Error     string `json:"error"`
}

// BotBatchResult 批量操作结果计数。
type BotBatchResult struct {
	Action    string          `json:"action"`
	Requested int             `json:"requested"`
	Succeeded int             `json:"succeeded"`
	Failed    int             `json:"failed"`
	Skipped   int             `json:"skipped"`
	Errors    []BotBatchError `json:"errors"`
}

// applyFilter 将筛选条件作用到查询，nodeID 优先匹配执行节点并兼容回退目标实例节点。
// scopeIDs 非 nil 时附加可访问实例集合谓词（跨组隔离下沉为 SQL）。
func applyFilter(q *gorm.DB, f BotFilter, scopeIDs []uint, scope bool) *gorm.DB {
	if scope {
		if len(scopeIDs) == 0 {
			// 无任何可见实例：强制空结果
			return q.Where("1 = 0")
		}
		q = q.Where("bots.instance_id IN ?", scopeIDs)
	}
	if f.InstanceID != nil {
		q = q.Where("bots.instance_id = ?", *f.InstanceID)
	}
	if f.StressSessionID != nil {
		q = q.Where("bots.stress_session_id = ?", *f.StressSessionID)
	}
	if f.NodeID != nil {
		legacyInstances := q.Session(&gorm.Session{NewDB: true}).
			Model(&model.Instance{}).
			Select("id").
			Where("node_id = ?", *f.NodeID)
		q = q.Where("bots.executor_node_id = ? OR (bots.executor_node_id IS NULL AND bots.instance_id IN (?))", *f.NodeID, legacyInstances)
	}
	if f.Status != nil {
		q = q.Where("bots.status = ?", *f.Status)
	}
	if f.Behavior != nil {
		q = q.Where("bots.behavior = ?", *f.Behavior)
	}
	if f.Keyword != "" {
		like := "%" + f.Keyword + "%"
		q = q.Where("bots.name LIKE ? OR bots.uuid LIKE ?", like, like)
	}
	if f.Kind != nil {
		q = q.Where("bots.kind = ?", *f.Kind)
	}
	if !f.CreatedBefore.IsZero() {
		q = q.Where("bots.created_at < ?", f.CreatedBefore)
	}
	return q
}

// ListPaged 分页查询 Bot，scopeIDs/scope 用于跨组隔离收敛。
func (s *BotService) ListPaged(query BotListQuery, scopeIDs []uint, scope bool) (*BotListResult, error) {
	page := query.Page
	if page < 1 {
		page = 1
	}
	size := query.PageSize
	if size < 1 {
		size = defaultBotPageSize
	}
	if size > maxBotPageSize {
		size = maxBotPageSize
	}

	base := applyFilter(s.db.Model(&model.Bot{}), query.Filter, scopeIDs, scope)

	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, fmt.Errorf("统计 Bot 总数失败: %w", err)
	}

	var items []model.Bot
	if total > 0 {
		if err := base.
			Preload("Instance.Node").
			Preload("ExecutorNode").
			Order("bots.id ASC").
			Offset((page - 1) * size).
			Limit(size).
			Find(&items).Error; err != nil {
			return nil, fmt.Errorf("查询 Bot 列表失败: %w", err)
		}
	}
	if items == nil {
		items = []model.Bot{}
	}

	// 列表也回填实时状态：否则重连/连接的 Bot 在聚合页一直显示 connecting。
	s.refreshStatuses(items)

	// 实例名已在 Preload("Instance.Node") 里，此处只是拷进视图，不产生额外查询。
	out := make([]BotListItem, len(items))
	for i := range items {
		out[i] = BotListItem{Bot: items[i], InstanceName: items[i].Instance.Name}
	}

	return &BotListResult{Items: out, Total: total, Page: page, PageSize: size}, nil
}

// ReconcileOrphanedBots 在原 Worker 重新连入时核对已失去目标实例的手动 Bot。
// 这些 Bot 没有可供心跳对账的实例，汇总页也不会逐条读取它们。
func (s *BotService) ReconcileOrphanedBots(ctx context.Context, nodeUUID string) error {
	if nodeUUID == "" {
		return nil
	}
	var bots []*model.Bot
	err := s.db.WithContext(ctx).
		Select("id", "uuid", "status", "desired_state", "desired_state_generation", "last_error").
		Where("worker_id = ? AND executor_node_id IS NULL", nodeUUID).
		Where("stress_session_id IS NULL AND load_batch_id IS NULL").
		Where("desired_state = ? AND status IN ?", model.BotDesiredRunning, []model.BotStatus{model.BotStatusConnected, model.BotStatusConnecting}).
		Where("instance_id NOT IN (?)", s.db.Model(&model.Instance{}).Select("id")).
		Find(&bots).Error
	if err != nil || len(bots) == 0 {
		return err
	}
	return s.refreshWorkerBots(ctx, nodeUUID, bots)
}

// observationNodeUUID 仅用于读取名单。目标实例已删除时，手动 Bot 可以用创建成功时
// 记录的 Worker 核对运行态。命令、重连和删除仍必须经执行节点解析器。
func observationNodeUUID(bot *model.Bot) string {
	if bot.LoadBatchID != nil {
		return ""
	}
	if bot.ExecutorNodeID != nil {
		if bot.ExecutorNode == nil || bot.ExecutorNode.ID != *bot.ExecutorNodeID {
			return ""
		}
		return bot.ExecutorNode.UUID
	}
	if bot.Instance.ID == 0 && !isFleetOwnedBot(bot) && bot.DesiredState == model.BotDesiredRunning {
		return bot.WorkerID
	}
	return bot.Instance.Node.UUID
}

// refreshStatuses 按节点聚合拉取，每个 Worker 仅一次 ListBots。预加载 Instance.Node
// 与 ExecutorNode，只有成功取得的名单才能证明运行时缺失。
func (s *BotService) refreshStatuses(bots []model.Bot) {
	byNode := map[string][]*model.Bot{}
	for i := range bots {
		if uuid := observationNodeUUID(&bots[i]); uuid != "" {
			byNode[uuid] = append(byNode[uuid], &bots[i])
		}
	}
	for uuid, group := range byNode {
		_ = s.refreshWorkerBots(context.Background(), uuid, group)
	}
}

func (s *BotService) refreshWorkerBots(ctx context.Context, uuid string, bots []*model.Bot) error {
	client, ok := s.pool.Get(uuid)
	if !ok {
		return fmt.Errorf("Worker %s 未连接", uuid)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resp, err := client.Worker.ListBots(ctx, &workerpb.ListBotsRequest{})
	if err != nil {
		return err
	}
	if resp == nil {
		return errors.New("Worker 未返回 Bot 清单")
	}
	live := make(map[string]string, len(resp.Bots))
	for _, bi := range resp.Bots {
		live[bi.GetBotUuid()] = bi.GetStatus()
	}
	for _, bot := range bots {
		status, present := live[bot.UUID]
		s.applyBotObservation(bot, status, present)
	}
	return nil
}

// Summary 计算 Bot 计数聚合，仅 DB 聚合不序列化 Bot 行。
// groupBy 为空只返回 total + byStatus；否则附加分组计数。
func (s *BotService) Summary(f BotFilter, groupBy string, scopeIDs []uint, scope bool) (*BotSummary, error) {
	summary := &BotSummary{ByStatus: map[string]int64{}}

	base := applyFilter(s.db.Model(&model.Bot{}), f, scopeIDs, scope)
	if err := base.Count(&summary.Total).Error; err != nil {
		return nil, fmt.Errorf("统计 Bot 总数失败: %w", err)
	}

	// byStatus 始终返回，供概览卡片使用
	type statusRow struct {
		Status string
		Cnt    int64
	}
	var statusRows []statusRow
	if err := applyFilter(s.db.Model(&model.Bot{}), f, scopeIDs, scope).
		Select("bots.status AS status, COUNT(*) AS cnt").
		Group("bots.status").
		Scan(&statusRows).Error; err != nil {
		return nil, fmt.Errorf("统计 Bot 状态分布失败: %w", err)
	}
	for _, r := range statusRows {
		summary.ByStatus[r.Status] = r.Cnt
	}

	if groupBy == "" {
		return summary, nil
	}
	summary.GroupBy = groupBy

	groups, err := s.summaryGroups(f, groupBy, scopeIDs, scope)
	if err != nil {
		return nil, err
	}
	summary.Groups = groups
	return summary, nil
}

// summaryGroups 按指定维度做 GROUP BY 聚合（含 online=connected 计数）。
func (s *BotService) summaryGroups(f BotFilter, groupBy string, scopeIDs []uint, scope bool) ([]BotSummaryGroup, error) {
	type groupRow struct {
		Key    string
		Total  int64
		Online int64
	}

	// online 计数：connected 状态在分组内的条数（CASE WHEN 兼容 SQLite/MySQL）
	onlineExpr := fmt.Sprintf("SUM(CASE WHEN bots.status = '%s' THEN 1 ELSE 0 END) AS online", model.BotStatusConnected)

	var keyCol, groupCol string
	switch groupBy {
	case "instance":
		keyCol = "bots.instance_id"
		groupCol = "bots.instance_id"
	case "node":
		keyCol = "COALESCE(bots.executor_node_id, instances.node_id)"
		groupCol = keyCol
	case "status":
		keyCol = "bots.status"
		groupCol = "bots.status"
	case "behavior":
		keyCol = "bots.behavior"
		groupCol = "bots.behavior"
	default:
		return nil, fmt.Errorf("不支持的分组维度: %s", groupBy)
	}

	q := applyFilter(s.db.Model(&model.Bot{}), f, scopeIDs, scope)
	if groupBy == "node" {
		q = q.Joins("JOIN instances ON instances.id = bots.instance_id")
	}

	var rows []groupRow
	if err := q.
		Select(fmt.Sprintf("%s AS key, COUNT(*) AS total, %s", keyCol, onlineExpr)).
		Group(groupCol).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("分组统计 Bot 失败: %w", err)
	}

	groups := make([]BotSummaryGroup, 0, len(rows))
	for _, r := range rows {
		groups = append(groups, BotSummaryGroup{
			Key:    r.Key,
			Label:  r.Key,
			Total:  r.Total,
			Online: r.Online,
		})
	}

	// instance/node 维度补充可读名（label）
	switch groupBy {
	case "instance":
		s.labelInstances(groups)
	case "node":
		s.labelNodes(groups)
	}
	return groups, nil
}

// labelInstances 用实例名填充 instance 分组的 label。
func (s *BotService) labelInstances(groups []BotSummaryGroup) {
	if len(groups) == 0 {
		return
	}
	ids := make([]string, 0, len(groups))
	for _, g := range groups {
		ids = append(ids, g.Key)
	}
	var rows []struct {
		ID   uint
		Name string
	}
	if err := s.db.Model(&model.Instance{}).Select("id, name").Where("id IN ?", ids).Scan(&rows).Error; err != nil {
		slog.Warn("查询实例名失败，分组 label 退化为 ID", "error", err)
		return
	}
	nameByID := map[string]string{}
	for _, r := range rows {
		nameByID[fmt.Sprintf("%d", r.ID)] = r.Name
	}
	for i := range groups {
		if name, ok := nameByID[groups[i].Key]; ok {
			groups[i].Label = name
		}
	}
}

// labelNodes 用节点名填充 node 分组的 label。
func (s *BotService) labelNodes(groups []BotSummaryGroup) {
	if len(groups) == 0 {
		return
	}
	ids := make([]string, 0, len(groups))
	for _, g := range groups {
		ids = append(ids, g.Key)
	}
	var rows []struct {
		ID   uint
		Name string
	}
	if err := s.db.Model(&model.Node{}).Select("id, name").Where("id IN ?", ids).Scan(&rows).Error; err != nil {
		slog.Warn("查询节点名失败，分组 label 退化为 ID", "error", err)
		return
	}
	nameByID := map[string]string{}
	for _, r := range rows {
		nameByID[fmt.Sprintf("%d", r.ID)] = r.Name
	}
	for i := range groups {
		if name, ok := nameByID[groups[i].Key]; ok {
			groups[i].Label = name
		}
	}
}

// resolveBatchTargets 解析批量目标 Bot（预加载实例+节点），并按可访问实例集合收敛。
// 返回 (目标 Bot 列表, skipped 数量)。skipped 为请求 IDs 中不存在或越权被剔除的数量（存在性隐藏）。
func (s *BotService) resolveBatchTargets(req BotBatchRequest, scopeIDs []uint, scope bool) ([]model.Bot, int, error) {
	var bots []model.Bot

	if len(req.IDs) > 0 {
		q := applyFilter(s.db.Model(&model.Bot{}).Preload("Instance.Node").Preload("ExecutorNode"), BotFilter{}, scopeIDs, scope)
		if err := q.Where("bots.id IN ?", req.IDs).Find(&bots).Error; err != nil {
			return nil, 0, fmt.Errorf("查询批量目标失败: %w", err)
		}
		// 请求了 N 个 id，鉴权/存在性过滤后剩 len(bots)，差额即 skipped
		skipped := len(req.IDs) - len(bots)
		if skipped < 0 {
			skipped = 0
		}
		return bots, skipped, nil
	}

	// filter 模式
	f := BotFilter{}
	if req.Filter != nil {
		f = *req.Filter
	}
	q := applyFilter(s.db.Model(&model.Bot{}).Preload("Instance.Node").Preload("ExecutorNode"), f, scopeIDs, scope)
	if err := q.Limit(maxBatchTargets + 1).Find(&bots).Error; err != nil {
		return nil, 0, fmt.Errorf("查询批量目标失败: %w", err)
	}
	return bots, 0, nil
}

// Batch 执行批量操作：解析目标 → 按节点分片 → 有界并发委托既有 per-bot RPC → 计数。
func (s *BotService) Batch(req BotBatchRequest, scopeIDs []uint, scope bool) (*BotBatchResult, error) {
	bots, skipped, err := s.resolveBatchTargets(req, scopeIDs, scope)
	if err != nil {
		return nil, err
	}
	if len(bots) > maxBatchTargets {
		return nil, fmt.Errorf("批量目标数 %d 超过上限 %d", len(bots), maxBatchTargets)
	}

	result := &BotBatchResult{
		Action:    string(req.Action),
		Requested: len(bots),
		Skipped:   skipped,
		Errors:    []BotBatchError{},
	}
	if len(bots) == 0 {
		return result, nil
	}

	// 委托前先把「本地就能判定会被 Worker 拒绝」的目标剔出去（R10）。
	//
	// Worker 对 Fleet 归属（load_batch_id / stress_session_id 非空）的 Bot 会明确拒绝
	// 旧 DeleteBot，而这类归属是**平台自己落的账**，不需要问 Worker 就知道。
	// 此前 stop / delete 先把 DB 改掉再委托：Worker 一拒，运行中的 Bot 还在跑、
	// 账本却已经「停了/删了」，后续普通查询也看不到这行——假成功。
	//
	// 但「委托失败不阻塞账本变更」是既有契约（Worker 失联的幽灵 Bot 必须还能从库里清掉），
	// 所以这里只把**确定性拒绝**的剔除，网络/未连接等失败仍按原语义处理。
	batchTargets := bots
	if !req.AllowFleetOwned {
		kept := make([]model.Bot, 0, len(bots))
		var held []uint
		defer func() {
			for _, id := range held {
				s.gameOwners.CompareAndDelete(id, "batch")
			}
		}()
		for i := range bots {
			if isFleetOwnedBot(&bots[i]) {
				result.Failed++
				if len(result.Errors) < maxBatchErrors {
					result.Errors = append(result.Errors, BotBatchError{
						BotID: bots[i].ID, ErrorCode: BotFleetManagedErrorCode, Error: ErrBotFleetManaged.Error(),
					})
				}
				continue
			}
			id := bots[i].ID
			owner, busy := s.gameOwners.LoadOrStore(id, "batch")
			if !busy {
				held = append(held, id)
			} else if req.programID == "" || owner != req.programID {
				result.Failed++
				if len(result.Errors) < maxBatchErrors {
					result.Errors = append(result.Errors, BotBatchError{BotID: id, ErrorCode: "BOT_BUSY", Error: ErrGameBusy.Error()})
				}
				continue
			}
			kept = append(kept, bots[i])
		}
		batchTargets = kept
	}

	// set-behavior 必须在 Worker 成功后再落库；其他动作保持既有账本语义（见上）。
	if req.Action != BotBatchSetBehavior && len(batchTargets) > 0 {
		if err := s.applyBatchDBChange(req, batchTargets); err != nil {
			return nil, err
		}
	}

	// 有界并发委托，按 Bot 各自所属节点路由
	var (
		mu                    sync.Mutex
		wg                    sync.WaitGroup
		sem                   = make(chan struct{}, batchConcurrency)
		successfulBehaviorIDs []uint
	)
	for i := range batchTargets {
		bot := batchTargets[i]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()

			derr := s.delegateBatchOne(req, &bot)
			if derr != nil {
				mu.Lock()
				result.Failed++
				if len(result.Errors) < maxBatchErrors {
					result.Errors = append(result.Errors, BotBatchError{
						BotID: bot.ID, ErrorCode: botBatchErrorCode(derr), Error: derr.Error(),
					})
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			result.Succeeded++
			if req.Action == BotBatchSetBehavior {
				successfulBehaviorIDs = append(successfulBehaviorIDs, bot.ID)
			}
			mu.Unlock()
		}()
	}
	wg.Wait()

	if req.Action == BotBatchSetBehavior && len(successfulBehaviorIDs) > 0 {
		changes := map[string]any{"behavior": req.Behavior}
		if req.Target != nil {
			changes["target"] = *req.Target
		}
		if err := s.db.Model(&model.Bot{}).Where("id IN ?", successfulBehaviorIDs).Updates(changes).Error; err != nil {
			result.Succeeded -= len(successfulBehaviorIDs)
			result.Failed += len(successfulBehaviorIDs)
			for _, botID := range successfulBehaviorIDs {
				if len(result.Errors) >= maxBatchErrors {
					break
				}
				result.Errors = append(result.Errors, BotBatchError{BotID: botID, Error: err.Error()})
			}
		}
	}

	return result, nil
}

func botBatchErrorCode(err error) string {
	if errors.Is(err, ErrBotFleetManaged) {
		return BotFleetManagedErrorCode
	}
	return ""
}

// applyBatchDBChange 应用批量停止和删除的数据库变更。
func (s *BotService) applyBatchDBChange(req BotBatchRequest, bots []model.Bot) error {
	ids := make([]uint, 0, len(bots))
	for _, b := range bots {
		ids = append(ids, b.ID)
	}
	switch req.Action {
	case BotBatchStop:
		// stop 必须对称地写 desired_state=stopped 并 bump generation。
		//
		// 此前只写 status，`desired_state` 停留在默认的 stopped —— **碰巧对**，
		// 但那是"默认值恰好等于期望值"的运气，不是正确实现：一旦 start 把 desired 写成 running
		// （见 delegateBatchOne），stop 只改 status 就会留下 "desired=running 但实际已停" 的
		// 漂移状态，reconcile 会按 desired 把它重新拉起来。
		if err := s.db.Model(&model.Bot{}).Where("id IN ?", ids).Updates(map[string]any{
			"desired_state":            model.BotDesiredStopped,
			"desired_state_generation": gorm.Expr("desired_state_generation + 1"),
			"status":                   model.BotStatusStopped,
		}).Error; err != nil {
			return fmt.Errorf("批量更新 Bot 状态失败: %w", err)
		}
	case BotBatchDelete:
		if err := s.db.Where("id IN ?", ids).Delete(&model.Bot{}).Error; err != nil {
			return fmt.Errorf("批量删除 Bot 失败: %w", err)
		}
	case BotBatchStart:
		// 状态由委托返回结果回写，见 delegateBatchOne
	}
	return nil
}

// delegateBatchOne 将单个 Bot 的批量动作委托到其所属 Worker（复用既有 per-bot RPC）。
func (s *BotService) delegateBatchOne(req BotBatchRequest, bot *model.Bot) error {
	if !req.AllowFleetOwned && isFleetOwnedBot(bot) {
		return ErrBotFleetManaged
	}
	node, instance, err := s.resolver.Resolve(bot)
	if err != nil {
		return err
	}
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		return fmt.Errorf("Worker %s 未连接", node.UUID)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	switch req.Action {
	case BotBatchSetBehavior:
		target := bot.Target
		if req.Target != nil {
			target = *req.Target
		}
		resp, err := client.Worker.SetBotBehavior(ctx, &workerpb.SetBotBehaviorRequest{
			BotUuid:  bot.UUID,
			Behavior: req.Behavior,
			Target:   target,
		})
		if err != nil {
			return fmt.Errorf("gRPC SetBotBehavior 失败: %w", err)
		}
		if !resp.Success {
			return fmt.Errorf("Worker SetBotBehavior 失败: %s", resp.Error)
		}
	case BotBatchStop, BotBatchDelete:
		resp, err := client.Worker.DeleteBot(ctx, &workerpb.DeleteBotRequest{BotUuid: bot.UUID})
		if err != nil {
			return fmt.Errorf("gRPC DeleteBot 失败: %w", err)
		}
		if !resp.Success {
			return fmt.Errorf("Worker DeleteBot 失败: %s", resp.Error)
		}
	case BotBatchStart:
		// 重连即重新上线：必须带连接目标（host/port/version），否则 Bot 连到默认端口连不上。
		host, port, conn := botConnTarget(bot, instance)
		resp, err := client.Worker.CreateBot(ctx, &workerpb.CreateBotRequest{
			BotUuid:      bot.UUID,
			InstanceUuid: instance.UUID,
			Name:         bot.Name,
			Host:         host,
			Port:         int32(port),
			Username:     conn.Username,
			Version:      conn.Version,
			Auth:         conn.Auth,
			Behavior:     bot.Behavior,
			Target:       bot.Target,
			BungeeConfig: string(conn.Bungee),
			// 压测 Bot 常需停在出生点等跨服/等插库，物理下坠会被 allow-flight=false 的反作弊踢掉。
			DisablePhysics: disablePhysicsOf(conn.DisablePhysics),
		})
		if err != nil {
			markBotDelegateFailure(s.db, bot.ID, fmt.Sprintf("gRPC CreateBot 失败: %v", err))
			return fmt.Errorf("gRPC CreateBot 失败: %w", err)
		}
		if !resp.Success {
			// 与单建路径同款账本：失败写 status=error + lastError，行内可见原因而非永卡原状态。
			markBotDelegateFailure(s.db, bot.ID, fmt.Sprintf("Worker CreateBot 失败: %s", resp.Error))
			return fmt.Errorf("Worker CreateBot 失败: %s", resp.Error)
		}
		// 真实状态由读取时 refreshStatus 回填，这里先置 connecting，不再乐观置 connected；委托成功清 lastError。
		//
		// ## 必须同时写 desired_state（真机 bug，2026-10-28）
		//
		// 这段此前只写 status，于是：
		//   接口返回 {"succeeded":1}（它的依据是"Worker gRPC 回了 Success"），
		//   而 GET /bots/:id 的 desiredState 仍是列默认值 stopped。
		//
		// 后果不只是"显示不一致"——`desired_state` 是 CP 侧所有归真机制的唯一筛选条件：
		//   · bot_freshness.MarkStale 只收敛 desired_state='running' 的行
		//   · bot_reclaim 的失效回收只扫 desired_state='running' 且 fleet-owned 的行
		//   · Worker 重启后的 reconcile 也按 desired 生成"应运行但没在跑"的补偿项
		// 它恒为 stopped 意味着 V1 Bot 被**排除在所有自愈之外**：崩了没人管，
		// Worker 重启后启动意图彻底丢失（Worker 内存里的 desired 账本也从未收到过它）。
		//
		// generation 必须 bump：它是"意图的第几版"，reconcile 靠它判断先后。
		// 不 bump 的话，先 stop 再 start 会被当成同一个意图的两个版本，状态推进不确定。
		if err := s.db.Model(&model.Bot{}).Where("id = ?", bot.ID).Updates(map[string]any{
			"desired_state":            model.BotDesiredRunning,
			"desired_state_generation": gorm.Expr("desired_state_generation + 1"),
			"status":                   model.BotStatusConnecting,
			"worker_id":                node.UUID,
			"last_error":               "",
		}).Error; err != nil {
			// 不吞错误：写不进去就意味着意图没落账，调用方必须知道这次 start 是"半成功"。
			return fmt.Errorf("记录 Bot 启动意图失败: %w", err)
		}
	default:
		return fmt.Errorf("不支持的批量动作: %s", req.Action)
	}
	return nil
}

// markBotDelegateFailure 把委托 Worker 失败写进 Bot 账本（status=error + lastError），
// 使批量/压测路径与单建路径反馈一致；写库失败仅记日志（原始委托错误另由调用方上抛）。
func markBotDelegateFailure(db *gorm.DB, botID uint, reason string) {
	if err := db.Model(&model.Bot{}).Where("id = ?", botID).
		Updates(map[string]any{"status": model.BotStatusError, "last_error": reason}).Error; err != nil {
		slog.Warn("写入 Bot 委托失败账本失败", "botID", botID, "error", err)
	}
}

// BotPurgeInput 清理历史 Bot 的请求。
//
// 与 Batch(delete) 的分工：Batch 是「按 ID 精确删几个」，受 Fleet 归属保护（Worker 会拒绝
// 动压测会话名下的 Bot）；Purge 是「按种类/时间窗成批回收残留」，是唯一允许跨越 Fleet
// 归属的入口——因为压测残留正是 Fleet 归属的，不跨过去就永远清不掉。
//
// 正因为跨越了那层保护，它必须自带闸门：
//   - Confirm 必须显式 true（拒绝「手滑一个 POST 清空全表」）；
//   - 只处理**非 running** 的 Bot（在跑的必须先 stop，否则 Worker 侧连接会变成幽灵）。
type BotPurgeInput struct {
	// Confirm 显式确认位，必须为 true。
	Confirm bool
	// Kind 限定种类；为空时默认只清临时 Bot（持久 Bot 必须显式指定才可能被清）。
	Kind *model.BotKind
	// CreatedBefore 只清早于该时刻创建的 Bot；零值表示不限（仍受其它条件约束）。
	CreatedBefore time.Time
	// Keyword 名称/UUID 模糊匹配，便于按前缀清某一轮压测。
	Keyword string
	// InstanceID 限定实例。
	InstanceID *uint
}

// BotPurgeResult 清理结果。
type BotPurgeResult struct {
	// Matched 命中筛选条件的总数。
	Matched int `json:"matched"`
	// Purged 实际删除数。
	Purged int `json:"purged"`
	// Skipped 因仍在运行而跳过（调用方应先 stop）。
	Skipped int `json:"skipped"`
	// Errors 失败明细（有界）。
	Errors []BotBatchError `json:"errors,omitempty"`
}

// ErrBotPurgeNotConfirmed 未带确认位时拒绝执行。
var ErrBotPurgeNotConfirmed = errors.New("清理历史 Bot 需要显式确认（confirm=true）")

// PurgeTemporary 批量回收历史 Bot。
//
// 实现要点：先把命中的运行中 Bot 剔除并计入 Skipped，再走与 Batch(delete) 相同的
// 「DB 变更 + 有界并发委托 Worker」链路，避免另写一套删除语义（两套实现必然分叉）。
func (s *BotService) PurgeTemporary(in BotPurgeInput, scopeIDs []uint, scope bool) (*BotPurgeResult, error) {
	if !in.Confirm {
		return nil, ErrBotPurgeNotConfirmed
	}
	kind := model.BotKindTemporary
	if in.Kind != nil {
		kind = *in.Kind
	}
	filter := BotFilter{
		Kind:          &kind,
		CreatedBefore: in.CreatedBefore,
		Keyword:       strings.TrimSpace(in.Keyword),
		InstanceID:    in.InstanceID,
	}
	result := &BotPurgeResult{}

	// 先只统计，不取全部行：历史残留可能上千条，逐条加载只为判定状态不划算。
	q := applyFilter(s.db.Model(&model.Bot{}), filter, scopeIDs, scope)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, err
	}
	result.Matched = int(total)

	// 运行中的不能删：DB 删掉而 Worker 侧连接还在，会变成谁也管不到的幽灵连接。
	// 这里把它们排除在删除集合之外并如实计数，让调用方知道「先 stop 再来」。
	running := model.BotStatusConnected
	qRunning := applyFilter(s.db.Model(&model.Bot{}), BotFilter{
		Kind:          filter.Kind,
		CreatedBefore: filter.CreatedBefore,
		Keyword:       filter.Keyword,
		InstanceID:    filter.InstanceID,
		Status:        &running,
	}, scopeIDs, scope)
	var runningCount int64
	if err := qRunning.Count(&runningCount).Error; err != nil {
		return nil, err
	}
	result.Skipped = int(runningCount)

	if result.Matched <= result.Skipped {
		return result, nil
	}

	// 取待删 ID 时同样排除 running，然后按块交给 Batch。
	//
	// 为什么要分块而不是一次性丢给 Batch：Batch 自己有 maxBatchTargets 上限，且它是
	// 「先改账本、再有界并发委托」，一次几千条时一旦中途失败，调用方拿到的只是
	// succeeded/failed 的混合结果，无法增量重试；分块后每块独立成败，前面成功的就是
	// 真的删掉了，后续重跑只会处理剩下的。
	remaining := result.Matched - result.Skipped
	for remaining > 0 {
		var ids []uint
		qIDs := applyFilter(s.db.Model(&model.Bot{}), filter, scopeIDs, scope).
			Where("bots.status <> ?", running).
			Limit(purgeChunkSize).
			Pluck("bots.id", &ids)
		if qIDs.Error != nil {
			return result, qIDs.Error
		}
		if len(ids) == 0 {
			break
		}
		// AllowFleetOwned=true：清理残留必须能越过 Fleet 归属保护，否则这个接口对
		// 它唯一的服务对象（压测残留）无效。安全边界由 Confirm + 非 running 两道闸门提供。
		batch, err := s.Batch(BotBatchRequest{
			Action:          BotBatchDelete,
			IDs:             ids,
			AllowFleetOwned: true,
		}, scopeIDs, scope)
		if err != nil {
			return result, err
		}
		result.Purged += batch.Succeeded
		result.Errors = append(result.Errors, batch.Errors...)
		if len(result.Errors) > maxPurgeErrors {
			result.Errors = result.Errors[:maxPurgeErrors]
		}
		// 一块都没删掉就停：继续循环只会对着同一批 ID 空转。
		if batch.Succeeded == 0 {
			break
		}
		remaining -= batch.Succeeded
		if result.Purged >= maxPurgeBots {
			break
		}
	}
	return result, nil
}

// purgeChunkSize 单块清理条数。
//
// 取 500 而非 Batch 的上限 5000：每块都要逐条向 Worker 委托 DeleteBot，
// 块越小失败影响面越小、结果越可读，也让「删到一半」的状态更容易重试收敛。
const purgeChunkSize = 500

// maxPurgeErrors 回报的失败明细上限，避免一次清理把响应撑爆。
const maxPurgeErrors = 50

// maxPurgeBots 单次清理上限：避免一次请求把十万行拖进内存，
// 也让「清了什么」的结果始终可读。超出部分由调用方再调一次。
const maxPurgeBots = 5000
