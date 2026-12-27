package gitops

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

const (
	maxCollectionTargets = 32
	sampleWriteTimeout   = 5 * time.Second
	sampleRunTimeout     = 30 * time.Second
	samplePeriod         = time.Minute
	sampleFreshness      = 5 * samplePeriod
	sampleTick           = 10 * time.Second
	sampleRoundLimit     = 8
)

type samplingRuntime struct {
	mu                sync.Mutex
	life              context.Context
	cancel            context.CancelFunc
	started, closed   bool
	owners, instances map[uint]bool
	wg                sync.WaitGroup
}

func (rt *samplingRuntime) initLocked() {
	if rt.life == nil {
		rt.life, rt.cancel = context.WithCancel(context.Background())
		rt.owners = make(map[uint]bool)
		rt.instances = make(map[uint]bool)
	}
}

// 一次认领全部目标，避免交错批次各占一部分。操作员编号仅用于互斥批量采集。
func (rt *samplingRuntime) claim(ctx context.Context, owner uint, ids []uint) (context.Context, func(), error) {
	// 锁序：仅运行时锁。两遍至多各处理一个批次的编号，绝不跨数据库、节点调用或等待。
	rt.mu.Lock()
	rt.initLocked()
	if rt.closed {
		rt.mu.Unlock()
		return nil, nil, sampleRPCFailure(context.Canceled)
	}
	if rt.owners[owner] {
		rt.mu.Unlock()
		return nil, nil, ErrCollectionInProgress
	}
	for _, id := range ids {
		if rt.instances[id] {
			rt.mu.Unlock()
			return nil, nil, ErrCollectionInProgress
		}
	}
	if owner != 0 {
		rt.owners[owner] = true
	}
	for _, id := range ids {
		rt.instances[id] = true
	}
	rt.wg.Add(1)
	life := rt.life
	rt.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, sampleRunTimeout)
	stop := context.AfterFunc(life, cancel)
	return ctx, func() {
		stop()
		cancel()
		// 锁序：仅运行时锁。最多删除一个批次的所有编号和一个操作员编号。
		rt.mu.Lock()
		delete(rt.owners, owner)
		for _, id := range ids {
			delete(rt.instances, id)
		}
		rt.mu.Unlock()
		rt.wg.Done()
	}, nil
}

// StartSampling 启动单个采样循环；首次立即回收遗留批次并处理已经到期的记录。
func (s *ImportDriftService) StartSampling() {
	rt := &s.sampling
	// 锁序：仅运行时锁。一次状态检查、初始化及登记，循环在锁外启动。
	rt.mu.Lock()
	if rt.started || rt.closed {
		rt.mu.Unlock()
		return
	}
	rt.initLocked()
	rt.started = true
	rt.wg.Add(1)
	ctx := rt.life
	rt.mu.Unlock()
	go func() {
		defer rt.wg.Done()
		ticker := time.NewTicker(sampleTick)
		defer ticker.Stop()
		for ctx.Err() == nil {
			if err := s.sampleDue(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("配置漂移采样异常", "code", ErrorCode(err))
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// StopSampling 先拒绝新操作，再取消自动和手动在途读取，等待失败回执写完才返回。
func (s *ImportDriftService) StopSampling() {
	rt := &s.sampling
	// 锁序：仅运行时锁。关闭只改一个标志并复制取消函数，取消和等待在锁外执行。
	rt.mu.Lock()
	rt.closed = true
	cancel := rt.cancel
	rt.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	rt.wg.Wait()
}

// 失败使用最近尝试时刻退避，不能靠改写上次成功时间来防止热循环。
func samplesDue(q *gorm.DB, now time.Time) *gorm.DB {
	before := now.Add(-samplePeriod)
	return q.Where(`(state = ? AND (reason = ? OR reason = '' OR reason IS NULL OR updated_at <= ?)) OR
		(state <> ? AND (sampled_at IS NULL OR sampled_at <= ? OR sampled_at > ?))`, DriftStateUnknown, "not_sampled", before, DriftStateUnknown, before, now)
}

func (r repository) dueTargets(now time.Time) ([]model.GitOpsDrift, error) {
	var targets []model.GitOpsDrift
	q := r.db.Model(&model.GitOpsDrift{}).Select("owner_id, instance_id").Where("instance_id IN (?)", r.db.Model(&model.Instance{}).Select("id"))
	if managedFileTableAvailable(r.db) {
		q = q.Where(`
			(owner_id <> 0 AND NOT EXISTS (
				SELECT 1 FROM gitops_managed_files mf
				WHERE mf.instance_id = gitops_drift.instance_id
				  AND mf.path = gitops_drift.path
				  AND mf.environment = gitops_drift.environment
			)) OR (owner_id = 0 AND source_type = ?)`, managedGitSourceType)
	}
	err := samplesDue(q, now).Group("owner_id, instance_id").Order("MIN(updated_at), MIN(id)").Limit(sampleRoundLimit).Find(&targets).Error
	return targets, err
}

func (r repository) expireCollections(now time.Time) error {
	// 异常退出时没有机会写失败回执。只处理超过整批读取和两次收尾预算的记录。
	return r.db.Model(&model.GitOpsCollection{}).Where("state = ? AND started_at < ?", "running", now.Add(-sampleRunTimeout-2*sampleWriteTimeout)).
		Updates(map[string]any{"state": ImportStateFailed, "finished_at": now, "error_code": string(ErrWorkerUnavailable)}).Error
}

func (s *ImportDriftService) sampleDue(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, sampleRunTimeout)
	defer cancel()
	now := time.Now().UTC()
	r := repository{s.db.WithContext(ctx)}
	if err := r.expireCollections(now); err != nil {
		return err
	}
	targets, err := r.dueTargets(now)
	if err != nil {
		return err
	}
	var failures []error
	for _, target := range targets {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		err := s.sampleDrift(ctx, target.OwnerID, target.InstanceID, &now)
		if err != nil && !errors.Is(err, ErrCollectionInProgress) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
