package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// WorldBackupService 编排按实例隔离的世界备份。并发预算只覆盖执行体，不让请求或调度器等待节点。
type WorldBackupService struct {
	store     worldBackupStore
	pool      *cpgrpc.ClientPool
	tasks     *TaskService
	onFailure func(*model.WorldBackupRun)
	ctx       context.Context
	stop      context.CancelFunc
	slots     chan struct{}
	// scanInterval 到期扫描节拍，仅测试注入覆盖（须在 Start 前写入，必须为正）；生产保持默认一分钟。
	scanInterval   time.Duration
	mu             sync.Mutex
	wg             sync.WaitGroup
	started        bool
	cancels        map[string]context.CancelFunc
	restoreMu      sync.Mutex
	restoreCancels map[string]context.CancelFunc
}

func NewWorldBackupService(db *gorm.DB, pool *cpgrpc.ClientPool, tasks *TaskService) *WorldBackupService {
	ctx, stop := context.WithCancel(context.Background())
	s := &WorldBackupService{store: worldBackupStore{db: db}, pool: pool, tasks: tasks, ctx: ctx, stop: stop, slots: make(chan struct{}, 3), scanInterval: time.Minute, cancels: make(map[string]context.CancelFunc), restoreCancels: make(map[string]context.CancelFunc)}
	tasks.cancelWorldBackup = s.cancelTask
	return s
}

// SetFailureHook 在启动前连接备份失败规则。
func (s *WorldBackupService) SetFailureHook(hook func(*model.WorldBackupRun)) { s.onFailure = hook }

// Start 在接收首个请求前回收上次进程遗留记录。没有可信回执的操作不能自动重放。
func (s *WorldBackupService) Start() error {
	// 单锁，无嵌套，仅登记一次调度协程，常数时间，不跨数据库访问。
	s.mu.Lock()
	if s.started || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil
	}
	s.started = true
	s.wg.Add(1)
	s.mu.Unlock()
	var unfinished []model.WorldBackupRun
	if err := s.store.db.Where("state IN ?", []string{"pending", "running"}).Find(&unfinished).Error; err != nil {
		s.mu.Lock()
		s.started = false
		s.mu.Unlock()
		s.wg.Done()
		return err
	}
	for i := range unfinished {
		run := &unfinished[i]
		run.State, run.ErrorCode = "interrupted", "INTERRUPTED"
		if err := s.complete(run, nil); err != nil {
			s.mu.Lock()
			s.started = false
			s.mu.Unlock()
			s.wg.Done()
			return err
		}
	}
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(s.scanInterval)
		defer ticker.Stop()
		// 首次扫描必须等到第一个节拍：Start 先于隧道提供者注入与 gRPC 监听装配，
		// 启动即扫会让恰在停机窗口到期的策略命中未就绪的传输层——事务内先把
		// next_run_at 推进一个完整周期，再落 NODE_OFFLINE 失败并触发虚假告警。
		// 遗留记录回收仍在 Start 里同步完成，不受节拍影响。
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
			}
			if err := s.runDue(time.Now().UTC()); err != nil && s.ctx.Err() == nil {
				slog.Error("世界备份到期检查失败", "error", err)
			}
		}
	}()
	return nil
}

func (s *WorldBackupService) Stop() {
	s.stop()
	// 单锁，等已通过关闭检查的请求完成计数登记，不在锁内等待执行体。
	s.mu.Lock()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *WorldBackupService) runDue(now time.Time) error {
	var ids []uint
	now = now.UTC()
	if err := s.store.db.Model(&model.WorldBackupPolicy{}).Where("enabled = ? AND next_run_at <= ?", true, now).
		Where("instance_id IN (?)", s.store.db.Model(&model.Instance{}).Select("id")).Order("next_run_at, instance_id").Pluck("instance_id", &ids).Error; err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		if s.ctx.Err() != nil {
			break
		}
		_, err := s.submit(id, 0, &now)
		if err != nil && !errors.Is(err, ErrBackupInFlight) && !errors.Is(err, ErrWorldPolicyChanged) && !errors.Is(err, ErrInstanceNotFound) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// WorldBackupTicket 只公开本次任务与执行记录的两个业务标识。
type WorldBackupTicket struct {
	RunID  string `json:"runId"`
	TaskID string `json:"taskId"`
}

func (s *WorldBackupService) Run(instanceID, actor uint) (*WorldBackupTicket, error) {
	return s.submit(instanceID, actor, nil)
}

func (s *WorldBackupService) submit(instanceID, actor uint, due *time.Time) (*WorldBackupTicket, error) {
	taskID := uuid.NewString()
	ctx, cancel := context.WithCancel(s.ctx)
	// 单锁，只做一次关闭检查、计数和映射插入。在任务提交可见前挂好取消函数，
	// 防止任务中心发现新任务后立即取消却找不到执行体。事务、排队、节点调用均在锁外。
	s.mu.Lock()
	if err := s.ctx.Err(); err != nil {
		s.mu.Unlock()
		cancel()
		return nil, err
	}
	s.wg.Add(1)
	s.cancels[taskID] = cancel
	s.mu.Unlock()
	cleanup := func() {
		// 单锁，仅移除本次登记，不持锁执行回调。
		s.mu.Lock()
		delete(s.cancels, taskID)
		s.mu.Unlock()
		cancel()
		s.wg.Done()
	}
	job, err := s.store.admit(instanceID, actor, due, taskID)
	if err != nil {
		cleanup()
		return nil, err
	}
	ticket := &WorldBackupTicket{TaskID: taskID, RunID: job.run.RunID}
	go func() {
		defer cleanup()
		s.execute(ctx, job)
	}()
	return ticket, nil
}

func (s *WorldBackupService) cancelTask(taskID string) {
	// 单锁，最多一次映射查询，取消操作在锁外。
	s.mu.Lock()
	cancel := s.cancels[taskID]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *WorldBackupService) execute(ctx context.Context, job *worldJob) {
	run := &job.run
	var removed []string
	code := "INTERNAL_ERROR"
	defer func() {
		if recover() != nil {
			code = "INTERNAL_ERROR"
		}
		if code != "" {
			run.State, run.ErrorCode = "failed", code
			if code == "INTERRUPTED" {
				run.State = "interrupted"
			}
		}
		if err := s.complete(run, removed); err != nil {
			slog.Error("世界备份结果写入失败，保留在途记录供启动复核", "runId", run.RunID, "error", err)
		}
	}()
	if !job.stopped {
		code = "INSTANCE_NOT_STOPPED"
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		code = "INTERRUPTED"
		return
	}
	if ctx.Err() != nil {
		code = "INTERRUPTED"
		return
	}
	if err := s.store.markRunning(job); err != nil {
		return
	}
	s.tasks.SetStage(run.TaskID, 10, "复核停写状态与备份渠道")
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	removed, code = s.dispatch(ctx, job)
}

func (s *WorldBackupService) complete(run *model.WorldBackupRun, removed []string) error {
	task, err := s.store.finish(run, removed)
	if err != nil {
		return err
	}
	s.tasks.finalizeTerminal(task)
	// 中断不告警：重启回收与用户主动取消都以 INTERRUPTED 收尾，二者均属正常运维路径
	// （重启回收的处置是「重新执行」而非故障、主动取消是用户明确意图），任务终态在
	// 任务中心已可见。告警的值班语义是「需要人处置的失败」，对中断告警只会淹没真实失败。
	if run.ErrorCode != "" && run.ErrorCode != "INTERRUPTED" && s.onFailure != nil {
		s.onFailure(run)
	}
	return nil
}
