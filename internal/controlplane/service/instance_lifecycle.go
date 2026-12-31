package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

func transientLifecycle(state model.InstanceStatus) bool {
	return state == model.InstanceStatusStarting || state == model.InstanceStatusStopping
}

// 操作序号只在受理新动作时递增。不能拿每拍心跳都会刷新的 updated_at 识别操作。
func lifecycleQuery(db *gorm.DB, i *model.Instance) *gorm.DB {
	return db.Model(&model.Instance{}).Where("id = ? AND uuid = ? AND node_id = ? AND status = ? AND lifecycle_revision = ?",
		i.ID, i.UUID, i.NodeID, i.Status, i.LifecycleRevision)
}

func beginLifecycle(db *gorm.DB, i *model.Instance, target model.InstanceStatus, budget time.Duration) error {
	if err := importReady(i); err != nil {
		return err
	}
	changes := map[string]any{"lifecycle_revision": gorm.Expr("lifecycle_revision + 1"), "lifecycle_deadline_at": nil,
		"status": target, "status_reason": "", "status_reason_source": "", "lifecycle": nil, "p_id": 0}
	if i.Lifecycle != nil && budget > 0 {
		changes["lifecycle"] = cpgrpc.LifecycleJSON(&model.InstanceLifecycle{
			Business: "unknown", Wrapper: "unknown", InFlight: true, ConfirmedAtMs: i.Lifecycle.ConfirmedAtMs,
			CheckedAtMs: i.Lifecycle.CheckedAtMs, CircuitReason: i.Lifecycle.CircuitReason,
		})
	}
	if budget > 0 {
		changes["lifecycle_deadline_at"] = time.Now().Add(budget)
	}
	result := lifecycleQuery(db, i).Updates(changes)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrInvalidTransition
	}
	i.LifecycleRevision++
	return nil
}

func lifecycleDue(i *model.Instance, now time.Time) bool {
	if !transientLifecycle(i.Status) {
		return false
	}
	if i.LifecycleDeadlineAt != nil {
		return !i.LifecycleDeadlineAt.After(now)
	}
	// 兼容升级前的过渡态；新操作用独立期限。
	return !i.UpdatedAt.Add(delegateRPCTimeout("restart", 0)).After(now)
}

// 未命中必须重读。只有原节点、原操作还在过期过渡态时，才允许发起一次新查询，绝不重放旧回执。
func saveLifecycle(db *gorm.DB, i *model.Instance, updates map[string]any) (*model.Instance, error) {
	return saveLifecycleWithLogger(db, i, updates, slog.Default())
}

func saveLifecycleWithLogger(db *gorm.DB, i *model.Instance, updates map[string]any, logger *slog.Logger) (*model.Instance, error) {
	// 旧数据没有独立时限。首次复核前固定原期限，避免重复核实刷新 updated_at 后延长等待。
	if transientLifecycle(i.Status) && i.LifecycleDeadlineAt == nil {
		if _, settled := updates["lifecycle_deadline_at"]; !settled {
			updates["lifecycle_deadline_at"] = i.UpdatedAt.Add(delegateRPCTimeout("restart", 0))
		}
	}
	result := lifecycleQuery(db, i).Updates(updates)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 0 {
		return nil, nil
	}
	var latest model.Instance
	err := db.First(&latest, i.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	logger.Warn("生命周期结果条件回写被跳过：派发前事实已变化", "instanceId", i.UUID, "observedStatus", i.Status, "currentStatus", latest.Status)
	if latest.UUID == i.UUID && latest.NodeID == i.NodeID && latest.LifecycleRevision == i.LifecycleRevision && lifecycleDue(&latest, time.Now()) {
		return &latest, nil
	}
	return nil, nil
}

func lifecycleChanges(state model.InstanceStatus, reason string) map[string]any {
	updates := map[string]any{"status": state, "status_reason": reason, "status_reason_source": ""}
	if state != model.InstanceStatusRunning {
		updates["p_id"] = 0
	}
	if !transientLifecycle(state) {
		updates["lifecycle_deadline_at"] = nil
		updates["lifecycle"] = nil
	}
	return updates
}

func writeLifecycleObservation(db *gorm.DB, i *model.Instance, target model.InstanceStatus, reason string) {
	latest, err := saveLifecycle(db, i, lifecycleChanges(target, reason))
	if err == nil && latest != nil {
		// 无可用客户端时也记录本次复核，不将旧操作的终态套用到新读数。
		err = queryLifecycle(context.Background(), db, nil, latest, latest.StatusReason, latest.StatusReason)
	}
	if err != nil {
		slog.Warn("生命周期结果条件回写失败", "instanceId", i.UUID, "error", err)
	}
}

func completeLifecycle(db *gorm.DB, w workerpb.WorkerServiceClient, i *model.Instance, target model.InstanceStatus) {
	latest, err := saveLifecycle(db, i, lifecycleChanges(target, ""))
	if err != nil {
		slog.Warn("生命周期结果条件回写失败", "instanceId", i.UUID, "error", err)
		return
	}
	if latest != nil {
		reconcileLifecycleResult(db, w, latest, latest.StatusReason, "操作结果待确认，等待复核")
	}
}

func reconcileLifecycleResult(db *gorm.DB, w workerpb.WorkerServiceClient, i *model.Instance, known, pending string) {
	if err := queryLifecycle(context.Background(), db, w, i, known, pending); err != nil {
		slog.Warn("生命周期状态复核失败", "instanceId", i.UUID, "error", err)
	}
}

// queryLifecycle 同时用于失败回查、超时巡检和人工复核。无响应、未知状态、在途操作都不写 status。
func queryLifecycle(parent context.Context, db *gorm.DB, w workerpb.WorkerServiceClient, i *model.Instance, known, pending string) error {
	for attempt := 0; attempt < 2; attempt++ {
		var reply *workerpb.GetInstanceStatusResponse
		if w != nil {
			ctx, cancel := context.WithTimeout(parent, 2*time.Second)
			r, err := w.GetInstanceStatus(ctx, &workerpb.InstanceActionRequest{InstanceUuid: i.UUID})
			cancel()
			if err == nil && r != nil && (r.InstanceUuid == "" || r.InstanceUuid == i.UUID) {
				reply = r
			}
		}
		status := model.InstanceStatus(reply.GetState())
		snapshot := cpgrpc.LifecycleSnapshot(reply.GetLifecycle(), i.Lifecycle)
		updates := map[string]any{"status_reason": pending, "status_reason_source": ""}
		if pending == i.StatusReason {
			updates["status_reason_source"] = i.StatusReasonSource
		}
		if snapshot == nil && (reply == nil || transientLifecycle(status) || status == "") {
			snapshot = &model.InstanceLifecycle{Business: "unknown", Wrapper: "unknown", CheckedAtMs: time.Now().UnixMilli(), WorkerOffline: reply == nil}
			if i.Lifecycle != nil {
				snapshot.ConfirmedAtMs = i.Lifecycle.ConfirmedAtMs
				snapshot.CircuitReason = i.Lifecycle.CircuitReason
			}
			if reply == nil {
				snapshot.PendingReason = "Worker 未连接或查询超时，等待重连后复核"
			} else if transientLifecycle(status) || status == "" {
				snapshot.PendingReason = "Worker 尚未提供可确认的进程状态"
			}
		}
		switch status {
		case model.InstanceStatusRunning, model.InstanceStatusStopped, model.InstanceStatusCrashed, model.InstanceStatusStarting, model.InstanceStatusStopping:
			if !cpgrpc.LifecyclePending(status, snapshot) {
				updates = lifecycleChanges(status, known)
				// 复核只接管 Worker 自己写入的熔断原因，不清理控制面失败或其他巡检结论。
				workerReason := known == i.StatusReason && i.StatusReasonSource == "worker"
				if workerReason {
					updates["status_reason_source"] = i.StatusReasonSource
				}
				if snapshot != nil && snapshot.CircuitReason != "" && (known == "" || workerReason) {
					updates["status_reason"] = snapshot.CircuitReason
					updates["status_reason_source"] = "worker"
				} else if workerReason && i.Lifecycle != nil && i.Lifecycle.CircuitReason == known &&
					snapshot != nil && snapshot.CircuitReason == "" && status == model.InstanceStatusRunning {
					updates["status_reason"] = ""
					updates["status_reason_source"] = ""
				}
			}
		}
		if snapshot != nil {
			updates["lifecycle"] = cpgrpc.LifecycleJSON(snapshot)
		}

		latest, err := saveLifecycle(db, i, updates)
		if err != nil || latest == nil {
			return err
		}
		i = latest
	}
	return nil
}

// RecheckLifecycle 不在生命周期锁后排队，更不能因复核本身触发新的启停。
func (s *InstanceService) RecheckLifecycle(ctx context.Context, id uint) (*model.Instance, error) {
	return s.recheckLifecycle(ctx, id, time.Time{})
}

func (s *InstanceService) recheckLifecycle(ctx context.Context, id uint, dueAt time.Time) (*model.Instance, error) {
	i, err := s.GetByID(id)
	if err != nil {
		return nil, err
	}
	if i.ImportState != "" || i.Status == model.InstanceStatusDamaged || (!dueAt.IsZero() && !lifecycleDue(i, dueAt)) {
		return i, nil
	}
	s.operationLocksMu.Lock()
	busy := s.operationLocks[id] != nil
	s.operationLocksMu.Unlock()
	if busy {
		o := &model.InstanceLifecycle{InFlight: true, Business: "unknown", Wrapper: "unknown", CheckedAtMs: time.Now().UnixMilli(), PendingReason: "控制面仍有在途操作，未重复派发"}
		if i.Lifecycle != nil {
			o.ConfirmedAtMs = i.Lifecycle.ConfirmedAtMs
			o.CircuitReason = i.Lifecycle.CircuitReason
		}
		_, err = saveLifecycle(s.db, i, map[string]any{"lifecycle": cpgrpc.LifecycleJSON(o)})
	} else {
		var node model.Node
		var w workerpb.WorkerServiceClient
		if s.pool != nil && s.db.First(&node, i.NodeID).Error == nil {
			if client, ok := s.pool.Get(node.UUID); ok {
				w = client.Worker
			}
		}
		err = queryLifecycle(ctx, s.db, w, i, i.StatusReason, i.StatusReason)
	}
	if err != nil {
		return nil, err
	}
	return s.GetByID(id)
}

// StartLifecycleReconciler 与异步委托共享退出信号，心跳中断时也能解释超时。
func (s *InstanceService) StartLifecycleReconciler() {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	if s.bgCtx.Err() != nil {
		return
	}
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-s.bgCtx.Done():
				return
			case now := <-t.C:
				s.recheckOverdue(now)
			}
		}
	}()
}

func (s *InstanceService) recheckOverdue(now time.Time) {
	var ids []uint
	err := s.db.Model(&model.Instance{}).Where("status IN ?", []model.InstanceStatus{model.InstanceStatusStarting, model.InstanceStatusStopping}).
		Where("lifecycle_deadline_at <= ? OR (lifecycle_deadline_at IS NULL AND updated_at <= ?)", now, now.Add(-delegateRPCTimeout("restart", 0))).
		Pluck("id", &ids).Error
	if err != nil {
		slog.Warn("查询超时生命周期操作失败", "error", err)
		return
	}
	for _, id := range ids {
		if s.bgCtx.Err() != nil {
			return
		}
		if _, err := s.recheckLifecycle(s.bgCtx, id, now); err != nil {
			slog.Warn("超时复核失败", "instanceID", id, "error", err)
		}
	}
}
