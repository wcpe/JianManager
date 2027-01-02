package service

import (
	"encoding/json"
	"maps"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"gorm.io/gorm"
)

// 联合交付的计划只提供期望值。仍须重新从在线 Worker 取得运行回执。
type pairedExpectation struct {
	BatchID              uint
	Revision             uint64
	CheckedAt, StartedAt time.Time
	Generation           string
}

func (r *deliveryRecord) sameBackendFiles(t model.DeliveryTarget, files, companions map[string]string) bool {
	seen := map[string]string{}
	for _, e := range r.events {
		if e.Kind != "delivery.file_readback" || e.TargetID == nil || *e.TargetID != t.ID {
			continue
		}
		var v struct {
			InstanceID                                   uint
			Path, Digest, ExpectedDigest, SemanticDigest string
			Written                                      *bool
		}
		if json.Unmarshal([]byte(e.Payload), &v) != nil || v.InstanceID != t.TargetID || seen[v.Path] != "" || !validSum(v.Digest) || v.Written == nil {
			return false
		}
		sum := v.Digest
		if v.ExpectedDigest != "" || v.SemanticDigest != "" {
			if *v.Written || !gitopsconfig.BackendCompanion(v.Path) || !validSum(v.ExpectedDigest) || !validSum(v.SemanticDigest) || v.SemanticDigest != companions[v.Path] {
				return false
			}
			sum = v.ExpectedDigest
		}
		seen[v.Path] = sum
	}
	return maps.Equal(seen, files)
}

// 无变更事件的旧回退，只接受随后连续、已审批并激活的相同配置。不能越过
// 其它写入、缺失回执或不同来源，把一次偶然相同的人数上限当作证据。
func recheckBackend(db *gorm.DB, original *deliveryRecord, t model.DeliveryTarget, i model.Instance, files map[string]string) (*configChange, pairedExpectation) {
	var none pairedExpectation
	b := original.batch
	if !isRollbackDelivery(b.IdempotencyKey) || original.manifest.Environment != "test" || len(files) > 3 || files[gitopsconfig.Properties] == "" {
		return nil, none
	}
	var order model.RollbackOrder
	if db.Where("delivery_id=?", b.ID).Take(&order).Error != nil || order.State != model.RollbackStatusSucceeded || order.ApprovalState != model.RollbackApprovalApproved || order.ApprovedBy == 0 || order.GitCommit != original.manifest.SourceCommit || order.Environment != original.manifest.Environment || order.HistoryDeliveryID != 0 || gitops.ValidateRollbackBatch(db, order, b) != nil {
		return nil, none
	}
	var source model.GitOpsSource
	if db.First(&source).Error != nil || !source.Enabled || source.Revision != original.manifest.Revision || source.Commit != original.manifest.SourceCommit || source.Tree != original.manifest.SourceTree || source.State != "ready" {
		return nil, none
	}
	var snap model.ReleaseManifestTargetSnapshot
	if db.Where("manifest_id=? AND target_id=?", original.manifest.ID, i.ID).Take(&snap).Error != nil || i.LifecycleRevision <= snap.InstanceRevision {
		return nil, none
	}
	var later []model.DeliveryTarget
	if db.Where("target_id=? AND batch_id>?", i.ID, b.ID).Order("batch_id").Find(&later).Error != nil || len(later) == 0 {
		return nil, none
	}
	var last pairedExpectation
	var change *configChange
	for _, row := range later {
		c, witness := original.pairExpectation(db, t, row, i, snap.InstanceRevision, files)
		if c == nil || change != nil && (change.Max != c.Max || change.Semantic != c.Semantic || change.MOTD != c.MOTD || !maps.Equal(change.Companions, c.Companions) || witness.Revision <= last.Revision || !witness.StartedAt.After(last.CheckedAt)) {
			return nil, none
		}
		change, last = c, witness
	}
	return change, last
}

func (original *deliveryRecord) pairExpectation(db *gorm.DB, t, row model.DeliveryTarget, i model.Instance, revision uint64, files map[string]string) (*configChange, pairedExpectation) {
	var next model.DeliveryBatch
	if db.First(&next, row.BatchID).Error != nil || next.CreatedBy != original.batch.CreatedBy || next.ApprovalID == nil || !next.CreatedAt.After(original.batch.UpdatedAt) || !gitops.VerifiedJarReceipt(next, i.ID) {
		return nil, pairedExpectation{}
	}
	record, err := loadCheckedDelivery(db, next)
	if err != nil || len(record.targets) != 1 || record.targets[0].ID != row.ID || record.job.State != model.TaskStateSucceeded ||
		record.manifest.Environment != original.manifest.Environment || record.manifest.SourceCommit != original.manifest.SourceCommit || record.manifest.SourceTree != original.manifest.SourceTree || record.manifest.Revision != original.manifest.Revision ||
		record.manifest.ArtifactLockID != original.manifest.ArtifactLockID || deliveryFilesDigest(record.files[i.ID]) != t.ExpectedDigest ||
		row.State != model.DeliveryTargetStateActivated || row.ExpectedDigest != t.ExpectedDigest || row.AppliedDigest != t.ExpectedDigest ||
		record.steps[row.ID]["activate"].State != model.DeliveryStepSucceeded || record.steps[row.ID]["readback"].Receipt != t.ExpectedDigest {
		return nil, pairedExpectation{}
	}
	var laterSnapshot model.ReleaseManifestTargetSnapshot
	if db.Where("manifest_id=? AND target_id=?", record.manifest.ID, i.ID).Take(&laterSnapshot).Error != nil {
		return nil, pairedExpectation{}
	}
	var base jarBaseline
	var jar model.JarReceipt
	if json.Unmarshal([]byte(next.JarBaseline), &base) != nil || json.Unmarshal([]byte(next.JarReceipt), &jar) != nil || jar.Runtime == nil || jar.Runtime.ProcessStartedAt == nil || jar.ConfigDigest != t.ExpectedDigest {
		return nil, pairedExpectation{}
	}
	p := base.Plan
	companions := p.companions()
	if laterSnapshot.InstanceRevision != p.Transition.Revision || p.NodeID != i.NodeID || p.Platform != runtimePlatform(&i) || p.Transition.Identity != gitops.RuntimeIdentity(i) || p.Transition.Revision < revision || i.LifecycleRevision <= p.Transition.Revision || i.LifecycleRevision-p.Transition.Revision < 2 ||
		len(companions) != len(files)-1 || !record.sameBackendFiles(row, files, companions) || !original.sameBackendFiles(t, files, companions) {
		return nil, pairedExpectation{}
	}
	for path, sum := range companions {
		if files[path] == "" || !validSum(sum) {
			return nil, pairedExpectation{}
		}
	}
	change := &configChange{Max: int64(p.Settings.Max), MOTD: p.Settings.MOTD, Semantic: p.Settings.Semantic, After: files[gitopsconfig.Properties], Companions: companions, Identity: p.Transition.Identity, Revision: p.Transition.Revision}
	last := pairedExpectation{BatchID: next.ID, Revision: p.Transition.Revision, CheckedAt: jar.Runtime.CheckedAt, StartedAt: *jar.Runtime.ProcessStartedAt, Generation: jar.Generation}
	return change, last
}
