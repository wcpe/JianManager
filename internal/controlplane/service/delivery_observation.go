package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"time"

	"github.com/pelletier/go-toml/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type velocityChange struct {
	Before, After string
	Max           int64
}

// 只对能在状态查询中验证的单一变化作出生效判断。其它字段、透传或多文件变更不推断。
func velocityDelta(before, after []byte) *velocityChange {
	var a, b map[string]any
	if toml.Unmarshal(before, &a) != nil || toml.Unmarshal(after, &b) != nil {
		return nil
	}
	const field = "show-max-players"
	old, known := a[field].(int64)
	max, ok := b[field].(int64)
	if !known || !ok || max <= 0 || max > 1<<31-1 || max == old {
		return nil
	}
	delete(a, field)
	delete(b, field)
	if !reflect.DeepEqual(a, b) {
		return nil
	}
	return &velocityChange{Before: gitops.ManifestDigest(before), After: gitops.ManifestDigest(after), Max: max}
}

func (r *deliveryRecord) velocityChange(t model.DeliveryTarget) *velocityChange {
	if r.steps[t.ID]["apply"].Receipt != "written:1,unchanged:0" {
		return nil
	}
	var found *velocityChange
	for _, event := range r.events {
		if event.Kind != "delivery.velocity_delta" || event.TargetID == nil || *event.TargetID != t.ID {
			continue
		}
		var delta velocityChange
		if found != nil || json.Unmarshal([]byte(event.Payload), &delta) != nil || !validSum(delta.Before) || delta.Before == delta.After || delta.After != t.AppliedDigest || delta.Max <= 0 {
			return nil
		}
		found = &delta
	}
	// 旧磁盘版本无法证明本批写入前的内容。缺少前置摘要就不追认生效。
	return found
}

func (r *deliveryRecord) singleVelocity(t model.DeliveryTarget) bool {
	if len(r.targets) != 1 || len(r.files[t.TargetID]) != 1 || !validSum(t.AppliedDigest) {
		return false
	}
	digest, ok := r.readbacks(t)[gitopsconfig.Velocity]
	return ok && digest == t.AppliedDigest
}

func earlierTargets(db *gorm.DB, t model.DeliveryTarget) *gorm.DB {
	return db.Model(&model.DeliveryTarget{}).Joins("JOIN delivery_batches b ON b.id=delivery_targets.batch_id").
		Joins("JOIN release_manifest_items i ON i.manifest_id=b.manifest_id AND i.target_id=delivery_targets.target_id").
		Where("delivery_targets.target_id=? AND b.id<? AND b.state=? AND i.kind=? AND i.path=?", t.TargetID, t.BatchID, model.DeliveryBatchSucceeded, "config", gitopsconfig.Velocity)
}

type velocityCandidate struct {
	batch  model.DeliveryBatch
	target model.DeliveryTarget
	inst   model.Instance
	max    int64
}

// 只检查可能写过同一文件的后续操作。准备失败、无写入的同摘要复核不会使先前版本失去观测机会。
func noLaterVelocityWrite(db *gorm.DB, original model.DeliveryTarget) bool {
	var rows []model.DeliveryTarget
	err := db.Model(&model.DeliveryTarget{}).Joins("JOIN delivery_batches d ON d.id=delivery_targets.batch_id").
		Joins("JOIN release_manifest_items i ON i.manifest_id=d.manifest_id AND i.target_id=delivery_targets.target_id").
		Where("delivery_targets.target_id=? AND d.id>? AND d.state<>? AND i.kind=? AND i.path=?", original.TargetID, original.BatchID, model.DeliveryBatchCancelled, "config", gitopsconfig.Velocity).Find(&rows).Error
	if err != nil {
		return false
	}
	for _, row := range rows {
		var apply model.DeliveryStep
		if db.Where("target_id=? AND name=?", row.ID, "apply").Take(&apply).Error != nil {
			return false
		}
		if row.State == model.DeliveryTargetStateFailed && row.CurrentStep == "prepare" && apply.State == model.DeliveryStepPending && apply.Attempt == 0 {
			continue
		}
		if apply.State != model.DeliveryStepSucceeded || apply.Receipt != "written:0,unchanged:1" || row.State != model.DeliveryTargetStateReadbackOK || row.AppliedDigest != original.AppliedDigest || row.ExpectedDigest != row.AppliedDigest {
			return false
		}
		var b model.DeliveryBatch
		if db.First(&b, row.BatchID).Error != nil {
			return false
		}
		record, err := loadDeliveryRecord(db, b)
		if err != nil || !record.singleVelocity(row) {
			return false
		}
	}
	return true
}

func currentVelocity(db *gorm.DB, id uint) (*velocityCandidate, error) {
	var b model.DeliveryBatch
	if e := db.First(&b, id).Error; e != nil {
		return nil, e
	}
	if b.Verification != nil {
		return nil, ErrDeliveryBatchState
	}
	r, e := loadDeliveryRecord(db, b)
	if e != nil || len(r.targets) != 1 {
		return nil, ErrDeliveryBatchState
	}
	t := r.targets[0]
	if !r.singleVelocity(t) {
		return nil, ErrDeliveryBatchState
	}
	var i model.Instance
	if db.Preload("Node").First(&i, t.TargetID).Error != nil || i.Node.Status != model.NodeStatusOnline || i.Node.UUID == "" || i.Status != model.InstanceStatusRunning ||
		i.Role != model.InstanceRoleProxy || i.ProcessType != model.ProcessTypeDaemon || i.RuntimeDriftPID != 0 || i.ImportState != "" || i.PID <= 0 || i.ServerPort <= 0 || i.ServerPort > 65535 ||
		deskEnvironment(&i) != r.manifest.Environment || !slices.Contains(model.ParseTags(i.Tags), "platform:velocity") {
		return nil, ErrDeliveryBatchState
	}
	if !noLaterVelocityWrite(db, t) {
		return nil, ErrDeliveryBatchState
	}
	var binding model.GitOpsManagedFile
	if db.Where("instance_id=? AND path=? AND environment=?", i.ID, gitopsconfig.Velocity, r.manifest.Environment).Take(&binding).Error != nil ||
		binding.RepoPath != "environments/"+r.manifest.Environment+"/instances/"+i.Name+"/files/"+gitopsconfig.Velocity || binding.ExpectedHash != t.AppliedDigest || binding.SourceCommit != r.manifest.SourceCommit || binding.SourceTree != r.manifest.SourceTree || binding.BindingRevision != r.manifest.Revision {
		return nil, ErrDeliveryManifestChanged
	}
	change := r.velocityChange(t)
	if change == nil || change.After != t.AppliedDigest {
		return nil, ErrDeliveryManifestChanged
	}
	return &velocityCandidate{batch: b, target: t, inst: i, max: change.Max}, nil
}

func (c *velocityCandidate) proof(r *workerpb.SafeLifecycleReceipt) *model.DeliveryVerification {
	i := &c.inst
	if !receiptCurrent(r, SafeReleasePlan{InstanceUUID: i.UUID}) || r.State != "RUNNING" || r.StoppedOperationId != "" || r.Velocity == nil {
		return nil
	}
	v := r.Velocity
	if v.ConfigDigest != c.target.AppliedDigest || int(v.ServerPort) != i.ServerPort || int64(v.ObservedMax) != c.max || v.ConfiguredMax != v.ObservedMax || c.max <= 0 ||
		v.ProcessStartedMs <= c.batch.UpdatedAt.UnixMilli() || v.ProcessStartedMs >= r.CheckedAtMs || v.FileModifiedMs <= 0 || v.FileModifiedMs >= v.ProcessStartedMs {
		return nil
	}
	started := time.UnixMilli(v.ProcessStartedMs).UTC()
	return &model.DeliveryVerification{Kind: runtimeVerified, ManifestDigest: c.batch.ManifestDigest, TargetCount: 1, FileCount: 1,
		Generation: jarGeneration(i, r.ProcessId), ProcessStartedAt: &started, CheckedAt: time.UnixMilli(r.CheckedAtMs).UTC(), ObservedMax: int(c.max)}
}

func (s *DeliveryService) confirmVelocity(ctx context.Context, first *velocityCandidate, r *workerpb.SafeLifecycleReceipt) error {
	db := s.db.WithContext(ctx)
	return db.Transaction(func(tx *gorm.DB) error {
		var locked model.Instance
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, first.inst.ID).Error; e != nil {
			return e
		}
		latest, e := currentVelocity(tx, first.batch.ID)
		if e != nil {
			return e
		}
		if latest.target.ID != first.target.ID || latest.batch.ManifestDigest != first.batch.ManifestDigest || latest.max != first.max ||
			latest.inst.LifecycleRevision != first.inst.LifecycleRevision || latest.inst.PID != first.inst.PID || latest.inst.NodeID != first.inst.NodeID ||
			latest.inst.ServerPort != first.inst.ServerPort || latest.inst.WorkDir != first.inst.WorkDir || latest.inst.Node.UUID != first.inst.Node.UUID || latest.inst.UUID != first.inst.UUID {
			return ErrDeliveryManifestChanged
		}
		proof := latest.proof(r)
		if proof == nil || !s.deployment.accepts(&latest.inst) || s.deployment.protects(&latest.inst) {
			return ErrDeliveryBatchState
		}
		if e = saveVerification(tx, latest.batch, proof); e != nil {
			return e
		}
		// 相同目标的旧版本没有本次运行代次的证据，绝不能回填成已激活。
		var older []model.DeliveryTarget
		if err := earlierTargets(tx, latest.target).Where("b.verification IS NULL AND delivery_targets.state=?", model.DeliveryTargetStateReadbackOK).Find(&older).Error; err != nil {
			return err
		}
		for _, prev := range older {
			var b model.DeliveryBatch
			if tx.First(&b, prev.BatchID).Error != nil {
				continue
			}
			record, err := loadDeliveryRecord(tx, b)
			if err != nil || !record.singleVelocity(prev) || record.manifest.Environment != deskEnvironment(&latest.inst) || !latest.batch.CreatedAt.After(b.UpdatedAt) {
				continue
			}
			v := &model.DeliveryVerification{Kind: deliverySuperseded, CheckedAt: proof.CheckedAt, ManifestDigest: b.ManifestDigest, TargetCount: 1, FileCount: 1, Generation: proof.Generation}
			// 其它申请人的操作不把批次编号带给本批的查看者。
			if b.CreatedBy == latest.batch.CreatedBy {
				v.EvidenceBatches = []uint{latest.batch.ID}
			}
			if err = saveVerification(tx, b, v); err != nil {
				return err
			}
		}
		return nil
	})
}

// 只走已连接的 Worker 反向隧道。启动未完成、旧节点或证据不完整时，保留待核验。
func (s *DeliveryService) observeVelocity(ctx context.Context, inst *InstanceService) {
	db := s.db.WithContext(ctx)
	var ids []uint
	if e := db.Table("delivery_batches b").Joins("JOIN delivery_targets t ON b.id=t.batch_id").
		Joins("JOIN release_manifest_items i ON i.manifest_id=b.manifest_id AND i.target_id=t.target_id").
		Where("EXISTS (SELECT 1 FROM delivery_events e WHERE e.batch_id=b.id AND e.target_id=t.id AND e.kind=?)", "delivery.velocity_delta").
		Where("b.state=? AND b.verification IS NULL AND t.state=? AND i.kind=? AND i.path=?", model.DeliveryBatchSucceeded, model.DeliveryTargetStateReadbackOK, "config", gitopsconfig.Velocity).
		Group("t.target_id").Pluck("max(b.id)", &ids).Error; e != nil {
		return
	}
	for _, id := range ids {
		c, e := currentVelocity(db, id)
		if e != nil || s.deployment == nil || s.deployment.Role != DevelopmentPlane || s.deployment.protects(&c.inst) || !s.deployment.accepts(&c.inst) {
			continue
		}
		client, ok := inst.pool.Get(c.inst.Node.UUID)
		if !ok || client.SafeLifecycle == nil {
			continue
		}
		limited, cancel := context.WithTimeout(ctx, 6*time.Second)
		r, err := client.SafeLifecycle.Inspect(limited, &workerpb.SafeLifecycleTarget{InstanceUuid: c.inst.UUID, ServerPort: uint32(c.inst.ServerPort), ObserveVelocity: true})
		cancel()
		if err == nil && c.proof(r) != nil {
			if e := s.confirmVelocity(ctx, c, r); e != nil && ctx.Err() == nil {
				slog.Warn("运行回执已变化，将重新核对", "batch", c.batch.ID)
			}
		}
	}
}

func (s *DeliveryService) ObserveDeliveryRuntime(ctx context.Context, inst *InstanceService) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		s.observeVelocity(ctx, inst)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
