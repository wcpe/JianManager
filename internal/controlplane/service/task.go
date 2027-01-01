package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// ErrTaskNotFound 任务不存在。
var ErrTaskNotFound = errors.New("任务不存在")

// ErrTaskAlreadyTerminal 任务已终态，无法强制停止。
var ErrTaskAlreadyTerminal = errors.New("任务已结束，无法停止")

var ErrWorkflowTask = errors.New("请在所属流程处理该任务")

// TaskService 全局任务中心服务。
// 负责：建任务（被 JDKService 等长任务发起方调用）、按归属列任务/查任务+日志、
// 以及把 Worker 经心跳上报的任务快照汇聚落库（IngestSnapshots）+ 终态副作用。
type TaskService struct {
	db *gorm.DB
	// notifications 终态时发站内信（jdk 成功/失败）。可为 nil（不发信，仅落库）。
	notifications *NotificationService
	events        *EventService
	// 世界备份由控制面持有调用上下文，取消时直接中断该调用，不等待节点任务心跳。
	cancelWorldBackup func(string)
	cancelCapacity    func(string) error
}

// NewTaskService 创建任务服务。
func NewTaskService(db *gorm.DB) *TaskService {
	return &TaskService{db: db}
}

// SetEventService 在任务状态落库后通知浏览器重新读取实例。
func (s *TaskService) SetEventService(events *EventService) { s.events = events }

// SetNotificationService 注入站内信服务，用于任务终态发信。
// 在 main 装配阶段调用，避免构造期循环依赖。
func (s *TaskService) SetNotificationService(n *NotificationService) {
	s.notifications = n
}

// CreateTask 登记一条新任务（state=pending），返回其业务 task_id。
// taskID 为调用方生成的 UUID（与下发 Worker 的一致）。
func (s *TaskService) CreateTask(taskID string, nodeID uint, kind, title, detail string, createdBy uint) (*model.Task, error) {
	return s.createTask(taskID, nodeID, 0, kind, title, detail, createdBy)
}

func (s *TaskService) createTask(taskID string, nodeID, instanceID uint, kind, title, detail string, createdBy uint, tickets ...uint) (*model.Task, error) {
	t := &model.Task{
		TaskID:     taskID,
		NodeID:     nodeID,
		InstanceID: instanceID,
		Kind:       kind,
		State:      model.TaskStatePending,
		Progress:   0,
		Title:      title,
		Detail:     detail,
		CreatedBy:  createdBy,
	}
	if len(tickets) > 0 {
		t.ApprovalID = tickets[0]
	}
	if err := s.db.Create(t).Error; err != nil {
		return nil, fmt.Errorf("创建任务失败: %w", err)
	}
	return t, nil
}

// MarkRunning 把任务置为 running（Worker 受理后由发起方调用）。
func (s *TaskService) MarkRunning(taskID string) error {
	r := s.db.Model(&model.Task{}).Where("task_id = ? AND state = ?", taskID, model.TaskStatePending).Update("state", model.TaskStateRunning)
	if r.Error != nil || r.RowsAffected != 0 {
		return r.Error
	}
	var t model.Task
	if err := s.db.Select("state").Where("task_id = ?", taskID).First(&t).Error; err != nil {
		return err
	}
	if t.State == model.TaskStateRunning {
		return nil
	}
	if t.State == model.TaskStatePending {
		return errors.New("任务仍在排队，未取得执行权")
	}
	return ErrTaskAlreadyTerminal
}

func (s *TaskService) MarkFailed(taskID, reason string) error {
	return s.finishTask(taskID, model.TaskStateFailed, map[string]any{"error": reason})
}

func (s *TaskService) MarkSucceeded(taskID, result string) error {
	return s.finishTask(taskID, model.TaskStateSucceeded, map[string]any{"progress": 100, "result": result})
}

// 只有赢得终态写入的一方能发信或执行其他副作用。
func (s *TaskService) finishTask(taskID string, state model.TaskState, updates map[string]any) error {
	updates["state"] = state
	res := s.activeTask(taskID).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	var t model.Task
	if err := s.db.Where("task_id = ?", taskID).First(&t).Error; err != nil {
		return err
	}
	if res.RowsAffected > 0 {
		s.finalizeTerminal(&t)
	}
	return nil
}

func (s *TaskService) activeTask(id string) *gorm.DB {
	return s.db.Model(&model.Task{}).Where("task_id = ? AND state IN ?", id, []model.TaskState{model.TaskStatePending, model.TaskStateRunning})
}

// SetStage 更新 CP 侧执行任务的阶段展示（进度百分比 + 详情行）。
// 同时把阶段行落 TaskLog（绝对序号自增），任务中心日志区可见完整阶段轨迹。
func (s *TaskService) SetStage(taskID string, progress int, stage string) {
	progress = clampProgress(progress)
	r := s.activeTask(taskID).Where("progress <= ?", progress).Updates(map[string]any{"progress": progress, "detail": stage})
	if r.Error != nil || r.RowsAffected == 0 {
		return
	}
	var maxSeq int64
	_ = s.db.Model(&model.TaskLog{}).Where("task_id = ?", taskID).
		Select("COALESCE(MAX(seq),0)").Scan(&maxSeq).Error
	_ = s.db.Create(&model.TaskLog{TaskID: taskID, Seq: int(maxSeq) + 1, Line: stage}).Error
}

// RunSpec 一次长操作任务化的参数（共享底座）。
type RunSpec struct {
	ApprovalID uint
	NodeID     uint          // 任务归属节点
	InstanceID uint          // 关联实例（0=无）；非 0 写 task.instance_id（启动闸/关联展示复用）
	Kind       string        // TaskKind（import/clone/backup_create/backup_restore/provision）
	Title      string        // 任务标题
	Detail     string        // 初始详情（空=「排队中」）
	CreatedBy  uint          // 发起人（归属隔离 + 终态站内信收件人）
	Timeout    time.Duration // 后台执行超时（0=默认 30min）
}

// RunAsync 把一个长操作跑成后台任务（共享底座）：登记任务→CP 后台 goroutine 执行→
// SetStage 阶段进度→MarkSucceeded/Failed→终态站内信。立即返回 taskID（不阻塞请求，独立
// context 不受前端断开影响）。work 收 (ctx, stage)，stage(progress,text) 上报阶段；返回
// (resultJSON, err)。业务副作用（statusReason/Backup record 状态/落库）由 work 自负——
// 底座只管任务生命周期 + instance_id 关联。
func (s *TaskService) RunAsync(spec RunSpec, work func(ctx context.Context, stage func(int, string)) (string, error)) string {
	taskID := uuid.New().String()
	detail := spec.Detail
	if detail == "" {
		detail = "排队中"
	}
	// 返回非空编号即表示工作函数一定会被调用。申请执行权失败时整体回滚，
	// 让备份等调用方沿用登记失败路径，及时释放预占的业务资源。
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		tasks := NewTaskService(tx)
		if _, err := tasks.createTask(taskID, spec.NodeID, spec.InstanceID, spec.Kind, spec.Title, detail, spec.CreatedBy, spec.ApprovalID); err != nil {
			return err
		}
		return tasks.MarkRunning(taskID)
	}); err != nil {
		slog.Error("登记长操作任务失败", "kind", spec.Kind, "error", err)
		return ""
	}
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		// 【为何必须 recover】这是裸 goroutine：work 里是各领域的具体业务代码，
		// 一次 panic 会直接终止整个 CP 进程（无 gin.Recovery 保护）。
		// 审批执行、JDK 安装、运行时安装都跑在这条路上，
		// 而它们的输入可能来自用户参数/上游响应。
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("长操作任务 panic 已捕获（进程存活）", "taskId", taskID, "kind", spec.Kind, "panic", rec)
				if err := s.MarkFailed(taskID, fmt.Sprint("任务内部错误：", rec)); err != nil {
					slog.Warn("panic 后标记任务失败失败", "taskId", taskID, "error", err)
				}
			}
		}()
		result, err := work(ctx, func(p int, text string) { s.SetStage(taskID, p, text) })
		if err != nil {
			slog.Error("长操作任务失败", "kind", spec.Kind, "taskId", taskID, "error", err)
			if markErr := s.MarkFailed(taskID, err.Error()); markErr != nil {
				slog.Warn("标记长操作任务失败状态失败", "taskId", taskID, "error", markErr)
			}
			return
		}
		if err := s.MarkSucceeded(taskID, result); err != nil {
			slog.Warn("标记长操作任务成功状态失败", "taskId", taskID, "error", err)
		}
	}()
	return taskID
}

// TaskListFilter 任务列表筛选条件。零值字段表示不限制。
type TaskListFilter struct {
	InstanceID  uint
	ActiveFirst bool
	Kind        string     // 任务种类（如 jdk_install）
	State       string     // 状态（pending/running/succeeded/failed/canceled）
	NodeID      uint       // 节点 id（0=不限）
	Keyword     string     // 标题/详情模糊匹配
	Since       *time.Time // 创建时间下界
	Until       *time.Time // 创建时间上界
	Limit       int        // 每窗行数，缺省 100、钳制 [1,500]
	Offset      int        // 偏移，负值归 0
}

// 任务列表分页窗口的缺省与上限。
const (
	taskListLimitDefault = 100
	taskListLimitMax     = 500
)

// EffectiveWindow 返回钳制后的生效分页窗口：limit 缺省 100、钳制 [1,500]；offset 负值归 0。
// service 查询与 router 信封回显共用，保证「实际生效值」单一来源。
func (f TaskListFilter) EffectiveWindow() (limit, offset int) {
	limit = f.Limit
	if limit <= 0 {
		limit = taskListLimitDefault
	}
	if limit > taskListLimitMax {
		limit = taskListLimitMax
	}
	offset = f.Offset
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// scopedTasks 收敛任务列表、日志、取消和通知中心的访问范围。
func scopedTasks(q *gorm.DB, access *UserAccess) *gorm.DB {
	if access == nil {
		return q
	}
	if !access.IsPlatformAdmin {
		q = q.Where("created_by = ?", access.UserID)
	}
	if access.TokenScopedNodeIDs != nil {
		q = q.Where("node_id IN ?", slices.Collect(maps.Keys(access.TokenScopedNodeIDs)))
	}
	if access.TokenScopedInstanceIDs != nil {
		q = q.Where("instance_id IN ?", slices.Collect(maps.Keys(access.TokenScopedInstanceIDs)))
	}
	return q
}

func (s *TaskService) List(access *UserAccess, f TaskListFilter) ([]model.Task, int64, error) {
	limit, offset := f.EffectiveWindow()
	q := scopedTasks(s.db.Model(&model.Task{}), access)
	if f.InstanceID != 0 {
		q = q.Where("instance_id = ?", f.InstanceID)
	}
	if f.Kind != "" {
		q = q.Where("kind = ?", f.Kind)
	}
	if f.State != "" {
		q = q.Where("state = ?", f.State)
	}
	if f.NodeID != 0 {
		q = q.Where("node_id = ?", f.NodeID)
	}
	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("title LIKE ? OR detail LIKE ?", like, like)
	}
	if f.Since != nil {
		q = q.Where("created_at >= ?", *f.Since)
	}
	if f.Until != nil {
		q = q.Where("created_at <= ?", *f.Until)
	}
	// Session 复用同一组筛选子句、Count 与 Find 各自克隆语句，避免子句互染。
	q = q.Session(&gorm.Session{})
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("统计任务总数失败: %w", err)
	}
	var tasks []model.Task
	if f.InstanceID != 0 && f.ActiveFirst {
		q = q.Order("CASE WHEN state IN ('pending','running') THEN 0 ELSE 1 END")
	}
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Offset(offset).Find(&tasks).Error; err != nil {
		return nil, 0, fmt.Errorf("查询任务列表失败: %w", err)
	}
	return tasks, total, nil
}

// Get 查单个任务（含日志）。非平台管理员只能查自己发起的；越权返回 ErrTaskNotFound（不泄露存在性）。
func (s *TaskService) Get(access *UserAccess, taskID string) (*model.Task, []model.TaskLog, error) {
	var t model.Task
	if err := scopedTasks(s.db, access).Where("task_id = ?", taskID).First(&t).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrTaskNotFound
		}
		return nil, nil, err
	}

	var logs []model.TaskLog
	if err := s.db.Where("task_id = ?", taskID).Order("seq ASC").Find(&logs).Error; err != nil {
		return nil, nil, err
	}
	return &t, logs, nil
}

// Cancel 请求强制停止任务。权限同 Get（非管理员仅能停自己发起的，越权返回 ErrTaskNotFound）。
// 已终态 → ErrTaskAlreadyTerminal。pending（Worker 未起）或节点离线 → 直接置 canceled（无 Worker 操作可中断）；
// running 在线 → 置 CancelRequested=true，由心跳下发 cancel_task_ids 真中断、Worker 回报 canceled 落终态。
func (s *TaskService) Cancel(access *UserAccess, taskID string) error {
	var t model.Task
	if err := scopedTasks(s.db, access).Where("task_id = ?", taskID).First(&t).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrTaskNotFound
		}
		return err
	}

	if t.State.IsTerminal() {
		return ErrTaskAlreadyTerminal
	}
	if t.Kind == model.TaskKindApprovalExecute || t.Kind == TaskKindGitOpsDelivery {
		return ErrWorkflowTask
	}
	if t.Kind == model.TaskKindCapacityRun {
		if s.cancelCapacity == nil {
			return ErrWorkflowTask
		}
		return s.cancelCapacity(t.TaskID)
	}
	if t.Kind == model.TaskKindWorldBackup && s.cancelWorldBackup != nil {
		result := s.db.Model(&model.Task{}).Where("task_id = ? AND state IN ?", taskID, []model.TaskState{model.TaskStatePending, model.TaskStateRunning}).Update("cancel_requested", true)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrTaskAlreadyTerminal
		}
		s.cancelWorldBackup(taskID)
		return nil
	}
	if t.State == model.TaskStatePending || !s.nodeOnline(t.NodeID) {
		// 无运行中 Worker 操作可中断：直接落 canceled 终态 + 触发副作用。
		r := s.activeTask(taskID).Where("state = ?", t.State).Updates(map[string]any{"state": model.TaskStateCanceled, "cancel_requested": true})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected == 0 {
			return ErrTaskAlreadyTerminal
		}
		t.State = model.TaskStateCanceled
		s.finalizeTerminal(&t)
		return nil
	}
	// running 在线：标记取消意图，等心跳下发 cancel_task_ids 真中断、Worker 回报 canceled。
	r := s.activeTask(taskID).Update("cancel_requested", true)
	if r.Error == nil && r.RowsAffected == 0 {
		return ErrTaskAlreadyTerminal
	}
	return r.Error
}

// nodeOnline 报告节点是否在线（DB status，由心跳/离线检测维护）。
func (s *TaskService) nodeOnline(nodeID uint) bool {
	var n model.Node
	if err := s.db.Select("status").First(&n, nodeID).Error; err != nil {
		return false
	}
	return n.Status == model.NodeStatusOnline
}

// PendingCancelTaskIDsByNodeUUID 返回某节点（按 UUID）上「已请求取消且未终态」的任务 id，
// 供心跳下发 cancel_task_ids。join 一次查询，避免心跳路径上额外解析节点 id。
func (s *TaskService) PendingCancelTaskIDsByNodeUUID(nodeUUID string) []string {
	var ids []string
	s.db.Model(&model.Task{}).
		Joins("JOIN nodes ON nodes.id = tasks.node_id").
		Where("tasks.kind <> ?", model.TaskKindWorldBackup).
		Where("nodes.uuid = ? AND tasks.cancel_requested = ? AND tasks.state IN ?", nodeUUID, true,
			[]model.TaskState{model.TaskStatePending, model.TaskStateRunning}).
		Pluck("tasks.task_id", &ids)
	return ids
}

// IngestSnapshots 把 Worker 经心跳上报的任务快照汇聚落库。
// 对每条快照：按 task_id upsert Task（更新 state/progress/error/result）+ 幂等追加日志；
// 并在任务**首次**从非终态跃迁为终态时触发副作用（落 NodeJDK / 发站内信）。
// 失败不影响心跳本身，仅记录告警。Worker 心跳侧不会上报未经 CP 建过的任务（task_id 由 CP 下发），
// 故快照对应的 Task 一般已存在；若不存在（异常）则跳过（无归属信息无法建）。
func (s *TaskService) IngestSnapshots(nodeUUID string, snaps []*workerpb.TaskSnapshot) error {
	if len(snaps) == 0 {
		return nil
	}
	var node model.Node
	if nodeUUID == "" {
		return nil
	}
	if err := s.db.Select("id").Where("uuid = ?", nodeUUID).Take(&node).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	for _, snap := range snaps {
		if snap == nil || snap.TaskId == "" {
			continue
		}
		var t model.Task
		err := s.db.Where("task_id = ?", snap.TaskId).First(&t).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// CP 未建过该任务（理论上不应发生，task_id 由 CP 下发）；跳过，缺归属无法补建。
			slog.Warn("心跳上报未知任务，跳过", "taskId", snap.TaskId, "nodeUUID", nodeUUID)
			continue
		} else if err != nil {
			slog.Warn("查询任务失败", "taskId", snap.TaskId, "error", err)
			continue
		}

		newState := model.TaskState(snap.State)
		if t.NodeID != node.ID || t.Kind == model.TaskKindApprovalExecute || t.Kind == TaskKindGitOpsDelivery || t.State.IsTerminal() {
			continue
		}
		if !newState.IsTerminal() && newState != model.TaskStateRunning && (newState != model.TaskStatePending || t.State != model.TaskStatePending) {
			continue
		}
		progress := clampProgress(int(snap.Progress))
		if newState == model.TaskStateSucceeded {
			progress = 100
		}
		updates := map[string]any{"state": newState, "progress": gorm.Expr("CASE WHEN progress > ? THEN progress ELSE ? END", progress, progress)}
		if snap.Error != "" {
			updates["error"] = snap.Error
		}
		if snap.Result != "" {
			updates["result"] = snap.Result
		}
		q := s.activeTask(snap.TaskId).Where("node_id = ?", node.ID)
		if newState == model.TaskStatePending {
			q = q.Where("state = ?", model.TaskStatePending)
		}
		res := q.Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			continue
		}
		s.appendLogs(snap.TaskId, snap.RecentLogLines)
		// 首次进入终态：触发副作用。
		if newState.IsTerminal() {
			t.State = newState
			t.Error = snap.Error
			t.Result = snap.Result
			s.finalizeTerminal(&t)
		}
	}
	return nil
}

// finalizeTerminal 执行任务终态副作用。
// 调用方须保证「首次进入终态」（用 DB 旧 state 非终态判定），本方法不再去重。
//   - jdk_install 成功：解析 result→落 model.NodeJDK + 发成功站内信；
//   - 失败：发失败站内信。
func (s *TaskService) finalizeTerminal(t *model.Task) {
	if s.events != nil && t.InstanceID != 0 {
		switch t.Kind {
		case model.TaskKindImport, model.TaskKindClone, model.TaskKindProvision, model.TaskKindBinaryProvision:
			var inst model.Instance
			if err := s.db.Select("uuid").First(&inst, t.InstanceID).Error; err == nil {
				s.events.refreshInstance(inst.UUID)
			}
		}
	}
	if s.notifications != nil && s.notifications.delegated(t) {
		return
	}
	// 被强制停止：发中性「已停止」站内信，不落 JDK、不发「失败」。
	if t.State == model.TaskStateCanceled {
		s.notify(t.CreatedBy, model.NotificationLevelInfo, t.Title+" 已停止", "任务已被强制停止", t.TaskID)
		return
	}
	switch t.Kind {
	case model.TaskKindJDKInstall:
		if t.State == model.TaskStateSucceeded {
			s.persistJDKFromTask(t)
			s.notify(t.CreatedBy, model.NotificationLevelSuccess,
				"JDK 安装完成", successJDKBody(t), t.TaskID)
		} else {
			s.notify(t.CreatedBy, model.NotificationLevelError,
				"JDK 安装失败", failBody(t), t.TaskID)
		}
	default:
		// 其它任务类型：仅按成功/失败发通用站内信。
		if t.State == model.TaskStateSucceeded {
			s.notify(t.CreatedBy, model.NotificationLevelSuccess, t.Title+" 完成", "", t.TaskID)
		} else {
			s.notify(t.CreatedBy, model.NotificationLevelError, t.Title+" 失败", failBody(t), t.TaskID)
		}
	}
}

// persistJDKFromTask 解析 jdk_install 任务的 result 落一条 model.NodeJDK（替代原同步路径的落库）。
// 同 path 已存在则跳过（幂等：心跳可能在 Drop 前重复携带终态，但状态已终态不会二次进入此处；
// 双保险按 node+path 去重）。
func (s *TaskService) persistJDKFromTask(t *model.Task) {
	var r struct {
		Vendor       string `json:"vendor"`
		MajorVersion int    `json:"majorVersion"`
		Version      string `json:"version"`
		Arch         string `json:"arch"`
		Path         string `json:"path"`
		Managed      bool   `json:"managed"`
	}
	if err := json.Unmarshal([]byte(t.Result), &r); err != nil || r.Path == "" {
		slog.Warn("解析 JDK 安装结果失败", "taskId", t.TaskID, "error", err)
		return
	}
	var n int64
	s.db.Model(&model.NodeJDK{}).Where("node_id = ? AND path = ?", t.NodeID, r.Path).Count(&n)
	if n > 0 {
		return
	}
	jdk := &model.NodeJDK{
		NodeID:       t.NodeID,
		Vendor:       r.Vendor,
		MajorVersion: r.MajorVersion,
		Version:      r.Version,
		Arch:         r.Arch,
		Path:         r.Path,
		Managed:      true,
	}
	if err := s.db.Create(jdk).Error; err != nil {
		slog.Warn("任务完成落 JDK 记录失败", "taskId", t.TaskID, "error", err)
	}
}

// appendLogs 幂等追加日志行。
// 每行编码为 "<绝对序号>\t<正文>"（Worker 侧赋予的全局单调序号）；CP 解析出绝对序号后
// 按 (task_id, seq) 唯一约束 ON CONFLICT DO NOTHING 入库——心跳「最近 N 行」窗口跨周期重叠时，
// 重叠行因绝对序号相同被天然去重，既不丢行也不重复。无法解析序号的行（异常）跳过。
func (s *TaskService) appendLogs(taskID string, lines []string) {
	if len(lines) == 0 {
		return
	}
	now := time.Now()
	logs := make([]model.TaskLog, 0, len(lines))
	for _, raw := range lines {
		seq, text, ok := parseLogLine(raw)
		if !ok {
			continue
		}
		logs = append(logs, model.TaskLog{TaskID: taskID, Seq: seq, Line: text, TS: now})
	}
	if len(logs) == 0 {
		return
	}
	if err := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&logs).Error; err != nil {
		slog.Debug("追加任务日志失败（容忍）", "taskId", taskID, "error", err)
	}
}

// parseLogLine 解析 "<绝对序号>\t<正文>" 编码的心跳日志行（见 taskreg 编码契约）。
func parseLogLine(raw string) (seq int, text string, ok bool) {
	i := strings.IndexByte(raw, '\t')
	if i <= 0 {
		return 0, "", false
	}
	n, err := strconv.Atoi(raw[:i])
	if err != nil {
		return 0, "", false
	}
	return n, raw[i+1:], true
}

// notify 发一条站内信（注入了 NotificationService 时）。userID=0（系统任务）不发。
func (s *TaskService) notify(userID uint, level model.NotificationLevel, title, body, taskID string) {
	if s.notifications == nil || userID == 0 {
		return
	}
	if err := s.notifications.Create(userID, level, title, body, taskID); err != nil {
		slog.Warn("发送站内信失败", "userId", userID, "taskId", taskID, "error", err)
	}
}

func clampProgress(p int) int {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func successJDKBody(t *model.Task) string {
	var r struct {
		Vendor  string `json:"vendor"`
		Version string `json:"version"`
		Path    string `json:"path"`
	}
	if json.Unmarshal([]byte(t.Result), &r) == nil && r.Version != "" {
		return fmt.Sprintf("%s %s 已安装到 %s", r.Vendor, r.Version, r.Path)
	}
	return t.Title + " 已完成"
}

func failBody(t *model.Task) string {
	if t.Error != "" {
		return t.Error
	}
	return "任务失败"
}
