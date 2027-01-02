package service

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"strings"
	"time"
)

// JarPlan contains only trusted, server-resolved values. One rollout replaces one
// existing plugin on a managed test instance, never arbitrary filenames from the request.
type JarPlan struct {
	PreviousProperties                   string
	Transition                           gitops.JarTransition
	Platform                             string
	Settings                             gitopsconfig.BackendSettings
	Global, Defaults                     string
	TargetID, NodeID, VersionID, AssetID uint
	Filename, Plugin, Version, SHA256    string
}

// JarObservation pins the original process and bytes through the approval wait.
// A stopped observation has no generation. Generations are opaque SHA256 values.
type JarObservation struct {
	Runtime    *model.JarRuntimeEvidence `json:",omitempty"`
	SHA256     string
	Generation string
	Stopped    bool
}

type JarDeliveryDriver interface {
	Inspect(context.Context, JarPlan) (JarObservation, error)
	Distribute(context.Context, JarPlan) error
	WriteStopped(context.Context, JarPlan, string, func() error) error
	Stop(context.Context, JarPlan, JarObservation) error
	Install(context.Context, JarPlan, string) error
	Start(context.Context, JarPlan) error
	Confirm(context.Context, JarPlan, string) (JarObservation, error)
}

func (s *DeliveryService) SetJarDriver(m *gitops.ManifestService, d JarDeliveryDriver) {
	s.jarManifests, s.jars = m, d
}

// SetJarAuthorizer 在联合交付时重新确认申请人仍有权为该目标创建制品锁。
// 交付审批资格与制品管理资格分别核验，未装配任意一项都不能进行联合交付。
func (s *DeliveryService) SetJarAuthorizer(check func(applicant, target uint) bool) {
	s.jarAuthorizer = check
}

func (s *DeliveryService) jarApplicantAllowed(applicant uint, targets []uint) bool {
	return s.jarAuthorizer != nil && s.deliveryAuthorizer != nil && applicant != 0 &&
		len(targets) == 1 && targets[0] != 0 && s.jarAuthorizer(applicant, targets[0])
}

type jarBaseline struct {
	Plan      JarPlan
	Process   JarObservation
	Config    map[string]string
	Preserved map[string]preservedFile `json:"-"`
}

func (s *DeliveryService) pairSnapshot(ctx context.Context, b *model.DeliveryBatch, id uint, items []model.ReleaseManifestItem) (jarBaseline, error) {
	var base jarBaseline
	if s.jars == nil || s.jarManifests == nil || s.files == nil || s.resolve == nil || b.JarLockID == "" || b.JarLockDigest == "" || len(items) == 0 {
		return base, ErrDeliveryExecutionMissing
	}
	var inst model.Instance
	if s.db.WithContext(ctx).First(&inst, id).Error != nil || runtimePlatform(&inst) == "" || inst.NodeID == 0 || opHold(s.db, id) || !s.deployment.accepts(&inst) || s.deployment.protects(&inst) {
		return base, ErrDeliveryManifestChanged
	}
	ctx = gitops.WithManifestTargetAccess(ctx, func(t uint) bool { return t == id })
	options, err := s.jarManifests.JarOptions(ctx, b.CreatedBy, items[0].ManifestID)
	if err != nil || fmt.Sprint(items[0].ManifestID) != b.ManifestID {
		return base, ErrDeliveryManifestChanged
	}
	for _, option := range options {
		if option.JarLockID != b.JarLockID || option.JarLockDigest != b.JarLockDigest || option.TargetID != id {
			continue
		}
		version, err := s.jarManifests.VerifyJarLock(ctx, b.CreatedBy, id, b.JarLockID, b.JarLockDigest)
		if err != nil || version.SHA256 != option.SHA256 || string(version.Version) != option.Version || !safeRuntimePluginField(option.Plugin) || !safeRuntimePluginField(option.Version) {
			return base, ErrDeliveryManifestChanged
		}
		base.Plan = JarPlan{Transition: gitops.JarTransition{Identity: gitops.RuntimeIdentity(inst), Revision: inst.LifecycleRevision}, Platform: runtimePlatform(&inst), TargetID: id, NodeID: inst.NodeID, VersionID: version.ID, AssetID: version.AssetID, Filename: option.Plugin + ".jar", Plugin: option.Plugin, Version: option.Version, SHA256: option.SHA256}
		break
	}
	if base.Plan.VersionID == 0 {
		return base, ErrDeliveryManifestChanged
	}
	base.Config = map[string]string{}
	base.Preserved = map[string]preservedFile{}
	for _, item := range items {
		if item.TargetID != id || item.Kind != "config" || item.ManifestID != items[0].ManifestID || base.Config[item.Path] != "" ||
			(item.Path != runtimePath(base.Plan.Platform) && (base.Plan.Platform == "velocity" || !gitopsconfig.BackendCompanion(item.Path))) {
			return base, ErrDeliveryManifestChanged
		}
		access, err := s.files.CheckPath(ctx, id, item.Path)
		if err != nil || !access.Exists || !access.Writable || access.IsDir {
			return base, ErrDeliveryManifestChanged
		}
		sum, err := s.files.HashFile(ctx, id, item.Path)
		if err != nil || !validSum(sum) {
			return base, ErrDeliveryManifestChanged
		}
		want, e := s.resolve(ctx, b.ManifestID, id, item.Path)
		if e != nil || gitops.ManifestDigest(want) != item.Digest || gitopsconfig.ValueReference.Match(want) && !gitopsconfig.BackendCompanion(item.Path) {
			return base, ErrDeliveryManifestChanged
		}
		if base.Plan.Platform != "velocity" {
			live, e := s.files.ReadFile(ctx, id, item.Path)
			if e != nil || gitops.ManifestDigest(live) != sum {
				return base, ErrDeliveryManifestChanged
			}
			if item.Path == gitopsconfig.Properties {
				expected, ok := gitopsconfig.BackendChange(string(live), string(want), true)
				if !ok {
					return base, ErrDeliveryManifestChanged
				}
				base.Plan.Settings = expected
				base.Plan.PreviousProperties = sum
			} else {
				if gitopsconfig.ValueReference.Match(want) {
					saved, e := preserveReference(item.Path, live, want, sum)
					if e != nil {
						return base, e
					}
					base.Preserved[item.Path] = saved
				} else if !sameConfig(item.Path, live, want) {
					return base, ErrDeliveryManifestChanged
				}
				semantic := gitopsconfig.SemanticDigest(item.Path, string(want))
				if item.Path == gitopsconfig.PaperGlobal {
					base.Plan.Global = semantic
				} else {
					base.Plan.Defaults = semantic
				}
			}
		}
		base.Config[item.Path] = sum
	}
	if base.Config[runtimePath(base.Plan.Platform)] == "" {
		return base, ErrDeliveryManifestChanged
	}
	base.Process, err = s.jars.Inspect(ctx, base.Plan)
	if err != nil || base.Process.Stopped || !validSum(base.Process.Generation) || !validSum(base.Process.SHA256) {
		return base, ErrDeliveryManifestChanged
	}
	return base, nil
}

func validSum(v string) bool {
	return len(v) == 64 && strings.Trim(v, "0123456789abcdef") == ""
}

func (s *DeliveryService) preparePair(b *model.DeliveryBatch, id uint, items []model.ReleaseManifestItem) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	snap, err := s.pairSnapshot(ctx, b, id, items)
	if err != nil {
		return err
	}
	// 制品实读可能耗时，建批前再次核对授权。
	if !s.jarApplicantAllowed(b.CreatedBy, []uint{id}) {
		return ErrDeliveryApprovalRequired
	}
	frozen, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	b.JarBaseline = string(frozen)
	b.JarPlugin, b.JarVersion, b.JarSHA256 = snap.Plan.Plugin, snap.Plan.Version, snap.Plan.SHA256
	return nil
}

// applyPair writes only while stopped. Never restart after an ambiguous write.
// The activation step cannot be completed by config readback or a cache receipt.
func (s *DeliveryService) applyPair(ctx context.Context, b *model.DeliveryBatch, t model.DeliveryTarget, items []model.ReleaseManifestItem) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	id := t.TargetID
	step := "prepare"
	defer func() {
		if err != nil {
			s.markStep(t.ID, step, model.DeliveryStepFailed, "PAIRED_DELIVERY_UNCONFIRMED", "需核对原批次和实例状态", "")
			s.failTarget(b.ID, t.ID, step, "PAIRED_DELIVERY_UNCONFIRMED")
		}
	}()
	s.markStep(t.ID, step, model.DeliveryStepRunning, "", "", "")
	if b.ApprovalID == nil || t.State != model.DeliveryTargetStatePending || b.JarReceipt != "" || len(items) == 0 {
		return ErrDeliveryApprovalStale
	}
	base, err := s.pairSnapshot(ctx, b, id, items)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(base)
	p := base.Plan
	if err != nil || string(raw) != b.JarBaseline || p.Version != b.JarVersion || p.Plugin != b.JarPlugin || p.SHA256 != b.JarSHA256 {
		return ErrDeliveryManifestChanged
	}
	path := runtimePath(p.Platform)
	var primary string
	for _, item := range items {
		if item.Path == path {
			primary = item.Digest
		}
	}
	content, err := s.resolve(ctx, b.ManifestID, id, path)
	if err != nil || gitops.ManifestDigest(content) != primary {
		return ErrDeliveryManifestChanged
	}
	if err = s.jars.Distribute(ctx, p); err != nil {
		return err
	}
	// Catalog distribution can take minutes. Confirm that neither the running
	// instance nor the intended bytes changed before taking it out of service.
	again, err := s.pairSnapshot(ctx, b, id, items)
	if err != nil {
		return err
	}
	refreshed, err := json.Marshal(again)
	if err != nil || string(refreshed) != b.JarBaseline {
		return ErrDeliveryManifestChanged
	}
	if live, e := s.resolve(ctx, b.ManifestID, id, path); e != nil || gitops.ManifestDigest(live) != primary {
		return ErrDeliveryManifestChanged
	}
	if err = s.validatePairApproval(b); err != nil {
		return err
	}
	if err = s.checkRollbackBinding(b); err != nil {
		return err
	}
	// Fence concurrent deliveries for this instance before entering maintenance.
	if err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.Instance
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, id).Error; err != nil || row.NodeID != p.NodeID || opHold(tx, id) || row.LifecycleRevision != p.Transition.Revision || gitops.RuntimeIdentity(row) != p.Transition.Identity {
			return ErrDeliveryManifestChanged
		}
		var count int64
		if err := tx.Table("delivery_batches b").Joins("JOIN delivery_targets t ON t.batch_id=b.id").Where("t.target_id = ? AND b.id <> ? AND b.state IN ?", id, b.ID, []model.DeliveryBatchState{model.DeliveryBatchPreparing, model.DeliveryBatchApplying}).Count(&count).Error; err != nil || count != 0 {
			return ErrDeliveryBatchState
		}
		result := tx.Model(&model.DeliveryBatch{}).Where("id = ? AND state = ? AND jar_baseline = ? AND jar_lock_id = ?", b.ID, model.DeliveryBatchPreparing, b.JarBaseline, b.JarLockID).Update("state", model.DeliveryBatchApplying)
		if result.Error != nil || result.RowsAffected != 1 {
			return ErrDeliveryBatchState
		}
		return nil
	}); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err = s.jars.Stop(ctx, p, base.Process); err != nil {
		return err
	}
	checkStopped := func(want string) error {
		current, e := s.jars.Inspect(ctx, p)
		if e != nil || !current.Stopped || current.SHA256 != want || ctx.Err() != nil {
			return ErrDeliveryManifestChanged
		}
		return nil
	}
	if err = checkStopped(base.Process.SHA256); err != nil {
		return err
	}
	for name, expected := range base.Config {
		if hash, e := s.files.HashFile(ctx, id, name); e != nil || hash != expected {
			return ErrDeliveryManifestChanged
		}
	}
	// 此时普通清单的运行快照已失效。只接续本批次刚刚确认的停服代次。
	frozenFiles := make(map[string][]byte, len(items))
	for _, item := range items {
		value, e := s.jarManifests.ResolveStoppedJarContent(ctx, b.ManifestID, id, item.Path, p.Transition)
		if e != nil || gitops.ManifestDigest(value) != item.Digest {
			return ErrDeliveryManifestChanged
		}
		frozenFiles[item.Path] = value
	}
	// 维护窗口内权限可能被撤回。首个写入前再核对申请人、审批人和关联回退单。
	if err = s.validatePairApproval(b); err != nil {
		return err
	}
	if err = s.checkRollbackBinding(b); err != nil {
		return err
	}
	s.markStep(t.ID, step, model.DeliveryStepSucceeded, "", "", "stopped")
	step = "apply"
	s.markStep(t.ID, step, model.DeliveryStepRunning, "", "", "")
	written := 0
	// 远程取件后在同一实例操作门内重查停服凭据和旧摘要，避免并发启动插入写盘窗口。
	if err = s.jars.WriteStopped(ctx, p, base.Process.SHA256, func() error {
		if err := s.validatePairApproval(b); err != nil {
			return err
		}
		for _, item := range items {
			if h, e := s.files.HashFile(ctx, id, item.Path); e != nil || h != base.Config[item.Path] {
				return ErrDeliveryManifestChanged
			}
		}
		for _, item := range items {
			if base.Config[item.Path] == base.Preserved[item.Path].expected(item.Digest) {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if h, e := s.files.HashFile(ctx, id, item.Path); e != nil || h != base.Config[item.Path] {
				return ErrDeliveryManifestChanged
			}
			if e := s.files.WriteFile(ctx, id, item.Path, frozenFiles[item.Path]); e != nil {
				return e
			}
			written++
			if h, e := s.files.HashFile(ctx, id, item.Path); e != nil || h != item.Digest {
				return ErrDeliveryManifestChanged
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if base.Process.SHA256 != p.SHA256 {
		if err = checkStopped(base.Process.SHA256); err != nil {
			return err
		}
		if err = s.jars.Install(ctx, p, base.Process.SHA256); err != nil {
			return err
		}
		written++
	}
	s.markStep(t.ID, step, model.DeliveryStepSucceeded, "", "", fmt.Sprintf("written:%d,unchanged:%d", written, len(items)+1-written))
	step = "readback"
	s.markStep(t.ID, step, model.DeliveryStepRunning, "", "", "")
	if err = checkStopped(p.SHA256); err != nil {
		return err
	}
	for _, item := range items {
		hash, e := s.files.HashFile(ctx, id, item.Path)
		if e != nil || hash != base.Preserved[item.Path].expected(item.Digest) {
			return ErrDeliveryManifestChanged
		}
		s.event(b.ID, &t.ID, "delivery.file_readback", base.Preserved[item.Path].readback(id, item.Path, hash, item.Digest, base.Config[item.Path] != hash), b.CreatedBy)
	}
	s.markStep(t.ID, step, model.DeliveryStepSucceeded, "", "", t.ExpectedDigest)
	step = "activate"
	s.markStep(t.ID, step, model.DeliveryStepRunning, "", "", "")
	if err = s.db.Model(&model.DeliveryTarget{}).Where("id = ?", t.ID).Updates(map[string]any{"state": model.DeliveryTargetStateReadbackOK, "current_step": step, "applied_digest": t.ExpectedDigest}).Error; err != nil {
		return err
	}
	if err = s.jars.Start(ctx, p); err != nil {
		return err
	}
	run, err := s.jars.Confirm(ctx, p, base.Process.Generation)
	if err != nil || run.Stopped || run.SHA256 != p.SHA256 || !validSum(run.Generation) || run.Generation == base.Process.Generation {
		return ErrDeliveryManifestChanged
	}
	evidence := run.Runtime
	run.Runtime = nil
	if evidence == nil || !evidence.Matches(p.Plugin, p.Version) || evidence.Platform != p.Platform || evidence.CheckedAt.Before(b.CreatedAt) || evidence.CheckedAt.After(time.Now().Add(time.Second)) {
		return ErrDeliveryManifestChanged
	}
	if p.Platform == "velocity" {
		if hash, e := s.files.HashFile(ctx, id, path); e != nil || hash != primary {
			return ErrDeliveryManifestChanged
		}
	} else {
		if evidence.ObservedMax != p.Settings.Max || evidence.MOTDVerified != (p.Settings.MOTD != "") || !evidence.ProcessStartedAt.After(b.CreatedAt) {
			return ErrDeliveryManifestChanged
		}
		for _, item := range items {
			live, e := s.files.ReadFile(ctx, id, item.Path)
			if e != nil {
				return ErrDeliveryManifestChanged
			}
			if !sameConfig(item.Path, live, frozenFiles[item.Path]) {
				return ErrDeliveryManifestChanged
			}
		}
	}
	if now, e := s.jars.Inspect(ctx, p); e != nil || now != run {
		return ErrDeliveryManifestChanged
	}
	receipt := model.JarReceipt{Runtime: evidence, TargetID: id, Plugin: p.Plugin, Version: p.Version, SHA256: p.SHA256, ConfigDigest: t.ExpectedDigest, Generation: run.Generation, State: "activated", JarLockID: b.JarLockID, JarLockDigest: b.JarLockDigest}
	encoded, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var live model.Instance
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&live, id).Error != nil || live.LifecycleRevision != p.Transition.Revision+2 || live.Status != model.InstanceStatusRunning ||
			live.PID <= 0 || live.RuntimeDriftPID != 0 || gitops.RuntimeIdentity(live) != p.Transition.Identity {
			return ErrDeliveryManifestChanged
		}
		res := tx.Model(&model.DeliveryBatch{}).Where("id = ? AND state = ? AND jar_lock_id = ? AND jar_lock_digest = ?", b.ID, model.DeliveryBatchApplying, b.JarLockID, b.JarLockDigest).Update("jar_receipt", string(encoded))
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrDeliveryBatchState
		}
		res = tx.Model(&model.DeliveryTarget{}).Where("id = ? AND applied_digest = ? AND current_step = ?", t.ID, t.ExpectedDigest, step).Updates(map[string]any{"state": model.DeliveryTargetStateActivated, "current_step": ""})
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrDeliveryBatchState
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.markStep(t.ID, step, model.DeliveryStepSucceeded, "", "", fmt.Sprintf("activated:%d", len(items)+1))
	s.event(b.ID, &t.ID, "delivery.target_activated", map[string]any{"instanceId": id, "digest": t.ExpectedDigest, "jarSha256": p.SHA256}, b.CreatedBy)
	if s.sample != nil {
		_, _ = s.sample(ctx, b.CreatedBy, id)
	}
	return nil
}

func (s *DeliveryService) validatePairApproval(b *model.DeliveryBatch) error {
	// At this point both direct approval and the approval center have claimed
	// the ticket. Validate the frozen payload again after the slow cache transfer.
	if b.ApprovalID == nil || s.approvals == nil || s.deliveryAuthorizer == nil {
		return ErrDeliveryApprovalRequired
	}
	pending := *b
	pending.State = model.DeliveryBatchPreparing
	return s.validateDeliveryTicket(&pending, 0, nil)
}

func sameConfig(path string, live, frozen []byte) bool {
	a := gitopsconfig.SemanticDigest(path, string(live))
	return a != "" && a == gitopsconfig.SemanticDigest(path, string(frozen))
}

func (p JarPlan) companions() map[string]string {
	out := map[string]string{}
	if p.Global != "" {
		out[gitopsconfig.PaperGlobal] = p.Global
	}
	if p.Defaults != "" {
		out[gitopsconfig.PaperDefaults] = p.Defaults
	}
	return out
}
