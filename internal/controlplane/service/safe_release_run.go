package service

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// 每个不可逆动作之前持久化阶段。若应答丢失，只能凭同一进程的退出或新进程回执继续。
func (s *SafeReleaseService) run(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan) error {
	if p.RunID == "" || p.RunID != p.ProcessID {
		return ErrSafeReleaseBlocked
	}
	if err := s.checkRoute(ctx, p); err != nil {
		return err
	}
	if op.Phase == "cancel" {
		return s.reopen(ctx, op, p, true)
	}
	if op.Phase == "drain" {
		if err := s.drain(ctx, op, p); err != nil {
			return err
		}
		if err := s.stop(ctx, op, p); err != nil {
			return err
		}
	}
	if op.Phase == "stopping" {
		if err := s.confirmStop(ctx, op, p); err != nil {
			return err
		}
		if p.Operation == "stop" {
			return s.advance(ctx, op, "stopped", "stopped")
		}
		if err := s.advance(ctx, op, "stopped", "running"); err != nil {
			return err
		}
	}
	if op.Phase == "stopped" {
		if err := s.start(ctx, op, p); err != nil {
			return err
		}
	}
	if op.Phase == "starting" {
		if err := s.warm(ctx, op, p); err != nil {
			return err
		}
	}
	if op.Phase == "resume" {
		return s.reopen(ctx, op, p, false)
	}
	return ErrSafeReleaseBlocked
}

func (s *SafeReleaseService) permitted(ctx context.Context, op *model.SafeRelease) error {
	var n int64
	err := s.db.WithContext(ctx).Model(&model.SafeRelease{}).Where("id = ? AND version = ? AND state = ? AND pause_requested = ?",
		op.ID, op.Version, "running", false).Count(&n).Error
	if err != nil || n != 1 {
		return ErrSafeReleaseBlocked
	}
	return ctx.Err()
}

func (s *SafeReleaseService) advance(ctx context.Context, op *model.SafeRelease, phase, state string) error {
	return s.move(s.db.WithContext(ctx), op, phase, state)
}

func (s *SafeReleaseService) move(db *gorm.DB, op *model.SafeRelease, phase, state string) error {
	updates := map[string]any{"dispatch_until_ms": op.DispatchUntilMs, "version": op.Version + 1, "phase": phase, "state": state, "new_run_id": op.NewRunID, "new_process_id": op.NewProcessID}
	if state == "succeeded" || state == "cancelled" {
		updates["active_instance_id"] = nil
	}
	res := db.Model(&model.SafeRelease{}).Where("id = ? AND version = ? AND state = ? AND pause_requested = ?", op.ID, op.Version, "running", false).Updates(updates)
	if res.Error != nil || res.RowsAffected != 1 {
		return ErrSafeReleaseBlocked
	}
	op.Version++
	op.Phase = phase
	op.State = state
	return nil
}

func (s *SafeReleaseService) wait(ctx context.Context, op *model.SafeRelease, budget time.Duration, check func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	ticker := time.NewTicker(s.poll)
	defer ticker.Stop()
	for {
		if err := s.permitted(ctx, op); err != nil || !time.Now().Before(deadline) {
			return ErrSafeReleaseBlocked
		}
		ready, err := check(ctx)
		// 回执与取消可能同时到达，计时器也可能晚于实际截止时间触发。
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return ErrSafeReleaseBlocked
		}
		if err != nil || ready {
			return err
		}
		select {
		case <-ctx.Done():
			return ErrSafeReleaseBlocked
		case <-ticker.C:
		}
	}
}

func (s *SafeReleaseService) checkProcess(ctx context.Context, p SafeReleasePlan, want string, revision uint64) error {
	inst, err := s.current(ctx, p)
	if err != nil || inst.Status != model.InstanceStatusRunning || inst.LifecycleRevision != revision {
		return ErrSafeReleaseBlocked
	}
	receipt, err := s.inspect(ctx, p)
	if err != nil || receipt.State != "RUNNING" || receipt.ProcessId != want {
		return ErrSafeReleaseBlocked
	}
	return nil
}

func (s *SafeReleaseService) intent(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan, run string, on bool) error {
	if err := s.permitted(ctx, op); err != nil {
		return err
	}
	if err := s.recheckAuthority(ctx, p); err != nil {
		return err
	}
	v, err := s.topology.client.SetServingDrain(ctx, topology.ServingIntent{
		Namespace: p.Namespace, ServerID: p.ServerID, OperationID: op.OperationID, ExpectedRunID: run,
		Reason: fmt.Sprintf("受控发布单 %d，审批单 %d", op.ID, op.ApprovalID),
	}, on)
	if err != nil {
		return err
	}
	if v.NamespaceID != p.NamespaceID || v.RunID != run || v.Draining != on ||
		(on && v.OperationID != op.OperationID) || (!on && v.OperationID != "") {
		return topology.ErrDrift
	}
	return nil
}

func (s *SafeReleaseService) drain(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan) error {
	if err := s.checkProcess(ctx, p, p.ProcessID, p.LifecycleRevision+op.Recovered); err != nil {
		return err
	}
	v, err := s.status(ctx, p)
	if err != nil || !v.ValidAt(time.Now()) || v.RunID != p.RunID {
		return ErrSafeReleaseBlocked
	}
	initial := uint64(0)
	if !v.Draining {
		if !v.Serving(time.Now()) {
			return ErrSafeReleaseBlocked
		}
		initial = v.Sequence
		if err = s.intent(ctx, op, p, p.RunID, true); err != nil {
			return err
		}
	} else if v.OperationID != op.OperationID {
		return ErrSafeReleaseBlocked
	}
	return s.wait(ctx, op, s.drainBudget, func(ctx context.Context) (bool, error) {
		now, err := s.status(ctx, p)
		if err != nil {
			return false, err
		}
		if !now.ValidAt(time.Now()) || !now.Draining || now.RunID != p.RunID || now.OperationID != op.OperationID {
			return false, ErrSafeReleaseBlocked
		}
		return now.Sequence > initial && now.Drained(time.Now(), p.RunID, op.OperationID), nil
	})
}

func (s *SafeReleaseService) stop(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan) error {
	if p.BatchID != 0 {
		if _, err := s.checkBatch(ctx, &p, false); err != nil {
			return err
		}
	}
	// 仅持有本实例已有的操作门，释放后再等待预热。节点 RPC 受既有优雅停服预算约束。
	defer s.instances.acquireInstanceOperation(p.InstanceID)()
	inst, err := s.current(ctx, p)
	if err != nil || inst.Status != model.InstanceStatusRunning || inst.LifecycleRevision != p.LifecycleRevision+op.Recovered {
		return ErrSafeReleaseBlocked
	}
	if p.Operation != "stop" {
		if err = s.instances.preflightStartContext(ctx, inst); err != nil {
			return ErrSafeReleaseBlocked
		}
	}
	if err = s.checkRoute(ctx, p); err != nil {
		return err
	}
	if err = s.checkProcess(ctx, p, p.ProcessID, p.LifecycleRevision+op.Recovered); err != nil {
		return err
	}
	client, ok := s.instances.pool.Get(p.NodeUUID)
	if !ok || client.SafeLifecycle == nil || client.Worker == nil {
		return ErrSafeReleaseBlocked
	}
	// 人数不可观测时不能使用零值。节点还会在生命周期门内对实际登记的端口再次直探。
	metricsCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	m, err := client.Worker.GetInstanceMetrics(metricsCtx, &workerpb.GetInstanceMetricsRequest{InstanceUuid: p.InstanceUUID,
		ServerPort: int32(p.Port), ProbePort: int32(inst.ProbePort), QueryPort: int32(inst.QueryPort)})
	cancel()
	if err != nil || m == nil || !m.PlayersAvailable || m.OnlinePlayers != 0 {
		return ErrSafeReleaseBlocked
	}
	v, err := s.status(ctx, p)
	if err != nil || !v.Drained(time.Now(), p.RunID, op.OperationID) {
		return ErrSafeReleaseBlocked
	}
	if err := s.recheckAuthority(ctx, p); err != nil {
		return err
	}
	op.DispatchUntilMs = v.ObservedAtMs + topology.ServingLifetime.Milliseconds()
	budget := delegateRPCTimeout("stop", s.instances.gracefulStopTimeoutSeconds())
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if e := s.move(tx, op, "stopping", "running"); e != nil {
			return e
		}
		return beginLifecycle(tx, inst, model.InstanceStatusStopping, budget)
	})
	if err != nil {
		return err
	}
	inst.Status = model.InstanceStatusStopping
	stopCtx, done := context.WithTimeout(ctx, budget)
	defer done()
	receipt, dispatchErr := client.SafeLifecycle.Stop(stopCtx, &workerpb.SafeStopRequest{Target: p.target(), ExpectedProcessId: p.ProcessID,
		OperationId: op.OperationID, ValidUntilMs: op.DispatchUntilMs})
	if dispatchErr != nil || !receiptCurrent(receipt, p) || receipt.State != "STOPPED" || receipt.StoppedOperationId != op.OperationID || receipt.ProcessId != p.ProcessID {
		reconcileLifecycleObservation(s.db, client.Worker, inst, "受控停止结果待复核")
		return ErrSafeReleaseBlocked
	}
	completeLifecycle(s.db, client.Worker, inst, model.InstanceStatusStopped)
	return nil
}

// confirmStop 同时约束生命周期序号和节点凭据。迟到响应或控制面重启后禁止推断操作已生效。
func (s *SafeReleaseService) confirmStop(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan) error {
	inst, err := s.current(ctx, p)
	if err != nil || inst.LifecycleRevision != p.LifecycleRevision+op.Recovered+1 {
		return ErrSafeReleaseBlocked
	}
	f, err := s.inspect(ctx, p)
	if err != nil || f.State != "STOPPED" || f.ProcessId != p.ProcessID || f.StoppedOperationId != op.OperationID {
		return ErrSafeReleaseBlocked
	}
	if inst.Status == model.InstanceStatusStopping {
		if latest, err := saveLifecycle(s.db, inst, lifecycleChanges(model.InstanceStatusStopped, "")); err != nil || latest != nil {
			return ErrSafeReleaseBlocked
		}
	} else if inst.Status != model.InstanceStatusStopped {
		return ErrSafeReleaseBlocked
	}
	return nil
}

func (s *SafeReleaseService) start(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan) error {
	if p.BatchID != 0 {
		if _, err := s.checkBatch(ctx, &p, false); err != nil {
			return err
		}
	}
	return s.instances.startWithGuard(p.InstanceID, p.NodeID, func(inst *model.Instance) error {
		if inst.Status != model.InstanceStatusStopped || inst.LifecycleRevision != p.LifecycleRevision+op.Recovered+1 {
			return ErrSafeReleaseBlocked
		}
		if err := s.confirmStop(ctx, op, p); err != nil {
			return err
		}
		if err := s.checkRoute(ctx, p); err != nil {
			return err
		}
		if err := s.recheckAuthority(ctx, p); err != nil {
			return err
		}
		budget := delegateRPCTimeout("start", s.instances.gracefulStopTimeoutSeconds())
		op.DispatchUntilMs = time.Now().Add(budget).UnixMilli()
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := s.move(tx, op, "starting", "running"); err != nil {
				return err
			}
			return beginLifecycle(tx, inst, model.InstanceStatusStarting, budget)
		})
	})
}

func (s *SafeReleaseService) warm(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan) error {
	err := s.wait(ctx, op, s.startupBudget, func(ctx context.Context) (bool, error) {
		inst, err := s.current(ctx, p)
		if err != nil || inst.LifecycleRevision != p.LifecycleRevision+op.Recovered+2 {
			return false, ErrSafeReleaseBlocked
		}
		if inst.Status == model.InstanceStatusStarting {
			return false, nil
		}
		if inst.Status != model.InstanceStatusRunning {
			return false, ErrSafeReleaseBlocked
		}
		f, err := s.inspect(ctx, p)
		if err != nil || f.State != "RUNNING" {
			return false, nil
		}
		if f.ProcessId == p.ProcessID || op.NewProcessID != "" && op.NewProcessID != f.ProcessId {
			return false, ErrSafeReleaseBlocked
		}
		if op.NewProcessID == "" {
			op.NewProcessID = f.ProcessId
			if err = s.advance(ctx, op, "starting", "running"); err != nil {
				return false, err
			}
		}
		v, err := s.status(ctx, p)
		if err != nil {
			return false, err
		}
		if !v.Draining || v.OperationID != op.OperationID {
			return false, ErrSafeReleaseBlocked
		}
		if !v.ValidAt(time.Now()) || v.RunID == p.RunID {
			return false, nil
		}
		if v.RunID != f.ProcessId || (op.NewRunID != "" && op.NewRunID != v.RunID) {
			return false, ErrSafeReleaseBlocked
		}
		if op.NewRunID == "" {
			op.NewRunID = v.RunID
			if err = s.advance(ctx, op, "starting", "running"); err != nil {
				return false, err
			}
		}
		return v.Drained(time.Now(), op.NewRunID, op.OperationID), nil
	})
	if err != nil {
		return err
	}
	return s.advance(ctx, op, "resume", "running")
}

func (s *SafeReleaseService) reopen(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan, cancel bool) error {
	run, process, revision := op.NewRunID, op.NewProcessID, p.LifecycleRevision+op.Recovered+2
	if cancel {
		run, process, revision = p.RunID, p.ProcessID, p.LifecycleRevision+op.Recovered
	}
	if run == "" || run != process {
		return ErrSafeReleaseBlocked
	}
	if !cancel && p.BatchID != 0 {
		if _, err := s.checkBatch(ctx, &p, true); err != nil {
			return err
		}
	}
	if err := s.checkRoute(ctx, p); err != nil {
		return err
	}
	if err := s.checkProcess(ctx, p, process, revision); err != nil {
		return err
	}
	v, err := s.status(ctx, p)
	if err != nil || !v.ValidAt(time.Now()) || v.RunID != run {
		return ErrSafeReleaseBlocked
	}
	if v.Draining {
		if v.OperationID != op.OperationID || !cancel && !v.Drained(time.Now(), run, op.OperationID) {
			return ErrSafeReleaseBlocked
		}
		if err = s.intent(ctx, op, p, run, false); err != nil {
			return err
		}
	} else if v.OperationID != "" {
		return ErrSafeReleaseBlocked
	} else if !cancel {
		// 上轮可能已解除但丢了回包。必须通过同单幂等接口再次核验归属。
		if err = s.intent(ctx, op, p, run, false); err != nil {
			return err
		}
	}
	err = s.wait(ctx, op, s.drainBudget, func(ctx context.Context) (bool, error) {
		v, err := s.status(ctx, p)
		if err != nil {
			return false, err
		}
		if v.RunID != run || v.Draining || v.OperationID != "" {
			return false, ErrSafeReleaseBlocked
		}
		return v.Serving(time.Now()), nil
	})
	if err != nil {
		return err
	}
	if err = s.checkProcess(ctx, p, process, revision); err != nil {
		return err
	}
	if err = s.checkRoute(ctx, p); err != nil {
		return err
	}
	if cancel {
		return s.advance(ctx, op, "complete", "cancelled")
	}
	if p.BatchID == 0 {
		return s.advance(ctx, op, "complete", "succeeded")
	}
	return s.completeBatch(ctx, op, p)
}

func (s *SafeReleaseService) completeBatch(ctx context.Context, op *model.SafeRelease, p SafeReleasePlan) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var target model.DeliveryTarget
		if err := tx.Where("batch_id = ? AND target_id = ? AND state = ?", p.BatchID, p.InstanceID, model.DeliveryTargetStateReadbackOK).Take(&target).Error; err != nil {
			return ErrDeliveryManifestChanged
		}
		res := tx.Model(&target).Where("state = ? AND applied_digest = ? AND expected_digest = ?", model.DeliveryTargetStateReadbackOK, p.FilesDigest, p.FilesDigest).Update("state", model.DeliveryTargetStateActivated)
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrDeliveryManifestChanged
		}
		payload, _ := json.Marshal(map[string]any{"operationId": op.OperationID, "approvalId": op.ApprovalID, "instanceId": p.InstanceID, "manifestDigest": p.ManifestDigest})
		if err := tx.Create(&model.DeliveryEvent{BatchID: p.BatchID, TargetID: &target.ID, Kind: "delivery.serving_confirmed", Payload: string(payload), CreatedBy: p.Actor}).Error; err != nil {
			return err
		}
		return s.move(tx, op, "complete", "succeeded")
	})
}
