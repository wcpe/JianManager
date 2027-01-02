package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"gorm.io/gorm"
)

// RollbackDelivery runs the standard delivery path, including its approval gate.
// Implementations may only return a batch ID, never an assertion of activation.
type RollbackDelivery interface {
	QueueRollback(context.Context, model.RollbackOrder, []uint) (uint, error)
	StartRollback(uint) error
}

func (s *RollbackService) WithReplay(m *ManifestService, d RollbackDelivery) *RollbackService {
	s.manifests, s.delivery = m, d
	return s
}

type replayKey struct {
	target uint
	path   string
}
type replaySelection struct {
	content map[replayKey]string
	plugins bool
}

func (s *ManifestService) replaySelection(ctx context.Context, m model.ReleaseManifest, targets []uint) (replaySelection, error) {
	var out replaySelection
	if m.State != ManifestStateVerified || (m.Environment != "dev" && m.Environment != "test") ||
		!strings.HasPrefix(m.ArtifactLockID, instanceConfigLockPrefix) {
		return out, ErrTargetVersionUnavailable
	}
	var snaps []model.ReleaseManifestTargetSnapshot
	db := s.db.WithContext(ctx)
	if err := db.Where("manifest_id = ?", m.ID).Find(&snaps).Error; err != nil {
		return out, err
	}
	items, err := s.frozenItems(ctx, m, snaps)
	if err != nil {
		return out, err
	}
	lock, err := s.artifactLock(ctx, m.ArtifactLockID)
	out.plugins = strings.HasPrefix(m.ArtifactLockID, pluginLockPrefix)
	if err != nil || !lock.Available || lock.Digest != m.ArtifactLockDigest || ManifestDigest([]byte(lock.Entries)) != lock.Digest ||
		lock.ID != lockPrefix(out.plugins)+lock.Digest {
		return out, ErrArtifactUnavailable
	}
	out.content = map[replayKey]string{}
	seen := map[uint]bool{}
	for _, item := range items {
		if !slices.Contains(targets, item.TargetID) {
			continue
		}
		if item.Kind != "config" || item.Source != "git" || item.Version != m.SourceCommit || item.SecretReference != "" ||
			!manifestDigestPattern.MatchString(item.Digest) || IsTopologyPath(item.Path) ||
			(out.plugins && !pluginconfig.ValidPath(item.Path)) || (!out.plugins && !gitopsconfig.SamplePath(item.Path)) {
			return out, ErrRollbackPathForbidden
		}
		key := replayKey{item.TargetID, item.Path}
		if _, exists := out.content[key]; exists {
			return out, ErrInputChanged
		}
		out.content[key] = item.Digest
		seen[item.TargetID] = true
	}
	if len(seen) != len(targets) || len(out.content) == 0 {
		return out, ErrTargetDrifted
	}
	return out, nil
}

// DeliveryFilesDigest is shared by the publisher and the historical receipt verifier.
func DeliveryFilesDigest(items []model.ReleaseManifestItem) string {
	if len(items) == 1 {
		return items[0].Digest
	}
	digests := make(map[string]string, len(items))
	for _, item := range items {
		digests[item.Path] = item.Digest
	}
	raw, _ := json.Marshal(digests)
	return ManifestDigest(raw)
}

func expectedReceipts(db *gorm.DB, mid uint, ids []uint) (map[uint]string, error) {
	var items []model.ReleaseManifestItem
	if err := db.Where("manifest_id = ? AND target_id IN ?", mid, ids).Find(&items).Error; err != nil {
		return nil, err
	}
	selected := make(map[uint][]model.ReleaseManifestItem)
	for _, row := range items {
		selected[row.TargetID] = append(selected[row.TargetID], row)
	}
	if len(selected) != len(ids) {
		return nil, ErrTargetDrifted
	}
	out := make(map[uint]string)
	for id, files := range selected {
		out[id] = DeliveryFilesDigest(files)
	}
	return out, nil
}

// Only a successful delivery with the exact expected and applied digests is eligible.
func (s *RollbackService) delivered(ctx context.Context, m model.ReleaseManifest, targets []uint) error {
	db := s.db.WithContext(ctx)
	expected, err := expectedReceipts(db, m.ID, targets)
	if err != nil {
		return err
	}
	var rows []model.DeliveryTarget
	err = db.Table("delivery_targets t").Select("t.*").Joins("JOIN delivery_batches b ON b.id = t.batch_id").
		Where("b.created_by = ? AND b.manifest_id = ? AND b.manifest_digest = ? AND b.state = ?", m.CreatedBy, strconv.Itoa(int(m.ID)), m.Digest, model.DeliveryBatchSucceeded).
		Where("t.target_id IN ? AND t.state IN ? AND t.current_step = ?", targets, []model.DeliveryTargetState{model.DeliveryTargetStateReadbackOK, model.DeliveryTargetStateActivated}, "").Find(&rows).Error
	if err != nil {
		return err
	}
	for _, t := range rows {
		if hash, ok := expected[t.TargetID]; ok && hash == t.ExpectedDigest && hash == t.AppliedDigest {
			delete(expected, t.TargetID)
		}
	}
	if len(expected) != 0 {
		return ErrTargetVersionUnavailable
	}
	return nil
}

// 当前分支始终提供交付正文。跨修订时，历史只能作为同仓库已观测的
// 对照样本，且仅允许配置回退。制品锁不能跨绑定沿用。
func replaySource(db *gorm.DB, old model.ReleaseManifest, paired bool) (model.GitOpsSource, error) {
	var src model.GitOpsSource
	if db.First(&src, singletonID).Error != nil || !src.Enabled || src.State != "ready" || old.Revision == 0 || src.Revision < old.Revision {
		return src, ErrSourceChanged
	}
	// 只切换 JAR 时允许沿用同一配置提交。仍然要求独立的新目标快照和全套审批。
	if src.Commit == old.SourceCommit && (!paired || src.Tree != old.SourceTree) {
		return src, ErrSourceChanged
	}
	if src.Revision == old.Revision {
		return src, nil
	}
	if paired || strings.HasPrefix(old.ArtifactLockID, pluginLockPrefix) || src.Owner == "" || src.Repo == "" || src.Branch == "" {
		return src, ErrSourceChanged
	}
	var seen model.GitOpsObservation
	err := db.Where("owner = ? AND repo = ? AND commit_sha = ? AND tree_sha = ?", strings.ToLower(src.Owner), strings.ToLower(src.Repo), old.SourceCommit, old.SourceTree).Order("id").Take(&seen).Error
	if err != nil || seen.Branch == "" || seen.ObservedAt.IsZero() || seen.ObservedAt.After(old.CreatedAt) {
		return src, ErrSourceChanged
	}
	return src, nil
}

// Only replay through a real, reviewed Git revision whose managed projections
// match the selected history exactly. Never synthesize a Git SHA from an order.
func (s *RollbackService) planReplay(ctx context.Context, h model.ReleaseManifest, ids []uint, order *model.RollbackOrder) error {
	old, err := s.manifests.replaySelection(ctx, h, ids)
	if err != nil {
		return err
	}
	history, err := s.history(ctx, h, ids)
	if err != nil {
		return err
	}
	if history.ID != order.HistoryDeliveryID {
		return ErrTargetVersionUnavailable
	}
	order.JarLockID, order.JarLockDigest = history.JarLockID, history.JarLockDigest
	db := s.db.WithContext(ctx)
	src, err := replaySource(db, h, history.ID != 0)
	if err != nil {
		return err
	}
	var managed []model.GitOpsManagedFile
	if err = db.Where("environment = ? AND instance_id IN ?", h.Environment, ids).Find(&managed).Error; err != nil {
		return err
	}
	request := ManifestCreateRequest{TargetIDs: ids, SourceCommit: src.Commit, ExpectedRevision: src.Revision, Environment: h.Environment}
	found := map[replayKey]string{}
	if old.plugins {
		request.ConfigScope = "plugins"
	}
	for _, r := range managed {
		if pluginconfig.ValidPath(r.Path) != old.plugins {
			continue
		}
		key := replayKey{r.InstanceID, r.Path}
		if _, selected := old.content[key]; !selected && old.plugins {
			continue
		}
		if r.SourceID != src.ID || r.BindingRevision != src.Revision || r.SourceCommit != src.Commit || r.SourceTree != src.Tree {
			return ErrSourceChanged
		}
		found[key] = r.ExpectedHash
		if old.plugins {
			request.PluginEntryIDs = append(request.PluginEntryIDs, r.EntryID)
		}
	}
	if !maps.Equal(found, old.content) {
		return ErrInputChanged
	}
	slices.Sort(request.PluginEntryIDs)
	created, err := s.manifests.Create(ctx, h.CreatedBy, request)
	if err != nil {
		return err
	}
	replay := created.Manifest
	if replay == nil || replay.ID == h.ID || replay.SourceCommit != src.Commit || replay.SourceTree != src.Tree {
		return ErrInputChanged
	}
	order.GitCommit = src.Commit
	order.ReplayManifestID = replay.ID
	order.ReplayDigest = replay.Digest
	order.HistoryDigest = h.Digest
	// Select the actual previous deployment. Never use a newer, unrelated draft.
	var recent []model.DeliveryBatch
	if err = db.Model(&model.DeliveryBatch{}).Joins("JOIN delivery_targets AS t ON t.batch_id = delivery_batches.id").
		Where("delivery_batches.created_by = ? AND delivery_batches.state = ? AND t.target_id IN ?", h.CreatedBy, model.DeliveryBatchSucceeded, ids).
		Group("delivery_batches.id").Having("COUNT(DISTINCT t.target_id) = ?", len(ids)).Order("delivery_batches.id DESC").Find(&recent).Error; err != nil {
		return err
	}
	for _, b := range recent {
		id, parseErr := strconv.ParseUint(b.ManifestID, 10, 32)
		if parseErr != nil {
			continue
		}
		candidate, e := s.manifest(ctx, h.CreatedBy, uint(id))
		if e == nil && candidate.Environment == h.Environment && candidate.Digest == b.ManifestDigest &&
			strings.HasPrefix(candidate.ArtifactLockID, instanceConfigLockPrefix) && strings.HasPrefix(candidate.ArtifactLockID, pluginLockPrefix) == old.plugins {
			order.SourceManifestID = candidate.ID
			break
		}
	}
	return s.checkReplay(ctx, *order, ids)
}

func (s *RollbackService) checkReplay(ctx context.Context, o model.RollbackOrder, ids []uint) error {
	old, err := s.manifest(ctx, o.CreatedBy, o.TargetManifestID)
	if err != nil || old.Digest != o.HistoryDigest || old.Environment != o.Environment {
		return ErrTargetVersionUnavailable
	}
	source, err := replaySource(s.db.WithContext(ctx), old, o.HistoryDeliveryID != 0)
	if err != nil || source.Commit != o.GitCommit {
		return ErrSourceChanged
	}
	historical, err := s.manifests.replaySelection(ctx, old, ids)
	if err != nil {
		return err
	}
	history, err := s.history(ctx, old, ids)
	if err != nil {
		return err
	}
	if history.ID != o.HistoryDeliveryID || history.JarLockID != o.JarLockID || history.JarLockDigest != o.JarLockDigest {
		return ErrInputChanged
	}
	if history.ID != 0 {
		if _, err = s.manifests.VerifyJarLock(ctx, o.CreatedBy, ids[0], o.JarLockID, o.JarLockDigest); err != nil {
			return err
		}
	}
	current, err := s.manifest(ctx, o.CreatedBy, o.ReplayManifestID)
	if err != nil || current.Environment != o.Environment || current.Digest != o.ReplayDigest || current.SourceCommit != o.GitCommit || current.ID == old.ID || source.Revision != current.Revision || source.Tree != current.SourceTree {
		return ErrApprovalStale
	}
	proof, err := s.manifests.Verify(ctx, o.CreatedBy, current.ID)
	if err != nil {
		return err
	}
	if proof.State != ManifestStateVerified {
		return ErrInputChanged
	}
	current.State = proof.State
	selected, err := s.manifests.replaySelection(ctx, current, ids)
	if err != nil {
		return err
	}
	if historical.plugins != selected.plugins || !maps.Equal(historical.content, selected.content) {
		return ErrInputChanged
	}
	return nil
}

func (s *RollbackService) Execute(ctx context.Context, actor, id uint, allowed func(uint) bool) (*RollbackOrderView, error) {
	if s.delivery == nil || s.manifests == nil {
		return nil, ErrTargetVersionUnavailable
	}
	var order model.RollbackOrder
	if err := s.db.WithContext(ctx).First(&order, id).Error; err != nil {
		return nil, ErrNotFound
	}
	if actor == 0 || (actor != order.CreatedBy && actor != order.ApprovedBy) {
		return nil, ErrForbidden
	}
	var ids []uint
	if json.Unmarshal([]byte(order.TargetIDsJSON), &ids) != nil || len(ids) == 0 {
		return nil, ErrTargetDrifted
	}
	for _, i := range ids {
		if allowed == nil || !allowed(i) || !manifestTargetAllowed(ctx, i) {
			return nil, ErrForbidden
		}
	}
	if order.ApprovalState != model.RollbackApprovalApproved || order.ApprovedBy == 0 || (order.ApprovedBy == order.CreatedBy && ((order.Environment != "test" && order.Environment != "dev") || !rollbackAuthorized(ctx, order.CreatedBy, order.ApprovedBy, ids))) || order.ReplayManifestID == 0 {
		return nil, ErrRollbackConflict
	}
	if order.FailureCode == "RECEIPT_UNCONFIRMED" || order.FailureCode == "DELIVERY_INTERRUPTED" {
		return nil, ErrRollbackConflict
	}
	retryPending := order.State == model.RollbackStatusPaused && order.FailureCode == deliveryNotStarted && order.DeliveryID != 0
	if order.DeliveryID != 0 && !retryPending {
		if err := s.SyncDelivery(ctx, order.DeliveryID); err != nil {
			return nil, err
		}
		return s.Get(ctx, order.CreatedBy, id)
	}
	if order.State != model.RollbackStatusApproved && order.State != model.RollbackStatusPaused {
		return nil, ErrRollbackConflict
	}
	if retryPending {
		var b model.DeliveryBatch
		if err := s.db.WithContext(ctx).First(&b, order.DeliveryID).Error; err != nil {
			return nil, err
		}
		if b.State != model.DeliveryBatchPending {
			return nil, ErrRollbackConflict
		}
		if err := ValidateRollbackBatch(s.db.WithContext(ctx), order, b); err != nil {
			return nil, err
		}
	}
	if err := s.checkReplay(ctx, order, ids); err != nil {
		return nil, err
	}
	for _, v := range ids {
		if !allowed(v) {
			return nil, ErrForbidden
		}
	}
	if !rollbackAuthorized(ctx, order.CreatedBy, order.ApprovedBy, ids) {
		return nil, ErrForbidden
	}
	claimed := s.db.WithContext(ctx).Model(&model.RollbackOrder{}).
		Where("id = ? AND state = ? AND delivery_id = ? AND approval_state = ? AND failure_code = ?", id, order.State, order.DeliveryID, model.RollbackApprovalApproved, order.FailureCode).
		Updates(map[string]any{"state": model.RollbackStatusRunning, "failure_code": ""})
	if claimed.Error != nil {
		return nil, claimed.Error
	}
	if claimed.RowsAffected != 1 {
		return nil, ErrRollbackConflict
	}
	bid := order.DeliveryID
	db := s.db.WithContext(context.WithoutCancel(ctx))
	pause := func(code string, cause error) error {
		return errors.Join(cause, pauseReplay(db, order.ID, code))
	}
	if bid == 0 {
		var err error
		bid, err = s.delivery.QueueRollback(ctx, order, ids)
		if err != nil || bid == 0 {
			if err == nil {
				err = ErrRollbackConflict
			}
			return nil, pause("DISPATCH_UNCONFIRMED", err)
		}
		bound := db.Model(&model.RollbackOrder{}).Where("id = ? AND state = ? AND delivery_id = 0", id, model.RollbackStatusRunning).Update("delivery_id", bid)
		if bound.Error != nil {
			return nil, pause("DISPATCH_UNCONFIRMED", bound.Error)
		}
		if bound.RowsAffected != 1 {
			return nil, ErrRollbackConflict
		}
	}
	if ctx.Err() != nil || !rollbackAuthorized(ctx, order.CreatedBy, order.ApprovedBy, ids) {
		// A queued batch may already carry a separate approval ticket.
		// Reconcile it without authorizing a dispatch or inviting a second one.
		if err := s.syncDelivery(context.WithoutCancel(ctx), bid, true); err != nil {
			return nil, pause("RECEIPT_UNCONFIRMED", err)
		}
		// A disconnected browser can lose the acknowledgement after the
		// approval was committed. Return the existing conflict signal, never a
		// permission denial, and let a fresh read show the bound batch.
		if ctx.Err() != nil {
			return nil, ErrRollbackConflict
		}
		return nil, ErrForbidden
	}
	// The batch now owns approval, progress and activation. Execute synchronously
	// so callers never see an invented success or a lost background error.
	err := s.delivery.StartRollback(bid)
	if syncErr := s.syncDelivery(context.WithoutCancel(ctx), bid, true); syncErr != nil {
		return nil, pause("RECEIPT_UNCONFIRMED", syncErr)
	}
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, order.CreatedBy, id)
}

func (s *RollbackService) SyncDelivery(ctx context.Context, bid uint) error {
	return s.syncDelivery(ctx, bid, false)
}

func (s *RollbackService) syncDelivery(ctx context.Context, bid uint, dispatchEnded bool) error {
	if bid == 0 {
		return ErrInvalidRequest
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var o model.RollbackOrder
		if err := tx.Where("delivery_id = ?", bid).First(&o).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var b model.DeliveryBatch
		if err := tx.First(&b, bid).Error; err != nil {
			return err
		}
		if !matchesBatch(o, b) {
			return ErrInputChanged
		}
		var rows []model.DeliveryTarget
		if err := tx.Where("batch_id = ?", bid).Find(&rows).Error; err != nil {
			return err
		}
		var ids []uint
		if json.Unmarshal([]byte(o.TargetIDsJSON), &ids) != nil || len(ids) != len(rows) || len(rows) == 0 {
			return ErrTargetDrifted
		}
		expected, err := expectedReceipts(tx, o.ReplayManifestID, ids)
		if err != nil {
			return err
		}
		if o.HistoryDeliveryID != 0 && b.State == model.DeliveryBatchSucceeded {
			if len(ids) != 1 || !replayJarActivated(tx, o, b, rows[0], expected[ids[0]]) {
				return ErrInputChanged
			}
		}
		status := model.RollbackStatusRunning
		code := ""
		switch b.State {
		case model.DeliveryBatchPending:
			if dispatchEnded || o.FailureCode == deliveryNotStarted {
				status, code = model.RollbackStatusPaused, deliveryNotStarted
			}
		case model.DeliveryBatchAwaitingApproval:
			status = model.RollbackStatusPaused
			code = "DELIVERY_APPROVAL_REQUIRED"
		case model.DeliveryBatchFailed, model.DeliveryBatchCancelled:
			status = model.RollbackStatusFailed
			code = "DELIVERY_FAILED"
		case model.DeliveryBatchPaused:
			status = model.RollbackStatusPaused
			code = "DELIVERY_PAUSED"
		case model.DeliveryBatchSucceeded:
			status = model.RollbackStatusSucceeded
		}
		for _, t := range rows {
			if expected[t.TargetID] == "" {
				return ErrTargetDrifted
			}
			if expected[t.TargetID] != t.ExpectedDigest {
				return ErrInputChanged
			}
			st, reason, fail := status, "", code
			switch t.State {
			case model.DeliveryTargetStateActivated, model.DeliveryTargetStateReadbackOK:
				if t.ExpectedDigest == "" || t.ExpectedDigest != expected[t.TargetID] || t.AppliedDigest != t.ExpectedDigest || t.CurrentStep != "" {
					return ErrInputChanged
				}
				// 联合回退在制品或新进程回执缺失时保持批次状态。
				if o.HistoryDeliveryID != 0 && b.State != model.DeliveryBatchSucceeded {
					break
				}
				st, fail = model.RollbackStatusSucceeded, ""
				if t.State == model.DeliveryTargetStateReadbackOK {
					reason = "disk_written_pending_restart"
				} else {
					reason = "activated"
				}
			case model.DeliveryTargetStateFailed:
				st, fail = model.RollbackStatusFailed, "DELIVERY_FAILED"
			}
			if status == model.RollbackStatusSucceeded && reason == "" {
				return ErrInputChanged
			}
			delete(expected, t.TargetID)
			r := tx.Model(&model.RollbackTarget{}).Where("order_id = ? AND instance_id = ?", o.ID, t.TargetID).Updates(map[string]any{"state": st, "reason": reason, "failure_code": fail})
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return ErrTargetDrifted
			}
		}
		return tx.Model(&o).Updates(map[string]any{"state": status, "failure_code": code}).Error
	})
}
