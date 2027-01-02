package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
)

const (
	historicalReadback = "historical_readback"
	runtimeVerified    = "runtime_verified"
	deliverySuperseded = "superseded"
)

type deliveryRecord struct {
	batch    model.DeliveryBatch
	manifest model.ReleaseManifest
	targets  []model.DeliveryTarget
	files    map[uint][]model.ReleaseManifestItem
	steps    map[uint]map[string]model.DeliveryStep
	events   []model.DeliveryEvent
	job      model.Task
}

func loadDeliveryRecord(db *gorm.DB, b model.DeliveryBatch) (*deliveryRecord, error) {
	if b.State != model.DeliveryBatchSucceeded || b.JarLockID != "" || b.JarLockDigest != "" || b.TaskID == "" {
		return nil, ErrDeliveryBatchState
	}
	return loadCheckedDelivery(db, b)
}

func loadCheckedDelivery(db *gorm.DB, b model.DeliveryBatch) (*deliveryRecord, error) {
	m, items, err := gitops.FrozenDeliveryFiles(db, b)
	if err != nil {
		return nil, err
	}
	if m.Environment != "test" && m.Environment != "dev" {
		return nil, ErrDeliveryManifestChanged
	}
	r := &deliveryRecord{batch: b, manifest: m, files: map[uint][]model.ReleaseManifestItem{}, steps: map[uint]map[string]model.DeliveryStep{}}
	if err := db.Where("task_id=? AND kind=? AND created_by=? AND detail=?", b.TaskID, TaskKindGitOpsDelivery, b.CreatedBy, b.ManifestID).Take(&r.job).Error; err != nil {
		return nil, err
	}
	if err := db.Where("batch_id=?", b.ID).Order("id").Find(&r.targets).Error; err != nil {
		return nil, err
	}
	var snapshots []model.ReleaseManifestTargetSnapshot
	if err := db.Where("manifest_id=?", m.ID).Find(&snapshots).Error; err != nil {
		return nil, err
	}
	selected := map[uint]bool{}
	for _, t := range r.targets {
		matches := 0
		for _, snapshot := range snapshots {
			if snapshot.TargetID == t.TargetID && snapshot.Authorized && snapshot.Online {
				matches++
			}
		}
		if matches != 1 || selected[t.TargetID] {
			return nil, ErrDeliveryManifestChanged
		}
		selected[t.TargetID] = true
	}
	for _, i := range items {
		if !selected[i.TargetID] {
			continue
		}
		if i.Kind == "instance_config_lock" || i.Kind == "instance_identity" || i.Kind == "beacon_topology" {
			continue
		}
		if i.Kind != "config" || i.Source != "git" || i.TargetID == 0 || !gitopsconfig.SamplePath(i.Path) || !validSum(i.Digest) || i.SecretReference != "" {
			return nil, ErrDeliveryManifestChanged
		}
		for _, f := range r.files[i.TargetID] {
			if f.Path == i.Path {
				return nil, ErrDeliveryManifestChanged
			}
		}
		r.files[i.TargetID] = append(r.files[i.TargetID], i)
	}
	if len(r.targets) == 0 || len(r.targets) != len(r.files) {
		return nil, ErrDeliveryManifestChanged
	}
	var ids, rows []uint
	for _, t := range r.targets {
		if t.CurrentStep != "" || t.LastError != "" || len(r.files[t.TargetID]) == 0 {
			return nil, ErrDeliveryBatchState
		}
		ids = append(ids, t.TargetID)
		rows = append(rows, t.ID)
		r.steps[t.ID] = map[string]model.DeliveryStep{}
	}
	if b.ApprovalID != nil {
		var ticket model.ApprovalTicket
		if db.First(&ticket, *b.ApprovalID).Error != nil || ticket.ApplicantUserID != b.CreatedBy || ticket.Action != deliveryApprovalAction ||
			ticket.TargetType != "delivery_batch" || ticket.TargetID != fmt.Sprint(b.ID) || ticket.Status != model.ApprovalStatusSucceeded ||
			ticket.ConsumedAt == nil || ticket.DecidedByUserID == nil || (*ticket.DecidedByUserID == b.CreatedBy && !recordedSelfReview(db, b, ticket)) || verifyDeliveryPayload(&b, ids, &ticket) != nil {
			return nil, ErrDeliveryApprovalStale
		}
	} else if b.Mode != "auto" {
		return nil, ErrDeliveryBatchState
	}
	if deliveryPolicyDigest(b.ManifestID, ids, b.Mode) != b.PolicyDigest {
		return nil, ErrDeliveryManifestChanged
	}
	var steps []model.DeliveryStep
	if err := db.Where("target_id IN ?", rows).Find(&steps).Error; err != nil {
		return nil, err
	}
	if len(steps) != 4*len(rows) {
		return nil, ErrDeliveryBatchState
	}
	for _, s := range steps {
		if s.ErrorCode != "" || s.Error != "" || s.FinishedAt == nil || s.StartedAt == nil || s.FinishedAt.Before(*s.StartedAt) {
			return nil, ErrDeliveryBatchState
		}
		r.steps[s.TargetID][s.Name] = s
	}
	for _, ss := range r.steps {
		for _, name := range []string{"prepare", "apply", "readback"} {
			if ss[name].State != model.DeliveryStepSucceeded {
				return nil, ErrDeliveryBatchState
			}
		}
		if ss["activate"].ID == 0 {
			return nil, ErrDeliveryBatchState
		}
	}
	if err := db.Where("batch_id=?", b.ID).Order("id").Find(&r.events).Error; err != nil {
		return nil, err
	}
	if len(r.events) < 3 || r.events[0].Kind != "delivery.created" {
		return nil, ErrDeliveryBatchState
	}
	var done struct {
		State                    string
		Failed, Pending, Skipped *int
	}
	count := 0
	for _, event := range r.events {
		if event.Kind != "delivery.finished" {
			continue
		}
		count++
		if json.Unmarshal([]byte(event.Payload), &done) != nil || done.State != "succeeded" || done.Failed == nil || done.Pending == nil || done.Skipped == nil || *done.Failed != 0 || *done.Pending != 0 || *done.Skipped != 0 {
			return nil, ErrDeliveryBatchState
		}
	}
	if count != 1 {
		return nil, ErrDeliveryBatchState
	}
	return r, nil
}

// 老协议的目标期望是首项摘要，读回步骤和事件只留了末项摘要。三者不能当成完整文件集的凭据。
func (r *deliveryRecord) legacyShape() bool {
	if len(r.events) < 3 {
		return false
	}
	if r.batch.Mode != "auto" || r.batch.ApprovalID != nil || r.job.State != model.TaskStateCanceled || !r.job.CancelRequested || !r.job.UpdatedAt.After(r.batch.UpdatedAt) || r.job.Progress != 0 || r.job.Error != "" || r.job.Result != "" || r.events[len(r.events)-1].Kind != "delivery.finished" {
		return false
	}
	if len(r.events) != len(r.targets)+2 {
		return false
	}
	for _, t := range r.targets {
		items := r.files[t.TargetID]
		n := len(items)
		ss := r.steps[t.ID]
		if t.State != model.DeliveryTargetStateActivated || t.RetryCount != 0 || t.ExpectedDigest != items[0].Digest || t.AppliedDigest != items[n-1].Digest ||
			ss["prepare"].Receipt != "paths_checked" || ss["apply"].Receipt != fmt.Sprintf("written:%d", n) || ss["readback"].Receipt != t.AppliedDigest ||
			ss["activate"].State != model.DeliveryStepSucceeded {
			return false
		}
		count := 0
		for _, e := range r.events {
			if e.TargetID == nil || *e.TargetID != t.ID {
				continue
			}
			var v struct {
				Files                  int
				LastDigest, Activation string
			}
			if e.Kind != "delivery.target_activated" || json.Unmarshal([]byte(e.Payload), &v) != nil || v.Files != n || v.LastDigest != t.AppliedDigest {
				return false
			}
			kind := v.Activation
			if kind == "" {
				kind = "activated"
			}
			if kind != "activated" && kind != "disk_written_pending_restart" || ss["activate"].Receipt != fmt.Sprintf("%s:%d", kind, n) {
				return false
			}
			count++
		}
		if count != 1 {
			return false
		}
	}
	return true
}

// 读回必须是后续同实例、同路径、同字节的逐项证据，同时核对该次聚合摘要和终态。
func (r *deliveryRecord) readbacks(t model.DeliveryTarget) map[string]string {
	return r.checkedReadbacks(t, false)
}

// 运行核对还会独立验证进程内的附属配置语义。历史字节证明不能走该分支。
func (r *deliveryRecord) checkedReadbacks(t model.DeliveryTarget, runtime bool) map[string]string {
	files := r.files[t.TargetID]
	digest := deliveryFilesDigest(files)
	ss := r.steps[t.ID]
	if len(files) == 0 || !validSum(digest) || r.job.State != model.TaskStateSucceeded || t.ExpectedDigest != digest || t.AppliedDigest != digest || ss["readback"].Receipt != digest {
		return nil
	}
	if t.State != model.DeliveryTargetStateReadbackOK || ss["activate"].State != model.DeliveryStepSkipped || ss["activate"].Receipt != fmt.Sprintf("disk_written_pending_restart:%d", len(files)) {
		return nil
	}
	out := map[string]string{}
	summary := 0
	for _, e := range r.events {
		if e.TargetID == nil || *e.TargetID != t.ID {
			continue
		}
		switch e.Kind {
		case "delivery.file_readback":
			var v struct {
				InstanceID                                   uint
				Path, Digest, ExpectedDigest, SemanticDigest string
				Written                                      *bool
			}
			if json.Unmarshal([]byte(e.Payload), &v) != nil || v.InstanceID != t.TargetID || out[v.Path] != "" || !validSum(v.Digest) {
				return nil
			}
			out[v.Path] = v.Digest
			if runtime && v.ExpectedDigest != "" && v.ExpectedDigest != v.Digest {
				if !gitopsconfig.BackendCompanion(v.Path) || !validSum(v.ExpectedDigest) || !validSum(v.SemanticDigest) || v.Written == nil || *v.Written {
					return nil
				}
				out[v.Path] = v.ExpectedDigest
			}
		case "delivery.target_readback":
			var v struct {
				Files              int
				Digest, Activation string
			}
			if json.Unmarshal([]byte(e.Payload), &v) != nil || v.Files != len(files) || v.Digest != digest || v.Activation != "disk_written_pending_restart" {
				return nil
			}
			summary++
		}
	}
	if summary != 1 || len(out) != len(files) {
		return nil
	}
	for _, f := range files {
		if out[f.Path] != f.Digest {
			return nil
		}
	}
	return out
}

func (r *deliveryRecord) historicalProof(later []*deliveryRecord) *model.DeliveryVerification {
	if !r.legacyShape() {
		return nil
	}
	proof := &model.DeliveryVerification{Kind: historicalReadback, CheckedAt: time.Now().UTC(), ManifestDigest: r.batch.ManifestDigest, TargetCount: len(r.targets)}
	for _, target := range r.targets {
		confirmed := false
		for _, candidate := range later {
			if candidate.batch.ID <= r.batch.ID || !candidate.batch.CreatedAt.After(r.batch.UpdatedAt) || candidate.manifest.Environment != r.manifest.Environment || candidate.manifest.Revision != r.manifest.Revision || candidate.batch.CreatedBy != r.batch.CreatedBy {
				continue
			}
			for _, t := range candidate.targets {
				if t.TargetID != target.TargetID {
					continue
				}
				evidence := candidate.readbacks(t)
				confirmed = true
				for _, f := range r.files[target.TargetID] {
					if evidence[f.Path] != f.Digest {
						confirmed = false
						break
					}
				}
				if confirmed {
					break
				}
			}
			if confirmed {
				if !slices.Contains(proof.EvidenceBatches, candidate.batch.ID) {
					proof.EvidenceBatches = append(proof.EvidenceBatches, candidate.batch.ID)
				}
				break
			}
		}
		if !confirmed {
			return nil
		}
		proof.FileCount += len(r.files[target.TargetID])
	}
	return proof
}

// 只追加核对结果。原任务、目标摘要、步骤和回退资格保持不变。
func saveVerification(tx *gorm.DB, b model.DeliveryBatch, v *model.DeliveryVerification) error {
	raw, e := json.Marshal(v)
	if e != nil {
		return e
	}
	result := tx.Model(&model.DeliveryBatch{}).Where("id=? AND state=? AND manifest_digest=? AND policy_digest=? AND task_id=? AND verification IS NULL", b.ID, model.DeliveryBatchSucceeded, b.ManifestDigest, b.PolicyDigest, b.TaskID).UpdateColumn("verification", string(raw))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrDeliveryBatchState
	}
	return tx.Create(&model.DeliveryEvent{BatchID: b.ID, Kind: "delivery." + v.Kind, Payload: string(raw)}).Error
}

func (s *DeliveryService) ReconcileDeliveryHistory(ctx context.Context) error {
	if err := s.repairClosedTasks(ctx); err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var batches []model.DeliveryBatch
		first := tx.Model(&model.DeliveryBatch{}).Joins("JOIN tasks t ON t.task_id=delivery_batches.task_id AND t.created_by=delivery_batches.created_by").
			Where("delivery_batches.state=? AND delivery_batches.verification IS NULL AND t.kind=? AND t.state=? AND t.cancel_requested=?", model.DeliveryBatchSucceeded, TaskKindGitOpsDelivery, model.TaskStateCanceled, true).Select("min(delivery_batches.id)")
		if e := tx.Where("state=? AND id >= (?)", model.DeliveryBatchSucceeded, first).Order("id").Find(&batches).Error; e != nil {
			return e
		}
		var old, later []*deliveryRecord
		for _, b := range batches {
			r, e := loadDeliveryRecord(tx, b)
			if e != nil {
				if errors.Is(e, ErrDeliveryApprovalStale) || errors.Is(e, ErrDeliveryBatchState) || errors.Is(e, ErrDeliveryManifestChanged) || errors.Is(e, gorm.ErrRecordNotFound) || errors.Is(e, gitops.ErrInputChanged) {
					continue
				}
				return e
			}
			if r.job.State == model.TaskStateCanceled && b.Verification == nil {
				old = append(old, r)
			} else if r.job.State == model.TaskStateSucceeded {
				later = append(later, r)
			}
		}
		for _, r := range old {
			if v := r.historicalProof(later); v != nil {
				if e := saveVerification(tx, r.batch, v); e != nil {
					return e
				}
			}
		}
		return nil
	})
}

// 安全发布在保留磁盘步骤的同时追加流量恢复事件。仅凭 activated 字符串不能证明生效。
func servingConfirmed(db *gorm.DB, b model.DeliveryBatch, t model.DeliveryTarget) bool {
	if b.State != model.DeliveryBatchSucceeded || t.State != model.DeliveryTargetStateActivated || !validSum(t.AppliedDigest) || t.AppliedDigest != t.ExpectedDigest || !validSum(b.ManifestDigest) || t.BatchID != b.ID {
		return false
	}
	var event model.DeliveryEvent
	if db.Where("batch_id=? AND target_id=? AND kind=?", b.ID, t.ID, "delivery.serving_confirmed").Order("id DESC").Take(&event).Error != nil {
		return false
	}
	var receipt struct {
		OperationID, ManifestDigest string
		ApprovalID, InstanceID      uint
	}
	if json.Unmarshal([]byte(event.Payload), &receipt) != nil || receipt.OperationID == "" || receipt.ApprovalID == 0 || receipt.ManifestDigest != b.ManifestDigest || receipt.InstanceID != t.TargetID {
		return false
	}
	var op model.SafeRelease
	if db.Where("operation_id=? AND instance_id=? AND approval_id=? AND state=? AND phase=?", receipt.OperationID, t.TargetID, receipt.ApprovalID, "succeeded", "complete").Take(&op).Error != nil {
		return false
	}
	var plan SafeReleasePlan
	return json.Unmarshal([]byte(op.PlanJSON), &plan) == nil && plan.BatchID == b.ID && plan.InstanceID == t.TargetID && plan.ManifestDigest == b.ManifestDigest && plan.FilesDigest == t.AppliedDigest &&
		op.NewProcessID != "" && op.NewProcessID == op.NewRunID && op.NewProcessID != plan.ProcessID
}

func recordedSelfReview(db *gorm.DB, b model.DeliveryBatch, t model.ApprovalTicket) bool {
	if t.ApplicantKind != model.ApprovalApplicantHuman {
		return false
	}
	var events []model.DeliveryEvent
	if db.Where("batch_id=? AND kind=? AND created_by=?", b.ID, "delivery.approved", b.CreatedBy).Limit(2).Find(&events).Error != nil || len(events) != 1 {
		return false
	}
	var proof struct{ SelfReview bool }
	return json.Unmarshal([]byte(events[0].Payload), &proof) == nil && proof.SelfReview
}
