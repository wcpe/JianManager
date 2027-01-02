package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/proto/workerpb"
)

type configChange struct {
	Identity   string            `json:"identity,omitempty"`
	Revision   uint64            `json:"revision,omitempty"`
	Companions map[string]string `json:"companions,omitempty"`
	Written    int               `json:"written,omitempty"`
	Before     string            `json:"before"`
	After      string            `json:"after"`
	Max        int64             `json:"max"`
	Semantic   string            `json:"semantic,omitempty"`
	MOTD       string            `json:"motd,omitempty"`
}

// 只对能在状态查询中验证的单一变化作出生效判断。其它字段、透传或多文件变更不推断。
func velocityDelta(before, after []byte) *configChange {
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
	return &configChange{Before: gitops.ManifestDigest(before), After: gitops.ManifestDigest(after), Max: max}
}

func runtimeDelta(path string, before, after []byte) *configChange {
	switch path {
	case gitopsconfig.Velocity:
		return velocityDelta(before, after)
	case gitopsconfig.Properties:
		expected, ok := gitopsconfig.BackendChange(string(before), string(after), true)
		if ok {
			return &configChange{Before: gitops.ManifestDigest(before), After: gitops.ManifestDigest(after), Max: int64(expected.Max), Semantic: expected.Semantic, MOTD: expected.MOTD}
		}
	}
	return nil
}

func changeEvent(path string) string {
	if path == gitopsconfig.Properties {
		return "delivery.backend_delta"
	}
	return "delivery.velocity_delta"
}

// 平台必须来自唯一的受管标签，不能根据文件名或实例名推断。
func runtimePlatform(i *model.Instance) string {
	platform := ""
	for _, tag := range model.ParseTags(i.Tags) {
		if strings.HasPrefix(tag, "platform:") {
			if platform != "" || tag == "platform:" {
				return ""
			}
			platform = strings.TrimPrefix(tag, "platform:")
		}
		if strings.HasPrefix(tag, "role:") && tag != "role:"+string(i.Role) {
			if i.Role == model.InstanceRoleBackend && slices.Contains([]string{"role:lobby", "role:game", "role:login"}, tag) {
				continue
			}
			return ""
		}
	}
	if platform == "velocity" && i.Role == model.InstanceRoleProxy || (platform == "paper" || platform == "folia") && i.Role == model.InstanceRoleBackend {
		return platform
	}
	return ""
}

func runtimePath(platform string) string {
	switch platform {
	case "velocity":
		return gitopsconfig.Velocity
	case "paper", "folia":
		return gitopsconfig.Properties
	}
	return ""
}

func (r *deliveryRecord) configChange(t model.DeliveryTarget, path string) *configChange {
	expected := r.checkedReadbacks(t, true)[path]
	if !validSum(expected) {
		return nil
	}
	var found *configChange
	for _, event := range r.events {
		if event.Kind != changeEvent(path) || event.TargetID == nil || *event.TargetID != t.ID {
			continue
		}
		var delta configChange
		if found != nil || json.Unmarshal([]byte(event.Payload), &delta) != nil || !validSum(delta.Before) || (delta.Before == delta.After && (path != gitopsconfig.Properties || !isRollbackDelivery(r.batch.IdempotencyKey))) || delta.After != expected || delta.Max <= 0 {
			return nil
		}
		if path == gitopsconfig.Properties {
			if !validSum(delta.Identity) || len(delta.Companions) != len(r.files[t.TargetID])-1 {
				return nil
			}
			for _, item := range r.files[t.TargetID] {
				if item.Path != path && (!gitopsconfig.BackendCompanion(item.Path) || !validSum(delta.Companions[item.Path])) {
					return nil
				}
			}
			if !validSum(delta.Semantic) || delta.MOTD != "" && !validSum(delta.MOTD) || delta.Max > 1<<31-1 {
				return nil
			}
		} else if delta.Semantic != "" || delta.MOTD != "" {
			return nil
		}
		if path == gitopsconfig.Velocity && delta.Written == 0 {
			delta.Written = 1
		}
		count := len(r.files[t.TargetID])
		if delta.Written < 0 || delta.Written == 0 && delta.Before != delta.After || delta.Written > count || r.steps[t.ID]["apply"].Receipt != fmt.Sprintf("written:%d,unchanged:%d", delta.Written, count-delta.Written) {
			return nil
		}
		found = &delta
	}
	// 旧磁盘版本无法证明本批写入前的内容。缺少前置摘要就不追认生效。
	return found
}

func (r *deliveryRecord) singleConfig(t model.DeliveryTarget, path string) bool {
	if len(r.targets) != 1 || len(r.files[t.TargetID]) != 1 || !validSum(t.AppliedDigest) {
		return false
	}
	digest, ok := r.readbacks(t)[path]
	return ok && digest == t.AppliedDigest
}

func earlierTargets(db *gorm.DB, t model.DeliveryTarget, path string) *gorm.DB {
	return db.Model(&model.DeliveryTarget{}).Joins("JOIN delivery_batches b ON b.id=delivery_targets.batch_id").
		Joins("JOIN release_manifest_items i ON i.manifest_id=b.manifest_id AND i.target_id=delivery_targets.target_id").
		Where("delivery_targets.target_id=? AND b.id<? AND b.state=? AND i.kind=? AND i.path=?", t.TargetID, t.BatchID, model.DeliveryBatchSucceeded, "config", path)
}

type runtimeCandidate struct {
	paired                   pairedExpectation
	batch                    model.DeliveryBatch
	target                   model.DeliveryTarget
	inst                     model.Instance
	max                      int64
	platform, semantic, motd string
	companions               map[string]string
	files                    map[string]string
}

// 只检查可能写过同一文件的后续操作。准备失败、无写入的同摘要复核不会使先前版本失去观测机会。
func noLaterConfigWrite(db *gorm.DB, original model.DeliveryTarget, path string, files map[string]string) bool {
	var rows []model.DeliveryTarget
	err := db.Model(&model.DeliveryTarget{}).Joins("JOIN delivery_batches d ON d.id=delivery_targets.batch_id").
		Joins("JOIN release_manifest_items i ON i.manifest_id=d.manifest_id AND i.target_id=delivery_targets.target_id").
		Where("delivery_targets.target_id=? AND d.id>? AND d.state<>? AND i.kind=? AND i.path=?", original.TargetID, original.BatchID, model.DeliveryBatchCancelled, "config", path).Find(&rows).Error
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
		if apply.State != model.DeliveryStepSucceeded || apply.Receipt != fmt.Sprintf("written:0,unchanged:%d", len(files)) || row.State != model.DeliveryTargetStateReadbackOK || row.AppliedDigest != original.AppliedDigest || row.ExpectedDigest != row.AppliedDigest {
			return false
		}
		var b model.DeliveryBatch
		if db.First(&b, row.BatchID).Error != nil {
			return false
		}
		record, err := loadDeliveryRecord(db, b)
		if err != nil || !maps.Equal(record.readbacks(row), files) {
			return false
		}
	}
	return true
}

func currentRuntime(db *gorm.DB, id uint) (*runtimeCandidate, error) {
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
	files := r.checkedReadbacks(t, true)
	if len(files) == 0 {
		return nil, ErrDeliveryBatchState
	}
	var i model.Instance
	if db.Preload("Node").First(&i, t.TargetID).Error != nil || i.Node.Status != model.NodeStatusOnline || i.Node.UUID == "" || i.Status != model.InstanceStatusRunning ||
		i.Type != model.InstanceTypeMinecraftJava || i.ProcessType != model.ProcessTypeDaemon || i.RuntimeDriftPID != 0 || i.ImportState != "" || i.PID <= 0 || i.ServerPort <= 0 || i.ServerPort > 65535 ||
		deskEnvironment(&i) != r.manifest.Environment {
		return nil, ErrDeliveryBatchState
	}
	path := runtimePath(runtimePlatform(&i))
	if files[path] == "" || path == gitopsconfig.Velocity && len(files) != 1 {
		return nil, ErrDeliveryManifestChanged
	}
	change := r.configChange(t, path)
	var paired pairedExpectation
	if path == gitopsconfig.Properties {
		if change == nil {
			for _, e := range r.events {
				if e.Kind == changeEvent(path) {
					return nil, ErrDeliveryManifestChanged
				}
			}
		}
		if change == nil || isRollbackDelivery(b.IdempotencyKey) && !noLaterConfigWrite(db, t, path, files) {
			expected, witness := recheckBackend(db, r, t, i, files)
			if expected == nil || change != nil && (expected.Identity != change.Identity || expected.Max != change.Max || expected.Semantic != change.Semantic || expected.MOTD != change.MOTD || !maps.Equal(expected.Companions, change.Companions)) {
				return nil, ErrDeliveryManifestChanged
			}
			change, paired = expected, witness
		}
		if change == nil || !r.sameBackendFiles(t, files, change.Companions) {
			return nil, ErrDeliveryManifestChanged
		}
	}
	for name, hash := range files {
		if name != path && !gitopsconfig.BackendCompanion(name) {
			return nil, ErrDeliveryManifestChanged
		}
		if paired.BatchID == 0 && !noLaterConfigWrite(db, t, name, files) {
			return nil, ErrDeliveryBatchState
		}
		var binding model.GitOpsManagedFile
		if db.Where("instance_id=? AND path=? AND environment=?", i.ID, name, r.manifest.Environment).Take(&binding).Error != nil ||
			binding.RepoPath != "environments/"+r.manifest.Environment+"/instances/"+i.Name+"/files/"+name || binding.ExpectedHash != hash || binding.SourceCommit != r.manifest.SourceCommit || binding.SourceTree != r.manifest.SourceTree || binding.BindingRevision != r.manifest.Revision {
			return nil, ErrDeliveryManifestChanged
		}
	}
	if change == nil || change.After != files[path] || path == gitopsconfig.Properties && (change.Identity != gitops.RuntimeIdentity(i) || i.LifecycleRevision <= change.Revision) {
		return nil, ErrDeliveryManifestChanged
	}
	return &runtimeCandidate{paired: paired, batch: b, target: t, inst: i, max: change.Max, platform: runtimePlatform(&i), semantic: change.Semantic, motd: change.MOTD, files: files, companions: change.Companions}, nil
}

func (c *runtimeCandidate) proof(r *workerpb.SafeLifecycleReceipt) *model.DeliveryVerification {
	i := &c.inst
	if !receiptCurrent(r, SafeReleasePlan{InstanceUUID: i.UUID}) || r.State != "RUNNING" || r.StoppedOperationId != "" {
		return nil
	}
	if c.platform == "paper" || c.platform == "folia" {
		v := r.Backend
		if r.Velocity != nil || v == nil || !validSum(v.ConfigDigest) || !validSum(c.semantic) || v.SemanticDigest != c.semantic || !maps.Equal(v.CompanionSemantics, c.companions) ||
			int(v.ServerPort) != i.ServerPort || int64(v.ObservedMax) != c.max || c.max <= 0 || c.motd != "" && (v.MotdDigest != c.motd || !validSum(c.motd)) ||
			v.ProcessStartedMs <= 0 || v.ProcessStartedMs <= c.batch.UpdatedAt.UnixMilli() || v.ProcessStartedMs >= r.CheckedAtMs {
			return nil
		}
		started := time.UnixMilli(v.ProcessStartedMs).UTC()
		proof := &model.DeliveryVerification{Kind: runtimeVerified, ManifestDigest: c.batch.ManifestDigest, TargetCount: 1, FileCount: 1,
			Generation: jarGeneration(i, r.ProcessId), ProcessStartedAt: &started, CheckedAt: time.UnixMilli(r.CheckedAtMs).UTC(), ObservedMax: int(v.ObservedMax), Platform: c.platform, MOTDVerified: c.motd != ""}
		if p := c.paired; p.BatchID != 0 {
			if !proof.CheckedAt.After(p.CheckedAt) || started.Before(p.StartedAt) || started.Equal(p.StartedAt) != (proof.Generation == p.Generation) {
				return nil
			}
			proof.EvidenceBatches = []uint{p.BatchID}
		}
		return proof
	}
	if c.platform != "velocity" || r.Velocity == nil || r.Backend != nil {
		return nil
	}
	v := r.Velocity
	if v.ConfigDigest != c.target.AppliedDigest || int(v.ServerPort) != i.ServerPort || int64(v.ObservedMax) != c.max || v.ConfiguredMax != v.ObservedMax || c.max <= 0 ||
		v.ProcessStartedMs <= 0 || v.ProcessStartedMs <= c.batch.UpdatedAt.UnixMilli() || v.ProcessStartedMs >= r.CheckedAtMs || v.FileModifiedMs <= 0 || v.FileModifiedMs >= v.ProcessStartedMs {
		return nil
	}
	started := time.UnixMilli(v.ProcessStartedMs).UTC()
	return &model.DeliveryVerification{Kind: runtimeVerified, ManifestDigest: c.batch.ManifestDigest, TargetCount: 1, FileCount: 1,
		Generation: jarGeneration(i, r.ProcessId), ProcessStartedAt: &started, CheckedAt: time.UnixMilli(r.CheckedAtMs).UTC(), ObservedMax: int(c.max), Platform: c.platform}
}

func (s *DeliveryService) confirmRuntime(ctx context.Context, first *runtimeCandidate, r *workerpb.SafeLifecycleReceipt) error {
	db := s.db.WithContext(ctx)
	return db.Transaction(func(tx *gorm.DB) error {
		var locked model.Instance
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, first.inst.ID).Error; e != nil {
			return e
		}
		latest, e := currentRuntime(tx, first.batch.ID)
		if e != nil {
			return e
		}
		if latest.paired != first.paired || latest.target.ID != first.target.ID || latest.batch.ManifestDigest != first.batch.ManifestDigest || !maps.Equal(latest.companions, first.companions) || !maps.Equal(latest.files, first.files) || latest.max != first.max || latest.platform != first.platform || latest.semantic != first.semantic || latest.motd != first.motd || latest.target.AppliedDigest != first.target.AppliedDigest ||
			latest.inst.LifecycleRevision != first.inst.LifecycleRevision || latest.inst.PID != first.inst.PID || latest.inst.NodeID != first.inst.NodeID ||
			latest.inst.ServerPort != first.inst.ServerPort || latest.inst.WorkDir != first.inst.WorkDir || latest.inst.Node.UUID != first.inst.Node.UUID || latest.inst.UUID != first.inst.UUID {
			return ErrDeliveryManifestChanged
		}
		proof := latest.proof(r)
		if proof == nil || !s.deployment.accepts(&latest.inst) || s.deployment.protects(&latest.inst) {
			return ErrDeliveryBatchState
		}
		proof.FileCount = len(latest.files)
		if e = saveVerification(tx, latest.batch, proof); e != nil {
			return e
		}
		if latest.paired.BatchID != 0 {
			return nil
		}
		// 相同目标的旧版本没有本次运行代次的证据，绝不能回填成已激活。
		var older []model.DeliveryTarget
		if err := earlierTargets(tx, latest.target, runtimePath(latest.platform)).Where("b.verification IS NULL AND delivery_targets.state=?", model.DeliveryTargetStateReadbackOK).Find(&older).Error; err != nil {
			return err
		}
		for _, prev := range older {
			var b model.DeliveryBatch
			if tx.First(&b, prev.BatchID).Error != nil {
				continue
			}
			record, err := loadDeliveryRecord(tx, b)
			if err != nil || !record.singleConfig(prev, runtimePath(latest.platform)) || record.manifest.Environment != deskEnvironment(&latest.inst) || !latest.batch.CreatedAt.After(b.UpdatedAt) {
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
func (s *DeliveryService) observeRuntime(ctx context.Context, inst *InstanceService) {
	db := s.db.WithContext(ctx)
	ids, err := runtimeBatchIDs(db)
	if err != nil {
		return
	}
	for _, id := range ids {
		c, e := currentRuntime(db, id)
		if e != nil || s.deployment == nil || s.deployment.Role != DevelopmentPlane || s.deployment.protects(&c.inst) || !s.deployment.accepts(&c.inst) {
			continue
		}
		client, ok := inst.pool.Get(c.inst.Node.UUID)
		if !ok || client.SafeLifecycle == nil {
			continue
		}
		limited, cancel := context.WithTimeout(ctx, 6*time.Second)
		r, err := client.SafeLifecycle.Inspect(limited, &workerpb.SafeLifecycleTarget{InstanceUuid: c.inst.UUID, ServerPort: uint32(c.inst.ServerPort), ObserveVelocity: c.platform == "velocity", ObserveBackend: c.platform != "velocity", BackendCompanions: slices.Sorted(maps.Keys(c.companions))})
		cancel()
		if err == nil && c.proof(r) != nil {
			if e := s.confirmRuntime(ctx, c, r); e != nil && ctx.Err() == nil {
				slog.Warn("运行回执已变化，将重新核对", "batch", c.batch.ID)
			}
		}
	}
}

func (s *DeliveryService) ObserveDeliveryRuntime(ctx context.Context, inst *InstanceService) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		s.observeRuntime(ctx, inst)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// 一份缺失变化事件的旧回退不能遮挡常规观测，也不应被较新的交付挤出候选集。
func runtimeBatchIDs(db *gorm.DB) ([]uint, error) {
	var ids []uint
	changes := db.Model(&model.DeliveryEvent{}).Select("1").Where("batch_id=b.id AND target_id=t.id AND kind IN ?", []string{changeEvent(gitopsconfig.Velocity), changeEvent(gitopsconfig.Properties)})
	old := db.Model(&model.RollbackOrder{}).Select("1").Where("delivery_id=b.id AND state=? AND history_delivery_id=0", model.RollbackStatusSucceeded)
	pairs := db.Table("delivery_targets n").Select("1").Joins("JOIN delivery_batches j ON j.id=n.batch_id").Where("n.target_id=t.target_id AND n.batch_id>b.id AND j.jar_lock_id<>'' AND j.state=?", model.DeliveryBatchSucceeded)
	err := db.Table("delivery_batches b").Joins("JOIN delivery_targets t ON b.id=t.batch_id").
		Joins("JOIN release_manifest_items i ON i.manifest_id=b.manifest_id AND i.target_id=t.target_id").
		Where("b.state=? AND b.verification IS NULL AND t.state=? AND i.kind=? AND i.path IN ?", model.DeliveryBatchSucceeded, model.DeliveryTargetStateReadbackOK, "config", []string{gitopsconfig.Velocity, gitopsconfig.Properties}).
		Where("EXISTS (?) OR (i.path=? AND EXISTS (?) AND EXISTS (?))", changes, gitopsconfig.Properties, old, pairs).
		Distinct("b.id").Order("b.id desc").Pluck("b.id", &ids).Error
	return ids, err
}
